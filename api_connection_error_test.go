package fishaudio

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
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

func checkHeaderError(t *testing.T, err error, want string) {
	t.Helper()
	input, ok := err.(*inputError)
	if !ok || input.Unwrap() != nil || err.Error() != want {
		t.Errorf("got %T (%v), want only an input error: %s", err, err, want)
	}
}

func TestDuplicateHandshakeHeaders(t *testing.T) {
	rec, client := newRecorder(t, reply(400, "{}"))
	ctx := context.Background()
	for _, name := range []string{"Connection", "Upgrade", "Sec-Websocket-Key", "Sec-Websocket-Version", "Sec-Websocket-Extensions"} {
		opts := &WebSocketOptions{Header: http.Header{name: {"value"}}}
		cause := "websocket: duplicate header not allowed: " + name
		want := "websocket dial failed: " + cause
		_, tts := client.TTS.StreamWebSocket(ctx, closedTextChan(), nil, opts)
		_, asr := client.ASR.StreamWebSocket(ctx, make(chan []byte), nil, opts)
		_, duplex := client.Duplex.Converse(ctx, make(chan []byte), pcm16Params(), opts)
		for stream, err := range map[string]error{"TTS": tts, "ASR": asr, "Duplex": duplex} {
			_, ws := err.(*WebSocketError)
			if err == nil || err.Error() != want || ws != (stream != "TTS") {
				t.Errorf("%s: got %T (%v), want %q (WebSocketError: %t)", stream, err, err, want, stream != "TTS")
			}
			checkHeaderError(t, errors.Unwrap(err), cause)
		}
	}
	if rec.n() != 0 {
		t.Errorf("got %d requests, want none", rec.n())
	}
}

func TestRawRequestHeaders(t *testing.T) {
	rec, client := newRecorder(t, reply(200, "{}"))
	ctx := context.Background()
	const key = `fishaudio: POST /test: header "Idempotency-Key" value contains a line break (CR or LF)`
	_, err := client.Request(ctx, "POST", "/test", nil, RequestOptions{
		IdempotencyKey: Value("ok"), AdditionalHeaders: map[string]string{"Idempotency-Key": "bad\r\nv"},
	})
	checkHeaderError(t, err, key)
	_, err = client.Request(ctx, "POST", "/test", nil, RequestOptions{IdempotencyKey: Value("bad\r\nv")})
	checkHeaderError(t, err, key)
	_, err = client.Request(ctx, "POST", "/test", nil, RequestOptions{
		AdditionalHeaders: map[string]string{"Authorization: Bearer sk-secret": "value"},
	})
	checkHeaderError(t, err, `fishaudio: POST /test: header name contains an invalid character after "Authorization"`)

	bad := RequestOptions{AdditionalHeaders: map[string]string{"x-test": "a\r\nb"}}
	good := RequestOptions{AdditionalHeaders: map[string]string{"X-Test": "ok"}}
	const reason = `header "x-test" value contains a line break (CR or LF)`
	_, err = client.Agents.List(ctx, nil, bad, good)
	checkHeaderError(t, err, "fishaudio: GET /v1/agent/agents: "+reason)
	_, err = client.Request(ctx, "GET", "/test", nil, bad, good)
	checkHeaderError(t, err, "fishaudio: GET /test: "+reason)
	if rec.n() != 0 {
		t.Errorf("got %d requests, want none", rec.n())
	}
}

func TestAPIConnectionError_InvalidHeaders(t *testing.T) {
	rec, client := newRecorder(t, reply(400, "{}"))
	ctx := context.Background()
	const model = `fishaudio: header "Model" value contains a line break (CR or LF)`
	_, err := client.TTS.Convert(ctx, &ConvertParams{Text: "hello", Model: "m\nx"})
	checkHeaderError(t, err, model)
	_, err = client.ASR.Transcribe(ctx, []byte("audio"), &TranscribeParams{Model: "m\nx"})
	checkHeaderError(t, err, model)

	bad := RequestOptions{AdditionalHeaders: map[string]string{"X-Test": "a\nb"}, MaxRetries: Value(2)}
	const reason = `header "X-Test" value contains a line break (CR or LF)`
	_, err = client.Agents.List(ctx, nil, bad)
	checkHeaderError(t, err, "fishaudio: GET /v1/agent/agents: "+reason)
	if _, again := retryDelay(err, &operation{retry: retryRead}, 0); again {
		t.Error("invalid header would be retried")
	}
	_, err = client.Request(ctx, "GET", "/test", nil, bad)
	checkHeaderError(t, err, "fishaudio: GET /test: "+reason)
	_, err = client.Request(ctx, "GET", "/test", nil, RequestOptions{AdditionalHeaders: map[string]string{"Bad Key": "x"}})
	checkHeaderError(t, err, `fishaudio: GET /test: header name contains an invalid character after "Bad"`)

	voiceClient := NewClient(WithAPIKey("a\x7fb"), WithBaseURL(client.baseURL))
	_, err = voiceClient.Voices.Create(ctx, &CreateVoiceParams{Title: "v", Voices: [][]byte{[]byte("audio")}})
	checkHeaderError(t, err, `fishaudio: header "Authorization" value contains a control character`)
	if rec.n() != 0 {
		t.Errorf("got %d requests, want none", rec.n())
	}
}
