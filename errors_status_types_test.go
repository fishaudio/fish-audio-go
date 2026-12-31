package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// statusTypeMatches is what errors.As finds in err for the two status types:
// nil when it reports no match. A match that leaves its target nil fails t.
func statusTypeMatches(t *testing.T, err error) (badRequest *BadRequestError, payment *PaymentRequiredError) {
	t.Helper()
	if ok := errors.As(err, &badRequest); ok != (badRequest != nil) {
		t.Errorf("errors.As(*BadRequestError) = %v with target %v", ok, badRequest)
	}
	if ok := errors.As(err, &payment); ok != (payment != nil) {
		t.Errorf("errors.As(*PaymentRequiredError) = %v with target %v", ok, payment)
	}
	return badRequest, payment
}

// A 400 is a *BadRequestError and a 402 a *PaymentRequiredError, returned
// like the other typed errors. errors.As with *APIError matches them as
// before, with the same fields and text; a type switch sees the new types,
// and err.(*APIError) is false for them, as it already is for a 401.
func TestNewAPIError_400And402Types(t *testing.T) {
	header := http.Header{"X-Fish-Trace-Id": {"trace-1"}}
	tests := []struct {
		status int
		body   string
		text   string
	}{
		{400, `{"message":"speed must be in [0.5, 2.0]"}`, "HTTP 400: speed must be in [0.5, 2.0]"},
		{402, `{"status":402,"message":"Insufficient balance"}`, "HTTP 402: Insufficient balance"},
		{402, ``, "HTTP 402: Payment Required"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.status, tt.body), func(t *testing.T) {
			err := newAPIError(tt.status, fmt.Sprintf("%d %s", tt.status, http.StatusText(tt.status)), tt.body, header)

			// What stays: errors.As with *APIError, its fields, the text.
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("errors.As(*APIError) did not match %T", err)
			}
			if apiErr.StatusCode != tt.status || apiErr.Body != tt.body || apiErr.Header.Get("x-fish-trace-id") != "trace-1" {
				t.Errorf("fields = %d %q %v", apiErr.StatusCode, apiErr.Body, apiErr.Header)
			}
			if got := err.Error(); got != tt.text {
				t.Errorf("Error() = %q, want %q", got, tt.text)
			}
			if got := apiErr.Error(); got != tt.text {
				t.Errorf("APIError.Error() = %q, want %q", got, tt.text)
			}
			var sdkErr FishAudioError
			if !errors.As(err, &sdkErr) {
				t.Errorf("%T is not a FishAudioError", err)
			}

			// What changes: the concrete type, as for the other typed errors.
			var typed *APIError
			switch e := err.(type) {
			case *BadRequestError:
				if tt.status != 400 {
					t.Fatalf("%d is a *BadRequestError", tt.status)
				}
				typed = e.APIError
			case *PaymentRequiredError:
				if tt.status != 402 {
					t.Fatalf("%d is a *PaymentRequiredError", tt.status)
				}
				typed = e.APIError
			default:
				t.Fatalf("type switch: %T is not the status's type", err)
			}
			if typed != apiErr {
				t.Errorf("errors.As(*APIError) = %p, want the typed error's %p", apiErr, typed)
			}
			if errors.Unwrap(err) != apiErr {
				t.Errorf("Unwrap = %v, want the APIError", errors.Unwrap(err))
			}
			if _, ok := err.(*APIError); ok {
				t.Errorf("err.(*APIError) = true for %d, want false as for 401", tt.status)
			}
			badRequest, payment := statusTypeMatches(t, err)
			if (badRequest != nil) != (tt.status == 400) || (payment != nil) != (tt.status == 402) {
				t.Errorf("errors.As: BadRequestError %v, PaymentRequiredError %v", badRequest, payment)
			}
		})
	}
}

// Every status from 400 to 599 has the expected type.
func TestNewAPIError_OtherStatusesUnchanged(t *testing.T) {
	for status := 400; status <= 599; status++ {
		err := newAPIError(status, "", "{}", nil)
		badRequest, payment := statusTypeMatches(t, err)
		if (badRequest != nil) != (status == 400) || (payment != nil) != (status == 402) {
			t.Errorf("%d: BadRequestError %v, PaymentRequiredError %v", status, badRequest != nil, payment != nil)
		}
		want := "*fishaudio.APIError"
		switch {
		case status == 400:
			want = "*fishaudio.BadRequestError"
		case status == 402:
			want = "*fishaudio.PaymentRequiredError"
		case status == 401:
			want = "*fishaudio.AuthenticationError"
		case status == 403:
			want = "*fishaudio.PermissionDeniedError"
		case status == 404:
			want = "*fishaudio.NotFoundError"
		case status == 409:
			want = "*fishaudio.ConflictError"
		case status == 422:
			want = "*fishaudio.UnprocessableEntityError"
		case status == 429:
			want = "*fishaudio.RateLimitError"
		case status >= 500:
			want = "*fishaudio.ServerError"
		}
		if got := fmt.Sprintf("%T", err); got != want {
			t.Errorf("%d: type %s, want %s", status, got, want)
		}
	}
}

