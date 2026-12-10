package fishaudio

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"
)

// The default limit is 240 s; these tests set a short one on the client
// itself (audioLimit), which is what NewClient sets from DefaultTimeout.
const testAudioLimit = 300 * time.Millisecond

func audioTestClient(t *testing.T, baseURL string, opts ...ClientOption) *Client {
	t.Helper()
	c := NewClient(append([]ClientOption{WithAPIKey("k"), WithBaseURL(baseURL)}, opts...)...)
	if c.audioLimit == DefaultTimeout {
		c.audioLimit = testAudioLimit
		// The whole-request limit of every other call gets the same short
		// value, so a TTS call sent through it instead fails the tests.
		c.httpClient.Timeout = testAudioLimit
	}
	return c
}

// dripServer sends n chunks of size bytes, one every gap, each flushed as
// its own HTTP chunk (or with Content-Length when length is true).
func dripServer(t *testing.T, n, size int, gap time.Duration, length bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "audio/mpeg")
		if length {
			w.Header().Set("Content-Length", fmt.Sprint(n*size))
		}
		w.WriteHeader(http.StatusOK)
		chunk := strings.Repeat("a", size)
		for i := 0; i < n; i++ {
			if _, err := io.WriteString(w, chunk); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			if i < n-1 {
				select {
				case <-time.After(gap):
				case <-r.Context().Done():
					return
				}
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// rawAudioServer accepts connections and hands each to fn.
func rawAudioServer(t *testing.T, fn func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done); _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				fn(conn)
				<-done
			}()
		}
	}()
	return "http://" + ln.Addr().String()
}

// readRequest reads one request with its body from conn.
func readRequest(conn net.Conn) *bufio.Reader {
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err == nil {
		_, _ = io.Copy(io.Discard, req.Body)
	}
	return br
}

func ttsParams() *StreamParams { return &StreamParams{Text: "hello"} }

func wantAudioTimeout(t *testing.T, err error, inBody bool) {
	t.Helper()
	var te *audioTimeoutError
	if !errors.As(err, &te) {
		t.Fatalf("err = %v, want the SDK's audio timeout", err)
	}
	if te.inBody != inBody {
		t.Errorf("timeout inBody = %v, want %v (%v)", te.inBody, inBody, err)
	}
	want := "no response within " + te.limit.String()
	if inBody {
		want = "a read of the audio did not return within " + te.limit.String()
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want it to say %q", err, want)
	}
	if !te.Temporary() {
		t.Errorf("Temporary() = false, want true")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, DeadlineExceeded) = false for %v", err)
	}
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Errorf("err is not a net.Error with Timeout(): %v", err)
	}
}

func tookAtMost(t *testing.T, start time.Time, max time.Duration) {
	t.Helper()
	if el := time.Since(start); el > max {
		t.Errorf("took %v, want at most %v", el, max)
	}
}

// A healthy stream that lasts several times the limit finishes, through
// Stream and Convert, chunked and with Content-Length.
func TestAudioTimeout_LongHealthyStreamFinishes(t *testing.T) {
	for _, length := range []bool{false, true} {
		srv := dripServer(t, 12, 1000, 100*time.Millisecond, length) // 1.1 s, gaps 100 ms
		c := audioTestClient(t, srv.URL)

		start := time.Now()
		s, err := c.TTS.Stream(guardCtx(t), ttsParams())
		if err != nil {
			t.Fatal(err)
		}
		var n int
		for s.Next() {
			n += len(s.Bytes())
		}
		_ = s.Close()
		if s.Err() != nil || n != 12000 {
			t.Errorf("length=%v Stream: %d bytes, err %v; want 12000, nil", length, n, s.Err())
		}
		if time.Since(start) < 3*testAudioLimit {
			t.Errorf("stream ended before it outlasted the limit")
		}

		b, err := c.TTS.Convert(guardCtx(t), &ConvertParams{Text: "hello"})
		if err != nil || len(b) != 12000 {
			t.Errorf("length=%v Convert: %d bytes, err %v; want 12000, nil", length, len(b), err)
		}
	}
}

