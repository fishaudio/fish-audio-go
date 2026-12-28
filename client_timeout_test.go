package fishaudio

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

// countingTransport counts the requests that pass through it. Of the last one it
// keeps the arrival time and the deadline, zero without one; read them after the
// call returned.
type countingTransport struct {
	n                 atomic.Int32
	arrived, deadline time.Time
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	c.arrived = time.Now()
	c.deadline, _ = r.Context().Deadline()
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

// checkTimesOut sends a request that must end by shortTimeout. The timeout also
// covers connecting, so on a slow machine it can end the request before the
// server's handler runs: the request and its deadline are checked at the
// transport.
func checkTimesOut(t *testing.T, client *Client, transport *countingTransport) {
	t.Helper()
	start := time.Now()
	if err := get(t, client); !isTimeout(err) {
		t.Fatalf("doRequest() error = %v, want a client timeout", err)
	}
	if n := transport.n.Load(); n != 1 {
		t.Errorf("transport saw %d requests, want 1", n)
	}
	// The timeout started after start and before the transport was called.
	if d := transport.deadline; d.Before(start.Add(shortTimeout)) || d.After(transport.arrived.Add(shortTimeout)) {
		t.Errorf("request deadline is %v after the start, want %v", d.Sub(start), shortTimeout)
	}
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
	slowAnswer   = 10 * time.Second       // never reached by a request that should time out
	quickAnswer  = 150 * time.Millisecond // longer than shortTimeout
)

// The caller's own client is used as given: its timeout applies, the request
// goes through its transport, and the client is not modified.
func TestWithHTTPClient_KeepsItsTimeout(t *testing.T) {
	server, _ := timeoutServer(t, slowAnswer)
	transport := &countingTransport{}
	own := &http.Client{Timeout: shortTimeout, Transport: transport}
	client := NewClient(WithAPIKey("k"), WithBaseURL(server.URL), WithHTTPClient(own))

	if own.Timeout != shortTimeout {
		t.Errorf("caller's client Timeout changed to %v", own.Timeout)
	}
	if client.httpClient != own {
		t.Error("a client with its own Timeout is not used as given")
	}
	checkTimesOut(t, client, transport)
}

// A client without a Timeout keeps the SDK's 240s protection: the SDK uses a
// copy with DefaultTimeout that shares the caller's Transport, Jar and
// CheckRedirect, and the caller's client is not modified.
func TestWithHTTPClient_NoTimeoutGetsDefaultOnACopy(t *testing.T) {
	for _, own := range []time.Duration{0, -time.Second} {
		server, reached := timeoutServer(t, 0)
		transport := &countingTransport{}
		jar := &nopJar{}
		redirect := func(*http.Request, []*http.Request) error { return nil }
		caller := &http.Client{Transport: transport, Jar: jar, CheckRedirect: redirect, Timeout: own}
		client := NewClient(WithAPIKey("k"), WithBaseURL(server.URL), WithHTTPClient(caller))

		if caller.Timeout != own {
			t.Errorf("caller's client Timeout changed to %v", caller.Timeout)
		}
		if client.httpClient == caller {
			t.Fatal("the SDK uses the caller's client itself; want a copy")
		}
		if client.httpClient.Timeout != DefaultTimeout {
			t.Errorf("copy Timeout = %v, want DefaultTimeout", client.httpClient.Timeout)
		}
		if client.httpClient.Transport != caller.Transport || client.httpClient.Jar != caller.Jar || client.httpClient.CheckRedirect == nil {
			t.Error("copy does not share the caller's Transport, Jar and CheckRedirect")
		}
		if err := get(t, client); err != nil {
			t.Fatalf("doRequest() error = %v", err)
		}
		if reached.Load() != 1 || transport.n.Load() != 1 {
			t.Errorf("handler saw %d requests, transport %d; want 1 and 1", reached.Load(), transport.n.Load())
		}
	}
}

type nopJar struct{}

func (*nopJar) SetCookies(*url.URL, []*http.Cookie) {}
func (*nopJar) Cookies(*url.URL) []*http.Cookie     { return nil }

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
		{"zero on a client without a timeout", 0, 0, quickAnswer, false},
		{"shorter timeout on a client without one", 0, shortTimeout, slowAnswer, true},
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
				if tc.wantError {
					checkTimesOut(t, client, transport)
					return
				}
				if err := get(t, client); err != nil {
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

// The caller's CheckRedirect still decides about redirects, also on the copy the
// SDK takes for WithTimeout or for a client without a Timeout.
func TestWithHTTPClient_CheckRedirectApplies(t *testing.T) {
	errNoRedirect := errors.New("no redirects")
	for _, tc := range []struct {
		name string
		own  time.Duration
		opts []ClientOption
	}{
		{"client with its own Timeout", time.Minute, nil},
		{"client without a Timeout", 0, nil},
		{"WithTimeout", time.Minute, []ClientOption{WithTimeout(time.Hour)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var targetHit atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/target", http.StatusFound)
			})
			mux.HandleFunc("/target", func(w http.ResponseWriter, r *http.Request) {
				targetHit.Add(1)
			})
			server := httptest.NewServer(mux)
			defer server.Close()

			var asked atomic.Int32
			caller := &http.Client{
				Timeout: tc.own,
				CheckRedirect: func(*http.Request, []*http.Request) error {
					asked.Add(1)
					return errNoRedirect
				},
			}
			client := NewClient(append([]ClientOption{WithAPIKey("k"), WithBaseURL(server.URL), WithHTTPClient(caller)}, tc.opts...)...)
			resp, err := client.doRequest(context.Background(), http.MethodGet, "/start", nil, nil)
			if err == nil {
				_ = resp.Body.Close()
			}
			if !errors.Is(err, errNoRedirect) {
				t.Errorf("doRequest() error = %v, want the CheckRedirect error", err)
			}
			if asked.Load() != 1 || targetHit.Load() != 0 {
				t.Errorf("CheckRedirect called %d times, redirect target hit %d times; want 1 and 0", asked.Load(), targetHit.Load())
			}
		})
	}
}

// When the SDK uses a copy, later changes to the caller's client fields do not
// reach it, while the Transport it holds stays shared.
func TestWithHTTPClient_CopyIsTakenInNewClient(t *testing.T) {
	transport := &countingTransport{}
	caller := &http.Client{Transport: transport}
	client := NewClient(WithAPIKey("k"), WithHTTPClient(caller))

	caller.Timeout = time.Millisecond
	caller.Transport = http.DefaultTransport
	if client.httpClient.Timeout != DefaultTimeout {
		t.Errorf("SDK copy Timeout = %v after the caller changed theirs, want DefaultTimeout", client.httpClient.Timeout)
	}
	if client.httpClient.Transport != transport {
		t.Error("SDK copy follows a later change of the caller's Transport")
	}
}
