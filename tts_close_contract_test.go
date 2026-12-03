package fishaudio

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

// A CloseWithError that comes after the server's normal finish does not cut
// the audio short: what was received stays readable and the stream still
// reports success. Here the caller has read one of three chunks when ctx
// ends.
func TestWebSocketAudioStream_CloseWithErrorAfterFinishKeepsAudio(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		for _, chunk := range []string{"A", "B", "C"} {
			_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte(chunk)})
		}
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
	})
	cause := errors.New("caller hung up")
	ctx, cancel := context.WithCancelCause(context.Background())
	stream, err := client.TTS.StreamWebSocket(ctx, closedTextChan(), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	defer func() { _ = stream.Close() }()
	aborted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = stream.CloseWithError(context.Cause(ctx))
		close(aborted)
	})
	defer stop()

	first := make([]byte, 1)
	if n, err := stream.Read(first); n != 1 || err != nil {
		t.Fatalf("Read() = %d, %v, want 1 byte", n, err)
	}
	waitForEnd(t, stream) // the finish has arrived
	cancel(cause)
	<-aborted

	rest, err := io.ReadAll(stream)
	if err != nil {
		t.Fatalf("ReadAll() error = %v, want nil: the stream had finished", err)
	}
	if got := string(first) + string(rest); got != "ABC" {
		t.Errorf("audio = %q, want %q", got, "ABC")
	}
	if err := stream.Err(); err != nil {
		t.Errorf("Err() = %v, want nil", err)
	}
}

// Done does not wait for the caller to read audio. Here the stream's buffer
// is full and one more chunk waits to be handed over when a text write
// fails: the stream has ended and the SDK no longer reads the text channel,
// so Done is closed although nobody reads the audio.
func TestWebSocketAudioStream_DoneDoesNotWaitForAudio(t *testing.T) {
	reset := make(chan struct{})
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		for i := 0; i <= cap(make(chan []byte, 100)); i++ { // 101 chunks
			if err := wsSend(conn, wsResponse{Event: "audio", Audio: []byte("x")}); err != nil {
				return
			}
		}
		<-reset
		// The client's next write fails.
		if tcp, ok := conn.NetConn().(*net.TCPConn); ok {
			_ = tcp.SetLinger(0)
		}
		_ = conn.NetConn().Close()
	})
	textChan := make(chan string)
	stream, err := client.TTS.StreamWebSocket(context.Background(), textChan, nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	defer func() { _ = stream.Close() }()

	// Wait until the buffer is full; the 101st chunk is then read and waits.
	deadline := time.Now().Add(wsEndTimeout)
	for len(stream.audioChan) < cap(stream.audioChan) {
		if !time.Now().Before(deadline) {
			t.Fatal("the audio buffer did not fill")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(reset)

	// A producer as in the README, without reading any audio.
	timeout := time.After(wsEndTimeout)
	for {
		select {
		case textChan <- "text":
			continue
		case <-stream.Done():
		case <-timeout:
			t.Fatal("Done not closed after a text write failed, while audio waits to be read")
		}
		break
	}
	waitForEnd(t, stream)
	if stream.result.get() == nil {
		t.Error("the stream's result is nil, want the write error")
	}
}

// CloseWithError over TLS, with a server that has stopped reading and an
// idle text writer, ends at once: it does not wait for the TLS close_notify,
// to which tls.Conn.Close gives 5 seconds. The connection is a net.Pipe, so
// every write blocks while nobody reads.
func TestWebSocketAudioStream_CloseWithErrorOverTLSWithAPeerThatStoppedReading(t *testing.T) {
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
			<-release // reads nothing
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
	stream := startWebSocketStream(conn, make(chan string))

	cause := errors.New("caller hung up")
	start := time.Now()
	_ = stream.CloseWithError(cause)
	if took := time.Since(start); took > time.Second {
		t.Errorf("CloseWithError took %v, want it to end at once", took)
	}
	if err := stream.Err(); !errors.Is(err, cause) {
		t.Errorf("Err() = %v, want the cause", err)
	}
}

// pausingCloseConn holds its first Close until release is closed, and closes
// closing when that Close starts.
type pausingCloseConn struct {
	net.Conn
	closing, release chan struct{}
	once             sync.Once
}

func (c *pausingCloseConn) Close() error {
	first := false
	c.once.Do(func() { first = true; close(c.closing) })
	if first {
		<-c.release
	}
	return c.Conn.Close()
}

// startStreamWithPausingClose connects to the server of client over TCP, sends
// a start event and runs a stream on a connection whose first Close waits.
func startStreamWithPausingClose(t *testing.T, client *Client) (*WebSocketAudioStream, *pausingCloseConn) {
	t.Helper()
	var netConn *pausingCloseConn
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			netConn = &pausingCloseConn{Conn: c, closing: make(chan struct{}), release: make(chan struct{})}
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
	return startWebSocketStream(conn, make(chan string)), netConn
}

// A CloseWithError that loses to another one still in progress returns at
// once, and the winner's error is already what Err reports; once the winner
// has closed the connection, Read reports it too. The winner is held while
// it closes the connection, so a loser that waited for the socket would not
// return in time; the test releases the winner before any call that could
// wait for it.
func TestWebSocketAudioStream_SecondCloseWithErrorSeesTheFirst(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("A")})
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("B")})
	})
	stream, netConn := startStreamWithPausingClose(t, client)
	defer func() { _ = stream.Close() }()
	waitForBufferedAudio(t, stream)

	first, second := errors.New("first"), errors.New("second")
	firstDone := make(chan struct{})
	go func() {
		_ = stream.CloseWithError(first)
		close(firstDone)
	}()
	<-netConn.closing // the first one has committed and is closing

	secondDone := make(chan struct{})
	go func() {
		_ = stream.CloseWithError(second)
		close(secondDone)
	}()
	select {
	case <-secondDone:
		if err := stream.Err(); !errors.Is(err, first) {
			t.Errorf("second CloseWithError returned with Err() = %v, want the first error", err)
		}
	case <-time.After(time.Second):
		t.Error("second CloseWithError waited for the first one to close the connection")
	}
	close(netConn.release)
	<-firstDone
	<-secondDone
	if err := stream.Err(); !errors.Is(err, first) {
		t.Errorf("Err() = %v, want the first error", err)
	}
	if n, err := stream.Read(make([]byte, 8)); n != 0 || !errors.Is(err, first) {
		t.Errorf("Read() = %d, %v, want 0 and the first error", n, err)
	}
}