// One HTTP chunk announced large and trickled in pieces: each read returns
// after at most maxAudioRead bytes, so the stream finishes although the
// chunk takes several limits to arrive.
func TestAudioTimeout_OneLargeTrickledChunkFinishes(t *testing.T) {
	const total = 6 * maxAudioRead
	url := rawAudioServer(t, func(conn net.Conn) {
		readRequest(conn)
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: audio/mpeg\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n", total)
		piece := strings.Repeat("b", maxAudioRead/4)
		for i := 0; i < total/len(piece); i++ { // 24 pieces, 50 ms apart: 1.2 s
			if _, err := io.WriteString(conn, piece); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		_, _ = io.WriteString(conn, "\r\n0\r\n\r\n")
	})
	c := audioTestClient(t, url)
	b, err := c.TTS.Convert(guardCtx(t), &ConvertParams{Text: "hello"})
	if err != nil || len(b) != total {
		t.Fatalf("Convert: %d bytes, err %v; want %d, nil", len(b), err, total)
	}
}

func TestAudioTimeout_StallBeforeHeaders(t *testing.T) {
	url := rawAudioServer(t, func(conn net.Conn) { readRequest(conn) })
	c := audioTestClient(t, url)
	start := time.Now()
	_, err := c.TTS.Stream(guardCtx(t), ttsParams())
	wantAudioTimeout(t, err, false)
	tookAtMost(t, start, testAudioLimit+500*time.Millisecond)
	if !strings.Contains(err.Error(), "no response within") {
		t.Errorf("err text = %q", err)
	}
}

// A server that stops reading the upload: the request cannot finish being
// written, and the limit still ends it.
func TestAudioTimeout_StalledUpload(t *testing.T) {
	url := rawAudioServer(t, func(conn net.Conn) {}) // never reads
	c := audioTestClient(t, url)
	start := time.Now()
	_, err := c.TTS.Stream(guardCtx(t), &StreamParams{Text: strings.Repeat("x", 32<<20)})
	wantAudioTimeout(t, err, false)
	tookAtMost(t, start, testAudioLimit+2*time.Second)
}

func TestAudioTimeout_StallMidBody(t *testing.T) {
	url := rawAudioServer(t, func(conn net.Conn) {
		readRequest(conn)
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: audio/mpeg\r\nTransfer-Encoding: chunked\r\n\r\n4\r\nabcd\r\n")
	})
	c := audioTestClient(t, url)

	start := time.Now()
	s, err := c.TTS.Stream(guardCtx(t), ttsParams())
	if err != nil {
		t.Fatal(err)
	}
	var n int
	for s.Next() {
		n += len(s.Bytes())
	}
	_ = s.Close()
	if n != 4 {
		t.Errorf("Stream delivered %d bytes before the stall, want 4", n)
	}
	wantAudioTimeout(t, s.Err(), true)
	tookAtMost(t, start, testAudioLimit+500*time.Millisecond)

	start = time.Now()
	_, err = c.TTS.Convert(guardCtx(t), &ConvertParams{Text: "hello"})
	wantAudioTimeout(t, err, true)
	tookAtMost(t, start, testAudioLimit+500*time.Millisecond)
}

// A gap slightly shorter than the limit, repeated, is not a stall.
func TestAudioTimeout_SlowTrickleUnderLimit(t *testing.T) {
	srv := dripServer(t, 4, 10, testAudioLimit*2/3, false)
	c := audioTestClient(t, srv.URL)
	b, err := c.TTS.Convert(guardCtx(t), &ConvertParams{Text: "hello"})
	if err != nil || len(b) != 40 {
		t.Fatalf("Convert: %d bytes, err %v; want 40, nil", len(b), err)
	}
}

// A gap longer than the limit ends the stream.
func TestAudioTimeout_TrickleOverLimit(t *testing.T) {
	srv := dripServer(t, 3, 10, testAudioLimit*2, false)
	c := audioTestClient(t, srv.URL)
	_, err := c.TTS.Convert(guardCtx(t), &ConvertParams{Text: "hello"})
	wantAudioTimeout(t, err, true)
}

// Between reads nothing runs: a consumer that pauses longer than the limit
// is not cut.
func TestAudioTimeout_SlowConsumerNotCut(t *testing.T) {
	srv := dripServer(t, 3, 4096, 0, false)
	c := audioTestClient(t, srv.URL)
	s, err := c.TTS.Stream(guardCtx(t), ttsParams())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var n int
	for s.Next() {
		n += len(s.Bytes())
		time.Sleep(2 * testAudioLimit)
	}
	if s.Err() != nil || n != 3*4096 {
		t.Fatalf("%d bytes, err %v; want %d, nil", n, s.Err(), 3*4096)
	}
}

func TestAudioTimeout_ErrorBodyStall(t *testing.T) {
	url := rawAudioServer(t, func(conn net.Conn) {
		readRequest(conn)
		_, _ = io.WriteString(conn, "HTTP/1.1 503 Service Unavailable\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"message\":\"busy")
	})
	c := audioTestClient(t, url)
	start := time.Now()
	_, err := c.TTS.Stream(guardCtx(t), ttsParams())
	var se *ServerError
	if !errors.As(err, &se) || se.StatusCode != 503 {
		t.Fatalf("err = %v, want a *ServerError with 503", err)
	}
	tookAtMost(t, start, testAudioLimit+500*time.Millisecond)
}

// The caller's cancellation is reported as the caller's, before headers and
// in the body.
func TestAudioTimeout_CallerCancelWins(t *testing.T) {
	stall := rawAudioServer(t, func(conn net.Conn) { readRequest(conn) })
	c := audioTestClient(t, stall)
	c.audioLimit = time.Hour

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := c.TTS.Stream(ctx, ttsParams())
	var te *audioTimeoutError
	if errors.As(err, &te) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("before headers: err = %v, want the caller's deadline, not the SDK's timeout", err)
	}

	mid := rawAudioServer(t, func(conn net.Conn) {
		readRequest(conn)
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n4\r\nabcd\r\n")
	})
	c = audioTestClient(t, mid)
	c.audioLimit = time.Hour
	ctx2, cancel2 := context.WithCancel(context.Background())
	s, err := c.TTS.Stream(ctx2, ttsParams())
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, cancel2)
	b, err := s.Collect()
	if errors.As(err, &te) || !errors.Is(err, context.Canceled) {
		t.Errorf("in body: %d bytes, err = %v; want context.Canceled, not the SDK's timeout", len(b), err)
	}
}

