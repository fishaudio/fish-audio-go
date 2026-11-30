package fishaudio

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// countingTransport counts the requests that pass through it.
type countingTransport struct{ n atomic.Int32 }

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return http.DefaultTransport.RoundTrip(r)
}

// timeoutServer answers after delay. It counts the requests it receives.
func timeoutServer(t *testing.T, delay time.Duration) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var reached atomic.Int32
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		select {
		case <-done:
		case <-time.After(delay):
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(func() {
		close(done)
		server.Close()
	})
	return server, &reached
}

// isTimeout reports whether err is an http.Client timeout. errors.Is with
// context.DeadlineExceeded does not hold on Go 1.22, where net/http builds this
// error from a string, so check net.Error.Timeout instead.
func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func get(t *testing.T, client *Client) error {
	t.Helper()
	resp, err := client.doRequest(context.Background(), http.MethodGet, "/", nil, nil)
	if err == nil {
		_ = resp.Body.Close()
	}
	return err
}

const (
	shortTimeout = 50 * time.Millisecond
	slowAnswer   = 2 * time.Second        // never reached by a request that should time out
	quickAnswer  = 150 * time.Millisecond // longer than shortTimeout
)

// The caller's own client is used as given: its timeout applies, the request
// goes through its transport, and the client is not modified.
func TestWithHTTPClient_KeepsItsTimeout(t *testing.T) {
	server, reached := timeoutServer(t, slowAnswer)
	transport := &countingTransport{}
	own := &http.Client{Timeout: shortTimeout, Transport: transport}
	client := NewClient(WithAPIKey("k"), WithBaseURL(server.URL), WithHTTPClient(own))

	if own.Timeout != shortTimeout {
		t.Errorf("caller's client Timeout changed to %v", own.Timeout)
	}
	if err := get(t, client); !isTimeout(err) {
		t.Fatalf("doRequest() error = %v, want a client timeout", err)
	}
	if reached.Load() != 1 || transport.n.Load() != 1 {
		t.Errorf("handler saw %d requests, transport %d; want 1 and 1", reached.Load(), transport.n.Load())
	}
}

// A client with no Timeout keeps none, as in net/http. Before, the SDK set 240s.
func TestWithHTTPClient_ZeroTimeoutStaysZero(t *testing.T) {
	own := &http.Client{}
	client := NewClient(WithAPIKey("k"), WithHTTPClient(own))
	if own.Timeout != 0 || client.httpClient.Timeout != 0 {
		t.Errorf("Timeout = %v (caller), %v (SDK); want 0 and 0", own.Timeout, client.httpClient.Timeout)
	}
}

// WithTimeout applies in either order, through the caller's transport, without
// modifying the caller's client.
func TestWithHTTPClient_WithTimeout(t *testing.T) {
	for _, tc := range []struct {
		name      string
		own       time.Duration
		timeout   time.Duration
		answer    time.Duration
		wantError bool
	}{
		{"shorter timeout applies", time.Hour, shortTimeout, slowAnswer, true},
		{"DefaultTimeout replaces a short one", shortTimeout, DefaultTimeout, quickAnswer, false},
		{"zero turns the timeout off", shortTimeout, 0, quickAnswer, false},
	} {
		for _, timeoutFirst := range []bool{false, true} {
			name := tc.name + "/WithHTTPClient first"
			if timeoutFirst {
				name = tc.name + "/WithTimeout first"
			}
			t.Run(name, func(t *testing.T) {
				server, reached := timeoutServer(t, tc.answer)
				transport := &countingTransport{}
				own := &http.Client{Timeout: tc.own, Transport: transport}
				opts := []ClientOption{WithHTTPClient(own), WithTimeout(tc.timeout)}
				if timeoutFirst {
					opts = []ClientOption{WithTimeout(tc.timeout), WithHTTPClient(own)}
				}
				client := NewClient(append([]ClientOption{WithAPIKey("k"), WithBaseURL(server.URL)}, opts...)...)

				if own.Timeout != tc.own {
					t.Errorf("caller's client Timeout changed to %v", own.Timeout)
				}
				if client.httpClient.Timeout != tc.timeout {
					t.Errorf("SDK client Timeout = %v, want %v", client.httpClient.Timeout, tc.timeout)
				}
				err := get(t, client)
				if tc.wantError && !isTimeout(err) {
					t.Fatalf("doRequest() error = %v, want a client timeout", err)
				}
				if !tc.wantError && err != nil {
					t.Fatalf("doRequest() error = %v, want nil", err)
				}
				if reached.Load() != 1 || transport.n.Load() != 1 {
					t.Errorf("handler saw %d requests, transport %d; want 1 and 1", reached.Load(), transport.n.Load())
				}
			})
		}
	}
}

// WithHTTPClient(nil) uses the SDK's default client instead of panicking.
func TestWithHTTPClient_Nil(t *testing.T) {
	server, reached := timeoutServer(t, 0)
	client := NewClient(WithAPIKey("k"), WithBaseURL(server.URL), WithHTTPClient(nil))
	if client.httpClient == nil || client.httpClient.Timeout != DefaultTimeout {
		t.Fatalf("httpClient = %+v, want a client with DefaultTimeout", client.httpClient)
	}
	if err := get(t, client); err != nil {
		t.Fatalf("doRequest() error = %v", err)
	}
	if reached.Load() != 1 {
		t.Errorf("handler saw %d requests, want 1", reached.Load())
	}
}