// A CloseWithError that comes after the server's finish returns at once,
// also while closing the connection is slow (a TLS peer that has stopped
// reading holds it up to 5 seconds), and the audio stays readable.
func TestWebSocketAudioStream_CloseWithErrorAfterFinishDoesNotWaitForTheSocket(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("A")})
		_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
	})
	stream, netConn := startStreamWithPausingClose(t, client)
	defer func() { _ = stream.Close() }()
	<-netConn.closing // the finish was committed; closing the connection is held

	done := make(chan struct{})
	go func() {
		_ = stream.CloseWithError(errors.New("late"))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("CloseWithError after the finish waited for the connection to close")
	}
	close(netConn.release)
	<-done
	audio, err := io.ReadAll(stream)
	if err != nil || string(audio) != "A" {
		t.Errorf("ReadAll() = %q, %v, want %q and no error", audio, err, "A")
	}
}

// A stream ended with CloseWithError(io.EOF) after part of its audio is not a
// clean end to io.ReadAll: Read returns io.ErrUnexpectedEOF, Err io.EOF. An
// error that only wraps io.EOF is returned as it is: io.ReadAll and io.Copy
// already treat it as an error, and it may say why the stream failed.
func TestWebSocketAudioStream_CloseWithEOFIsNotACleanEnd(t *testing.T) {
	wrapped := fmt.Errorf("source drained: %w", io.EOF)
	joined := errors.Join(errors.New("source failed"), io.EOF)
	for name, tc := range map[string]struct{ cause, read error }{
		"io.EOF":         {io.EOF, io.ErrUnexpectedEOF},
		"wrapped io.EOF": {wrapped, wrapped},
		"joined io.EOF":  {joined, joined},
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := wsEndServer(t, func(conn *websocket.Conn) {
				for _, chunk := range []string{"A", "B", "C"} {
					_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte(chunk)})
				}
			})
			stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
			if err != nil {
				t.Fatalf("StreamWebSocket() error = %v", err)
			}
			defer func() { _ = stream.Close() }()
			if n, err := stream.Read(make([]byte, 1)); n != 1 || err != nil {
				t.Fatalf("Read() = %d, %v, want 1 byte", n, err)
			}
			_ = stream.CloseWithError(tc.cause)

			if _, err := io.ReadAll(stream); err != tc.read { //nolint:errorlint // the exact error
				t.Errorf("io.ReadAll() error = %v, want %v", err, tc.read)
			}
			if _, err := io.Copy(io.Discard, stream); err != tc.read { //nolint:errorlint // the exact error
				t.Errorf("io.Copy() error = %v, want %v", err, tc.read)
			}
			if err := stream.Err(); err != tc.cause { //nolint:errorlint // the cause as given
				t.Errorf("Err() = %v, want the cause as given", err)
			}
		})
	}
}

// After an abort that decided the result, and after Close, the chunks that
// were queued are released: nothing can read them.
func TestWebSocketAudioStream_EndDropsQueuedAudio(t *testing.T) {
	for name, end := range map[string]func(*WebSocketAudioStream){
		"CloseWithError": func(s *WebSocketAudioStream) { _ = s.CloseWithError(errors.New("abort")) },
		"Close":          func(s *WebSocketAudioStream) { _ = s.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := wsEndServer(t, func(conn *websocket.Conn) {
				for _, chunk := range []string{"A", "B", "C"} {
					_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte(chunk)})
				}
			})
			stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
			if err != nil {
				t.Fatalf("StreamWebSocket() error = %v", err)
			}
			waitForBufferedAudio(t, stream)
			end(stream)
			if n := len(stream.audioChan); n != 0 {
				t.Errorf("%d chunks still queued after the stream ended", n)
			}
		})
	}
}
