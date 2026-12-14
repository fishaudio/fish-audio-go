package fishaudio

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Every call family, for every failure before a response: an
// *APIConnectionError unless the caller's context ended, Timeout() for the
// SDK's own time limits, and every answer v1.8.3 gave, its text included.
func TestAPIConnectionError_EveryCallAndFailure(t *testing.T) {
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

		var ce *APIConnectionError
		if got := errors.As(err, &ce); got != connection {
			t.Errorf("%s: errors.As(*APIConnectionError) = %v, want %v: %v", key, got, connection, err)
		} else if got && ce.Timeout() != (kind == "sdk-timeout") {
			t.Errorf("%s: Timeout() = %v, want %v", key, ce.Timeout(), kind == "sdk-timeout")
		}

		now, was := answers[key], before[key]
		// What changes: a connection failure is an error of the SDK, as the
		// other Fish Audio errors are, and where its outermost type was one a
		// caller cannot name, it may now be the *APIConnectionError. A
		// *url.Error or *WebSocketError stays outermost.
		// The Err of a *url.Error or *WebSocketError that is outermost holds
		// the *APIConnectionError, around the error it held before.
		if connection {
			was.FishAudioError = true
			if now.Outer == "*fishaudio.APIConnectionError" &&
				(was.Outer == "*fmt.wrapError" || was.Outer == "*fishaudio.connectionError") {
				was.Outer = now.Outer
			}
			if was.Outer == "*url.Error" {
				was.URLErr, was.Unwrap = "*fishaudio.urlConnectionError", "*fishaudio.urlConnectionError"
			}
			if was.Outer == "*fishaudio.WebSocketError" {
				was.WebSocketErr, was.Unwrap = "*fishaudio.APIConnectionError", "*fishaudio.APIConnectionError"
			}
		}
		if now != was {
			t.Errorf("%s:\n got %+v\nwant %+v", key, now, was)
		}
	}
}

// The zero value does not panic when printed.
func TestAPIConnectionError_ZeroValue(t *testing.T) {
	var ce APIConnectionError
	if ce.Error() == "" || ce.Unwrap() != nil || ce.Timeout() {
		t.Errorf("zero APIConnectionError: %q, %v, %v", ce.Error(), ce.Unwrap(), ce.Timeout())
	}
	var _ FishAudioError = &ce
}

// A caller canceling during the backoff of an Agents read, after a refused
// first attempt, gets ctx's error, not an *APIConnectionError.
func TestAPIConnectionError_CanceledDuringRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel) // the first backoff is at least 375 ms
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(refusedURL(t)))
	_, err := client.Agents.List(ctx, nil)
	var ce *APIConnectionError
	if !errors.Is(err, context.Canceled) || errors.As(err, &ce) {
		t.Errorf("err %v, want context.Canceled and no *APIConnectionError", err)
	}
}

// A redirect net/http does not follow (here the eleventh) comes with a
// response: the connection worked, so it is no *APIConnectionError.
func TestAPIConnectionError_NotAfterARedirect(t *testing.T) {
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
		var ce *APIConnectionError
		if err == nil || errors.As(err, &ce) {
			t.Errorf("%s: err %v, want an error that is no *APIConnectionError", f.name, err)
		}
	}
}

// A tracing transport wraps the timeout, so url.Error.Timeout cannot see it.
// The SDK still reports it and does not send the request again.
func TestAPIConnectionError_WrappedTimeout(t *testing.T) {
	server, _ := timeoutServer(t, slowAnswer)
	tr := &http.Transport{ResponseHeaderTimeout: shortTimeout}
	defer tr.CloseIdleConnections()
	calls := 0
	trace := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		resp, err := tr.RoundTrip(r)
		if err != nil {
			return nil, fmt.Errorf("trace: %w", err)
		}
		return resp, nil
	})
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL), WithHTTPClient(&http.Client{Transport: trace}), WithMaxRetries(1))
	for _, f := range probeFamilies {
		if f.ws {
			continue
		}
		calls = 0
		err := f.call(context.Background(), client)
		var ce *APIConnectionError
		if !errors.As(err, &ce) || !ce.Timeout() || calls != 1 {
			t.Errorf("%s: err = %v after %d attempts, want a timeout after one", f.name, err, calls)
		}
		var ue *url.Error
		if !errors.As(err, &ue) || ue.Timeout() || ue.Temporary() { //nolint:staticcheck // these are url.Error's own answers
			t.Errorf("%s: want a *url.Error with Timeout and Temporary false, got %v", f.name, err)
		}
	}
}

