package fishaudio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// These tests guard what outside reviews of the realtime stream found: the
// producer side of the audio channel, which error a session reports, and the
// drain of the server's last events after a write fails.

// The producer pattern the README and the GoDoc show: start after
// StreamWebSocket, a new slice for each chunk, select on Done. Every chunk
// arrives whole and in order.
func TestASRRealtime_ProducerWithFreshSlices(t *testing.T) {
	asrTestDeadline(t)
	const chunks = 200
	received := make(chan [][]byte, 1)
	f := newFakeASRServer(t, func(c *fakeASRConn) {
		if c.start() == nil {
			return
		}
		var got [][]byte
		for {
			m, _, ok := c.recv()
			if !ok {
				break
			}
			if m["type"] == "audio_done" {
				c.done()
				break
			}
			if data, ok := m["data"].([]byte); ok {
				got = append(got, data)
			}
		}
		received <- got
	})

	audio := make(chan []byte)
	stream := mustStream(t, f, context.Background(), audio, nil)
	go func() {
		defer close(audio)
		for i := 0; i < chunks; i++ {
			chunk := bytes.Repeat([]byte{byte(i)}, 64) // a new slice each time
			select {
			case audio <- chunk:
			case <-stream.Done():
				return
			}
		}
	}()
	collect(t, stream)
	if err := stream.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	got := <-received
	if len(got) != chunks {
		t.Fatalf("server got %d chunks, want %d", len(got), chunks)
	}
	for i, chunk := range got {
		if want := bytes.Repeat([]byte{byte(i)}, 64); !bytes.Equal(chunk, want) {
			t.Fatalf("chunk %d = %v, want %v", i, chunk[:4], want[:4])
		}
	}
}

// The session ends before the audio does. A producer that selects on Done is
// released; without Done it would block on its next send for ever, because
// the SDK reads no more audio.
func TestASRRealtime_DoneReleasesTheProducer(t *testing.T) {
	asrTestDeadline(t)
	ends := map[string]func(c *fakeASRConn){
		"server error": func(c *fakeASRConn) {
			c.fail("invalid_config", 400, "bad", 4400)
		},
		"lost connection": func(c *fakeASRConn) {
			_ = c.conn.UnderlyingConn().Close()
		},
		"close by the caller": func(c *fakeASRConn) {
			c.waitClosed(5 * time.Second)
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			started := make(chan struct{})
			f := newFakeASRServer(t, func(c *fakeASRConn) {
				if c.start() == nil {
					return
				}
				<-started
				end(c)
			})
			audio := make(chan []byte)
			stream := mustStream(t, f, context.Background(), audio, nil)

			producerDone := make(chan struct{})
			go func() {
				defer close(producerDone)
				for {
					select {
					case audio <- pcm(20):
					case <-stream.Done():
						return
					}
				}
			}()
			close(started)
			if name == "close by the caller" {
				_ = stream.Close()
			} else {
				collect(t, stream)
			}
			within(t, "the producer to return", func() { <-producerDone })
			select {
			case <-stream.Done():
			default:
				t.Error("Done() is not closed after the session ended")
			}
		})
	}
}

// Done is closed by a normal end too, and is the same channel every call.
func TestASRRealtime_DoneAfterNormalEnd(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeASRServer(t, func(c *fakeASRConn) {
		if c.start() != nil {
			c.serve2()
		}
	})
	stream := mustStream(t, f, context.Background(), audioOf(pcm(20)), nil)
	if first, second := stream.Done(), stream.Done(); first != second {
		t.Error("Done() returns a different channel on each call")
	}
	select {
	case <-stream.Done():
		t.Fatal("Done() is closed while the session is open")
	default:
	}
	collect(t, stream)
	within(t, "Done to close", func() { <-stream.Done() })
}

