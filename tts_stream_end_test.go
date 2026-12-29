package fishaudio

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

// --- How a StreamWebSocket stream ends ---

// wsEndTimeout is how long a test waits for something that should happen at once.
const wsEndTimeout = 2 * time.Second

// raceRuns is how often a test repeats an ending whose outcome depends on
// which goroutine is faster. Every run opens a TCP connection; wsEndServer
// resets it once the client has closed it (releaseClientPort), so repeating
// the suite does not use up local ports. FISH_TEST_RACE_RUNS sets another
// count.
var raceRuns = func() int {
	if n, err := strconv.Atoi(os.Getenv("FISH_TEST_RACE_RUNS")); err == nil && n > 0 {
		return n
	}
	return 1000
}()

// streamGoroutines counts the live goroutines of WebSocket streams.
func streamGoroutines() int {
	var buf bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&buf, 2)
	n := 0
	for _, g := range strings.Split(buf.String(), "\n\n") {
		// The goroutines are started in startWebSocketStream; in v1.2.0
		// they were started in StreamWebSocket.
		if strings.Contains(g, "created by github.com/fishaudio/fish-audio-go.startWebSocketStream") ||
			strings.Contains(g, "created by github.com/fishaudio/fish-audio-go.(*TTSService).StreamWebSocket") {
			n++
		}
	}
	return n
}

// requireNoStreamGoroutines fails the test if goroutines of a stream are still
// alive after wait. Pass 0 where they must be gone already.
func requireNoStreamGoroutines(t *testing.T, wait time.Duration) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for {
		n := streamGoroutines()
		if n == 0 {
			return
		}
		if !time.Now().Before(deadline) {
			t.Errorf("%d stream goroutines still alive, want 0", n)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// wsEndServer is a local server for /v1/tts/live. It reads the start event,
// runs serve in its own goroutine, and reports on clientGone how the client's
// side of the connection ended. It keeps reading what the client sends and
// does not close the connection unless serve does.
func wsEndServer(t *testing.T, serve func(conn *websocket.Conn)) (client *Client, clientGone <-chan error) {
	t.Helper()
	gone := make(chan error, 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		// Read start event
		report := func(err error) {
			select {
			case gone <- err:
			default: // the test does not look at clientGone
			}
		}
		if _, _, err := conn.ReadMessage(); err != nil {
			report(err)
			return
		}
		go serve(conn)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				report(err)
				releaseClientPort(conn, err)
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL)), gone
}

// releaseClientPort makes the server's coming Close reset the connection
// when the client has already closed TCP. The SDK closes the connection
// first, so without this each such stream leaves the client's local port in
// TIME_WAIT for 2*MSL (30 s on macOS); the race tests open about 10,000
// streams per run, and -count=4 ran out of local ports.
//
// gorilla reports the end of the TCP stream, with no close frame, as close
// code 1006. Only then is the connection reset: the client has closed, so it
// loses nothing. Any other error (a close frame, a connection the test's
// serve function closed itself) is left to the normal close.
func releaseClientPort(conn *websocket.Conn, readErr error) {
	if !websocket.IsCloseError(readErr, websocket.CloseAbnormalClosure) {
		return
	}
	if tcp, ok := conn.NetConn().(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
}

func wsSend(conn *websocket.Conn, resp wsResponse) error {
	data, _ := msgpack.Marshal(resp)
	return conn.WriteMessage(websocket.BinaryMessage, data)
}

// requireClientGone fails the test if the server does not see the client's
// side of the connection end.
func requireClientGone(t *testing.T, clientGone <-chan error) {
	t.Helper()
	select {
	case <-clientGone: //nolint:errcheck // the value is the read error that shows the client left
	case <-time.After(wsEndTimeout):
		t.Error("server did not see the client close the connection")
	}
}

// collectWithin runs Collect and fails the test if the stream does not end.
func collectWithin(t *testing.T, stream *WebSocketAudioStream) ([]byte, error) {
	t.Helper()
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := stream.Collect()
		done <- result{data, err}
	}()
	select {
	case r := <-done:
		return r.data, r.err
	case <-time.After(wsEndTimeout):
		t.Fatalf("stream did not end within %v", wsEndTimeout)
		return nil, nil
	}
}

func closedTextChan() chan string {
	textChan := make(chan string)
	close(textChan)
	return textChan
}

// activeTextChan is a caller that keeps sending text until stop is called.
func activeTextChan(text string) (textChan chan string, stop func()) {
	textChan = make(chan string)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case textChan <- text:
			case <-done:
				return
			}
		}
	}()
	return textChan, func() { close(done) }
}

// waitForEnd waits until the stream's result is committed.
func waitForEnd(t *testing.T, stream *WebSocketAudioStream) {
	t.Helper()
	select {
	case <-stream.result.done:
	case <-time.After(wsEndTimeout):
		t.Fatal("the stream did not end")
	}
}

// waitForBufferedAudio waits until the stream holds a chunk the caller has
// not read yet.
func waitForBufferedAudio(t *testing.T, stream *WebSocketAudioStream) {
	t.Helper()
	deadline := time.Now().Add(wsEndTimeout)
	for len(stream.audioChan) == 0 {
		if !time.Now().Before(deadline) {
			t.Fatal("no audio arrived")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTTSService_StreamWebSocket_CloseReleasesConnection(t *testing.T) {
	// The server keeps sending audio and never finishes.
	client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {
		for wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")}) == nil {
			time.Sleep(time.Millisecond)
		}
	})

	// The caller never closes the text channel.
	stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	if !stream.Next() {
		t.Fatalf("Next() = false, want a chunk; Err() = %v", stream.Err())
	}

	if err := stream.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	requireNoStreamGoroutines(t, 0)
	requireClientGone(t, clientGone)

	if stream.Next() {
		t.Error("Next() should return false after Close()")
	}
	if err := stream.Err(); err != nil {
		t.Errorf("Err() = %v, want nil after Close()", err)
	}
	if err := stream.Close(); err != nil {
		t.Errorf("second Close() error = %v", err)
	}
}

func TestTTSService_StreamWebSocket_CloseWithUnreadAudio(t *testing.T) {
	// More audio than the stream buffers, then finish. The caller reads none of it.
	sent := make(chan struct{})
	client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {
		for i := 0; i < 300; i++ {
			_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
		}
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
		close(sent)
	})

	stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	<-sent
	time.Sleep(100 * time.Millisecond) // let the reader fill the buffer

	if err := stream.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	requireNoStreamGoroutines(t, 0)
	requireClientGone(t, clientGone)

	// The audio that was not read is dropped.
	if stream.Next() {
		t.Error("Next() should return false after Close()")
	}
}

