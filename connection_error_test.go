package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Every call family, for every failure before a response: a
// *ConnectionError unless the caller's context ended, Timeout() for the
// SDK's own time limits, and every answer v1.8.3 gave, its text included.
func TestConnectionError_EveryCallAndFailure(t *testing.T) {
	golden := "testdata/connection_v1.8.3.json"
	if strings.HasPrefix(runtime.Version(), "go1.22.") {
		// net/http's own timeout matches context.DeadlineExceeded from Go 1.23.
		golden = "testdata/connection_v1.8.3_go1.22.json"
	}
	data, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	var before map[string]probeAnswer
	if err := json.Unmarshal(data, &before); err != nil {
		t.Fatal(err)
	}
	if want := len(probeFamilies) * len(probeKinds); len(before) != want {
		t.Fatalf("%s has %d cases, want %d", golden, len(before), want)
	}

	answers, errs := probeAnswers(t)
	for key, err := range errs {
		kind := key[strings.Index(key, "/")+1:]
		connection := kind == "refused" || kind == "reset" || kind == "tls" || kind == "sdk-timeout"

		var ce *ConnectionError
		if got := errors.As(err, &ce); got != connection {
			t.Errorf("%s: errors.As(*ConnectionError) = %v, want %v: %v", key, got, connection, err)
		} else if got && ce.Timeout() != (kind == "sdk-timeout") {
			t.Errorf("%s: Timeout() = %v, want %v", key, ce.Timeout(), kind == "sdk-timeout")
		}

		now, was := answers[key], before[key]
		// What changes: a connection failure is an error of the SDK, as the
		// other Fish Audio errors are, and where its outermost type was one a
		// caller cannot name, it may now be the *ConnectionError. A
		// *url.Error or *WebSocketError stays outermost.
		// The Err of a *url.Error or *WebSocketError that is outermost holds
		// the *ConnectionError, around the error it held before.
		if connection {
			was.FishAudioError = true
			if now.Outer == "*fishaudio.ConnectionError" &&
				(was.Outer == "*fmt.wrapError" || was.Outer == "*fishaudio.connectionError") {
				was.Outer = now.Outer
			}
			if was.Outer == "*url.Error" {
				was.URLErr, was.Unwrap = "*fishaudio.urlConnectionError", "*fishaudio.urlConnectionError"
			}
			if was.Outer == "*fishaudio.WebSocketError" {
				was.WebSocketErr, was.Unwrap = "*fishaudio.ConnectionError", "*fishaudio.ConnectionError"
			}
		}
		if now != was {
			t.Errorf("%s:\n got %+v\nwant %+v", key, now, was)
		}
	}
}

// The zero value does not panic when printed.
func TestConnectionError_ZeroValue(t *testing.T) {
	var ce ConnectionError
	if ce.Error() == "" || ce.Unwrap() != nil || ce.Timeout() {
		t.Errorf("zero ConnectionError: %q, %v, %v", ce.Error(), ce.Unwrap(), ce.Timeout())
	}
	var _ FishAudioError = &ce
}

// A caller canceling during the backoff of an Agents read, after a refused
// first attempt, gets ctx's error, not a *ConnectionError.
func TestConnectionError_CanceledDuringRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel) // the first backoff is at least 375 ms
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(refusedURL(t)))
	_, err := client.Agents.List(ctx, nil)
	var ce *ConnectionError
	if !errors.Is(err, context.Canceled) || errors.As(err, &ce) {
		t.Errorf("err %v, want context.Canceled and no *ConnectionError", err)
	}
}

// A redirect net/http does not follow (here the eleventh) comes with a
// response: the connection worked, so it is no *ConnectionError.
func TestConnectionError_NotAfterARedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		http.Redirect(w, r, r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(srv.URL))
	for _, f := range probeFamilies {
		if f.ws || strings.HasPrefix(f.name, "Agents.") || strings.HasPrefix(f.name, "Request.") {
			continue // the Agent API does not follow redirects: an *APIError
		}
		err := f.call(context.Background(), client)
		var ce *ConnectionError
		if err == nil || errors.As(err, &ce) {
			t.Errorf("%s: err %v, want an error that is no *ConnectionError", f.name, err)
		}
	}
}
