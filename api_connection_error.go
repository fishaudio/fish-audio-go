package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
)

// APIConnectionError is returned when a call got no answer from the API because
// the connection failed: it could not be opened (refused, host not found,
// TLS handshake, proxy), it was lost before the response arrived, or it timed
// out. It is returned by every service: text to speech and speech to text
// over HTTP and the opening of their WebSocket streams, voices, account,
// client.Agents and Client.Request. client.Agents and Client.Request also
// return it when the connection is lost while they read a 2xx response body,
// as they read the whole body before they return.
//
// It is not returned when the call's context was canceled or its deadline
// passed. errors.Is then finds ctx.Err() for client.Agents and
// Client.Request, and both ctx.Err() and context.Cause(ctx) for the opening
// of a WebSocket stream. The other HTTP calls return what net/http returns:
// from Go 1.23 context.Cause(ctx) only, so for a context canceled with a
// cause (context.WithCancelCause) errors.Is finds the cause and not
// context.Canceled; before Go 1.23, ctx.Err(). Nor is it returned
// for an HTTP error status (an *APIError), or for a failure on a WebSocket
// stream that has opened.
//
// Find it with errors.As. It may be inside an error of another type, which
// keeps the type it had before this error existed: the *url.Error that
// Voices.Create and Voices.Update return, and the *WebSocketError of
// ASR.StreamWebSocket. Unwrap gives the underlying error, so errors.Is and
// errors.As still find the transport's error, such as syscall.ECONNREFUSED,
// a *net.OpError or a *url.Error.
//
// A failed connection does not tell whether the API received the request: a
// connection lost after the request went out may have been processed, and
// the message then says so for a write. client.Agents and Client.Request
// already send a read again on a failed connection (see WithMaxRetries);
// send a write again only if doing it twice is safe.
type APIConnectionError struct {
	err error
	// msg is the text, when it is not err's.
	msg     string
	timeout bool
}

// Error returns the error's text: the call's message with the underlying
// error's text in it, the same text as before this type existed.
func (e *APIConnectionError) Error() string {
	switch {
	case e.msg != "":
		return e.msg
	case e.err != nil:
		return e.err.Error()
	}
	return "fishaudio: connection failed"
}

// Unwrap returns the underlying error.
func (e *APIConnectionError) Unwrap() error { return e.err }

// Timeout reports whether the connection failed because a time limit ran
// out: the SDK's own (WithTimeout, RequestOptions.Timeout, the default limit
// of text to speech, the 45 s limit on opening a WebSocket) or one of the
// transport's. It is never the call's context: a canceled context or one
// whose deadline passed gives no APIConnectionError.
func (e *APIConnectionError) Timeout() bool { return e.timeout }

// IsFishAudioError marks it as an error of the SDK.
func (e *APIConnectionError) IsFishAudioError() {}

// Mask the URL before wrapping it: errors.Unwrap exposes the *url.Error too.
func maskURLError(err error, keys ...string) error {
	if u, ok := err.(*url.Error); ok {
		if masked := maskKey(u.URL, keys...); masked != u.URL {
			cp := *u
			cp.URL = masked
			return &cp
		}
	}
	return err
}

// requestFailed is the error of a failed http.Client.Do: "request failed: ",
// err's text and note. It is an *APIConnectionError that unwraps to err when no
// response arrived; when ctx, the caller's, has ended, or a response did
// arrive (Do returns one with a redirect it did not follow, as after 10
// redirects or a CheckRedirect error), it is the plain wrap of err it was
// before APIConnectionError existed.
func (c *Client) requestFailed(ctx context.Context, resp *http.Response, err error, note string) error {
	err = maskURLError(err, c.apiKey)
	if ctx.Err() != nil || resp != nil {
		return fmt.Errorf("request failed: %w%s", err, note)
	}
	return failedWith(err, maskKey("request failed: "+err.Error()+note, c.apiKey))
}

// failedWith is err as an *APIConnectionError with the text msg, for a caller
// that has checked the context. It unwraps to err itself.
func failedWith(err error, msg string) *APIConnectionError {
	ce := newAPIConnectionError(err)
	ce.msg = msg
	return ce
}

// newAPIConnectionError is err as an *APIConnectionError, for a caller that has
// already checked the context.
func newAPIConnectionError(err error) *APIConnectionError {
	var netErr net.Error
	return &APIConnectionError{err: err, timeout: errors.As(err, &netErr) && netErr.Timeout()}
}

// connectionFailedURL marks err, the *url.Error of a failed http.Client.Do,
// when no response arrived and ctx, the caller's, has not ended. The
// *url.Error stays
// outermost with the same Op and URL, and the *APIConnectionError goes inside
// it, around its Err. The wrapper between them answers url.Error's Timeout
// and Temporary as Err did.
func (c *Client) connectionFailedURL(ctx context.Context, resp *http.Response, err error) error {
	err = maskURLError(err, c.apiKey)
	var ue *url.Error
	if ctx.Err() != nil || resp != nil || !errors.As(err, &ue) || ue != err {
		return err
	}
	cp := *ue
	cp.Err = &urlConnectionError{failedWith(ue.Err, maskKey(ue.Err.Error(), c.apiKey))}
	return &cp
}

// urlConnectionError carries an *APIConnectionError as the Err of a *url.Error.
// url.Error asks its Err for Timeout and Temporary with a type assertion, not
// errors.As, so they are answered here as the wrapped error answered them.
// errors.As meets the *url.Error first, so it finds what it found before.
type urlConnectionError struct{ conn *APIConnectionError }

func (e *urlConnectionError) Error() string { return e.conn.Error() }
func (e *urlConnectionError) Unwrap() error { return e.conn }

// Timeout is the wrapped error's answer, for url.Error.Timeout.
func (e *urlConnectionError) Timeout() bool {
	t, ok := e.conn.err.(interface{ Timeout() bool })
	return ok && t.Timeout()
}

// Temporary is the wrapped error's answer, for url.Error.Temporary.
func (e *urlConnectionError) Temporary() bool {
	t, ok := e.conn.err.(interface{ Temporary() bool })
	return ok && t.Temporary()
}