func TestTTSService_StreamWebSocket_CloseUnblocksNext(t *testing.T) {
	// The server sends nothing.
	client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {})

	stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}

	nextDone := make(chan bool, 1)
	go func() { nextDone <- stream.Next() }()
	time.Sleep(50 * time.Millisecond) // Next is now waiting for audio

	closeDone := make(chan error, 1)
	go func() { closeDone <- stream.Close() }()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Errorf("Close() error = %v", err)
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("Close() did not return while Next() was waiting")
	}
	select {
	case ok := <-nextDone:
		if ok {
			t.Error("Next() = true, want false after Close()")
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("Next() did not return after Close()")
	}
	if err := stream.Err(); err != nil {
		t.Errorf("Err() = %v, want nil after Close()", err)
	}
	requireNoStreamGoroutines(t, 0)
	requireClientGone(t, clientGone)
}

func TestTTSService_StreamWebSocket_CloseUnblocksRead(t *testing.T) {
	// The server sends nothing.
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {})

	stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}

	readDone := make(chan error, 1)
	go func() {
		_, err := stream.Read(make([]byte, 16))
		readDone <- err
	}()
	time.Sleep(50 * time.Millisecond) // Read is now waiting for audio

	go func() { _ = stream.Close() }()

	select {
	case err := <-readDone:
		if err != io.EOF {
			t.Errorf("Read() error = %v, want io.EOF after Close()", err)
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("Read() did not return after Close()")
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

func TestTTSService_StreamWebSocket_CloseAfterFinish(t *testing.T) {
	client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
	})

	stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}

	data, err := collectWithin(t, stream)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if string(data) != "audio_chunk" {
		t.Errorf("Collect() = %q, want %q", string(data), "audio_chunk")
	}

	// A finished stream has released everything without Close.
	requireNoStreamGoroutines(t, wsEndTimeout)
	requireClientGone(t, clientGone)

	for i := 0; i < 2; i++ {
		if err := stream.Close(); err != nil {
			t.Errorf("Close() after finish error = %v", err)
		}
	}
	if err := stream.Err(); err != nil {
		t.Errorf("Err() = %v, want nil", err)
	}
}

func TestTTSService_StreamWebSocket_ServerErrorMessage(t *testing.T) {
	tests := []struct {
		name    string
		message map[string]string
		want    string
	}{
		{
			// Observed in production on 2026-11-26 for an unknown
			// reference_id: this message, then nothing, connection left open.
			name:    "with text",
			message: map[string]string{"event": "error", "error": "Reference not found"},
			want:    "Reference not found",
		},
		{
			name:    "without text",
			message: map[string]string{"event": "error"},
			want:    "server reported an error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {
				data, _ := msgpack.Marshal(tt.message)
				_ = conn.WriteMessage(websocket.BinaryMessage, data)
			})

			stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
			if err != nil {
				t.Fatalf("StreamWebSocket() error = %v", err)
			}

			var data []byte
			data, err = collectWithin(t, stream)
			if data != nil {
				t.Errorf("Collect() returned %q with its error, want no audio", data)
			}
			var wsErr *WebSocketError
			if !errors.As(err, &wsErr) {
				t.Fatalf("expected *WebSocketError, got %T: %v", err, err)
			}
			if wsErr.Message != tt.want {
				t.Errorf("error message = %q, want %q", wsErr.Message, tt.want)
			}
			if stream.Next() {
				t.Error("Next() should return false after error")
			}
			if _, err := stream.Read(make([]byte, 16)); err != error(wsErr) {
				t.Errorf("Read() after error = %v, want %v", err, wsErr)
			}

			requireNoStreamGoroutines(t, wsEndTimeout)
			requireClientGone(t, clientGone)

			// Close after the end keeps the stream's error.
			if err := stream.Close(); err != nil {
				t.Errorf("Close() error = %v", err)
			}
			if stream.Err() != error(wsErr) {
				t.Errorf("Err() after Close() = %v, want %v", stream.Err(), wsErr)
			}
		})
	}
}

func TestTTSService_StreamWebSocket_ClosedBeforeFinish(t *testing.T) {
	tests := []struct {
		name string
		// end closes the connection from the server side.
		end      func(conn *websocket.Conn)
		wantCode int // 0: no close frame arrives
	}{
		{
			// Observed in production on 2026-11-26 for format "flac9": no
			// message, then a close frame without a status code.
			name: "close frame without status code",
			end: func(conn *websocket.Conn) {
				_ = conn.WriteControl(websocket.CloseMessage, []byte{}, time.Now().Add(time.Second))
			},
			wantCode: websocket.CloseNoStatusReceived,
		},
		{
			name: "normal closure",
			end: func(conn *websocket.Conn) {
				msg := websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")
				_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
			},
			wantCode: websocket.CloseNormalClosure,
		},
		{
			name: "connection dropped",
			end: func(conn *websocket.Conn) {
				_ = conn.UnderlyingConn().Close()
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, _ := wsEndServer(t, func(conn *websocket.Conn) {
				_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
				tt.end(conn)
			})

			stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
			if err != nil {
				t.Fatalf("StreamWebSocket() error = %v", err)
			}
			time.Sleep(50 * time.Millisecond) // the connection is gone before the caller reads

			// Audio that arrived before the connection closed is not lost.
			if !stream.Next() {
				t.Fatalf("Next() = false, want the chunk sent before the close; Err() = %v", stream.Err())
			}
			if string(stream.Bytes()) != "audio_chunk" {
				t.Errorf("Bytes() = %q, want %q", string(stream.Bytes()), "audio_chunk")
			}

			// The error is the connection's own, so gorilla's helpers work on it.
			_, err = collectWithin(t, stream)
			if err == nil {
				t.Fatal("Collect() error = nil, want the error that ended the connection")
			}
			if tt.wantCode != 0 && !websocket.IsCloseError(err, tt.wantCode) {
				t.Errorf("Collect() error = %v, want close code %d", err, tt.wantCode)
			}

			requireNoStreamGoroutines(t, wsEndTimeout)
		})
	}
}

