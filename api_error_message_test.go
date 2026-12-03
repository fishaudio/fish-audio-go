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

// secret stands for text a caller sent, which the message never shows.
const secret = "my private script text"

// private is the same, in the end-to-end tests below.
const private = "my private words"

// The message for every body of the Python SDK's tests, the inventory of the
// API's error shapes and the review reproductions (api_error_cases_test.go).
func TestNewAPIError_PythonCases(t *testing.T) {
	for _, tc := range pythonCases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.body) != tc.size {
				t.Fatalf("body is %d bytes, want %d as in the Python case", len(tc.body), tc.size)
			}
			err := newAPIError(tc.status, tc.statusLine, tc.body, tc.header)
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("newAPIError() = %T, want *APIError", err)
			}
			if apiErr.Message != tc.want {
				t.Errorf("Message = %q, want %q", apiErr.Message, tc.want)
			}
			if got, want := err.Error(), fmt.Sprintf("HTTP %d: %s", tc.status, tc.want); got != want {
				t.Errorf("Error() = %q, want %q", got, want)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("Error() = %q shows the submitted text", err.Error())
			}
			if apiErr.Body != tc.body || apiErr.StatusCode != tc.status {
				t.Error("Body or StatusCode changed")
			}
		})
	}
}

// A missing header, or one Go cannot parse, gives a message like any other.
func TestNewAPIError_OddHeaders(t *testing.T) {
	for _, header := range []http.Header{
		nil,
		{"Content-Type": {"text/plain; charset"}},
		{"Content-Type": {";;;=\x00"}},
		{"Content-Type": {"text/plain; charset=\"utf-8"}},
	} {
		if got := apiErrorMessage(http.StatusForbidden, "", `{"message":"m"}`, header, false); got != "m" {
			t.Errorf("header %q: message %q, want m", header, got)
		}
		if got := apiErrorMessage(http.StatusForbidden, "", "", header, false); got != "Forbidden" {
			t.Errorf("header %q, empty body: message %q, want Forbidden", header, got)
		}
	}
}

// The work of building a message is bounded by the message, not by the
// body: each body below, from the reviews, costs at most a fixed number of
// allocations, the same for a body ten times its size. The limit has room
// for json.Valid's scanner, which comes from a sync.Pool that a GC or the
// race detector may empty; no two measurements are compared.
func TestNewAPIError_Allocations(t *testing.T) {
	floats := strings.TrimSuffix(strings.Repeat("1.25, ", 2500), ", ")
	bodies := map[string]string{
		"array of numbers":        "[" + strings.Repeat("1,", 5000) + "1]",
		"long numeric location":   numericLocationBody(),
		"long location of floats": `{"detail": [{"loc": [` + floats + `], "msg": "bad"}]}`,
		"100,000 location parts":  `{"detail": [{"loc": [` + strings.TrimSuffix(strings.Repeat(`"part", `, 100000), ", ") + `], "msg": "bad"}]}`,
		"thousand entries":        thousandEntriesBody(),
		"10,000 entries":          `{"detail": [` + strings.Repeat(`{"loc": ["body", 0], "msg": "Field required", "input": "x"}, `, 10000) + `{"msg": "last"}]}`,
		"300 KB of entries":       bigEntriesBody(),
		"megabyte unknown field":  `{"detail":{"note":"` + strings.Repeat(`\n`, 1<<20) + `"}}`,
		"megabyte text":           strings.Repeat("upstream unavailable ", 50000),
	}
	header := http.Header{"Content-Type": {"text/plain"}}
	for name, body := range bodies {
		allocs := testing.AllocsPerRun(10, func() {
			_ = apiErrorMessage(http.StatusUnprocessableEntity, "", body, header, false)
		})
		if allocs > 300 {
			t.Errorf("%s (%d bytes): %v allocations per message, want at most 300", name, len(body), allocs)
		}
	}
}