// The new types behave as the existing ones when the caller builds them.
func TestStatusTypes_BuiltByCaller(t *testing.T) {
	built := &PaymentRequiredError{APIError: &APIError{StatusCode: 402}}
	var payment *PaymentRequiredError
	var apiErr *APIError
	if !errors.As(fmt.Errorf("wrapped: %w", built), &payment) || payment != built ||
		!errors.As(built, &apiErr) || apiErr != built.APIError {
		t.Error("a built PaymentRequiredError does not match itself and its APIError")
	}
	var badRequest *BadRequestError
	if errors.As(&APIError{StatusCode: 400}, &badRequest) {
		t.Error("a plain APIError of status 400 matched *BadRequestError")
	}
	if (&BadRequestError{}).Unwrap() != nil || (&PaymentRequiredError{}).Unwrap() != nil {
		t.Error("Unwrap of an empty status type is not nil")
	}
	var _ FishAudioError = &BadRequestError{}
	var _ FishAudioError = &PaymentRequiredError{}
}

// Every way the SDK builds an error from a status gives the new types, with
// the same text as before.
func TestStatusTypes_EveryPath(t *testing.T) {
	type call func(*Client) error
	paths := []struct {
		name   string
		call   call
		prefix string // the text before the APIError's own
	}{
		{"TTS.Convert", func(c *Client) error {
			_, err := c.TTS.Convert(context.Background(), &ConvertParams{Text: "hi"})
			return err
		}, ""},
		{"TTS.Stream", func(c *Client) error {
			_, err := c.TTS.Stream(context.Background(), &StreamParams{Text: "hi"})
			return err
		}, ""},
		{"ASR.Transcribe", func(c *Client) error {
			_, err := c.ASR.Transcribe(context.Background(), []byte("audio"), nil)
			return err
		}, ""},
		{"Voices.Create", func(c *Client) error {
			_, err := c.Voices.Create(context.Background(), &CreateVoiceParams{Title: "v", Voices: [][]byte{[]byte("a")}})
			return err
		}, ""},
		{"Voices.Update", func(c *Client) error {
			return c.Voices.Update(context.Background(), "voice-1", &UpdateVoiceParams{Title: "v"})
		}, ""},
		{"Account.GetCredits", func(c *Client) error {
			_, err := c.Account.GetCredits(context.Background(), nil)
			return err
		}, ""},
		{"TTS.StreamWebSocket", func(c *Client) error {
			text := make(chan string)
			close(text)
			_, err := c.TTS.StreamWebSocket(context.Background(), text, &StreamParams{}, nil)
			return err
		}, "websocket dial failed: websocket: bad handshake: "},
		{"ASR.StreamWebSocket", func(c *Client) error {
			audio := make(chan []byte)
			close(audio)
			stream, err := c.ASR.StreamWebSocket(context.Background(), audio, nil, nil)
			if stream != nil {
				_ = stream.Close()
			}
			return err
		}, ""},
	}
	statuses := []struct {
		status  int
		body    string
		message string
	}{
		{400, `{"message":"Reference Audio is not valid"}`, "Reference Audio is not valid"},
		{402, `{"status":402,"message":"Insufficient balance"}`, "Insufficient balance"},
	}
	for _, st := range statuses {
		for _, p := range paths {
			t.Run(fmt.Sprintf("%d/%s", st.status, p.name), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("x-fish-trace-id", "trace-9")
					w.WriteHeader(st.status)
					_, _ = w.Write([]byte(st.body))
				}))
				defer server.Close()
				client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

				err := p.call(client)
				if err == nil {
					t.Fatal("error = nil")
				}
				want := p.prefix + fmt.Sprintf("HTTP %d: %s", st.status, st.message)
				if got := err.Error(); got != want {
					t.Errorf("Error() = %q, want %q", got, want)
				}
				var apiErr *APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != st.status || apiErr.Body != st.body ||
					apiErr.Header.Get("x-fish-trace-id") != "trace-9" {
					t.Fatalf("errors.As(*APIError) = %v", apiErr)
				}
				// Where the SDK returns the typed error itself (all but the
				// TTS handshake, which wraps it), a type switch sees it.
				if p.prefix == "" {
					want := map[int]string{400: "*fishaudio.BadRequestError", 402: "*fishaudio.PaymentRequiredError"}[st.status]
					if got := fmt.Sprintf("%T", err); got != want {
						t.Errorf("type %s, want %s", got, want)
					}
				}
				badRequest, payment := statusTypeMatches(t, err)
				switch st.status {
				case 400:
					if badRequest == nil || badRequest.APIError != apiErr || payment != nil {
						t.Errorf("BadRequestError %v, PaymentRequiredError %v", badRequest, payment)
					}
				case 402:
					if payment == nil || payment.APIError != apiErr || badRequest != nil {
						t.Errorf("PaymentRequiredError %v, BadRequestError %v", payment, badRequest)
					}
				}
			})
		}
	}
}

// A 409 is now a *ConflictError, also from the calls that came before the
// Agent API. errors.As with *APIError matches it as before, with the same
// fields and text.
func TestConflictError_ExistingCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(409)
		_, _ = w.Write([]byte(`{"message":"voice is being trained","reason":"busy"}`))
	}))
	defer srv.Close()
	client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL))
	_, err := client.Voices.Get(context.Background(), "voice-1")

	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 409 || err.Error() != "HTTP 409: voice is being trained" {
		t.Fatalf("errors.As(*APIError): %v, err %v", apiErr, err)
	}
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.APIError != apiErr || conflict.Reason != "busy" {
		t.Fatalf("errors.As(*ConflictError): %v", conflict)
	}
	if errors.Unwrap(err) != apiErr {
		t.Errorf("Unwrap = %v, want the APIError", errors.Unwrap(err))
	}
}