func TestTTSService_StreamWebSocket_FinishErrorAlwaysReported(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "error"})
	})

	// The error must reach the caller every time, after the audio, also when
	// the stream has already ended before the caller starts to read.
	for i := 0; i < raceRuns; i++ {
		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		if i%2 == 0 {
			waitForEnd(t, stream)
		}

		if !stream.Next() || string(stream.Bytes()) != "audio_chunk" {
			t.Fatalf("stream %d: Next() did not return the chunk; Err() = %v", i, stream.Err())
		}
		if err := stream.Err(); err != nil {
			t.Fatalf("stream %d: Err() = %v before the end of the audio, want nil", i, err)
		}
		_, err = collectWithin(t, stream)
		var wsErr *WebSocketError
		if !errors.As(err, &wsErr) || wsErr.Message != "stream finished with error" {
			t.Fatalf("stream %d: Collect() error = %v, want *WebSocketError %q", i, err, "stream finished with error")
		}
	}

	requireNoStreamGoroutines(t, wsEndTimeout)
}

func TestTTSService_StreamWebSocket_UndecodableMessage(t *testing.T) {
	client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte{0xc1}) // not MessagePack
	})

	stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	waitForEnd(t, stream)

	if !stream.Next() || string(stream.Bytes()) != "audio_chunk" {
		t.Fatalf("Next() did not return the chunk; Err() = %v", stream.Err())
	}
	_, err = collectWithin(t, stream)
	if err == nil || !strings.Contains(err.Error(), "failed to decode response") {
		t.Errorf("Collect() error = %v, want a decode error", err)
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
	requireClientGone(t, clientGone)
}

func TestTTSService_StreamWebSocket_EndsWhileSendingText(t *testing.T) {
	// The caller is still sending text when the server ends the stream. The
	// reader and the writer can both notice first. Whichever does, the audio
	// that was received comes first and the stream ends with an error.
	tests := []struct {
		name string
		end  func(conn *websocket.Conn)
		// check looks at the stream's error, which is not nil.
		check func(t *testing.T, err error)
	}{
		{
			name: "connection dropped",
			end: func(conn *websocket.Conn) {
				_ = conn.UnderlyingConn().Close()
			},
		},
		{
			name: "close frame, then connection dropped",
			end: func(conn *websocket.Conn) {
				msg := websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "")
				_ = conn.WriteControl(websocket.CloseMessage, msg, time.Now().Add(time.Second))
				_ = conn.UnderlyingConn().Close()
			},
		},
		{
			// The connection stays open, so no send fails before the reader
			// has the message.
			name: "error message, connection left open",
			end: func(conn *websocket.Conn) {
				data, _ := msgpack.Marshal(map[string]string{"event": "error", "error": "Reference not found"})
				_ = conn.WriteMessage(websocket.BinaryMessage, data)
			},
			check: func(t *testing.T, err error) {
				var wsErr *WebSocketError
				if !errors.As(err, &wsErr) || wsErr.Message != "Reference not found" {
					t.Fatalf("Err() = %v, want *WebSocketError %q", err, "Reference not found")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			received := make(chan chan struct{}, 1)
			client, _ := wsEndServer(t, func(conn *websocket.Conn) {
				audioReceived := <-received
				_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
				<-audioReceived
				tt.end(conn)
			})

			sendErrors := 0
			for i := 0; i < raceRuns; i++ {
				audioReceived := make(chan struct{})
				received <- audioReceived
				textChan, stopText := activeTextChan("hello")

				stream, err := client.TTS.StreamWebSocket(context.Background(), textChan, nil, nil)
				if err != nil {
					t.Fatalf("StreamWebSocket() error = %v", err)
				}
				waitForBufferedAudio(t, stream)
				close(audioReceived)
				if i%2 == 0 {
					waitForEnd(t, stream)
				}

				if !stream.Next() || string(stream.Bytes()) != "audio_chunk" {
					t.Fatalf("stream %d: Next() did not return the chunk received before the end; Err() = %v", i, stream.Err())
				}
				var data []byte
				data, err = collectWithin(t, stream)
				if data != nil {
					t.Errorf("Collect() returned %q with its error, want no audio", data)
				}
				if err == nil {
					t.Fatalf("stream %d: Collect() error = nil, want an error", i)
				}
				if tt.check != nil {
					tt.check(t, err)
				}
				if strings.Contains(err.Error(), "failed to send") {
					sendErrors++
				}
				stopText()
			}
			t.Logf("the send error was the result in %d of %d streams", sendErrors, raceRuns)

			requireNoStreamGoroutines(t, wsEndTimeout)
		})
	}
}

func TestTTSService_StreamWebSocket_CloseWithBlockedWriter(t *testing.T) {
	// The server reads the start event and then stops reading, so the text
	// writer blocks once the connection's buffers are full.
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _, _ = conn.ReadMessage()
		<-release
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	// 64 MB of text is offered; the writer is blocked when no more is taken.
	textChan := make(chan string)
	taken := make(chan struct{}, 64)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		text := strings.Repeat("x", 1<<20)
		for i := 0; i < 64; i++ {
			select {
			case textChan <- text:
				taken <- struct{}{}
			case <-stop:
				return
			}
		}
	}()

	stream, err := client.TTS.StreamWebSocket(context.Background(), textChan, nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	for blocked := false; !blocked; {
		select {
		case <-taken:
		case <-time.After(300 * time.Millisecond):
			blocked = true
		}
	}

	start := time.Now()
	if err := stream.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("Close() took %v with the writer blocked, want it to return at once", took)
	}
	requireNoStreamGoroutines(t, 0)
}

