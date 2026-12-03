package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

const private = "my private words"

// checkMessage builds an APIError from body and checks its message, that
// no submitted text reaches Error(), and that Body is the body as received.
func checkMessage(t *testing.T, contentType, body, want string) {
	t.Helper()
	header := http.Header{"X-Test": {"1"}}
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	err := newAPIError(http.StatusBadRequest, "400 Bad Request", body, header)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("newAPIError() = %T, want *APIError", err)
	}
	if apiErr.Message != want {
		t.Errorf("Message = %q, want %q", apiErr.Message, want)
	}
	if got := err.Error(); got != "HTTP 400: "+want || strings.Contains(got, private) {
		t.Errorf("Error() = %q, want %q and no submitted text", got, "HTTP 400: "+want)
	}
	if apiErr.Body != body || apiErr.StatusCode != 400 || apiErr.Header.Get("X-Test") != "1" {
		t.Errorf("Body, StatusCode or Header changed: %+v", apiErr)
	}
}

// The message is exactly one of: the API's string message or detail;
// validation entries; an excerpt of a body that is not JSON; the status.
func TestNewAPIError_Message(t *testing.T) {
	big := strings.Repeat("9", 316)
	const status = "400 Bad Request"
	tests := []struct {
		name, contentType, body, want string
	}{
		// (a) the API's string message, else detail.
		{"message", "application/json", `{"message":"speed must be in [0.5, 2.0]","status":400}`, "speed must be in [0.5, 2.0]"},
		{"detail", "application/json", `{"detail":"Reference not found"}`, "Reference not found"},
		{"message wins over detail", "", `{"message":"m","detail":"d"}`, "m"},
		{"empty message, then detail", "", `{"message":"","detail":"d"}`, "d"},
		{"null message, then detail", "", `{"message":null,"detail":"d"}`, "d"},
		{"zero message, then detail", "", `{"message":-0.0e3,"detail":"d"}`, "d"},
		{"BOM and whitespace before JSON", "application/json", "\uFEFF \n" + `{"message":"m","input":"` + private + `"}`, "m"},
		// (b) validation entries.
		{"validation detail: msg after location, nothing else", "application/json",
			`{"detail":[{"type":"greater_than_equal","loc":["query","page_size"],"msg":"Must be at least 1","input":"0"},` +
				`{"loc":["body","voices",0],"msg":"Field required","input":{"text":"` + private + `"}}]}`,
			"query.page_size: Must be at least 1; body.voices.0: Field required"},
		{"validation errors list", "", `{"errors":[{"loc":["page_size"],"msg":"Must be at least 1","input":"` + private + `"}]}`,
			"page_size: Must be at least 1"},
		{"location that is not a list of names", "", `{"detail":[{"loc":[{"x":1}],"msg":"bad"},{"loc":"body","msg":"worse"}]}`, "bad; worse"},
		// (c) an excerpt of a body that is not JSON.
		{"text body", "text/plain", "  upstream timed out\n", "upstream timed out"},
		{"text body, no content type", "", "upstream timed out", "upstream timed out"},
		{"text with control characters", "text/plain; charset=utf-8", "line one\r\nline\ttwo\x1b[31m", `line one\r\nline\ttwo\u001b[31m`},
		// (d) the status.
		{"validation entry without msg", "", `{"detail":[{"loc":["text"],"input":"` + private + `"}]}`, status},
		{"structured message", "", `{"message":{"code":7},"detail":"d"}`, status},
		{"number message", "", `{"message":42}`, status},
		{"huge number in message still counts as set", "", `{"message":{"n":` + big + `},"detail":"unknown"}`, status},
		{"neither field", "application/json", `{"error":"invalid_token","input":"` + private + `"}`, status},
		{"empty fields", "", `{"message":false,"detail":""}`, status},
		{"JSON array", "", `["` + private + `"]`, status},
		{"truncated JSON", "", `{"detail":[{"loc":["text"],"msg":"too long","input":"` + private, status},
		{"truncated JSON after a BOM", "", "\uFEFF" + `{"detail":[{"msg":"x","input":"` + private, status},
		{"declared JSON that is not JSON", "application/problem+json", private, status},
		{"declared Latin-1", "text/plain; charset=iso-8859-1", "dur\xe9e invalide", status},
		{"declared Latin-1 that is valid UTF-8", "text/plain; charset=iso-8859-1", "price \xc2\xa3", status},
		{"invalid UTF-8", "text/plain", "dur\xe9e invalide", status},
		{"empty body", "", "", status},
		{"whitespace body", "text/plain", " \n ", status},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkMessage(t, tt.contentType, tt.body, tt.want)
		})
	}
}