// BenchmarkAPIErrorMessage reports the cost of the review's long location
// of floats, the body that once took 15,000 allocations.
func BenchmarkAPIErrorMessage(b *testing.B) {
	body := `{"detail": [{"loc": [` + strings.TrimSuffix(strings.Repeat("1.25, ", 2500), ", ") + `], "msg": "bad"}]}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = apiErrorMessage(http.StatusUnprocessableEntity, "", body, nil, false)
	}
}

// numericLocationBody is a validation entry whose location has 2,500
// numbers, about 12 KB.
func numericLocationBody() string {
	parts := make([]string, 2500)
	for i := range parts {
		parts[i] = fmt.Sprint(i)
	}
	return `{"detail": [{"loc": [` + strings.Join(parts, ", ") + `], "msg": "bad"}]}`
}

// thousandEntriesBody is 1,000 validation entries as Pydantic writes them
// for a list of integers, each with the submitted text in its input.
func thousandEntriesBody() string {
	entries := make([]string, 1000)
	for i := range entries {
		entries[i] = fmt.Sprintf(`{"type": "int_parsing", "loc": [%d], "msg": "Input should be a valid integer, unable to parse string as an integer", "input": %q}`, i, secret)
	}
	return `{"detail": [` + strings.Join(entries, ", ") + `]}`
}

// bigEntriesBody is about 700 KB: a short first entry, a long non-ASCII msg
// second, then 2,000 ordinary entries, each with an input field.
func bigEntriesBody() string {
	entries := []string{
		fmt.Sprintf(`{"loc": ["a"], "msg": "short", "input": %q}`, secret),
		`{"loc": ["b"], "msg": "` + strings.Repeat(`\u00e9\u4f60`, 60000) + fmt.Sprintf(`", "input": %q}`, secret),
	}
	for i := 0; i < 2000; i++ {
		entries = append(entries, fmt.Sprintf(`{"loc": ["body", %d], "msg": "Field required", "input": %q}`, i, secret))
	}
	return `{"detail": [` + strings.Join(entries, ", ") + `]}`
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
			if apiErr.Message != "Unprocessable Entity" || strings.Contains(err.Error(), private) {
				t.Errorf("Message = %q, Error() = %q; want the status and no submitted text", apiErr.Message, err.Error())
			}
			if apiErr.Body != partial {
				t.Errorf("Body = %q, want the bytes received", apiErr.Body)
			}
		})
	}
}

// gorilla keeps only the first 1024 bytes of a refused handshake's body. The
// status appears when that prefix is not complete, usable JSON; complete
// JSON in the prefix, even with whitespace after it, gives its reason.
func TestRefusedHandshake_CutBody(t *testing.T) {
	padding := strings.Repeat("x", 2000)
	object := `{"message":"bad speed","pad":"` + padding[:900] + `"}`
	tests := []struct {
		name, contentType, body, want string
	}{
		{"JSON that fits", "application/json", object, "bad speed"},
		{"complete JSON, then whitespace past the cut", "application/json", object + strings.Repeat(" ", 300), "bad speed"},
		{"JSON cut, message first", "application/json", `{"status":400,"message":"bad speed","pad":"` + padding + `"}`, "Bad Request"},
		{"text cut", "text/plain", "upstream refused " + padding, "upstream refused " + padding[:maxMessage-1-len("upstream refused ")] + "…"},
		// A JSON string whose closing quote was cut is not shown as text.
		{"JSON string cut, sent as text", "text/plain", `"` + secret + " " + padding + `"`, "Bad Request"},
		{"JSON string cut after whitespace", "text/plain", "  \n\"" + secret + " " + padding + `"`, "Bad Request"},
		// The cut splits the 342nd character: the 341 before it are text.
		{"text cut inside a character", "text/plain; charset=utf-8", strings.Repeat("界", 400), strings.Repeat("界", maxMessage-1) + "…"},
		{"invalid byte before the cut", "text/plain", "bad \xff byte " + padding, "Bad Request"},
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

// Text in a charset Go does not decode gives the status text.
func TestNewAPIError_UnknownCharset(t *testing.T) {
	header := http.Header{"Content-Type": {"text/plain; charset=utf-16"}}
	if got := apiErrorMessage(http.StatusServiceUnavailable, "", "queue full", header, false); got != "Service Unavailable" {
		t.Errorf("message %q, want Service Unavailable", got)
	}
}

// Of a body that may be cut, only an incomplete last character is dropped:
// stray continuation bytes at the end are invalid UTF-8, and give the status.
func TestNewHandshakeAPIError_InvalidEnd(t *testing.T) {
	header := http.Header{"Content-Type": {"text/plain"}}
	var apiErr *APIError
	body := strings.Repeat("x", handshakeBodyLimit-4) + "\x80\x80\x80\x80"
	if err := newHandshakeAPIError(http.StatusBadRequest, "", body, header); !errors.As(err, &apiErr) || apiErr.Message != "Bad Request" {
		t.Errorf("error = %v, want the status text", err)
	}
	body = strings.Repeat("x", handshakeBodyLimit-1) + "\xe7"
	if err := newHandshakeAPIError(http.StatusBadRequest, "", body, header); !errors.As(err, &apiErr) || apiErr.Message != strings.Repeat("x", maxMessage-1)+"…" {
		t.Errorf("error = %v, want the text without the cut character", err)
	}
}