func TestTTSService_StreamWebSocket_ReadAfterClose(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("hello world")})
	})

	stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}

	// A partial read leaves the rest of the chunk in the stream.
	buf := make([]byte, 5)
	if n, err := stream.Read(buf); n != 5 || err != nil {
		t.Fatalf("Read() = %d, %v, want 5, nil", n, err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if n, err := stream.Read(buf); n != 0 || err != io.EOF {
		t.Errorf("Read() after Close() = %d, %v, want 0, io.EOF", n, err)
	}
}

func TestTTSService_StreamWebSocket_ContextCoversConnectingOnly(t *testing.T) {
	// A caller that gives StreamWebSocket a short context for connecting and
	// then reads a stream that lasts longer.
	connected := make(chan struct{})
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		<-connected
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
	})

	ctx, cancel := context.WithCancel(context.Background())
	stream, err := client.TTS.StreamWebSocket(ctx, closedTextChan(), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	close(connected)

	data, err := collectWithin(t, stream)
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil: the context ended after the stream had started", err)
	}
	if string(data) != "audio_chunk" {
		t.Errorf("Collect() = %q, want %q", string(data), "audio_chunk")
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

// The guide's realtime TTS example: context.AfterFunc calls Close when ctx
// ends, which releases a Next that is waiting for audio, and the producer,
// which selects on ctx.Done at each send, exits although the SDK has
// stopped reading the text channel.
func TestTTSService_StreamWebSocket_ReadmeCancelExample(t *testing.T) {
	release := make(chan struct{})
	client, _ := wsEndServer(t, func(conn *websocket.Conn) { <-release })
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	textChan := make(chan string)
	producerDone := make(chan struct{})
	go func() {
		defer close(producerDone)
		defer close(textChan)
		for {
			select {
			case textChan <- "Hello, ":
			case <-ctx.Done():
				return
			}
		}
	}()

	stream, err := client.TTS.StreamWebSocket(ctx, textChan, nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	defer func() { _ = stream.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
	defer stop()

	next := make(chan bool, 1)
	go func() { next <- stream.Next() }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case ok := <-next:
		if ok {
			t.Error("Next() = true after cancel, want false")
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("Next() still waiting after ctx was canceled")
	}
	if err := stream.Err(); err != nil {
		t.Errorf("Err() = %v, want nil after Close", err)
	}
	select {
	case <-producerDone:
	case <-time.After(wsEndTimeout):
		t.Fatal("the producer is still blocked after ctx was canceled")
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

func TestTTSService_StreamWebSocket_ContextCancelledBeforeDial(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := client.TTS.StreamWebSocket(ctx, closedTextChan(), nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("StreamWebSocket() error = %v, want %v", err, context.Canceled)
	}
	requireNoStreamGoroutines(t, 0)
}

// The server takes the upgrade request and withholds its response. ctx has
// no deadline, so only its cancellation can end the wait.
func TestTTSService_StreamWebSocket_ContextCancelDuringUpgrade(t *testing.T) {
	release := make(chan struct{})
	gotRequest := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequest <- struct{}{}
		<-release
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.TTS.StreamWebSocket(ctx, closedTextChan(), nil, nil)
		done <- err
	}()
	select {
	case <-gotRequest:
	case <-time.After(wsEndTimeout):
		t.Fatal("the server got no upgrade request")
	}
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("StreamWebSocket() error = %v, want %v", err, context.Canceled)
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("StreamWebSocket() still waiting for the upgrade response after ctx was canceled")
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

func TestTTSService_StreamWebSocket_ContextCancelDuringStartEvent(t *testing.T) {
	// The server completes the handshake and then reads nothing, so a start
	// event larger than the connection's buffers cannot be written.
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		<-release
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	params := &StreamParams{
		References: []ReferenceAudio{{Audio: make([]byte, 16<<20), Text: "reference"}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)

	done := make(chan error, 1)
	go func() {
		_, err := client.TTS.StreamWebSocket(ctx, closedTextChan(), params, nil)
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("StreamWebSocket() error = %v, want %v", err, context.Canceled)
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("StreamWebSocket() did not return after its context was cancelled")
	}
	requireNoStreamGoroutines(t, 0)
}

// --- A send that fails while the connection can still be read ---

// failingWriteConn is a TCP connection whose writes can be made to fail while
// its reads go on working.
type failingWriteConn struct {
	net.Conn
	fail     atomic.Bool
	failed   chan struct{} // closed by the first failed write
	failOnce sync.Once
}

func (c *failingWriteConn) Write(p []byte) (int, error) {
	if c.fail.Load() {
		c.failOnce.Do(func() { close(c.failed) })
		return 0, &net.OpError{Op: "write", Net: "tcp", Err: syscall.EPIPE}
	}
	return c.Conn.Write(p)
}

// startStreamWithFailingWrites connects to the server of client over TCP,
// sends a start event and runs a stream on the connection. Writes work until
// the returned connection is told to fail them.
func startStreamWithFailingWrites(t *testing.T, client *Client, textChan <-chan string) (*WebSocketAudioStream, *failingWriteConn) {
	t.Helper()
	var netConn *failingWriteConn
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			netConn = &failingWriteConn{Conn: c, failed: make(chan struct{})}
			return netConn, nil
		},
	}
	conn, _, err := dialer.Dial(strings.Replace(client.baseURL, "http://", "ws://", 1)+"/v1/tts/live", nil)
	if err != nil {
		t.Fatalf("dial error = %v", err)
	}
	start, _ := msgpack.Marshal(startEvent{Event: "start", Request: &ttsRequest{}})
	if err := conn.WriteMessage(websocket.BinaryMessage, start); err != nil {
		t.Fatalf("start event error = %v", err)
	}
	return startWebSocketStream(conn, textChan, autoFlushDefault), netConn
}

// oneText is a text channel that holds one text.
func oneText(text string) chan string {
	textChan := make(chan string, 1)
	textChan <- text
	return textChan
}

func TestWebSocketStream_FailedSendEndsStream(t *testing.T) {
	tests := []struct {
		name string
		// text gives the stream its text channel.
		text func() chan string
		want string
	}{
		{"text", func() chan string { return oneText("hello") }, "failed to send text"},
		{"stop event", closedTextChan, "failed to send stop event"},
		{"flush event", func() chan string { return oneText(Flush) }, "failed to send flush event"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The server sends nothing and keeps the connection open: only
			// the failed send can end the stream.
			client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {})

			textChan := make(chan string)
			stream, netConn := startStreamWithFailingWrites(t, client, textChan)
			netConn.fail.Store(true)
			go func() {
				source := tt.text()
				for text := range source {
					textChan <- text
					if len(source) == 0 {
						return
					}
				}
				close(textChan)
			}()

			_, err := collectWithin(t, stream)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Collect() error = %v, want %q", err, tt.want)
			}
			if !errors.Is(err, syscall.EPIPE) {
				t.Errorf("Collect() error = %v, want it to wrap the write error", err)
			}
			requireNoStreamGoroutines(t, wsEndTimeout)
			requireClientGone(t, clientGone)
		})
	}
}

func TestWebSocketStream_AudioBeforeFailedSendIsDelivered(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
	})

	for i := 0; i < raceRuns; i++ {
		textChan := make(chan string, 1)
		stream, netConn := startStreamWithFailingWrites(t, client, textChan)
		waitForBufferedAudio(t, stream)
		netConn.fail.Store(true)
		textChan <- "hello"
		if i%2 == 0 {
			waitForEnd(t, stream)
		}

		if !stream.Next() || string(stream.Bytes()) != "audio_chunk" {
			t.Fatalf("stream %d: Next() did not return the chunk received before the send failed; Err() = %v", i, stream.Err())
		}
		_, err := collectWithin(t, stream)
		if err == nil || !strings.Contains(err.Error(), "failed to send text") {
			t.Fatalf("stream %d: Collect() error = %v, want the send error", i, err)
		}
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

func TestWebSocketStream_ChunkHeldByReaderSurvivesFailedSend(t *testing.T) {
	// One chunk more than the stream buffers: the reader holds the last one
	// until the caller makes room.
	const chunks = 101
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		for i := 0; i < chunks; i++ {
			_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
		}
	})

	textChan := make(chan string, 1)
	stream, netConn := startStreamWithFailingWrites(t, client, textChan)
	deadline := time.Now().Add(wsEndTimeout)
	for len(stream.audioChan) < chunks-1 {
		if !time.Now().Before(deadline) {
			t.Fatal("the audio buffer did not fill")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // the reader now holds the last chunk

	netConn.fail.Store(true)
	textChan <- "hello"
	waitForEnd(t, stream)

	got := 0
	for stream.Next() {
		got++
	}
	if got != chunks {
		t.Errorf("got %d chunks, want %d", got, chunks)
	}
	if err := stream.Err(); err == nil || !strings.Contains(err.Error(), "failed to send text") {
		t.Errorf("Err() = %v, want the send error", err)
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

func TestWebSocketStream_PongCannotBeWritten(t *testing.T) {
	// The caller sends no text, so no send of its own can fail. The server
	// pings and then stays silent.
	sendPing := make(chan struct{})
	client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {
		<-sendPing
		_ = conn.WriteControl(websocket.PingMessage, []byte("ping"), time.Now().Add(time.Second))
	})

	stream, netConn := startStreamWithFailingWrites(t, client, make(chan string))
	netConn.fail.Store(true)
	close(sendPing)

	_, err := collectWithin(t, stream)
	if !errors.Is(err, syscall.EPIPE) {
		t.Errorf("Collect() error = %v, want the write error", err)
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
	requireClientGone(t, clientGone)
}

// --- One result, committed once ---

func TestWSResult_FirstCommitWins(t *testing.T) {
	errs := []error{nil, io.ErrUnexpectedEOF, io.ErrClosedPipe, syscall.EPIPE}

	for i := 0; i < raceRuns; i++ {
		result := newWSResult()
		if err := result.get(); err != nil {
			t.Fatalf("get() before a commit = %v, want nil", err)
		}

		var wg sync.WaitGroup
		var winners atomic.Int32
		var winner atomic.Int32
		start := make(chan struct{})
		for n := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if result.commit(errs[n], n%2 == 0) {
					winners.Add(1)
					winner.Store(int32(n))
				}
			}()
		}
		close(start)
		wg.Wait()

		if winners.Load() != 1 {
			t.Fatalf("run %d: %d commits won, want 1", i, winners.Load())
		}
		if got, want := result.get(), errs[winner.Load()]; got != want {
			t.Fatalf("run %d: get() = %v, want the first commit %v", i, got, want)
		}
		if got, want := result.discarded(), winner.Load()%2 == 0; got != want {
			t.Fatalf("run %d: discarded() = %v, want the first commit's %v", i, got, want)
		}
		select {
		case <-result.done:
		default:
			t.Fatalf("run %d: done is not closed after the commit", i)
		}
	}
}

func TestTTSService_StreamWebSocket_ErrDoesNotWaitForNext(t *testing.T) {
	// The server sends nothing, so Next waits.
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {})

	stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	t.Cleanup(func() { _ = stream.Close() })

	go stream.Next()
	time.Sleep(50 * time.Millisecond) // Next is now waiting for audio

	errDone := make(chan error, 1)
	go func() { errDone <- stream.Err() }()
	select {
	case err := <-errDone:
		if err != nil {
			t.Errorf("Err() = %v, want nil while the stream is running", err)
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("Err() did not return while Next() was waiting")
	}
}

func TestTTSService_StreamWebSocket_CloseFromManyGoroutines(t *testing.T) {
	// The server sends nothing.
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {})

	for i := 0; i < raceRuns; i++ {
		stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			stream.Next()
		}()
		for n := 0; n < 4; n++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = stream.Close()
			}()
		}

		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(wsEndTimeout):
			t.Fatalf("stream %d: Close() or Next() did not return", i)
		}
		if err := stream.Err(); err != nil {
			t.Fatalf("stream %d: Err() = %v, want nil after Close()", i, err)
		}
	}
	requireNoStreamGoroutines(t, 0)
}