// Explicit WithTimeout keeps its whole-request meaning, body included.
func TestAudioTimeout_ExplicitWithTimeoutUnchanged(t *testing.T) {
	srv := dripServer(t, 10, 10, 100*time.Millisecond, false) // 0.9 s
	c := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), WithTimeout(300*time.Millisecond))
	if c.audioLimit != 0 {
		t.Fatalf("audioLimit = %v with WithTimeout, want 0", c.audioLimit)
	}
	_, err := c.TTS.Convert(guardCtx(t), &ConvertParams{Text: "hello"})
	var te *audioTimeoutError
	if err == nil || errors.As(err, &te) {
		t.Fatalf("err = %v, want net/http's whole-request timeout", err)
	}

	c = NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), WithTimeout(0))
	if c.audioLimit != 0 || c.httpClient.Timeout != 0 {
		t.Fatalf("WithTimeout(0): audioLimit %v, Timeout %v; want 0, 0", c.audioLimit, c.httpClient.Timeout)
	}
}

// A caller's client with its own Timeout is used as given; one without a
// Timeout gets the default behaviour; neither is modified.
func TestAudioTimeout_CallerClients(t *testing.T) {
	srv := dripServer(t, 10, 10, 100*time.Millisecond, false) // 0.9 s

	own := &http.Client{Timeout: 300 * time.Millisecond}
	c := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), WithHTTPClient(own))
	if c.audioLimit != 0 || c.httpClient != own {
		t.Fatalf("client with Timeout: audioLimit %v, used as given %v", c.audioLimit, c.httpClient == own)
	}
	if _, err := c.TTS.Convert(guardCtx(t), &ConvertParams{Text: "hello"}); err == nil {
		t.Errorf("client with a 300 ms Timeout finished a 0.9 s body")
	}

	bare := &http.Client{}
	c = audioTestClient(t, srv.URL, WithHTTPClient(bare))
	if c.audioLimit != testAudioLimit || c.audioClient == bare || c.audioClient.Timeout != 0 {
		t.Fatalf("client without Timeout: audioLimit %v, audioClient %+v", c.audioLimit, c.audioClient)
	}
	if b, err := c.TTS.Convert(guardCtx(t), &ConvertParams{Text: "hello"}); err != nil || len(b) != 100 {
		t.Errorf("client without Timeout: %d bytes, err %v; want 100, nil", len(b), err)
	}
	if bare.Timeout != 0 || own.Timeout != 300*time.Millisecond {
		t.Errorf("caller clients modified: %v, %v", bare.Timeout, own.Timeout)
	}
}

