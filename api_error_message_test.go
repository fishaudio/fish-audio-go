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

// The rule, case by case (the Python SDK's). "Bad Request" is the status.
func TestNewAPIError_Message(t *testing.T) {
	const status = "Bad Request"
	entry := `{"loc":["body","text"],"msg":"too long","input":"` + private + `"}`
	tests := []struct {
		name, contentType, body, want string
	}{
		// The first non-blank string among message and detail.
		{"message", "application/json", `{"message":"speed must be in [0.5, 2.0]","status":400}`, "speed must be in [0.5, 2.0]"},
		{"detail", "application/json", `{"detail":"Reference not found"}`, "Reference not found"},
		{"message wins over detail", "", `{"message":"m","detail":"d"}`, "m"},
		{"blank message, then detail", "", `{"message":"  ","detail":"d"}`, "d"},
		{"null message, then detail", "", `{"message":null,"detail":"d"}`, "d"},
		{"code when there is no message or detail", "application/json", `{"code":"account_pending_closure"}`, "account_pending_closure"},
		{"detail wins over code", "", `{"code":"c","detail":"d"}`, "d"},
		{"numeric code is not a reason", "", `{"code":403}`, status},
		{"text/plain that starts like JSON gets the status", "text/plain", "[warn] upstream refused", status},
		{"structured message does not stop the search", "", `{"message":{"code":7},"detail":"Unknown voice"}`, "Unknown voice"},
		{"huge number in message does not stop the search", "", `{"message":` + strings.Repeat("9", 316) + `,"detail":"d"}`, "d"},
		{"BOM after whitespace", "", " \uFEFF " + `{"message":"m","input":"` + private + `"}`, "m"},

		// Validation entries: a top-level array, then message, detail, errors.
		{"validation detail: msg after location, nothing else", "application/json",
			`{"detail":[{"type":"greater_than_equal","loc":["query","page_size"],"msg":"Must be at least 1","input":"0"},` +
				`{"loc":["body","voices",0],"msg":"Field required","input":{"text":"` + private + `"}}]}`,
			"query.page_size: Must be at least 1; body.voices.0: Field required"},
		{"top-level array of entries", "application/json", "[" + entry + "]", "body.text: too long"},
		{"errors list", "", `{"errors":[` + entry + `]}`, "body.text: too long"},
		{"message list before detail list", "", `{"message":[{"msg":"first"}],"detail":[{"msg":"second"}]}`, "first"},
		{"a list without entries, then the next place", "", `{"message":[1,"` + private + `"],"detail":[{"msg":"second"}]}`, "second"},
		{"elements after the shown ones are counted whatever they are", "",
			`{"detail":[{"msg":"a"},{"msg":"b"},"x",{"msg":"c"},"` + private + `",7,{"msg":"d"}]}`, "a; b; c (and 3 more)"},
		{"top-level array with trailing data", "", "[" + entry + "] " + private, status},
		{"truncated top-level array", "", "[" + entry + `,{"msg":"` + private, status},
		{"entries without msg are skipped", "", `{"detail":[{"input":"` + private + `"},{"loc":["a"],"msg":"m"}]}`, "a: m"},
		{"location that is not a list of names", "", `{"detail":[{"loc":[{"x":1}],"msg":"bad"},{"loc":"body","msg":"worse"}]}`, "bad; worse"},

		// JSON with nothing to show, and JSON scalars, give the status.
		{"no entry has msg", "", `{"detail":[{"loc":["text"],"input":"` + private + `"}]}`, status},
		{"neither field", "application/json", `{"error":"invalid_token","input":"` + private + `"}`, status},
		{"JSON string", "", `"` + private + `"`, status},
		{"JSON number", "", `42`, status},
		{"JSON literal", "", `null`, status},
		{"array of strings", "", `["` + private + `"]`, status},
		{"truncated JSON", "", `{"detail":[` + entry[:40] + private, status},
		{"truncated JSON after a BOM", "", "\uFEFF" + `{"detail":[{"msg":"x","input":"` + private, status},
		{"declared JSON that is not JSON", "application/problem+json", private, status},

		// Text that is not JSON gives its start.
		{"text body", "text/plain", "  upstream timed out\n", "upstream timed out"},
		{"text body, no content type", "", "upstream timed out", "upstream timed out"},
		{"text with control characters", "text/plain; charset=utf-8", "line one\r\nline\ttwo\x1b[31m\u2028end\u2029 done", `line one\r\nline\ttwo\u001b[31m\u2028end\u2029 done`},

		// An encoding other than UTF-8 gives the status, also for JSON.
		{"declared Latin-1", "text/plain; charset=iso-8859-1", "dur\xe9e invalide", status},
		{"declared Latin-1 that is valid UTF-8", "text/plain; charset=iso-8859-1", "price \xc2\xa3", status},
		{"JSON declared Latin-1", "application/json; charset=iso-8859-1", `{"message":"dur\xe9e"}`, status},
		{"JSON with invalid UTF-8", "application/json", `{"message":"dur\xe9e"}`, status},
		{"invalid UTF-8 text", "text/plain", "dur\xe9e invalide", status},
		{"empty body", "", "", status},
		{"empty body declared JSON", "application/json", "", status},
		{"whitespace body", "text/plain", " \n ", status},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkMessage(t, tt.contentType, tt.body, tt.want)
		})
	}
}