func TestTTSService_StreamWebSocket_CloseRacesServerError(t *testing.T) {
	// The server ends the stream with an error while the caller calls Close.
	// Whichever is first is the result, and it does not change afterwards.
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "error"})
	})

	sawNil, sawError := 0, 0
	for i := 0; i < raceRuns; i++ {
		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		// Close at a different moment in each run: before, while and after
		// the server's message arrives.
		time.Sleep(time.Duration(i%50) * 20 * time.Microsecond)
		if err := stream.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}

		first := stream.Err()
		var wsErr *WebSocketError
		switch {
		case first == nil:
			sawNil++
		case errors.As(first, &wsErr) && wsErr.Message == "stream finished with error":
			sawError++
		default:
			t.Fatalf("stream %d: Err() = %v, want nil or the server's error", i, first)
		}
		if stream.Next() {
			t.Fatalf("stream %d: Next() = true after Close()", i)
		}
		_ = stream.Close()
		if again := stream.Err(); again != first {
			t.Fatalf("stream %d: Err() changed from %v to %v", i, first, again)
		}
	}
	t.Logf("Close() was first in %d streams, the server's error in %d", sawNil, sawError)
	requireNoStreamGoroutines(t, 0)
}

func TestTTSService_StreamWebSocket_CloseKeepsUnreadError(t *testing.T) {
	client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "error"})
	})

	stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	// The stream has ended with the server's error. The caller reads nothing.
	requireClientGone(t, clientGone)

	if err := stream.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	var wsErr *WebSocketError
	if !errors.As(stream.Err(), &wsErr) || wsErr.Message != "stream finished with error" {
		t.Errorf("Err() after Close() = %v, want *WebSocketError %q", stream.Err(), "stream finished with error")
	}
	if stream.Next() {
		t.Error("Next() should return false after Close()")
	}
}

