package fishaudio

import (
	"context"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// connClosed reports whether the stream's connection is closed: a write on a
// closed gorilla connection fails with net.ErrClosed. An open one takes the
// ping, which the fake server ignores.
func connClosed(s *ASRRealtimeStream) bool {
	return s.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second)) != nil
}

// The end of a session is visible only once the connection is closed: when
// Done is closed, for every way a session ends.
func TestASRRealtime_DoneOnlyOnceTheConnectionIsClosed(t *testing.T) {
	asrTestDeadline(t)
	for _, tt := range []struct {
		name string
		end  func(s *ASRRealtimeStream, cancel context.CancelFunc)
	}{
		{"Close", func(s *ASRRealtimeStream, _ context.CancelFunc) { _ = s.Close() }},
		{"ctx", func(_ *ASRRealtimeStream, cancel context.CancelFunc) { cancel() }},
		{"session_done", func(*ASRRealtimeStream, context.CancelFunc) {}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeASRServer(t, func(c *fakeASRConn) {
				if c.start() != nil {
					c.serve2()
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			audio := make(chan []byte)
			if tt.name == "session_done" {
				close(audio)
			}
			// Set before the session starts: it can end at once.
			atDone := make(chan bool, 1)
			asrAfterDone = func(s *ASRRealtimeStream) {
				select {
				case atDone <- connClosed(s):
				default:
				}
			}
			defer func() { asrAfterDone = nil }()
			stream := mustStream(t, f, ctx, audio, nil)

			tt.end(stream, cancel)
			select {
			case closed := <-atDone:
				if !closed {
					t.Error("Done was closed while the connection was still open")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the session did not end")
			}
			_ = stream.Close()
		})
	}
}

// A Next waiting in another goroutine returns false only once Close has
// closed the connection. The hook holds the end of the session open for a
// moment after done is closed, as a slow close frame to a peer that stopped
// reading would.
func TestASRRealtime_NextDuringCloseReturnsOnceTheConnectionIsClosed(t *testing.T) {
	asrTestDeadline(t)
	asrAfterDone = func(*ASRRealtimeStream) { time.Sleep(20 * time.Millisecond) }
	defer func() { asrAfterDone = nil }()
	for i := 0; i < 20; i++ {
		f := newFakeASRServer(t, func(c *fakeASRConn) {
			if c.start() != nil {
				c.serve2()
			}
		})
		stream := mustStream(t, f, context.Background(), make(chan []byte), nil)
		next := make(chan bool, 1)
		go func() {
			for stream.Next() {
			}
			next <- connClosed(stream)
		}()
		_ = stream.Close()
		if !<-next {
			t.Fatalf("run %d: Next returned false while the connection was still open", i)
		}
	}
}

// A zero-value stream reports no error and ends at once.
func TestASRRealtime_ZeroValueStream(t *testing.T) {
	var s ASRRealtimeStream
	if err := s.Close(); err != nil {
		t.Errorf("Close() = %v, want nil", err)
	}
	if err := s.Err(); err != nil {
		t.Errorf("Err() = %v, want nil", err)
	}
	if s.Next() {
		t.Error("Next() = true on a zero-value stream")
	}
}