// The default keeps the whole-request limit for every call except HTTP TTS.
func TestAudioTimeout_DefaultShape(t *testing.T) {
	c := NewClient(WithAPIKey("k"))
	if c.httpClient.Timeout != DefaultTimeout || c.audioClient.Timeout != 0 || c.audioLimit != DefaultTimeout {
		t.Fatalf("httpClient %v, audioClient %v, audioLimit %v", c.httpClient.Timeout, c.audioClient.Timeout, c.audioLimit)
	}
	if c.audioClient.Transport != c.httpClient.Transport {
		t.Errorf("audioClient does not share the transport")
	}
}

// A timer callback that lost the race with the end of its wait does
// nothing, also after the next wait has begun.
func TestAudioWatch_StaleCallbackIgnored(t *testing.T) {
	ctx, w := newAudioWatch(context.Background(), time.Hour)
	w.begin()
	stale := w.gen
	if w.end() {
		t.Fatal("fired without a callback")
	}
	w.begin()
	w.fire(stale)
	if w.end() || ctx.Err() != nil {
		t.Fatalf("stale callback fired the watch: ctx.Err %v", ctx.Err())
	}
	w.cancel(context.Canceled)
}

// Once the limit fired during a read, the read reports the timeout even if
// data came back with it, and every later read does too.
func TestAudioWatch_FiredWinsOverData(t *testing.T) {
	ctx, w := newAudioWatch(context.Background(), 50*time.Millisecond)
	body := &audioBody{rc: ctxReader{ctx}, w: w}
	n, err := body.Read(make([]byte, 8))
	if n != 8 {
		t.Errorf("n = %d, want the 8 bytes delivered with the timeout", n)
	}
	wantAudioTimeout(t, err, true)
	n, err = body.Read(make([]byte, 8))
	if n != 0 {
		t.Errorf("read after the timeout: n %d, want 0", n)
	}
	wantAudioTimeout(t, err, true)
	_ = body.Close()
}

// A transport that ignores the SDK's cancel and answers with success after
// the opening limit fired: the call reports the timeout.
func TestAudioTimeout_FiredBeforeSuccessfulResponse(t *testing.T) {
	c := audioTestClient(t, "http://fish.invalid", WithHTTPClient(&http.Client{Transport: lateTransport{}}))
	_, err := c.TTS.Stream(guardCtx(t), ttsParams())
	wantAudioTimeout(t, err, false)
	if !strings.Contains(err.Error(), "fish.invalid") {
		t.Errorf("err %q does not name the URL", err)
	}
}