func TestTTSService_StreamWebSocket_ErrorFieldNotAString(t *testing.T) {
	send := func(conn *websocket.Conn, msg map[string]any) {
		data, _ := msgpack.Marshal(msg)
		_ = conn.WriteMessage(websocket.BinaryMessage, data)
	}

	t.Run("on an audio and a finish message", func(t *testing.T) {
		client, _ := wsEndServer(t, func(conn *websocket.Conn) {
			send(conn, map[string]any{"event": "audio", "audio": []byte("audio_"), "error": false})
			// A map with an integer key cannot be decoded into a Go
			// interface value; the field has to be skipped.
			send(conn, map[string]any{"event": "audio", "audio": []byte("chunk"), "error": map[int]string{404: "missing"}})
			send(conn, map[string]any{"event": "finish", "reason": "stop", "error": nil})
		})

		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		data, err := collectWithin(t, stream)
		if err != nil {
			t.Fatalf("Collect() error = %v", err)
		}
		if string(data) != "audio_chunk" {
			t.Errorf("Collect() = %q, want %q", string(data), "audio_chunk")
		}
	})

	t.Run("binary text on an error message", func(t *testing.T) {
		client, _ := wsEndServer(t, func(conn *websocket.Conn) {
			send(conn, map[string]any{"event": "error", "error": []byte("binary detail")})
		})

		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		_, err = collectWithin(t, stream)
		var wsErr *WebSocketError
		if !errors.As(err, &wsErr) || wsErr.Message != "binary detail" {
			t.Errorf("Collect() error = %v, want *WebSocketError %q", err, "binary detail")
		}
	})

	t.Run("on an error message", func(t *testing.T) {
		client, _ := wsEndServer(t, func(conn *websocket.Conn) {
			send(conn, map[string]any{"event": "error", "error": map[int]string{404: "missing"}})
		})

		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		_, err = collectWithin(t, stream)
		var wsErr *WebSocketError
		if !errors.As(err, &wsErr) || wsErr.Message != "server reported an error" {
			t.Errorf("Collect() error = %v, want *WebSocketError %q", err, "server reported an error")
		}
	})
}

func TestTTSService_StreamWebSocket_ReadOnlyCallerSeesError(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "error"})
	})

	stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}

	// The caller uses Read only, never Next or Close.
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(stream)
		done <- result{data, err}
	}()
	select {
	case r := <-done:
		if string(r.data) != "audio_chunk" {
			t.Errorf("io.ReadAll() = %q, want %q", string(r.data), "audio_chunk")
		}
		var wsErr *WebSocketError
		if !errors.As(r.err, &wsErr) || wsErr.Message != "stream finished with error" {
			t.Fatalf("io.ReadAll() error = %v, want *WebSocketError %q", r.err, "stream finished with error")
		}
		if stream.Err() != r.err {
			t.Errorf("Err() = %v, want the error Read returned", stream.Err())
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("io.ReadAll() did not return")
	}
}

// closePause holds up the first Close after arm until release is closed;
// Closes before arm, such as the one of a failed handshake, and later ones do
// not wait. That Close announces itself by closing entered, so a test sees it
// whether it began waiting before or after.
type closePause struct {
	entered chan struct{}
	release chan struct{}
	unpause sync.Once
	armed   atomic.Bool
	closed  atomic.Bool
}

func newClosePause() *closePause {
	return &closePause{entered: make(chan struct{}), release: make(chan struct{})}
}

// arm also releases at the end of the test, so that a failed one leaves no
// goroutine behind for the tests that count them.
func (p *closePause) arm(t *testing.T) {
	t.Cleanup(p.resume)
	p.armed.Store(true)
}

// resume closes release.
func (p *closePause) resume() { p.unpause.Do(func() { close(p.release) }) }

// waitEntered returns when the first Close after arm has started.
func (p *closePause) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case _, open := <-p.entered:
		if open {
			t.Fatal("entered received a value, want it closed")
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("the connection's Close was not called")
	}
}

// close runs closeConn, waiting first if this is the first Close after arm.
func (p *closePause) close(closeConn func() error) error {
	if p.armed.CompareAndSwap(true, false) {
		close(p.entered)
		<-p.release
	}
	err := closeConn()
	p.closed.Store(true)
	return err
}

// pausedCloseConn is a TCP connection whose first Close after arm waits until
// release is closed.
type pausedCloseConn struct {
	net.Conn
	*closePause
}

func (c *pausedCloseConn) Close() error { return c.close(c.Conn.Close) }

func TestPausedCloseConn_OnlyTheFirstCloseWaits(t *testing.T) {
	// The stream may reach its first Close before the test waits for it: that
	// Close must still wait for release, and entered must still report it.
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	conn := &pausedCloseConn{Conn: client, closePause: newClosePause()}
	conn.arm(t)

	closeInBackground := func() chan struct{} {
		done := make(chan struct{})
		go func() {
			_ = conn.Close()
			close(done)
		}()
		return done
	}
	first := closeInBackground()
	conn.waitEntered(t)

	select {
	case <-closeInBackground():
	case <-time.After(wsEndTimeout):
		t.Fatal("a second Close() waited for release")
	}
	select {
	case <-first:
		t.Fatal("the first Close() did not wait for release")
	default:
	}

	conn.resume()
	select {
	case <-first:
	case <-time.After(wsEndTimeout):
		t.Fatal("the first Close() did not return after release")
	}
}