// Whatever is chosen is cut to maxMessage bytes on a rune boundary, on one
// line; Body keeps all of it.
func TestNewAPIError_MessageIsBounded(t *testing.T) {
	long := strings.Repeat("é", 8000) + "\n" + strings.Repeat("x", 8000) // 24 KB
	entries := make([]string, 1000)
	for i := range entries {
		entries[i] = fmt.Sprintf(`{"loc":["field%d"],"msg":"bad","input":"%s"}`, i, private)
	}
	tests := []struct {
		name, contentType, body, wantPrefix string
	}{
		{"16 KB message with a newline", "application/json", `{"message":"` + strings.Repeat("a", 8000) + `\n` + strings.Repeat("b", 8000) + `"}`, "aaa"},
		{"long text body", "text/html", "<html>" + long, "<html>é"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := newAPIError(http.StatusBadGateway, "502 Bad Gateway", tt.body, http.Header{"Content-Type": {tt.contentType}})
			var apiErr *APIError
			_ = errors.As(err, &apiErr)
			msg := apiErr.Message
			if len(msg) > maxMessage+len("…") || !strings.HasPrefix(msg, tt.wantPrefix) || !strings.HasSuffix(msg, "…") {
				t.Errorf("Message = %q (%d bytes), want at most %d bytes and an ellipsis", msg, len(msg), maxMessage)
			}
			if !utf8.ValidString(msg) || strings.ContainsAny(msg, "\n\r") || apiErr.Body != tt.body {
				t.Errorf("Message valid UTF-8 on one line, Body kept: %v %v %v", utf8.ValidString(msg), !strings.ContainsAny(msg, "\n\r"), apiErr.Body == tt.body)
			}
		})
	}
	t.Run("1,000 validation entries", func(t *testing.T) {
		checkMessage(t, "application/json", `{"detail":[`+strings.Join(entries, ",")+`]}`,
			"field0: bad; field1: bad; field2: bad (and 997 more)")
	})
}

// The excerpt of a large text body is made in one pass that stops when it
// is full: the work does not grow with the body.
func TestNewAPIError_LargeBodyAllocations(t *testing.T) {
	body := strings.Repeat("word ", 1<<20/5) // 1 MiB
	header := http.Header{"Content-Type": {"text/plain"}}
	allocs := testing.AllocsPerRun(20, func() {
		_ = newAPIError(http.StatusBadGateway, "502 Bad Gateway", body, header)
	})
	if allocs > 10 {
		t.Errorf("newAPIError with a 1 MiB body: %v allocations per call, want at most 10", allocs)
	}
	result := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = newAPIError(http.StatusBadGateway, "502 Bad Gateway", body, header)
		}
	})
	if bytes := result.AllocedBytesPerOp(); bytes > 4096 {
		t.Errorf("newAPIError with a 1 MiB body: %d bytes allocated per call, want at most 4096", bytes)
	}
}

// rawServer answers every request, also a WebSocket upgrade, with response
// written as is on the connection, which it then closes.
func rawServer(t *testing.T, response string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("Hijack: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = buf.WriteString(response)
		_ = buf.Flush()
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// A JSON body cut short shows the status, on the HTTP path and on both
// WebSocket handshakes; Body holds the bytes received.
func TestAPIError_TruncatedJSON(t *testing.T) {
	partial := `{"detail":[{"loc":["body","text"],"msg":"too long","input":"` + private
	response := "HTTP/1.1 422 Unprocessable Entity\r\nContent-Type: application/json\r\nContent-Length: 200\r\n\r\n" + partial
	calls := map[string]func(context.Context, *Client) error{
		"Voices.Get": func(ctx context.Context, c *Client) error {
			_, err := c.Voices.Get(ctx, "v")
			return err
		},
		"TTS.StreamWebSocket": dialStreams["TTS"],
		"ASR.StreamWebSocket": dialStreams["ASR"],
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			client := NewClient(WithAPIKey("k"), WithBaseURL(rawServer(t, response)))
			err := call(context.Background(), client)
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error = %v, want an *APIError", err)
			}
			if apiErr.Message != "422 Unprocessable Entity" || strings.Contains(err.Error(), private) {
				t.Errorf("Message = %q, Error() = %q; want the status and no submitted text", apiErr.Message, err.Error())
			}
			if apiErr.Body != partial {
				t.Errorf("Body = %q, want the bytes received", apiErr.Body)
			}
		})
	}
}

// gorilla keeps only the first 1024 bytes of a refused handshake's body. A
// JSON body cut there shows the status; a text body shows its start; a body
// that fits is read as usual.
func TestRefusedHandshake_CutBody(t *testing.T) {
	padding := strings.Repeat("x", 2000)
	tests := []struct {
		name, contentType, body, want string
	}{
		{"JSON that fits", "application/json", `{"message":"bad speed","pad":"` + padding[:900] + `"}`, "bad speed"},
		{"JSON cut, message first", "application/json", `{"status":400,"message":"bad speed","pad":"` + padding + `"}`, "400 Bad Request"},
		{"text cut", "text/plain", "upstream refused " + padding, "upstream refused " + padding[:maxMessage-len("upstream refused ")] + "…"},
	}
	for _, tt := range tests {
		for name, dial := range dialStreams {
			t.Run(tt.name+"/"+name, func(t *testing.T) {
				response := fmt.Sprintf("HTTP/1.1 400 Bad Request\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s", tt.contentType, len(tt.body), tt.body)
				err := dial(context.Background(), NewClient(WithAPIKey("k"), WithBaseURL(rawServer(t, response))))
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