// The status is the reason phrase, else the standard text, else "Error",
// and it goes through the same bounding and escaping as any other message.
func TestNewAPIError_StatusText(t *testing.T) {
	longReason := strings.Repeat("r", 600) + "\t"
	tests := []struct {
		code         int
		status, want string
	}{
		{400, "400 Bad Request", "Bad Request"},
		{400, "400 Custom Reason", "Custom Reason"},
		{422, "422", "Unprocessable Entity"},
		{599, "599", "Error"},
		{400, "Unauthorized", "Unauthorized"},
		{400, "400 Bad\xffRequest", `Bad\xffRequest`},
		{400, "400 Bad\tRequest\u2028 here", `Bad\tRequest\u2028 here`},
		{400, "400 " + longReason, strings.Repeat("r", maxMessage) + "…"},
	}
	for _, tt := range tests {
		err := newAPIError(tt.code, tt.status, "", nil)
		var apiErr *APIError
		_ = errors.As(err, &apiErr)
		if apiErr.Message != tt.want {
			t.Errorf("status %q: Message = %q, want %q", tt.status, apiErr.Message, tt.want)
		}
	}
}

// Whatever is chosen is cut to maxMessage bytes on a rune boundary, on one
// line; Body keeps all of it.
func TestNewAPIError_MessageIsBounded(t *testing.T) {
	long := strings.Repeat("é", 8000) + "\n" + strings.Repeat("x", 8000)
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
}

// validationBody is a 422 body with n entries, each echoing the request.
func validationBody(n int) string {
	entries := make([]string, n)
	for i := range entries {
		entries[i] = fmt.Sprintf(`{"loc":["body","field%d"],"msg":"bad","input":"%s %d"}`, i, private, i)
	}
	return `{"detail":[` + strings.Join(entries, ",") + `],"trace":"` + strings.Repeat("t", 1000) + `"}`
}

// Only the first entries are decoded; the rest are counted.
func TestNewAPIError_ManyEntries(t *testing.T) {
	checkMessage(t, "application/json", validationBody(1000),
		"body.field0: bad; body.field1: bad; body.field2: bad (and 997 more)")
}

// A body larger than maxDiagnosticBody is not read: the status.
func TestNewAPIError_BodyOverDiagnosticLimit(t *testing.T) {
	body := `{"message":"m","pad":"` + strings.Repeat("x", maxDiagnosticBody) + `"}`
	checkMessage(t, "application/json", body, "Bad Request")
}

// The work of choosing a message is bounded by the body's size: a 1 MiB text
// body takes a few small allocations; a body of validation entries takes a
// fixed number of allocations however many entries it has (the ones after
// the first few are counted, not decoded), and at most twice its size in
// bytes (one copy to decode it, one of the field that is read).
func TestNewAPIError_Allocations(t *testing.T) {
	measure := func(contentType, body string) (allocs float64, bytes int64) {
		header := http.Header{"Content-Type": {contentType}}
		build := func() { _ = newAPIError(http.StatusUnprocessableEntity, "422 Unprocessable Entity", body, header) }
		allocs = testing.AllocsPerRun(5, build)
		bytes = testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				build()
			}
		}).AllocedBytesPerOp()
		return allocs, bytes
	}

	text := strings.Repeat("word ", 1<<20/5)
	if allocs, bytes := measure("text/plain", text); allocs > 16 || bytes > 4096 {
		t.Errorf("1 MiB text: %v allocations, %d bytes per call; want at most 16 and 4096", allocs, bytes)
	}

	few, many := validationBody(1000), validationBody(14000)
	if len(many) > maxDiagnosticBody {
		t.Fatalf("validation body is %d bytes, over maxDiagnosticBody", len(many))
	}
	fewAllocs, _ := measure("application/json", few)
	manyAllocs, manyBytes := measure("application/json", many)
	// Under -race, sync.Pool drops items, so encoding/json allocates for
	// every entry it skips: check only a looser byte bound there.
	factor := int64(2)
	if raceEnabled {
		factor = 4
	} else if manyAllocs > fewAllocs+10 {
		t.Errorf("allocations grow with the entries: %v for 1,000, %v for 14,000", fewAllocs, manyAllocs)
	}
	if limit := factor*int64(len(many)) + 64<<10; manyBytes > limit {
		t.Errorf("%d bytes allocated per call for a %d-byte body, want at most %d", manyBytes, len(many), limit)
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

func TestNewAPIError_OddHeaders(t *testing.T) {
	for _, header := range []http.Header{
		nil,
		{"Content-Type": {"application/json; charset"}},
		{"Content-Type": {";;;=\x00"}},
		{"Content-Type": {"text/plain; charset=\"utf-8"}},
	} {
		err := newAPIError(http.StatusForbidden, "", `{"message":"m"}`, header)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Message == "" {
			t.Errorf("header %v: %v", header, err)
		}
	}
}

func TestOrFallback(t *testing.T) {
	if got := orFallback("Forbidden", func() string { panic("boom") }); got != "Forbidden" {
		t.Errorf("after a panic: %q, want the fallback", got)
	}
	if got := orFallback("Forbidden", func() string { return "reason" }); got != "reason" {
		t.Errorf("without a panic: %q", got)
	}
}