func TestWebSocketStream_EveryCloseWaitsForTheConnection(t *testing.T) {
	// One Close has committed the end and is still closing the connection.
	// Meanwhile the server finishes, so both goroutines of the stream exit.
	// A second Close must not return before the connection is closed.
	finish := make(chan struct{})
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		<-finish
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
	})

	var netConn *pausedCloseConn
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			netConn = &pausedCloseConn{Conn: c, closePause: newClosePause()}
			return netConn, nil
		},
	}
	conn, _, err := dialer.Dial(strings.Replace(client.baseURL, "http://", "ws://", 1)+"/v1/tts/live", nil)
	if err != nil {
		t.Fatalf("dial error = %v", err)
	}
	start, _ := msgpack.Marshal(startEvent{Event: "start", Request: &ttsRequest{}})
	if err := conn.WriteMessage(websocket.BinaryMessage, start); err != nil {
		t.Fatalf("start event error = %v", err)
	}
	netConn.arm(t)
	stream := startWebSocketStream(conn, make(chan string), autoFlushDefault)

	firstDone := make(chan struct{})
	go func() {
		_ = stream.Close()
		close(firstDone)
	}()
	netConn.waitEntered(t)
	close(finish)
	time.Sleep(50 * time.Millisecond) // the reader has seen the finish

	secondDone := make(chan bool, 1)
	go func() {
		_ = stream.Close()
		secondDone <- netConn.closed.Load()
	}()
	select {
	case <-secondDone:
		t.Fatal("the second Close() returned while the connection was still open")
	case <-time.After(100 * time.Millisecond):
	}

	netConn.resume()
	select {
	case closed := <-secondDone:
		if !closed {
			t.Error("the second Close() returned before the connection was closed")
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("the second Close() did not return")
	}
	select {
	case <-firstDone:
	case <-time.After(wsEndTimeout):
		t.Fatal("the first Close() did not return")
	}
}

func TestTTSService_StreamWebSocket_CloseDuringCollectKeepsError(t *testing.T) {
	// The stream has ended with the server's error. The caller then reads it
	// in one goroutine and calls Close in another. Collect must not report
	// success: the error came before Close.
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
		data, _ := msgpack.Marshal(map[string]string{"event": "error", "error": "Reference not found"})
		_ = conn.WriteMessage(websocket.BinaryMessage, data)
	})

	for i := 0; i < raceRuns; i++ {
		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		waitForEnd(t, stream)

		collected := make(chan error, 1)
		go func() {
			_, err := stream.Collect()
			collected <- err
		}()
		_ = stream.Close()

		select {
		case err := <-collected:
			var wsErr *WebSocketError
			if !errors.As(err, &wsErr) || wsErr.Message != "Reference not found" {
				t.Fatalf("stream %d: Collect() error = %v, want *WebSocketError %q", i, err, "Reference not found")
			}
		case <-time.After(wsEndTimeout):
			t.Fatalf("stream %d: Collect() did not return", i)
		}
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

func TestTTSService_StreamWebSocket_CollectAgreesWithErrDuringClose(t *testing.T) {
	// Close races with the server's error. Whichever is first is the result,
	// and a Collect running at the same time reports that same result.
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "error"})
	})

	for i := 0; i < raceRuns; i++ {
		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		collected := make(chan error, 1)
		go func() {
			_, err := stream.Collect()
			collected <- err
		}()
		time.Sleep(time.Duration(i%50) * 20 * time.Microsecond)
		_ = stream.Close()

		select {
		case err := <-collected:
			if err != stream.Err() {
				t.Fatalf("stream %d: Collect() error = %v, but Err() = %v", i, err, stream.Err())
			}
		case <-time.After(wsEndTimeout):
			t.Fatalf("stream %d: Collect() did not return", i)
		}
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

// failingWritePausedCloseConn fails writes once told to, and its first Close
// after arm waits until release is closed.
type failingWritePausedCloseConn struct {
	failingWriteConn
	*closePause
}

func (c *failingWritePausedCloseConn) Close() error { return c.close(c.Conn.Close) }

func TestWebSocketStream_EndOfAudioMeansConnectionClosed(t *testing.T) {
	// A send fails and the writer commits that error; it is still closing the
	// connection when the server's finish reaches the reader. The caller must
	// not see the end of the audio before the connection is closed.
	sendFailed := make(chan struct{})
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		<-sendFailed
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
	})

	var netConn *failingWritePausedCloseConn
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			netConn = &failingWritePausedCloseConn{
				failingWriteConn: failingWriteConn{Conn: c, failed: make(chan struct{})},
				closePause:       newClosePause(),
			}
			return netConn, nil
		},
	}
	conn, _, err := dialer.Dial(strings.Replace(client.baseURL, "http://", "ws://", 1)+"/v1/tts/live", nil)
	if err != nil {
		t.Fatalf("dial error = %v", err)
	}
	start, _ := msgpack.Marshal(startEvent{Event: "start", Request: &ttsRequest{}})
	if err := conn.WriteMessage(websocket.BinaryMessage, start); err != nil {
		t.Fatalf("start event error = %v", err)
	}
	netConn.fail.Store(true)
	netConn.arm(t)
	stream := startWebSocketStream(conn, oneText("hello"), autoFlushDefault)

	netConn.waitEntered(t) // the writer has committed and is closing the connection
	close(sendFailed)

	collected := make(chan error, 1)
	go func() {
		_, err := stream.Collect()
		collected <- err
	}()
	select {
	case err := <-collected:
		t.Fatalf("Collect() returned %v while the connection was still open", err)
	case <-time.After(100 * time.Millisecond):
	}

	netConn.resume()
	select {
	case err := <-collected:
		if !netConn.closed.Load() {
			t.Error("Collect() returned before the connection was closed")
		}
		if err == nil || !strings.Contains(err.Error(), "failed to send text") {
			t.Errorf("Collect() error = %v, want the send error", err)
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("Collect() did not return")
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

func TestWebSocketStream_EndedOnlyAfterCommit(t *testing.T) {
	// Err reports the result once the stream is marked ended. If it could be
	// marked ended before the result is committed, Err could return nil and
	// later an error. Watch for that state while Close runs.
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {})

	seen := 0
	for i := 0; i < raceRuns; i++ {
		stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}

		var stop atomic.Bool
		watched := make(chan bool, 1)
		go func() {
			bad := false
			for !stop.Load() {
				if stream.ended.Load() {
					select {
					case <-stream.result.done:
					default:
						bad = true
					}
				}
			}
			watched <- bad
		}()
		_ = stream.Close()
		stop.Store(true)
		if <-watched {
			seen++
		}
	}
	if seen > 0 {
		t.Errorf("the stream was marked ended before its result was committed in %d of %d streams", seen, raceRuns)
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

func TestWebSocketStream_NextDuringCloseWaitsForTheConnection(t *testing.T) {
	// The server's error ends the stream, and the reader is still closing
	// the connection when the caller calls Close in another goroutine. A
	// Next or Read that sees Close must still not report the end before the
	// connection is closed: the type doc promises that once Next has
	// returned false, or Read io.EOF, the connection is closed.
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		// wsEndServer keeps reading the connection: a second reader here
		// would break gorilla's one-reader rule.
		data, _ := msgpack.Marshal(map[string]string{"event": "error", "error": "Reference not found"})
		_ = conn.WriteMessage(websocket.BinaryMessage, data)
	})

	var netConn *pausedCloseConn
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			netConn = &pausedCloseConn{Conn: c, closePause: newClosePause()}
			return netConn, nil
		},
	}
	conn, _, err := dialer.Dial(strings.Replace(client.baseURL, "http://", "ws://", 1)+"/v1/tts/live", nil)
	if err != nil {
		t.Fatalf("dial error = %v", err)
	}
	start, _ := msgpack.Marshal(startEvent{Event: "start", Request: &ttsRequest{}})
	if err := conn.WriteMessage(websocket.BinaryMessage, start); err != nil {
		t.Fatalf("start event error = %v", err)
	}
	netConn.arm(t)
	stream := startWebSocketStream(conn, make(chan string), autoFlushDefault)

	netConn.waitEntered(t) // the reader committed the error and is closing the connection
	closeDone := make(chan struct{})
	go func() {
		_ = stream.Close()
		close(closeDone)
	}()
	deadline := time.Now().Add(wsEndTimeout)
	for !stream.closed.Load() {
		if time.Now().After(deadline) {
			t.Fatal("Close() did not mark the stream closed")
		}
		time.Sleep(time.Millisecond)
	}

	type ended struct {
		next      bool
		readErr   error
		socketWas bool
	}
	got := make(chan ended, 1)
	go func() {
		next := stream.Next()
		_, readErr := stream.Read(make([]byte, 1))
		got <- ended{next, readErr, netConn.closed.Load()}
	}()
	select {
	case e := <-got:
		t.Fatalf("Next() = %v and Read() = %v returned while the connection was still open", e.next, e.readErr)
	case <-time.After(100 * time.Millisecond):
	}

	netConn.resume()
	select {
	case e := <-got:
		if e.next || e.readErr == nil || !e.socketWas {
			t.Errorf("Next() = %v, Read() = %v, connection closed = %v; want false, an error, true", e.next, e.readErr, e.socketWas)
		}
	case <-time.After(wsEndTimeout):
		t.Fatal("Next() did not return after the connection was closed")
	}
	select {
	case <-closeDone:
	case <-time.After(wsEndTimeout):
		t.Fatal("Close() did not return")
	}

	var wsErr *WebSocketError
	if err := stream.Err(); !errors.As(err, &wsErr) || wsErr.Message != "Reference not found" {
		t.Errorf("Err() = %v, want the server's error", err)
	}
}

