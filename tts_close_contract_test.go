package fishaudio

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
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
