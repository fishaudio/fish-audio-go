package fishaudio

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// connClosed reports whether the stream's TCP connection is closed. It asks
// the socket itself: a deadline cannot be set on a closed net.Conn. (A
// WebSocket write is no test: after the close frame, gorilla refuses every
// write with ErrCloseSent while the socket may still be open.)
func connClosed(s *ASRRealtimeStream) bool {
	return s.conn.NetConn().SetWriteDeadline(time.Time{}) != nil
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
	select {
	case <-s.Done():
	default:
		t.Error("Done() is not closed on a zero-value stream")
	}
}

// oneConnListener hands a single net.Conn to http.Serve.
type oneConnListener struct{ conns chan net.Conn }

func (l oneConnListener) Accept() (net.Conn, error) {
	c, ok := <-l.conns
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}
func (l oneConnListener) Close() error   { return nil }
func (l oneConnListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// Closing a session over TLS whose server has stopped reading does not wait
// for the TLS close_notify (tls.Conn.Close gives it 5 s): Close returns after
// the bounded close frame, with the connection closed. The connection is a
// net.Pipe, so no port is used and every write blocks while nobody reads.
func TestASRRealtime_CloseOverTLSWithAPeerThatStoppedReading(t *testing.T) {
	asrTestDeadline(t)
	ts := httptest.NewUnstartedServer(nil)
	ts.StartTLS() // only for its certificate
	cert := ts.TLS.Certificates
	ts.Close()

	clientSide, serverSide := net.Pipe()
	defer func() { _ = serverSide.Close() }()
	release := make(chan struct{})
	defer close(release)
	conns := make(chan net.Conn, 1)
	conns <- tls.Server(serverSide, &tls.Config{Certificates: cert})
	close(conns)
	go func() {
		_ = http.Serve(oneConnListener{conns}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				return
			}
			<-release // reads nothing more
			_ = conn.Close()
		}))
	}()

	dialer := websocket.Dialer{NetDialContext: func(context.Context, string, string) (net.Conn, error) {
		return tls.Client(clientSide, &tls.Config{InsecureSkipVerify: true}), nil //nolint:gosec // a test certificate
	}}
	conn, _, err := dialer.Dial("ws://pipe/", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	stream := &ASRRealtimeStream{
		conn:    conn,
		events:  make(chan ASREvent),
		control: make(chan asrControl),
		started: make(chan struct{}),
		done:    make(chan struct{}),
		aborted: make(chan struct{}),
	}

	start := time.Now()
	_ = stream.Close()
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("Close took %v, want about the 250 ms of the close frame", took)
	}
	if !connClosed(stream) {
		t.Error("the connection is still open after Close")
	}
}
