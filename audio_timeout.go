package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// maxAudioRead caps one read of an HTTP TTS response body. A read inside
// net/http can keep waiting while it fills its buffer from one HTTP chunk or
// frame; a small cap makes a read return as soon as a modest piece of audio
// has arrived, so the read limit below measures waiting, not stream length.
const maxAudioRead = 16 << 10

// errAudioTimeout marks a request context ended by the SDK's own limit, so
// that a caller's cancellation is never reported as the SDK's timeout.
var errAudioTimeout = errors.New("fishaudio: audio timeout")

// audioTimeoutError is the error of an HTTP TTS call that hit the default
// limit: no response within it, or a read of the audio that had not returned
// within it. The SDK then cancels the request; how fast the transport
// returns after that is the transport's.
// It is a net.Error with Timeout() true and matches
// context.DeadlineExceeded, on every Go and HTTP version.
type audioTimeoutError struct {
	limit  time.Duration
	inBody bool
}

func (e *audioTimeoutError) Error() string {
	if e.inBody {
		return fmt.Sprintf("a read of the audio did not return within %v", e.limit)
	}
	return fmt.Sprintf("no response within %v", e.limit)
}

func (e *audioTimeoutError) Timeout() bool   { return true }
func (e *audioTimeoutError) Temporary() bool { return true }

func (e *audioTimeoutError) Is(target error) bool { return target == context.DeadlineExceeded }

// audioWatch limits each wait of one HTTP TTS request: the wait for the
// final response headers (and an error response's body), then each read of
// the audio. Each completed read starts a fresh limit; between reads nothing
// runs, so a consumer that pauses is not cut. When the limit fires, the SDK
// cancels the request; how fast the read then returns is the transport's.
//
// All state is under mu. Each wait gets a new generation; the timer's
// callback acts only if the same wait is still pending, so a callback that
// lost the race with the end of its wait does nothing. Whichever of the
// callback and end takes mu first decides. Once fired, the watch stays fired.
type audioWatch struct {
	limit  time.Duration
	parent context.Context // the caller's
	ctx    context.Context
	cancel context.CancelCauseFunc

	mu      sync.Mutex
	timer   *time.Timer
	gen     uint64
	pending bool
	fired   bool
	closed  bool
}

func newAudioWatch(ctx context.Context, limit time.Duration) (context.Context, *audioWatch) {
	child, cancel := context.WithCancelCause(ctx)
	return child, &audioWatch{limit: limit, parent: ctx, ctx: child, cancel: cancel}
}

// begin starts a wait. It reports false if the watch already fired.
func (w *audioWatch) begin() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fired {
		return false
	}
	w.gen++
	w.pending = true
	gen := w.gen
	w.timer = time.AfterFunc(w.limit, func() { w.fire(gen) })
	return true
}

func (w *audioWatch) fire(gen uint64) {
	w.mu.Lock()
	if !w.pending || gen != w.gen || w.closed || w.fired {
		w.mu.Unlock()
		return
	}
	// A custom caller context may report its cancellation before it passes
	// it on to the child: stop the request now, with the caller's cause, and
	// do not count it as the SDK's timeout.
	if w.parent.Err() != nil {
		w.cancel(context.Cause(w.parent))
		w.mu.Unlock()
		return
	}
	// A caller's cancellation that came first keeps its cause; then the
	// SDK's cancel is a no-op and the watch does not count as fired.
	w.cancel(errAudioTimeout)
	w.fired = context.Cause(w.ctx) == errAudioTimeout
	w.mu.Unlock()
}

// end ends the current wait and reports whether the limit fired during it
// (or before it).
func (w *audioWatch) end() (fired bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending = false
	if w.timer != nil {
		w.timer.Stop()
	}
	return w.fired
}

// release stops the watch for good and frees its context.
func (w *audioWatch) release() {
	w.mu.Lock()
	w.closed = true
	w.pending = false
	if w.timer != nil {
		w.timer.Stop()
	}
	w.mu.Unlock()
	w.cancel(context.Canceled)
}

// doAudio sends an HTTP TTS request. With the default configuration
// (c.audioLimit > 0) the response must start within c.audioLimit and each
// read of the audio may wait at most c.audioLimit; there is no limit on the
// total, which is the caller's ctx. Otherwise the request goes through
// c.httpClient exactly as doRequest sends it.
func (c *Client) doAudio(req *http.Request) (*http.Response, error) {
	if c.audioLimit <= 0 {
		return c.send(c.httpClient, req)
	}
	ctx, w := newAudioWatch(req.Context(), c.audioLimit)
	w.begin()
	resp, err := c.audioClient.Do(req.WithContext(ctx))
	if err != nil {
		fired := w.end()
		w.release()
		if fired {
			err = withAudioTimeout(err, req, &audioTimeoutError{limit: c.audioLimit})
		}
		return nil, fmt.Errorf("request failed: %w", err)
	}
	if resp.StatusCode >= 400 {
		// The error body is read inside the same wait.
		apiErr := c.responseError(resp)
		w.end()
		w.release()
		return nil, apiErr
	}
	if w.end() {
		_ = resp.Body.Close()
		w.release()
		final := req
		if resp.Request != nil && resp.Request.URL != nil {
			final = resp.Request // after redirects
		}
		return nil, fmt.Errorf("request failed: %w", withAudioTimeout(nil, final, &audioTimeoutError{limit: c.audioLimit}))
	}
	resp.Body = &audioBody{rc: resp.Body, w: w}
	return resp, nil
}

// withAudioTimeout reports the SDK's timeout in net/http's own *url.Error
// when Do returned one, so Op and URL stay exactly as net/http set them;
// otherwise it builds one from req with the password masked.
func withAudioTimeout(err error, req *http.Request, timeout error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		cp := *ue
		cp.Err = timeout
		return &cp
	}
	u := ""
	if req != nil && req.URL != nil {
		u = req.URL.Redacted()
	}
	op := "Post"
	if req != nil && req.Method != "" {
		op = req.Method[:1] + strings.ToLower(req.Method[1:])
	}
	return &url.Error{Op: op, URL: u, Err: timeout}
}

// audioBody limits each read of an HTTP TTS response body.
type audioBody struct {
	rc io.ReadCloser
	w  *audioWatch
}

func (b *audioBody) Read(p []byte) (int, error) {
	timeout := &audioTimeoutError{limit: b.w.limit, inBody: true}
	if !b.w.begin() {
		return 0, timeout
	}
	if len(p) > maxAudioRead {
		p = p[:maxAudioRead]
	}
	n, err := b.rc.Read(p)
	if b.w.end() {
		return n, timeout
	}
	return n, err
}

// Close closes the body before it cancels the request, so net/http can
// still drain a small remainder and reuse the connection.
func (b *audioBody) Close() error {
	err := b.rc.Close()
	b.w.release()
	return err
}
