package fishaudio

import (
	"bytes"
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
	"sync/atomic"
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

// readCountingConn keeps the bytes read from it and fails every write once
// failWrites is set.
type readCountingConn struct {
	net.Conn
	mu         sync.Mutex
	read       []byte
	failWrites atomic.Bool
}

func (c *readCountingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.mu.Lock()
	c.read = append(c.read, p[:n]...)
	c.mu.Unlock()
	return n, err
}

// hasRead reports whether b has been read from the connection, whole.
func (c *readCountingConn) hasRead(b []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Contains(c.read, b)
}

func (c *readCountingConn) Write(p []byte) (int, error) {
	if c.failWrites.Load() {
		return 0, errors.New("text write broken by the test")
	}
	return c.Conn.Write(p)
}

// Done does not wait for the caller to read audio. The server sends 101
// chunks: 100 fill the stream's queue and the SDK holds the 101st. Then only
// the text write fails (the connection still reads). Done must close while
// all of that audio is unread, and all 101 chunks must stay readable before
// the write error.
func TestWebSocketAudioStream_DoneDoesNotWaitForAudio(t *testing.T) {
	const chunks = 101
	// The last frame's payload, as it appears on the wire; its audio is
	// unique, so seeing these bytes means the whole frame was received.
	lastAudio := []byte(fmt.Sprintf("chunk %d of %d", chunks, chunks))
	lastFrame, _ := msgpack.Marshal(wsResponse{Event: "audio", Audio: lastAudio})
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		for i := 1; i < chunks; i++ {
			if err := wsSend(conn, wsResponse{Event: "audio", Audio: []byte(fmt.Sprint(i))}); err != nil {
				return
			}
		}
		if err := wsSend(conn, wsResponse{Event: "audio", Audio: lastAudio}); err != nil {
			return
		}
		time.Sleep(2 * wsEndTimeout) // keeps the connection open; never finishes
	})
	var netConn *readCountingConn
	dialer := websocket.Dialer{NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		netConn = &readCountingConn{Conn: c}
		return netConn, nil
	}}
	conn, _, err := dialer.Dial(strings.Replace(client.baseURL, "http://", "ws://", 1)+"/v1/tts/live", nil)
	if err != nil {
		t.Fatalf("dial error = %v", err)
	}
	start, _ := msgpack.Marshal(startEvent{Event: "start", Request: &ttsRequest{}})
	if err := conn.WriteMessage(websocket.BinaryMessage, start); err != nil {
		t.Fatalf("start event error = %v", err)
	}
	textChan := make(chan string)
	stream := startWebSocketStream(conn, textChan, autoFlushDefault)
	defer func() { _ = stream.Close() }()

	// Wait until the client has received all of frame 101 and the queue
	// holds 100 chunks: the SDK then holds chunk 101 (or has it buffered and
	// takes it next), and the connection is no longer needed for it.
	deadline := time.Now().Add(wsEndTimeout)
	for !netConn.hasRead(lastFrame) || len(stream.audioChan) < cap(stream.audioChan) {
		if !time.Now().Before(deadline) {
			t.Fatal("frame 101 was not received with a full queue")
		}
		time.Sleep(time.Millisecond)
	}

	// Only the text write fails.
	netConn.failWrites.Store(true)
	timeout := time.After(wsEndTimeout)
	for done := false; !done; {
		select {
		case textChan <- "text":
		case <-stream.Done():
			done = true
		case <-timeout:
			t.Fatal("Done not closed after a text write failed, while audio waits to be read")
		}
	}

	var got []string
	for stream.Next() {
		got = append(got, string(stream.Bytes()))
	}
	if len(got) != chunks || got[0] != "1" || got[chunks-1] != string(lastAudio) {
		t.Errorf("read %d chunks (%v ... %v), want all %d in order", len(got), first(got), lastOf(got), chunks)
	}
	if err := stream.Err(); err == nil || !strings.Contains(err.Error(), "text write broken by the test") {
		t.Errorf("Err() = %v, want the text write error", err)
	}
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func lastOf(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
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
	stream := startWebSocketStream(conn, make(chan string), autoFlushDefault)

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
	return startWebSocketStream(conn, make(chan string), autoFlushDefault), netConn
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

// Read and Collect agree about what is left: after Read has taken one byte
// of "ABC", the rest of that chunk comes first, also from Collect, and a
// CloseWithError after the server's finish keeps all of it.
func TestWebSocketAudioStream_ReadThenCollectKeepsTheRestOfTheChunk(t *testing.T) {
	for name, rest := range map[string]func(*WebSocketAudioStream) ([]byte, error){
		"io.ReadAll": func(s *WebSocketAudioStream) ([]byte, error) { return io.ReadAll(s) },
		"Collect":    func(s *WebSocketAudioStream) ([]byte, error) { return s.Collect() },
	} {
		t.Run(name, func(t *testing.T) {
			client, _ := wsEndServer(t, func(conn *websocket.Conn) {
				_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("ABC")})
				_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("DEF")})
				_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
			})
			stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
			if err != nil {
				t.Fatalf("StreamWebSocket() error = %v", err)
			}
			defer func() { _ = stream.Close() }()
			if n, err := stream.Read(make([]byte, 1)); n != 1 || err != nil {
				t.Fatalf("Read() = %d, %v, want 1 byte", n, err)
			}
			select {
			case <-stream.Done():
			case <-time.After(wsEndTimeout):
				t.Fatal("Done not closed after the finish")
			}
			waitForEnd(t, stream)
			_ = stream.CloseWithError(errors.New("too late"))

			got, err := rest(stream)
			if err != nil || string(got) != "BCDEF" {
				t.Errorf("%s = %q, %v, want %q and no error", name, got, err, "BCDEF")
			}
		})
	}
}

