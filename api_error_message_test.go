package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The message rule, case by case (the same as the Python SDK's).
func TestNewAPIError_Message(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"message", `{"message":"speed must be in [0.5, 2.0]","status":400}`, "speed must be in [0.5, 2.0]"},
		{"detail", `{"detail":"Reference not found"}`, "Reference not found"},
		{"message wins over detail", `{"message":"m","detail":"d"}`, "m"},
		{"empty message, then detail", `{"message":"","detail":"d"}`, "d"},
		{"null message, then detail", `{"message":null,"detail":"d"}`, "d"},
		{"structured detail as JSON text", `{"detail": [{"loc": ["body", "speed"], "msg": "too high"}]}`, `[{"loc":["body","speed"],"msg":"too high"}]`},
		{"structured message as JSON text", `{"message":{"code":7}}`, `{"code":7}`},
		{"number message as JSON text", `{"message":42}`, "42"},
		{"neither field: the body", `{"error":"invalid_token"}`, `{"error":"invalid_token"}`},
		{"empty fields: the body", `{"message":false,"detail":""}`, `{"message":false,"detail":""}`},
		{"JSON that is not an object: the body", `["a","b"]`, `["a","b"]`},
		{"text body", "upstream timed out", "upstream timed out"},
		{"empty body: the status", "", "400 Bad Request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := newAPIError(http.StatusBadRequest, "400 Bad Request", tt.body, http.Header{"X-Test": {"1"}})
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("newAPIError() = %T, want *APIError", err)
			}
			if apiErr.Message != tt.want {
				t.Errorf("Message = %q, want %q", apiErr.Message, tt.want)
			}
			if got, want := err.Error(), "HTTP 400: "+tt.want; got != want {
				t.Errorf("Error() = %q, want %q", got, want)
			}
			// Body, status and headers are as before.
			if apiErr.Body != tt.body || apiErr.StatusCode != 400 || apiErr.Header.Get("X-Test") != "1" {
				t.Errorf("APIError = %+v, want Body, StatusCode and Header unchanged", apiErr)
			}
		})
	}
}

// messageServer answers every request, also a WebSocket upgrade, with
// status and a JSON body carrying message.
func messageServer(t *testing.T, status int, message string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"status":%d,"message":%q}`, status, message)
	}))
	t.Cleanup(server.Close)
	return NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
}

// Every request path reports the API's message: plain requests, streams,
// transcription, voice creation and both WebSocket handshakes.
func TestAPIError_MessageOnEveryPath(t *testing.T) {
	const message = "speed must be in [0.5, 2.0]"
	paths := map[string]func(context.Context, *Client) error{
		"TTS.Convert": func(ctx context.Context, c *Client) error {
			_, err := c.TTS.Convert(ctx, &ConvertParams{Text: "hi"})
			return err
		},
		"TTS.Stream": func(ctx context.Context, c *Client) error {
			_, err := c.TTS.Stream(ctx, &StreamParams{Text: "hi"})
			return err
		},
		"ASR.Transcribe": func(ctx context.Context, c *Client) error {
			_, err := c.ASR.Transcribe(ctx, []byte("audio"), nil)
			return err
		},
		"Voices.Get": func(ctx context.Context, c *Client) error {
			_, err := c.Voices.Get(ctx, "v")
			return err
		},
		"Voices.Create": func(ctx context.Context, c *Client) error {
			_, err := c.Voices.Create(ctx, &CreateVoiceParams{Title: "t", Voices: [][]byte{[]byte("a")}})
			return err
		},
		"Voices.Update": func(ctx context.Context, c *Client) error {
			return c.Voices.Update(ctx, "v", &UpdateVoiceParams{Title: "t"})
		},
		"TTS.StreamWebSocket": dialStreams["TTS"],
		"ASR.StreamWebSocket": dialStreams["ASR"],
	}
	for name, call := range paths {
		t.Run(name, func(t *testing.T) {
			client := messageServer(t, http.StatusBadRequest, message)
			err := call(context.Background(), client)
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error = %v, want an *APIError", err)
			}
			if apiErr.Message != message {
				t.Errorf("Message = %q, want %q", apiErr.Message, message)
			}
			if !strings.Contains(err.Error(), message) {
				t.Errorf("Error() = %q, want it to contain %q", err.Error(), message)
			}
		})
	}
}