// lateTransport waits for the request's context to end and then returns a
// successful response anyway.
type lateTransport struct{}

func (lateTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader("audio")), Request: r}, nil
}

// ctxReader blocks until ctx ends, then returns data and no error.
type ctxReader struct{ ctx context.Context }

func (r ctxReader) Read(p []byte) (int, error) {
	<-r.ctx.Done()
	return copy(p, "12345678"), nil
}
func (ctxReader) Close() error { return nil }

// A caller's earlier cancellation keeps the watch from firing.
func TestAudioWatch_CallerCancelFirst(t *testing.T) {
	parent, cancel := context.WithCancelCause(context.Background())
	_, w := newAudioWatch(parent, time.Hour)
	w.begin()
	cancel(errors.New("caller"))
	w.fire(w.gen)
	if w.end() {
		t.Fatal("the watch fired after the caller's cancellation")
	}
	w.cancel(context.Canceled)
}

// guardCtx bounds a test call, so that a missing SDK limit fails the test
// (with the caller's deadline instead of the SDK's timeout) instead of
// hanging it.
func guardCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// Closing a stream early keeps the connection for the next call as often as
// a plain net/http request does with the same client (how often depends on
// the Go version).
func TestAudioTimeout_EarlyCloseReusesConnection(t *testing.T) {
	srv := dripServer(t, 1, 512, 0, true)
	count := func(send func(ctx context.Context) io.Closer) int {
		reused := 0
		for i := 0; i < 5; i++ {
			ctx := httptrace.WithClientTrace(guardCtx(t), &httptrace.ClientTrace{
				GotConn: func(info httptrace.GotConnInfo) {
					if info.Reused {
						reused++
					}
				},
			})
			body := send(ctx)
			time.Sleep(20 * time.Millisecond) // let the small body arrive
			_ = body.Close()
		}
		return reused
	}

	plainClient := audioTestClient(t, srv.URL)
	plain := count(func(ctx context.Context) io.Closer {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/tts", strings.NewReader("{}"))
		resp, err := plainClient.audioClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.Body
	})
	c := audioTestClient(t, srv.URL)
	sdk := count(func(ctx context.Context) io.Closer {
		s, err := c.TTS.Stream(ctx, ttsParams())
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
	if sdk < plain {
		t.Errorf("after an early Close the SDK reused %d connections, plain net/http %d", sdk, plain)
	}
}

// Rule 2, Close: a Close in flight must return within the limit. The body's
// Close waits until its request is canceled.
func TestAudioTimeout_CloseInFlightIsLimited(t *testing.T) {
	c := audioTestClient(t, "http://fish.invalid", WithHTTPClient(&http.Client{Transport: stuckCloseTransport{}}))
	s, err := c.TTS.Stream(guardCtx(t), ttsParams())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = s.Close()
	tookAtMost(t, start, testAudioLimit+500*time.Millisecond)
	wantAudioTimeout(t, err, true)
}

type stuckCloseTransport struct{}

func (stuckCloseTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Request: r,
		Body: stuckCloseBody{r.Context()}}, nil
}

type stuckCloseBody struct{ ctx context.Context }

func (stuckCloseBody) Read([]byte) (int, error) { return 0, io.EOF }
func (b stuckCloseBody) Close() error           { <-b.ctx.Done(); return nil }

// A caller's deadline that ends first is reported as the caller's error, not
// as the SDK's timeout, before the headers and in the body. A context type
// that passes its deadline on late may see the SDK's timeout first; that
// still matches context.DeadlineExceeded.
func TestAudioTimeout_CallerDeadlineWins(t *testing.T) {
	wantCallerDeadline := func(t *testing.T, err error, start time.Time) {
		t.Helper()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want it to match context.DeadlineExceeded", err)
		}
		var te *audioTimeoutError
		if errors.As(err, &te) {
			t.Fatalf("err = %v, want the caller's deadline, not the SDK's timeout", err)
		}
		tookAtMost(t, start, testAudioLimit-50*time.Millisecond)
	}

	t.Run("standard ctx, before headers", func(t *testing.T) {
		stall := rawAudioServer(t, func(conn net.Conn) { readRequest(conn) })
		c := audioTestClient(t, stall)
		ctx, cancel := context.WithTimeout(guardCtx(t), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := c.TTS.Stream(ctx, ttsParams())
		wantCallerDeadline(t, err, start)
	})

	t.Run("standard ctx, in the body", func(t *testing.T) {
		srv := dripServer(t, 2, 100, 10*time.Second, false) // stalls after one chunk
		c := audioTestClient(t, srv.URL)
		ctx, cancel := context.WithTimeout(guardCtx(t), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		s, err := c.TTS.Stream(ctx, ttsParams())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		for s.Next() {
		}
		wantCallerDeadline(t, s.Err(), start)
	})

	t.Run("custom ctx that passes its deadline on late", func(t *testing.T) {
		stall := rawAudioServer(t, func(conn net.Conn) { readRequest(conn) })
		c := audioTestClient(t, stall)
		start := time.Now()
		_, err := c.TTS.Stream(lateDeadlineCtx(t, 50*time.Millisecond, 400*time.Millisecond), ttsParams())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want it to match context.DeadlineExceeded", err)
		}
		tookAtMost(t, start, testAudioLimit+200*time.Millisecond)
	})
}

// lateDeadlineCtx has a deadline after from now, but closes Done (and then
// reports DeadlineExceeded) only late after that, as a custom context may.
func lateDeadlineCtx(t *testing.T, after, late time.Duration) context.Context {
	t.Helper()
	ctx := &lateCtx{Context: context.Background(), done: make(chan struct{}), at: time.Now().Add(after)}
	tm := time.AfterFunc(after+late, func() { close(ctx.done) })
	t.Cleanup(func() { tm.Stop() })
	return ctx
}

type lateCtx struct {
	context.Context
	done chan struct{}
	at   time.Time
}

func (c *lateCtx) Deadline() (time.Time, bool) { return c.at, true }
func (c *lateCtx) Done() <-chan struct{}       { return c.done }
func (c *lateCtx) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// Many concurrent streams on one client, run with -race.
func TestAudioTimeout_ConcurrentStreams(t *testing.T) {
	srv := dripServer(t, 3, 2048, 20*time.Millisecond, false)
	// At most 32 connections, so 192 dials at once do not overflow the
	// test server's listen backlog; the streams still run concurrently.
	tr := &http.Transport{MaxConnsPerHost: 32}
	t.Cleanup(tr.CloseIdleConnections)
	c := audioTestClient(t, srv.URL, WithHTTPClient(&http.Client{Transport: tr}))
	const n = 192
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			if i%2 == 0 {
				b, err := c.TTS.Convert(guardCtx(t), &ConvertParams{Text: "hello"})
				if err == nil && len(b) != 3*2048 {
					err = fmt.Errorf("Convert: %d bytes", len(b))
				}
				errs <- err
				return
			}
			s, err := c.TTS.Stream(guardCtx(t), ttsParams())
			if err != nil {
				errs <- err
				return
			}
			total := 0
			for s.Next() {
				total += len(s.Bytes())
			}
			if err = s.Err(); err == nil && total != 3*2048 {
				err = fmt.Errorf("Stream: %d bytes", total)
			}
			if cerr := s.Close(); err == nil {
				err = cerr
			}
			errs <- err
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

// A request that cannot be built fails before anything is sent.
func TestAudioTimeout_BadRequestNotSent(t *testing.T) {
	c := audioTestClient(t, "http://bad\x7fhost")
	if _, err := c.TTS.Stream(guardCtx(t), ttsParams()); err == nil || !strings.Contains(err.Error(), "failed to create request") {
		t.Fatalf("err = %v, want a request-creation error", err)
	}
}