func TestAPIConnectionError_JoinedErrors(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		tr := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.Join(io.EOF, fmt.Errorf("trace: %w", cause))
		})
		client := NewClient(WithAPIKey("test-key"), WithBaseURL("http://127.0.0.1:1"), WithHTTPClient(&http.Client{Transport: tr}))
		_, err := client.Voices.List(context.Background(), nil)
		var ce *APIConnectionError
		if !errors.As(err, &ce) || ce.Timeout() != (cause == context.DeadlineExceeded) || !errors.Is(err, cause) {
			t.Errorf("err = %v, want timeout only for the deadline", err)
		}
	}
}

// The upgrade arrived, but the compression parameters are invalid.
func TestAPIConnectionError_InvalidCompression(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Sec-WebSocket-Key")
		accept := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		w.Header().Set("Sec-WebSocket-Accept", base64.StdEncoding.EncodeToString(accept[:]))
		w.Header().Set("Sec-WebSocket-Extensions", "permessage-deflate")
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", "websocket")
		w.WriteHeader(http.StatusSwitchingProtocols)
	}))
	defer srv.Close()
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(srv.URL))
	for name, open := range dialStreams {
		err := open(context.Background(), client)
		var ce *APIConnectionError
		if err == nil || !strings.Contains(err.Error(), "invalid compression") || errors.As(err, &ce) {
			t.Errorf("%s: err = %v, want only the negotiation error", name, err)
		}
	}
}

func TestAPIConnectionError_InvalidHeaders(t *testing.T) {
	rec, client := newRecorder(t, reply(400, "{}"))
	ctx := context.Background()
	check := func(err error, want string) {
		t.Helper()
		var ce *APIConnectionError
		if err == nil || err.Error() != want || errors.As(err, &ce) {
			t.Errorf("err = %T (%v), want %q without a connection error", err, err, want)
		}
	}
	opts := &WebSocketOptions{Header: http.Header{"Connection": {"Upgrade"}}}
	const duplicate = "websocket dial failed: websocket: duplicate header not allowed: Connection"
	_, err := client.TTS.StreamWebSocket(ctx, closedTextChan(), nil, opts)
	check(err, duplicate)
	_, err = client.ASR.StreamWebSocket(ctx, make(chan []byte), nil, opts)
	check(err, duplicate)
	_, err = client.TTS.Convert(ctx, &ConvertParams{Text: "hello", Model: "m\nx"})
	check(err, fmt.Sprintf(`request failed: Post "%s/v1/tts": net/http: invalid header field value for "Model"`, client.baseURL))
	_, err = client.ASR.Transcribe(ctx, []byte("audio"), &TranscribeParams{Model: "m\nx"})
	check(err, fmt.Sprintf(`request failed: Post "%s/v1/asr": net/http: invalid header field value for "Model"`, client.baseURL))
	_, err = client.Request(ctx, "GET", "/test", nil, RequestOptions{AdditionalHeaders: map[string]string{"X-Test": "a\nb"}, MaxRetries: Value(0)})
	check(err, fmt.Sprintf(`GET /test: connection failed: Get "%s/test": net/http: invalid header field value for "X-Test"`, client.baseURL))
	if rec.n() != 0 {
		t.Errorf("got %d requests, want none", rec.n())
	}
}
