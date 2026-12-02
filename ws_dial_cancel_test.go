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
// the test ends. If status is not zero, it sends that status and its headers
// first, and withholds the body.
func withholdingServer(t *testing.T, status int) *Client {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(status)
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

// The server refuses the upgrade (headers sent, body withheld) and ctx is
// canceled while the SDK reads the body: the error keeps both.
func TestWebSocketDial_CancelWhileReadingARefusal(t *testing.T) {
	for _, tc := range []struct {
		status int
		as     func(error) bool
	}{
		{http.StatusUnauthorized, func(err error) bool { var e *AuthenticationError; return errors.As(err, &e) }},
		{http.StatusTooManyRequests, func(err error) bool { var e *RateLimitError; return errors.As(err, &e) }},
	} {
		for name, open := range dialStreams {
			t.Run(name+"/"+http.StatusText(tc.status), func(t *testing.T) {
				client := withholdingServer(t, tc.status)
				ctx, cancel := context.WithCancel(context.Background())
				time.AfterFunc(100*time.Millisecond, cancel)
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
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Errorf("StreamWebSocket() error = %v, want the connection's timeout to stay reachable", err)
	}
}
