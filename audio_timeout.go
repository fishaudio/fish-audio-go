// Default limit of HTTP text to speech (TTS.Stream, TTS.Convert), when
// WithTimeout is not given and no client with its own Timeout is used:
//  1. The response must start within the limit.
//  2. Each Read or Close of the audio in flight must return within the limit,
//     else the request is canceled and the error is a timeout.
//  3. Between calls nothing runs: a paused consumer is not cut, and a stream
//     the caller abandons stays open until it is closed.
//  4. The caller's ctx, an explicit WithTimeout and a client's own Timeout
//     behave as on every other call.

package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

// audioWatch limits each wait of one HTTP TTS request (rules 1 and 2 above).
// All state is under mu. Each wait gets a new generation, and the timer's
// callback acts only if that same wait is still pending, so a callback that
// lost the race with the end of its wait does nothing. Once fired, the watch
// stays fired. A caller's cancellation that came first keeps its own error:
// the SDK's cancel is then a no-op and the watch does not count as fired.
type audioWatch struct {
	limit  time.Duration
	ctx    context.Context
	cancel context.CancelCauseFunc

	mu      sync.Mutex
	timer   *time.Timer
	gen     uint64
	pending bool
	waits   int // waits in progress: a Close from another goroutine can overlap a Read
	fired   bool
}

func newAudioWatch(ctx context.Context, limit time.Duration) (context.Context, *audioWatch) {
	child, cancel := context.WithCancelCause(ctx)
	return child, &audioWatch{limit: limit, ctx: child, cancel: cancel}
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
	w.waits++
	gen := w.gen
	if w.timer != nil {
		w.timer.Stop()
	}
	// The newest wait sets the limit; one that ends while another is still
	// in progress leaves it running, so an overlapping Close stays limited.
	w.timer = time.AfterFunc(w.limit, func() { w.fire(gen) })
	return true
}

func (w *audioWatch) fire(gen uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.pending || gen != w.gen || w.fired {
		return
	}
	w.cancel(errAudioTimeout)
	w.fired = context.Cause(w.ctx) == errAudioTimeout
}

// end ends the current wait and reports whether the limit fired.
func (w *audioWatch) end() (fired bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.waits > 0 {
		w.waits--
	}
	if w.waits == 0 {
		w.pending = false
		if w.timer != nil {
			w.timer.Stop()
		}
	}
	return w.fired
}

// doAudio sends an HTTP TTS request. With the default configuration
// (c.audioLimit > 0) it applies the limit described at the top of this file;
// otherwise it sends through c.httpClient exactly as doRequest does.
func (c *Client) doAudio(req *http.Request, note *writeNote) (*http.Response, error) {
	if c.audioLimit <= 0 {
		return c.send(c.httpClient, req, note)
	}
	if err := checkHeaderValues(req.Header); err != nil {
		return nil, err
	}
	ctx, w := newAudioWatch(req.Context(), c.audioLimit)
	w.begin()
	resp, err := c.audioClient.Do(req.WithContext(ctx))
	if err != nil {
		if w.end() {
			err = timeoutURLError(err, req, &audioTimeoutError{limit: c.audioLimit})
		}
		w.cancel(context.Canceled)
		return nil, requestFailed(req.Context(), resp, err, note.text())
	}
	if resp.StatusCode >= 400 {
		// The error body is read in the same wait; the status error wins,
		// as on every other call.
		apiErr := c.responseError(resp)
		w.end()
		w.cancel(context.Canceled)
		return nil, apiErr
	}
	if w.end() {
		_ = resp.Body.Close()
		w.cancel(context.Canceled)
		return nil, requestFailed(req.Context(), nil, timeoutURLError(nil, req, &audioTimeoutError{limit: c.audioLimit}), note.text())
	}
	resp.Body = &audioBody{rc: resp.Body, w: w}
	return resp, nil
}

// timeoutURLError reports the SDK's timeout in net/http's own *url.Error when
// err holds one, so Op and URL stay as net/http set them; otherwise it builds
// one from req with the password masked.
func timeoutURLError(err error, req *http.Request, timeout error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		cp := *ue
		cp.Err = timeout
		return &cp
	}
	return requestURLError(req, timeout)
}

// audioBody applies rule 2 to the audio body: each Read and Close is one
// limited wait.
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

// Close closes the body inside one limited wait, then frees the request.
// Closing first lets net/http drain a small remainder and reuse the
// connection.
func (b *audioBody) Close() error {
	firedBefore := !b.w.begin()
	err := b.rc.Close()
	if b.w.end() && !firedBefore {
		err = &audioTimeoutError{limit: b.w.limit, inBody: true}
	}
	b.w.cancel(context.Canceled)
	return err
}
