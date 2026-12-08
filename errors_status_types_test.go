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

// The error of a 400 or 402 is still the *APIError it was before those
// statuses had their own types: a type switch, a type assertion and
// errors.As for *APIError match it, and its fields and text are the same.
func TestNewAPIError_400And402StayAPIError(t *testing.T) {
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

			// A type switch with a case for *APIError takes that case.
			switch err.(type) {
			case *AuthenticationError, *PermissionError, *NotFoundError, *ValidationError, *RateLimitError, *ServerError:
				t.Fatalf("type switch took a status type's case for %T", err)
			case *APIError:
			default:
				t.Fatalf("type switch: %T is not *APIError", err)
			}
			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("err.(*APIError) failed for %T", err)
			}
			if got := fmt.Sprintf("%T", err); got != "*fishaudio.APIError" {
				t.Errorf("%%T = %s, want *fishaudio.APIError", got)
			}
			var asAPI *APIError
			if !errors.As(err, &asAPI) || asAPI != apiErr {
				t.Errorf("errors.As(*APIError) = %p, want %p", asAPI, apiErr)
			}
			if apiErr.StatusCode != tt.status || apiErr.Body != tt.body || apiErr.Header.Get("x-fish-trace-id") != "trace-1" {
				t.Errorf("fields = %d %q %v", apiErr.StatusCode, apiErr.Body, apiErr.Header)
			}
			if got := err.Error(); got != tt.text {
				t.Errorf("Error() = %q, want %q", got, tt.text)
			}
			var sdkErr FishAudioError
			if !errors.As(err, &sdkErr) {
				t.Errorf("%T is not a FishAudioError", err)
			}

			// The new type shares the APIError: same fields, same text.
			badRequest, payment := statusTypeMatches(t, err)
			var typed *APIError
			var text string
			switch tt.status {
			case 400:
				if badRequest == nil || payment != nil {
					t.Fatalf("400: BadRequestError %v, PaymentRequiredError %v", badRequest, payment)
				}
				typed, text = badRequest.APIError, badRequest.Error()
				if got := errors.Unwrap(badRequest); got != apiErr {
					t.Errorf("Unwrap = %v, want the APIError", got)
				}
			case 402:
				if payment == nil || badRequest != nil {
					t.Fatalf("402: PaymentRequiredError %v, BadRequestError %v", payment, badRequest)
				}
				typed, text = payment.APIError, payment.Error()
				if got := errors.Unwrap(payment); got != apiErr {
					t.Errorf("Unwrap = %v, want the APIError", got)
				}
			}
			if typed != apiErr {
				t.Errorf("the status type holds %p, want the returned APIError %p", typed, apiErr)
			}
			if text != tt.text {
				t.Errorf("status type Error() = %q, want %q", text, tt.text)
			}
		})
	}
}

// No other status gains a type, and every other status keeps its type.
func TestNewAPIError_OtherStatusesUnchanged(t *testing.T) {
	for status := 400; status <= 599; status++ {
		err := newAPIError(status, "", "{}", nil)
		badRequest, payment := statusTypeMatches(t, err)
		if (badRequest != nil) != (status == 400) || (payment != nil) != (status == 402) {
			t.Errorf("%d: BadRequestError %v, PaymentRequiredError %v", status, badRequest != nil, payment != nil)
		}
		want := "*fishaudio.APIError"
		switch {
		case status == 401:
			want = "*fishaudio.AuthenticationError"
		case status == 403:
			want = "*fishaudio.PermissionError"
		case status == 404:
			want = "*fishaudio.NotFoundError"
		case status == 422:
			want = "*fishaudio.ValidationError"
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

// An APIError the caller builds, and a nil one, are handled as well.
func TestAPIError_AsEdgeCases(t *testing.T) {
	var nilErr *APIError
	if nilErr.As(new(*BadRequestError)) {
		t.Error("a nil *APIError matched *BadRequestError")
	}
	var payment *PaymentRequiredError
	if !errors.As(fmt.Errorf("wrapped: %w", &APIError{StatusCode: 402}), &payment) || payment.StatusCode != 402 {
		t.Error("a wrapped APIError of status 402 did not match *PaymentRequiredError")
	}
	// A status type whose embedded APIError has another status does not match.
	var badRequest *BadRequestError
	if errors.As(&AuthenticationError{APIError: &APIError{StatusCode: 401}}, &badRequest) {
		t.Error("an AuthenticationError matched *BadRequestError")
	}
	// A status type the caller builds matches itself and the APIError.
	built := &PaymentRequiredError{APIError: &APIError{StatusCode: 402}}
	var apiErr *APIError
	if !errors.As(built, &payment) || payment != built || !errors.As(built, &apiErr) || apiErr != built.APIError {
		t.Error("a built PaymentRequiredError does not match itself and its APIError")
	}
	if (&BadRequestError{}).Unwrap() != nil || (&PaymentRequiredError{}).Unwrap() != nil {
		t.Error("Unwrap of an empty status type is not nil")
	}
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
