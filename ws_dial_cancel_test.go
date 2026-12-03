package fishaudio

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"testing"
	"time"
)

// dialStreams opens each WebSocket stream; the error is what StreamWebSocket
// returned.
var dialStreams = map[string]func(context.Context, *Client) error{
	"TTS": func(ctx context.Context, c *Client) error {
		_, err := c.TTS.StreamWebSocket(ctx, closedTextChan(), nil, nil)
		return err
	},
	"ASR": func(ctx context.Context, c *Client) error {
		_, err := c.ASR.StreamWebSocket(ctx, make(chan []byte), nil, nil)
		return err
	},
}

// withholdingServer takes the upgrade request and sends nothing back until
// the test ends. If status is not zero, it sends that status, its headers and
// the first bytes of the body first, and withholds the rest of the body.
func withholdingServer(t *testing.T, status int) *Client {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			// Headers and the start of the body in one write, so the
			// client has the headers as soon as it reads anything.
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"status":`))
			w.(http.Flusher).Flush()
		}
		<-release
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	return NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
}

// dialWithin runs one StreamWebSocket and fails the test if it is still
// waiting after wsEndTimeout.
func dialWithin(t *testing.T, ctx context.Context, open func(context.Context, *Client) error, c *Client) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- open(ctx, c) }()
	select {
	case err := <-done:
		return err
	case <-time.After(wsEndTimeout):
		t.Fatal("StreamWebSocket() still waiting after ctx ended")
		return nil
	}
}

// ctx is canceled once TCP is connected and before the SDK has the socket in
// hand. The upgrade that follows must still end with ctx.
func TestWebSocketDial_CancelRightAfterConnect(t *testing.T) {
	for name, open := range dialStreams {
		t.Run(name, func(t *testing.T) {
			client := withholdingServer(t, 0)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
				ConnectDone: func(_, _ string, err error) {
					if err == nil {
						cancel()
						// Let ctx's callbacks run before the dialer returns
						// the socket.
						time.Sleep(50 * time.Millisecond)
					}
				},
			})
			err := dialWithin(t, ctx, open, client)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("StreamWebSocket() error = %v, want %v", err, context.Canceled)
			}
		})
	}
}

// refusals are the refused handshakes the refusal tests use.
var refusals = []struct {
	status int
	as     func(error) bool
}{
	{http.StatusUnauthorized, func(err error) bool { var e *AuthenticationError; return errors.As(err, &e) }},
	{http.StatusTooManyRequests, func(err error) bool { var e *RateLimitError; return errors.As(err, &e) }},
}

// The server refuses the upgrade (headers sent, body withheld) and ctx is
// canceled once the client has started reading the response: the error
// keeps both.
func TestWebSocketDial_CancelWhileReadingARefusal(t *testing.T) {
	for _, tc := range refusals {
		for name, open := range dialStreams {
			t.Run(name+"/"+http.StatusText(tc.status), func(t *testing.T) {
				client := withholdingServer(t, tc.status)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: cancel})
				err := dialWithin(t, ctx, open, client)
				if !errors.Is(err, context.Canceled) {
					t.Errorf("StreamWebSocket() error = %v, want it to match %v", err, context.Canceled)
				}
				if !tc.as(err) {
					t.Errorf("StreamWebSocket() error = %v, want the %d refusal too", err, tc.status)
				}
			})
		}
	}
}

// ctx's deadline passes while the client reads a response that does not
// upgrade (a refusal, or a proxy's 200 or 302), and the socket's timer fires
// before ctx is done (lateContext): gorilla drops the body read error, so
// only the deadline tells. The error matches context.DeadlineExceeded, and a
// refusal keeps its API error.
func TestWebSocketDial_DeadlineWhileReadingARefusal(t *testing.T) {
	shortSettle(t)
	for _, status := range []int{http.StatusOK, http.StatusFound, http.StatusTooManyRequests} {
		for name, open := range dialStreams {
			t.Run(name+"/"+http.StatusText(status), func(t *testing.T) {
				client := withholdingServer(t, status)
				withDeadline, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
				defer cancel()
				ctx := lateContext{Context: withDeadline, open: context.Background()}
				err := dialWithin(t, ctx, open, client)
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("StreamWebSocket() error = %v, want it to match %v", err, context.DeadlineExceeded)
				}
				var rateErr *RateLimitError
				if status == http.StatusTooManyRequests && !errors.As(err, &rateErr) {
					t.Errorf("StreamWebSocket() error = %v, want the 429 too", err)
				}
			})
		}
	}
}

// The same with a real context.WithTimeoutCause, where either timer may fire
// first: the error carries the cause every time. The client is held, once it
// has the response headers, until the deadline has passed, so the deadline
// expires while it reads the 429's body. A run whose headers arrive only
// after the deadline cannot see the 429 and checks the cause alone.
func TestWebSocketDial_DeadlineCauseWhileReadingARefusal(t *testing.T) {
	cause := errors.New("the caller's time budget is spent")
	for name, open := range dialStreams {
		t.Run(name, func(t *testing.T) {
			refusalsSeen := 0
			for i := 0; i < 20; i++ {
				client := withholdingServer(t, http.StatusTooManyRequests)
				ctx, cancel := context.WithTimeoutCause(context.Background(), 100*time.Millisecond, cause)
				deadline, _ := ctx.Deadline()
				gotHeaders := false
				traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
					GotFirstResponseByte: func() {
						gotHeaders = true
						time.Sleep(time.Until(deadline))
					},
				})
				err := dialWithin(t, traced, open, client)
				cancel()
				if !errors.Is(err, cause) || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("run %d: StreamWebSocket() error = %v, want it to match the cause and %v", i, err, context.DeadlineExceeded)
				}
				if !gotHeaders {
					continue
				}
				refusalsSeen++
				var rateErr *RateLimitError
				if !errors.As(err, &rateErr) {
					t.Fatalf("run %d: StreamWebSocket() error = %v, want the 429 too", i, err)
				}
			}
			if refusalsSeen == 0 {
				t.Skip("no response arrived before the deadline in any run")
			}
		})
	}
}

// The socket's timer fires before ctx is done (lateContext), as in
// TestASRRealtime_DeadlineReportedByTheConnection: the TTS error matches
// context.DeadlineExceeded too, and the timeout stays reachable.
func TestTTSService_StreamWebSocket_DeadlineReportedByTheConnection(t *testing.T) {
	shortSettle(t)
	client := withholdingServer(t, 0)
	withDeadline, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	ctx := lateContext{Context: withDeadline, open: context.Background()}

	err := dialWithin(t, ctx, dialStreams["TTS"], client)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("StreamWebSocket() error = %v, want it to match %v", err, context.DeadlineExceeded)
	}
	// context.DeadlineExceeded is a net.Error with Timeout() true itself:
	// look for the socket's own error.
	var opErr *net.OpError
	if !errors.As(err, &opErr) || !opErr.Timeout() {
		t.Errorf("StreamWebSocket() error = %v, want the connection's *net.OpError timeout to stay reachable", err)
	}
}