// Only an error the server could not recover from, or server_restarting,
// explains how a session ends. A recoverable error the session survived does
// not, even when nothing else came between it and the close.
func TestASRRealtime_ReportedErrorIsTheOneThatEndsTheSession(t *testing.T) {
	asrTestDeadline(t)
	tests := []struct {
		name   string
		script func(c *fakeASRConn)
		want   ASRRealtimeError
	}{
		{
			name: "recoverable error, then an unrelated close",
			script: func(c *fakeASRConn) {
				c.send(msg{"type": "error", "code": 400, "error_type": "invalid_request", "message": "dropped bad chunk",
					"request_id": "r-old", "recoverable": true})
				time.Sleep(50 * time.Millisecond)
				c.close(4408, "idle timeout")
			},
			want: ASRRealtimeError{Message: "idle timeout", CloseCode: 4408},
		},
		{
			name: "server_restarting, then an engine error and a degraded commit",
			script: func(c *fakeASRConn) {
				c.send(msg{"type": "error", "code": 503, "error_type": "server_restarting", "message": "restarting",
					"request_id": "req-restart", "recoverable": true})
				c.send(msg{"type": "error", "code": 500, "error_type": "engine_error", "message": "engine",
					"request_id": "req-engine", "recoverable": true})
				c.send(msg{"type": "committed", "turn_index": 0, "text": "last draft", "reason": "finalize",
					"user_turn": true, "degraded": true})
				c.close(1012, "")
			},
			want: ASRRealtimeError{Message: "restarting", ErrorType: "server_restarting", Code: 503, RequestID: "req-restart", CloseCode: 1012},
		},
		{
			name: "recoverable error, then a fatal one",
			script: func(c *fakeASRConn) {
				c.send(msg{"type": "error", "code": 400, "error_type": "invalid_request", "message": "dropped",
					"request_id": "r-old", "recoverable": true})
				c.fail("max_duration_exceeded", 413, "session too long", 4413)
			},
			want: ASRRealtimeError{Message: "session too long", ErrorType: "max_duration_exceeded", Code: 413, RequestID: "req-1", CloseCode: 4413},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeASRServer(t, func(c *fakeASRConn) {
				if c.start() != nil {
					tt.script(c)
				}
			})
			stream := mustStream(t, f, context.Background(), make(chan []byte), nil)
			collect(t, stream)
			var rtErr *ASRRealtimeError
			if !errors.As(stream.Err(), &rtErr) {
				t.Fatalf("Err() = %T (%v), want *ASRRealtimeError", stream.Err(), stream.Err())
			}
			if *rtErr != tt.want {
				t.Errorf("Err() = %+v, want %+v", *rtErr, tt.want)
			}
		})
	}
}

