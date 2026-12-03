package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// The message rule, case by case. Where main is the reference (it showed
// the status only), the case says so.
func TestNewAPIError_Message(t *testing.T) {
	big := strings.Repeat("9", 316)
	tests := []struct {
		name, body, want string
	}{
		{"message", `{"message":"speed must be in [0.5, 2.0]","status":400}`, "speed must be in [0.5, 2.0]"},
		{"detail", `{"detail":"Reference not found"}`, "Reference not found"},
		{"message wins over detail", `{"message":"m","detail":"d"}`, "m"},
		{"empty message, then detail", `{"message":"","detail":"d"}`, "d"},
		{"null message, then detail", `{"message":null,"detail":"d"}`, "d"},
		{"zero message, then detail", `{"message":-0.0e3,"detail":"d"}`, "d"},
		{"validation detail: msg after location, nothing else",
			`{"detail":[{"type":"greater_than_equal","loc":["query","page_size"],"msg":"Must be at least 1","input":"0"},` +
				`{"loc":["body","voices",0],"msg":"Field required","input":{"text":"my private words"}}]}`,
			"query.page_size: Must be at least 1; body.voices.0: Field required"},
		{"validation errors list", `{"errors":[{"loc":["page_size"],"msg":"Must be at least 1","input":"my private words"}]}`,
			"page_size: Must be at least 1"},
		{"location that is not a list of names", `{"detail":[{"loc":[{"x":1}],"msg":"bad"},{"loc":"body","msg":"worse"}]}`, "bad; worse"},
		// main is the reference for JSON without a reason: the status.
		{"validation entry without msg: the status", `{"detail":[{"loc":["text"],"input":"my private words"}]}`, "400 Bad Request"},
		{"structured message: the status", `{"message":{"code":7},"detail":"d"}`, "400 Bad Request"},
		{"number message: the status", `{"message":42}`, "400 Bad Request"},
		{"huge number in message still counts as set", `{"message":{"n":` + big + `},"detail":"unknown"}`, "400 Bad Request"},
		{"neither field: the status", `{"error":"invalid_token","input":"my private words"}`, "400 Bad Request"},
		{"empty fields: the status", `{"message":false,"detail":""}`, "400 Bad Request"},
		{"JSON that is not an object: the status", `["my private words"]`, "400 Bad Request"},
		{"text body", "upstream timed out\n", "upstream timed out"},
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
			if strings.Contains(err.Error(), "private") {
				t.Errorf("Error() = %q shows request data", err.Error())
			}
			// Body, status and headers are as before.
			if apiErr.Body != tt.body || apiErr.StatusCode != 400 || apiErr.Header.Get("X-Test") != "1" {
				t.Errorf("APIError = %+v, want Body, StatusCode and Header unchanged", apiErr)
			}
		})
	}
}

// A body that is not JSON is shown as a short excerpt on one line, cut on a
// rune boundary; Body keeps all of it.
func TestNewAPIError_LongBodyExcerpt(t *testing.T) {
	page := "<html>\n<body>" + strings.Repeat("é", 40000) + "</body>\n</html>"
	err := newAPIError(http.StatusBadGateway, "502 Bad Gateway", page, http.Header{"Content-Type": {"text/html; charset=utf-8"}})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("newAPIError() = %T, want *APIError", err)
	}
	msg := apiErr.Message
	if len(msg) > maxReasonExcerpt+len("…") || !strings.HasPrefix(msg, "<html> <body>é") || !strings.HasSuffix(msg, "é…") {
		t.Errorf("Message = %q (%d bytes), want the page's start, at most %d bytes and an ellipsis", msg, len(msg), maxReasonExcerpt)
	}
	if !utf8.ValidString(msg) || apiErr.Body != page {
		t.Errorf("Message valid UTF-8 = %v, Body kept = %v; want both", utf8.ValidString(msg), apiErr.Body == page)
	}
}

// The display text is valid UTF-8; Body keeps the bytes as received.
func TestNewAPIError_TextIsUTF8(t *testing.T) {
	latin1 := "dur\xe9e invalide"
	tests := []struct {
		name, contentType, want string
	}{
		{"declared Latin-1", "text/plain; charset=iso-8859-1", "durée invalide"},
		{"undeclared bytes", "text/plain", "dur�e invalide"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := newAPIError(http.StatusBadRequest, "400 Bad Request", latin1, http.Header{"Content-Type": {tt.contentType}})
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("newAPIError() = %T, want *APIError", err)
			}
			if apiErr.Message != tt.want || apiErr.Body != latin1 {
				t.Errorf("Message = %q, Body = %q; want %q and the bytes received", apiErr.Message, apiErr.Body, tt.want)
			}
		})
	}
}

// bodyRefusingServer refuses every WebSocket handshake with status 400 and body.
func bodyRefusingServer(t *testing.T, contentType, body string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
}

// gorilla keeps only the first 1024 bytes of a refused handshake's body. A
// body cut there is not shown: the message is a "message" read whole from its
// start, or else the status, as on main. A body that fits is read as usual.
func TestRefusedHandshake_CutBody(t *testing.T) {
	padding := strings.Repeat("x", 2000)
	tests := []struct {
		name, contentType, body, want string
	}{
		{"fits", "application/json", `{"message":"bad speed","pad":"` + padding[:900] + `"}`, "bad speed"},
		{"cut, message first", "application/json", `{"status":400,"message":"bad speed","pad":"` + padding + `"}`, "bad speed"},
		{"cut, message after the cut", "application/json", `{"pad":"` + padding + `","message":"bad speed"}`, "400 Bad Request"},
		{"cut, detail only: may not be the reason", "application/json", `{"detail":"d","pad":"` + padding + `"}`, "400 Bad Request"},
		{"cut, not JSON", "text/html", "<html>" + padding + "</html>", "400 Bad Request"},
	}
	for _, tt := range tests {
		for name, dial := range dialStreams {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				err := dial(context.Background(), bodyRefusingServer(t, tt.contentType, tt.body))
				var apiErr *APIError
				if !errors.As(err, &apiErr) {
					t.Fatalf("error = %v, want an *APIError", err)
				}
				if apiErr.Message != tt.want {
					t.Errorf("Message = %q, want %q", apiErr.Message, tt.want)
				}
				if !strings.HasPrefix(tt.body, apiErr.Body) || apiErr.Body == "" {
					t.Errorf("Body = %q, want the bytes received", apiErr.Body)
				}
			})
		}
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

// What prefixMessage reads from the start of a cut JSON body.
func TestPrefixMessage(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{"message read whole", `{"status":400,"message":"bad speed","pad":"xx`, "bad speed"},
		{"cut inside the message", `{"status":400,"message":"bad sp`, ""},
		{"cut inside a key", `{"status":400,"mess`, ""},
		{"message not a string", `{"message":{"code":7},"pad":"xx`, ""},
		{"not an object", `["bad speed",`, ""},
	}
	for _, tt := range tests {
		if got := prefixMessage([]byte(tt.body)); got != tt.want {
			t.Errorf("%s: prefixMessage(%q) = %q, want %q", tt.name, tt.body, got, tt.want)
		}
	}
}
