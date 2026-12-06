package fishaudio

import (
	"context"
	"encoding/json"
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

// capBodies are the costliest shapes the SDK parses: JSON of maxParsed
// bytes with as many values as fit, each read as a json.RawMessage.
func capBodies() map[string]string {
	fill := func(prefix, item, suffix string) string {
		n := (maxParsed - len(prefix) - len(suffix)) / len(item)
		return prefix + strings.Repeat(item, n) + suffix
	}
	return map[string]string{
		"array of numbers":   fill("[", "1,", "1]"),
		"location of floats": fill(`{"detail":[{"loc":[`, "1.25,", `1],"msg":"m"}]}`),
		"entries":            fill(`{"detail":[`, `{"msg":"m"},`, `{"msg":"m"}]}`),
		"empty objects":      fill(`{"detail":[`, `{},`, `{}]}`),
		"keys":               fill(`{`, `"k":1,`, `"k":1}`),
	}
}

// Building a message reads at most maxParsed bytes as JSON, so its cost has
// a fixed bound: the costliest shapes at that size stay under it, and a
// larger body is not parsed at all.
func TestNewAPIError_Allocations(t *testing.T) {
	const limit = 200000 // about 3 per byte of maxParsed; empty objects cost 2.3
	bodies := capBodies()
	bodies["megabyte of entries"] = `{"detail": [` + strings.Repeat(`{"loc": ["body", 0], "msg": "Field required", "input": "x"}, `, 16000) + `{"msg": "last"}]}`
	bodies["megabyte text"] = strings.Repeat("upstream unavailable ", 50000)
	header := http.Header{"Content-Type": {"text/plain"}}
	for name, body := range bodies {
		if len(body) <= maxParsed && !json.Valid([]byte(body)) {
			t.Fatalf("%s: not valid JSON", name)
		}
		allocs := testing.AllocsPerRun(5, func() {
			_ = apiErrorMessage(http.StatusUnprocessableEntity, "", body, header, false)
		})
		if allocs > limit {
			t.Errorf("%s (%d bytes): %v allocations per message, want at most %d", name, len(body), allocs, limit)
		}
	}
}

// BenchmarkAPIErrorMessage reports the cost of a message for a typical
// validation error and for the costliest bodies at the size limit.
func BenchmarkAPIErrorMessage(b *testing.B) {
	bodies := capBodies()
	bodies["typical validation error"] = `{"detail": [{"type": "missing", "loc": ["body", "text"], "msg": "Field required", "input": {}}]}`
	for name, body := range bodies {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_ = apiErrorMessage(http.StatusUnprocessableEntity, "", body, nil, false)
			}
		})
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

// A text body that ends early, after `"sample` of a declared 22 bytes, gives
// the status text on the HTTP path and on both handshakes: text that starts
// with a quote is never shown, cut or not.
func TestNewAPIError_QuotedTextCutShort(t *testing.T) {
	response := "HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain\r\nContent-Length: 22\r\n\r\n\"sample"
	calls := map[string]func(context.Context, *Client) error{
		"Account.GetPackage":  func(ctx context.Context, c *Client) error { _, err := c.Account.GetPackage(ctx); return err },
		"TTS.StreamWebSocket": dialStreams["TTS"],
		"ASR.StreamWebSocket": dialStreams["ASR"],
	}
	for name, call := range calls {
		err := call(context.Background(), NewClient(WithAPIKey("k"), WithBaseURL(rawServer(t, response))))
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Message != "Bad Request" {
			t.Errorf("%s: error = %v, want an APIError with the status text", name, err)
		}
	}
}

// Text that is a JSON value once trimmed (a number, true, false, null) is
// not shown, whatever whitespace follows it; text that only starts with a
// digit is.
func TestNewAPIError_JSONScalarAsText(t *testing.T) {
	header := http.Header{"Content-Type": {"text/plain"}}
	for body, want := range map[string]string{
		"12345":                              "Unprocessable Entity",
		"12345" + strings.Repeat(" ", 65536): "Unprocessable Entity",
		"\f-1.5e3\n":                         "Unprocessable Entity",
		"\ftrue":                             "Unprocessable Entity",
		"\fnull\f":                           "Unprocessable Entity",
		`  "quoted, and complete"`:           "Unprocessable Entity",
		"429 try again":                      "429 try again",
		"1.2.3":                              "1.2.3",
	} {
		if got := apiErrorMessage(http.StatusUnprocessableEntity, "", body, header, false); got != want {
			t.Errorf("body %.20q: message %q, want %q", body, got, want)
		}
	}
}

// longFirstEntryBody is a 56 KiB first message followed by 99 short entries.
func longFirstEntryBody() string {
	return `{"detail": [{"msg": "` + strings.Repeat("x", 56<<10) + `"}` + strings.Repeat(`, {"loc": ["body", "speed"], "msg": "bad"}`, 99) + `]}`
}

// The validation line is built once. For a long first entry followed by
// short ones, the bytes allocated stay near a few copies of the 57 KB body
// (they were 6.9 MB when the line was joined again for each entry taken
// back). testing.Benchmark counts the bytes, which AllocsPerRun does not.
//
// The limit is 2 MiB because CI runs this test with -race, which makes the
// same code allocate about 2.5 times as much: 0.41 MB without -race,
// 1.03 to 1.05 MB with it. A 1 MiB limit failed there from time to time.
func TestNewAPIError_EntriesLineBytes(t *testing.T) {
	body := longFirstEntryBody()
	result := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = apiErrorMessage(http.StatusUnprocessableEntity, "", body, nil, false)
		}
	})
	t.Logf("%d bytes, %d allocations per message", result.AllocedBytesPerOp(), result.AllocsPerOp())
	if bytes := result.AllocedBytesPerOp(); bytes > 2<<20 {
		t.Errorf("%d bytes allocated per message for a %d-byte body, want at most 2 MiB", bytes, len(body))
	}
}