func TestWebSocketStream_ReadAfterCloseKeepsTheFailure(t *testing.T) {
	// The server sends some audio and then fails. The caller has read part
	// of it when Close runs. A reader that only looks at Read, such as
	// io.Copy or io.ReadAll, must still see the failure, not io.EOF: the
	// audio it has is incomplete.
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("partial audio")})
		data, _ := msgpack.Marshal(map[string]string{"event": "error", "error": "synthesis failed"})
		_ = conn.WriteMessage(websocket.BinaryMessage, data)
	})
	stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	select {
	case <-stream.sess.released: // the failure is committed and the connection closed
	case <-time.After(wsEndTimeout):
		t.Fatal("the stream did not end after the server's error")
	}

	first := make([]byte, 7)
	if n, err := stream.Read(first); n != 7 || err != nil {
		t.Fatalf("first Read() = %d, %v; want 7, nil", n, err)
	}
	_ = stream.Close()

	_, err = io.ReadAll(stream)
	var wsErr *WebSocketError
	if !errors.As(err, &wsErr) || wsErr.Message != "synthesis failed" {
		t.Errorf("io.ReadAll() after Close error = %v, want the server's error", err)
	}
	if !errors.Is(stream.Err(), err) {
		t.Errorf("Err() = %v, Read() = %v; want the same error", stream.Err(), err)
	}
}

func TestWebSocketStream_ReadAfterCloseOfAHealthyStreamIsEOF(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio")})
	})
	stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	if !stream.Next() {
		t.Fatalf("Next() = false, err %v", stream.Err())
	}
	_ = stream.Close()
	if n, err := stream.Read(make([]byte, 8)); n != 0 || err != io.EOF {
		t.Errorf("Read() after Close = %d, %v; want 0, io.EOF", n, err)
	}
	if err := stream.Err(); err != nil {
		t.Errorf("Err() = %v, want nil after Close of a healthy stream", err)
	}
}

func TestWebSocketAudioStream_ZeroValueCloseThenErr(t *testing.T) {
	var s WebSocketAudioStream
	_ = s.Close()
	if err := s.Err(); err != nil {
		t.Errorf("Err() = %v, want nil", err)
	}
	if n, err := s.Read(make([]byte, 8)); n != 0 || err != io.EOF {
		t.Errorf("Read() = %d, %v; want 0, io.EOF", n, err)
	}
}

func TestWebSocketStream_FailedAutoFlushEndsStream(t *testing.T) {
	client, clientGone := wsEndServer(t, func(conn *websocket.Conn) {})

	textChan := make(chan string)
	stream, netConn := startStreamWithFailingWrites(t, client, textChan)
	textChan <- "One moment."
	// A local write takes far less than this; the flush is due at
	// autoFlushDelay, and it is the next write.
	time.Sleep(autoFlushDelay / 3)
	netConn.fail.Store(true)

	_, err := collectWithin(t, stream)
	if err == nil || !strings.Contains(err.Error(), "failed to send flush event") {
		t.Fatalf("Collect() error = %v, want a failed flush", err)
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
	requireClientGone(t, clientGone)
}

// A stream that has ended takes no waiting text, whatever select would pick:
// the text stays in the caller's channel.
func TestWebSocketStream_TakesNoWaitingTextOnceEnded(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {})
	conn, _, err := websocket.DefaultDialer.Dial(strings.Replace(client.baseURL, "http://", "ws://", 1)+"/v1/tts/live", nil)
	if err != nil {
		t.Fatalf("dial error = %v", err)
	}
	defer func() { _ = conn.Close() }()

	taken := 0
	const runs = 100 // without the check, about half of them take the text
	for i := 0; i < runs; i++ {
		sess := &wsSession{conn: conn, result: newWSResult(), autoFlush: true}
		sess.result.commit(nil, false)
		textChan := oneText("for the next stream")
		sess.sendText(textChan)
		if len(textChan) == 0 {
			taken++
		}
	}
	if taken > 0 {
		t.Errorf("%d of %d ended streams took a waiting text", taken, runs)
	}
}