// A CloseWithError that decides the result drops the rest of a chunk that
// Read has started: Read, Next and Bytes do not return it, and the stream
// does not keep it.
func TestWebSocketAudioStream_AbortDropsTheRestOfTheChunk(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 1<<20)
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "audio", Audio: big})
	})
	stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	defer func() { _ = stream.Close() }()
	if n, err := stream.Read(make([]byte, 1)); n != 1 || err != nil {
		t.Fatalf("Read() = %d, %v, want 1 byte", n, err)
	}
	cause := errors.New("abort")
	_ = stream.CloseWithError(cause)

	if b := stream.Bytes(); len(b) != 0 {
		t.Errorf("Bytes() = %d bytes after the abort, want none", len(b))
	}
	if stream.Next() {
		t.Errorf("Next() = true after the abort, with %d bytes", len(stream.Bytes()))
	}
	if n, err := stream.Read(make([]byte, 8)); n != 0 || !errors.Is(err, cause) {
		t.Errorf("Read() = %d, %v, want 0 and the abort", n, err)
	}
	stream.mu.Lock()
	kept := len(stream.tail) + len(stream.buf)
	stream.mu.Unlock()
	if kept != 0 {
		t.Errorf("the stream still holds %d bytes of dropped audio", kept)
	}
}

// A zero-value stream has ended: Read returns io.EOF at once, before and
// after CloseWithError, and Next returns false.
func TestWebSocketAudioStream_ZeroValueReadEnds(t *testing.T) {
	var stream WebSocketAudioStream
	<-stream.Done()
	for _, step := range []string{"before CloseWithError", "after CloseWithError"} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			if n, err := stream.Read(make([]byte, 1)); n != 0 || err != io.EOF { //nolint:errorlint // io.EOF itself
				t.Errorf("Read() %s = %d, %v, want 0, io.EOF", step, n, err)
			}
			if stream.Next() {
				t.Errorf("Next() %s = true", step)
			}
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatalf("Read on a zero-value stream blocked %s", step)
		}
		_ = stream.CloseWithError(errors.New("abort"))
	}
}