// shutWrites makes every later write of the stream fail, as when the network
// refuses to send while reads still arrive.
func shutWrites(t *testing.T, stream *ASRRealtimeStream) {
	t.Helper()
	if err := stream.conn.NetConn().(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
}

// After server_restarting the server commits the open turn and closes with
// 1012. A write that fails meanwhile must not cut that short: the commit is
// the user's last words.
func TestASRRealtime_WriteFailureAfterServerRestarting(t *testing.T) {
	asrTestDeadline(t)
	const grace = 50 * time.Millisecond
	oldGrace := asrCloseGrace
	asrCloseGrace = grace
	var stream *ASRRealtimeStream
	defer func() {
		if stream != nil {
			stream.wg.Wait()
		}
		asrCloseGrace = oldGrace
	}()

	commit := make(chan struct{})
	f := newFakeASRServer(t, func(c *fakeASRConn) {
		if c.start() == nil {
			return
		}
		c.send(msg{"type": "error", "code": 503, "error_type": "server_restarting", "message": "restarting",
			"request_id": "req-1", "recoverable": true})
		<-commit
		c.commit("please cancel my order", "finalize")
		c.close(1012, "")
	})
	opts := DefaultWebSocketOptions()
	opts.PingInterval = 0
	var err error
	stream, err = f.client().ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, opts)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	within(t, "server_restarting to arrive", func() {
		for !stream.restarting.Load() {
			time.Sleep(time.Millisecond)
		}
	})
	shutWrites(t, stream)
	if err := stream.Finalize(); err == nil {
		t.Fatal("Finalize() = nil on a connection that cannot be written to")
	}
	time.Sleep(4 * grace) // well past the wait that follows a failed send
	select {
	case <-stream.done:
		t.Fatalf("the failed send ended the session, with %v", stream.Err())
	default:
	}
	close(commit)

	events := collect(t, stream)
	if got, want := eventTypes(events), []string{"session_started", "error", "committed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	var rtErr *ASRRealtimeError
	if !errors.As(stream.Err(), &rtErr) {
		t.Fatalf("Err() = %T (%v), want *ASRRealtimeError", stream.Err(), stream.Err())
	}
	want := ASRRealtimeError{Message: "restarting", ErrorType: "server_restarting", Code: 503, RequestID: "req-1", CloseCode: 1012}
	if *rtErr != want {
		t.Errorf("Err() = %+v, want %+v", *rtErr, want)
	}
	assertNoASRGoroutines(t)
}

// The WebSocket library answers a ping inside the read. If that pong cannot
// be written after the server's fatal error, the read must go on: the server
// is still committing the open turn.
func TestASRRealtime_FailedPongAfterFatalErrorKeepsTheDrain(t *testing.T) {
	asrTestDeadline(t)
	ping := make(chan struct{})
	f := newFakeASRServer(t, func(c *fakeASRConn) {
		if c.start() == nil {
			return
		}
		c.send(msg{"type": "error", "code": 413, "error_type": "max_duration_exceeded", "message": "session too long",
			"request_id": "req-1", "recoverable": false})
		<-ping
		_ = c.conn.WriteControl(websocket.PingMessage, []byte("ping"), time.Now().Add(time.Second))
		time.Sleep(50 * time.Millisecond) // the client has tried its pong
		c.commit("please cancel my order", "finalize")
		c.close(4413, "max duration exceeded")
	})
	opts := DefaultWebSocketOptions()
	opts.PingInterval = 0
	stream, err := f.client().ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, opts)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	t.Cleanup(func() {
		_ = stream.Close()
		assertNoASRGoroutines(t)
	})
	within(t, "the fatal error to arrive", func() {
		for !stream.fatal.Load() {
			time.Sleep(time.Millisecond)
		}
	})
	shutWrites(t, stream)
	close(ping)

	if got, want := eventTypes(collect(t, stream)), []string{"session_started", "committed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
	var rtErr *ASRRealtimeError
	if !errors.As(stream.Err(), &rtErr) {
		t.Fatalf("Err() = %T (%v), want *ASRRealtimeError", stream.Err(), stream.Err())
	}
	want := ASRRealtimeError{Message: "session too long", ErrorType: "max_duration_exceeded", Code: 413, RequestID: "req-1", CloseCode: 4413}
	if *rtErr != want {
		t.Errorf("Err() = %+v, want %+v", *rtErr, want)
	}
}

// A pong that fails with no server error before it ends the session as any
// failed write does: after the grace, with a *WebSocketError.
func TestASRRealtime_FailedPongEndsTheSession(t *testing.T) {
	asrTestDeadline(t)
	shortGrace(t)
	release := make(chan struct{})
	ping := make(chan struct{})
	f := newFakeASRServer(t, func(c *fakeASRConn) {
		if c.start() == nil {
			return
		}
		<-ping
		_ = c.conn.WriteControl(websocket.PingMessage, []byte("ping"), time.Now().Add(time.Second))
		<-release
	})
	t.Cleanup(func() { close(release) })
	opts := DefaultWebSocketOptions()
	opts.PingInterval = 0
	stream := mustStreamWith(t, f, opts)
	shutWrites(t, stream)
	close(ping)

	collect(t, stream)
	var wsErr *WebSocketError
	if !errors.As(stream.Err(), &wsErr) {
		t.Fatalf("Err() = %T (%v), want *WebSocketError", stream.Err(), stream.Err())
	}
	if want := "failed to send pong"; !bytes.Contains([]byte(wsErr.Message), []byte(want)) {
		t.Errorf("Err() = %q, want it to mention %q", wsErr.Message, want)
	}
}

func mustStreamWith(t *testing.T, f *fakeASRServer, opts *WebSocketOptions) *ASRRealtimeStream {
	t.Helper()
	stream, err := f.client().ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, opts)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", fmt.Sprint(err))
	}
	t.Cleanup(func() {
		_ = stream.Close()
		assertNoASRGoroutines(t)
	})
	return stream
}
