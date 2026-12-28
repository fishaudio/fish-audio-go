package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"
)

// refusingServer answers every request, WebSocket handshakes included, with a
// 401 that carries the API's diagnostic headers.
func refusingServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-fish-trace-id", "trace-123")
		w.Header().Set("x-fish-error-code", "invalid_api_key")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"status":401,"message":"Invalid Token"}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestAPIError_HeaderFromHTTPError(t *testing.T) {
	server := refusingServer(t)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	_, err := client.TTS.Convert(context.Background(), &ConvertParams{Text: "hi"})

	// The guide's pattern: *APIError matches a typed error such as 401.
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("errors.As(*APIError) did not match %T: %v", err, err)
	}
	if got := apiErr.Header.Get("x-fish-trace-id"); got != "trace-123" {
		t.Errorf("trace id = %q, want %q", got, "trace-123")
	}
	if got := apiErr.Header.Get("x-fish-error-code"); got != "invalid_api_key" {
		t.Errorf("error code = %q, want %q", got, "invalid_api_key")
	}
	var authErr *AuthenticationError
	if !errors.As(err, &authErr) {
		t.Errorf("errors.As(*AuthenticationError) did not match %T", err)
	}
}

func TestAPIError_HeaderAbsent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	_, err := client.Account.GetCredits(context.Background(), nil)

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("errors.As(*APIError) did not match %T: %v", err, err)
	}
	if got := apiErr.Header.Get("x-fish-trace-id"); got != "" {
		t.Errorf("trace id = %q, want empty", got)
	}
	// An APIError built without a response has a nil Header; Get still works.
	if got := (&APIError{}).Header.Get("x-fish-trace-id"); got != "" {
		t.Errorf("nil Header.Get = %q, want empty", got)
	}
}

func TestStreamWebSocket_RefusedHandshake(t *testing.T) {
	server := refusingServer(t)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	textChan := make(chan string)
	close(textChan)
	_, err := client.TTS.StreamWebSocket(context.Background(), textChan, nil, nil)

	var authErr *AuthenticationError
	if !errors.As(err, &authErr) {
		t.Fatalf("errors.As(*AuthenticationError) did not match %T: %v", err, err)
	}
	if authErr.StatusCode != http.StatusUnauthorized {
		t.Errorf("StatusCode = %d, want 401", authErr.StatusCode)
	}
	if authErr.Body != `{"status":401,"message":"Invalid Token"}` {
		t.Errorf("Body = %q", authErr.Body)
	}
	if got := authErr.Header.Get("x-fish-trace-id"); got != "trace-123" {
		t.Errorf("trace id = %q, want %q", got, "trace-123")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr != authErr.APIError {
		t.Errorf("errors.As(*APIError) = %v, want the typed error's APIError", apiErr)
	}
	if !errors.Is(err, authErr) || !errors.Is(err, apiErr) {
		t.Errorf("errors.Is does not find the API error in %v", err)
	}
	// The error reads and unwraps as it did before the response was kept.
	if !errors.Is(err, websocket.ErrBadHandshake) {
		t.Errorf("errors.Is(websocket.ErrBadHandshake) = false for %v", err)
	}
	if got := errors.Unwrap(err); got != websocket.ErrBadHandshake {
		t.Errorf("errors.Unwrap = %v, want websocket.ErrBadHandshake", got)
	}
	// The text starts as before, then has the API's reason and what to do.
	if got, want := err.Error(), "websocket dial failed: websocket: bad handshake: HTTP 401: Invalid Token. "+wrongKeyHint; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// Header is not part of an APIError's JSON form.
func TestAPIError_JSONWithoutHeader(t *testing.T) {
	apiErr := APIError{StatusCode: 401, Message: "Unauthorized", Body: "{}", Header: http.Header{"X-Fish-Trace-Id": {"trace-123"}}}
	encoded, err := json.Marshal(apiErr)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if want := `{"StatusCode":401,"Message":"Unauthorized","Body":"{}"}`; string(encoded) != want {
		t.Errorf("JSON = %s, want %s", encoded, want)
	}
}

func TestStreamWebSocket_DialFailureWithoutResponse(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close() // nothing listens: the dial fails before any response

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	textChan := make(chan string)
	close(textChan)
	_, err := client.TTS.StreamWebSocket(context.Background(), textChan, nil, nil)

	if err == nil {
		t.Fatal("expected an error")
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		t.Errorf("a failed connection must not be an APIError: %v", err)
	}
}

// Every typed error unwraps to the *APIError that carries the headers.
func TestAPIError_TypedErrorsUnwrap(t *testing.T) {
	for _, status := range []int{400, 401, 402, 403, 404, 422, 429, 500, 503} {
		header := http.Header{"X-Fish-Trace-Id": {"trace-123"}}
		err := newAPIError(status, "refused", "", header)

		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Errorf("status %d: errors.As(*APIError) did not match %T", status, err)
			continue
		}
		if apiErr.StatusCode != status || apiErr.Header.Get("x-fish-trace-id") != "trace-123" {
			t.Errorf("status %d: got status %d, header %v", status, apiErr.StatusCode, apiErr.Header)
		}
	}
}

// A typed error built without an APIError, as a caller's test double may
// build one, does not match *APIError: errors.As must not hand back a nil
// pointer.
func TestAPIError_ZeroValueTypedErrorsDoNotMatch(t *testing.T) {
	for _, err := range []error{
		&BadRequestError{},
		&AuthenticationError{},
		&PaymentRequiredError{},
		&PermissionError{},
		&NotFoundError{},
		&RateLimitError{},
		&ValidationError{},
		&ServerError{},
	} {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			t.Errorf("%T: errors.As(*APIError) matched, apiErr = %v", err, apiErr)
		}
	}
}

// The calls that build their APIError outside doRequest keep the headers too.
func TestAPIError_HeaderFromASRAndVoicesErrors(t *testing.T) {
	server := refusingServer(t)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	ctx := context.Background()

	_, transcribeErr := client.ASR.Transcribe(ctx, []byte("audio"), nil)
	_, createErr := client.Voices.Create(ctx, &CreateVoiceParams{Title: "voice", Voices: [][]byte{[]byte("audio")}})
	updateErr := client.Voices.Update(ctx, "voice-id", &UpdateVoiceParams{Title: "voice"})

	for name, err := range map[string]error{
		"ASR.Transcribe": transcribeErr,
		"Voices.Create":  createErr,
		"Voices.Update":  updateErr,
	} {
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Errorf("%s: errors.As(*APIError) did not match %T: %v", name, err, err)
			continue
		}
		if got := apiErr.Header.Get("x-fish-trace-id"); got != "trace-123" {
			t.Errorf("%s: trace id = %q, want %q", name, got, "trace-123")
		}
	}
}
