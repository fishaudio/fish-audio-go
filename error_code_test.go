package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ErrorCode is the header, else Reason; TraceID is the header only. Both are
// the same for every SDK, on every way of calling the API.
func TestAPIError_TraceIDAndErrorCode(t *testing.T) {
	for name, tc := range map[string]struct {
		body   string
		header http.Header
		code   string
		trace  string
	}{
		"the header":                   {`{"message":"Invalid Token"}`, http.Header{"X-Fish-Error-Code": {"invalid_api_key"}, "X-Fish-Trace-Id": {"t"}}, "invalid_api_key", "t"},
		"the header before the body":   {`{"code":"body_code"}`, http.Header{"X-Fish-Error-Code": {"header_code"}}, "header_code", ""},
		"code in the body":             {`{"code":"invalid_audio"}`, nil, "invalid_audio", ""},
		"reason in the body":           {`{"reason":"concurrency_limit"}`, nil, "concurrency_limit", ""},
		"reason before code":           {`{"reason":"a_reason","code":"a_code"}`, nil, "a_reason", ""},
		"code when reason is empty":    {`{"reason":"","code":"a_code"}`, nil, "a_code", ""},
		"the body for an empty header": {`{"code":"a_code"}`, http.Header{"X-Fish-Error-Code": {""}}, "a_code", ""},
		"none":                         {`{"status":404,"message":"Model not found","code":7}`, http.Header{}, "", ""},
		"a body that is not JSON":      {`<html>`, http.Header{"X-Fish-Trace-Id": {"t"}}, "", "t"},
		"a reason that is not a token": {`{"reason":"denied\nBearer x","code":"a_code"}`, nil, "a_code", ""},
		"a reason of another type":     {`{"reason":7,"code":"a_code"}`, nil, "a_code", ""},
		"a lone surrogate":             {`{"reason":"\ud800"}`, nil, "", ""},
		"a line break after it":        {`{"code":"a_code\n"}`, nil, "", ""},
		"64 characters":                {`{"code":"` + strings.Repeat("a", 64) + `"}`, nil, strings.Repeat("a", 64), ""},
		"65 characters":                {`{"code":"` + strings.Repeat("a", 65) + `"}`, nil, "", ""},
		"headers that are not tokens":  {`{"code":"a_code"}`, http.Header{"X-Fish-Error-Code": {"two words"}, "X-Fish-Trace-Id": {strings.Repeat("t", 129)}}, "a_code", ""},
		"headers sent twice":           {`{"code":"a_code"}`, http.Header{"X-Fish-Error-Code": {"first", "second"}, "X-Fish-Trace-Id": {"a", "b"}}, "a_code", ""},
		"a body of 64 KiB":             {`{"code":"a_code"}` + strings.Repeat(" ", maxParsed-17), nil, "a_code", ""},
		"a body over 64 KiB":           {`{"code":"a_code"}` + strings.Repeat(" ", maxParsed-16), nil, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var apiErr *APIError
			if err := newAPIError(400, "Bad Request", tc.body, tc.header); !errors.As(err, &apiErr) {
				t.Fatalf("%T is not an APIError", err)
			}
			if apiErr.ErrorCode != tc.code || apiErr.TraceID != tc.trace {
				t.Errorf("ErrorCode %q, TraceID %q, want %q, %q", apiErr.ErrorCode, apiErr.TraceID, tc.code, tc.trace)
			}
		})
	}
}

func TestAPIError_TraceIDAndErrorCodeOnEveryPath(t *testing.T) {
	ctx := context.Background()
	refused := NewClient(WithAPIKey("test-key"), WithBaseURL(refusingServer(t).URL))
	texts := make(chan string)
	close(texts)
	_, httpErr := refused.TTS.Convert(ctx, &ConvertParams{Text: "hi"})
	_, asrErr := refused.ASR.Transcribe(ctx, []byte("audio"), nil)
	_, wsErr := refused.TTS.StreamWebSocket(ctx, texts, nil, nil)
	_, agentErr := refused.Agents.Get(ctx, "a")

	headers := []string{"X-Fish-Trace-Id", "trace-123", "X-Fish-Error-Code", "invalid_api_key"}
	_, notObject := newRecorder(t, reply(200, `[1]`, headers...))
	_, agentShape := notObject.Agents.Get(ctx, "a")
	_, credits := newRecorder(t, reply(200, `[1]`, headers...))
	_, creditShape := credits.Account.GetCredits(ctx, nil)
	_, moved := newRecorder(t, reply(302, ``, append(headers, "Location", "/elsewhere")...))
	_, redirectErr := moved.Agents.Get(ctx, "a")

	for name, err := range map[string]error{
		"HTTP": httpErr, "ASR": asrErr, "WebSocket": wsErr, "agents": agentErr,
		"agents, wrong success body": agentShape, "credits, wrong success body": creditShape, "redirect": redirectErr,
	} {
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Errorf("%s: %T is not an APIError: %v", name, err, err)
			continue
		}
		if apiErr.TraceID != "trace-123" || apiErr.ErrorCode != "invalid_api_key" {
			t.Errorf("%s: TraceID %q, ErrorCode %q", name, apiErr.TraceID, apiErr.ErrorCode)
		}
	}
}

// A refused handshake gives the code of a body received whole, and no other.
func TestAPIError_ErrorCodeOfARefusedHandshake(t *testing.T) {
	const body = `{"reason":"a_reason"}`
	for name, tc := range map[string]struct {
		body   string
		length int64
		header string
		code   string
	}{
		"whole":                         {body, int64(len(body)), "", "a_reason"},
		"no Content-Length":             {body, -1, "", ""}, // chunked: nothing says that it is whole
		"cut before its Content-Length": {body, 500, "", ""},
		"1,023 bytes":                   {body + strings.Repeat(" ", 1023-len(body)), 1023, "", "a_reason"},
		"1,024 bytes, may be cut":       {body + strings.Repeat(" ", 1024-len(body)), -1, "", ""},
		"cut, with the header":          {body, 500, "a_header", "a_header"},
	} {
		resp := &http.Response{StatusCode: 403, Status: "403 Forbidden", ContentLength: tc.length, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}
		if tc.header != "" {
			resp.Header.Set("X-Fish-Error-Code", tc.header)
		}
		var apiErr *APIError
		if err := refusedUpgradeError(resp, tc.body); !errors.As(err, &apiErr) || apiErr.ErrorCode != tc.code || apiErr.Reason != "a_reason" {
			t.Errorf("%s: %v, ErrorCode %q, want %q", name, err, apiErr.ErrorCode, tc.code)
		}
	}
}

// Where the message masks the API key, a trace id or code with the key in it
// counts as missing, so the two keep their shape; elsewhere they are as sent.
// Header and Body have what was sent.
func TestAPIError_TraceIDAndErrorCodeWithTheKeyAreMissing(t *testing.T) {
	const key = "demo-secret"
	ctx := context.Background()
	body := `{"message":"denied demo-secret","reason":"x.demo-secret"}`
	for name, tc := range map[string]struct {
		status           int
		headers          []string
		call             func(*Client) error
		message          string
		traceID, errCode string
	}{
		"Agents, an error status": {400, nil, func(c *Client) error { _, err := c.Agents.Get(ctx, "a"); return err }, "[redacted]", "", ""},
		"Agents, a redirect":      {302, []string{"Location", "/demo-secret"}, func(c *Client) error { _, err := c.Agents.Get(ctx, "a"); return err }, "[redacted]", "", ""},
		"Client.Request":          {400, nil, func(c *Client) error { _, err := c.Request(ctx, "GET", "/a", nil); return err }, "[redacted]", "", ""},
		"credits":                 {400, nil, func(c *Client) error { _, err := c.Account.GetCredits(ctx, nil); return err }, key, "t-" + key, "x." + key},
	} {
		headers := append([]string{"X-Fish-Trace-Id", "t-" + key}, tc.headers...)
		server := httptest.NewServer(http.HandlerFunc(reply(tc.status, body, headers...)))
		err := tc.call(NewClient(WithAPIKey(key), WithBaseURL(server.URL)))
		server.Close()
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("%s: %T is not an APIError: %v", name, err, err)
		}
		if !strings.Contains(apiErr.Message, tc.message) || apiErr.TraceID != tc.traceID || apiErr.ErrorCode != tc.errCode {
			t.Errorf("%s: Message %q, TraceID %q, ErrorCode %q", name, apiErr.Message, apiErr.TraceID, apiErr.ErrorCode)
		}
		if apiErr.Header.Get("X-Fish-Trace-Id") != "t-"+key || apiErr.Body != body {
			t.Errorf("%s: Header or Body is not as sent: %+v", name, apiErr)
		}
	}
}

// A short key that is part of an ordinary code does not rewrite the code into
// something that is not a token.
func TestAPIError_AShortKeyDoesNotRewriteTheCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(reply(401, `{}`, "X-Fish-Error-Code", "invalid_api_key", "X-Fish-Trace-Id", "tr-1")))
	defer server.Close()
	_, err := NewClient(WithAPIKey("a"), WithBaseURL(server.URL)).Request(context.Background(), "GET", "/a", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("%T is not an APIError: %v", err, err)
	}
	if apiErr.ErrorCode != "" || apiErr.TraceID != "tr-1" {
		t.Fatalf("%v: ErrorCode %q, TraceID %q, want \"\" and \"tr-1\"", err, apiErr.ErrorCode, apiErr.TraceID)
	}
}

// A chunked refusal cut before its end gives no code of its body.
func TestAPIError_ACutChunkedRefusalGivesNoCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 403 Forbidden\r\nTransfer-Encoding: chunked\r\n\r\n100\r\n{\"code\":\"cut\"}")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	defer server.Close()
	ctx := context.Background()
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	texts := make(chan string)
	close(texts)
	_, tts := client.TTS.StreamWebSocket(ctx, texts, nil, nil)
	_, asr := client.ASR.StreamWebSocket(ctx, make(chan []byte), nil, nil)
	_, httpErr := client.Account.GetCredits(ctx, nil)
	for name, err := range map[string]error{"TTS": tts, "ASR": asr, "HTTP": httpErr} {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 403 || apiErr.ErrorCode != "" {
			t.Errorf("%s: %v, %+v", name, err, apiErr)
		}
	}
}

// A redirect and a success with the wrong body keep the fields they had: only
// the two new ones are filled.
func TestAPIError_NotAnErrorStatusFillsOnlyTheNewFields(t *testing.T) {
	body := `{"reason":"r","errors":[{"field":"f","message":"m"}]}`
	headers := []string{"X-Fish-Trace-Id", "t", "X-Request-Id", "q", "Retry-After", "12", "Location", "/elsewhere"}
	for _, status := range []int{200, 302} {
		_, client := newRecorder(t, reply(status, body, headers...))
		_, err := client.Agents.List(context.Background(), nil)
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("%d: %T is not an APIError: %v", status, err, err)
		}
		if apiErr.TraceID != "t" || apiErr.ErrorCode != "r" {
			t.Errorf("%d: TraceID %q, ErrorCode %q", status, apiErr.TraceID, apiErr.ErrorCode)
		}
		if apiErr.Reason != "" || apiErr.RequestID != "" || apiErr.Errors != nil || apiErr.RetryAfter != (APIError{}).RetryAfter {
			t.Errorf("%d: a field from before changed: %+v", status, apiErr)
		}
	}
}

// Code written before TraceID and ErrorCode: the types it matches, the fields
// it reads and the shape of the JSON it logs are unchanged.
func TestAPIError_CallingCodeFromBeforeStillWorks(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(refusingServer(t).URL))
	_, err := client.TTS.Convert(context.Background(), &ConvertParams{Text: "hi"})

	var authErr *AuthenticationError
	if !errors.As(err, &authErr) || authErr.StatusCode != 401 {
		t.Fatalf("errors.As(*AuthenticationError) = %v", authErr)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Header.Get("x-fish-error-code") != "invalid_api_key" ||
		apiErr.Header.Get("x-fish-trace-id") != "trace-123" {
		t.Fatalf("errors.As(*APIError) = %v", apiErr)
	}
	if got, want := err.Error(), "HTTP 401: Invalid Token. "+wrongKeyHint; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	encoded, jsonErr := json.Marshal(apiErr)
	if want := `{"StatusCode":401,"Message":"Invalid Token. ` + wrongKeyHint + `","Body":"{\"status\":401,\"message\":\"Invalid Token\"}"}`; jsonErr != nil || string(encoded) != want {
		t.Errorf("JSON = %s, %v, want %s", encoded, jsonErr, want)
	}
}

// TTSStreamError has the trace id as APIError does: a field, empty when the
// response has none, next to Header, and not in the JSON it logs.
func TestTTSStreamError_TraceID(t *testing.T) {
	for _, trace := range []string{"trace-123", ""} {
		header := http.Header{}
		if trace != "" {
			header.Set("X-Fish-Trace-Id", trace)
		}
		err := (&TTSTimestampStream{Header: header}).streamError(TTSStreamServerError, "m", nil)
		if err.TraceID != trace || err.Header.Get("x-fish-trace-id") != trace {
			t.Errorf("TraceID %q, Header %q, want %q", err.TraceID, err.Header.Get("x-fish-trace-id"), trace)
		}
		encoded, jsonErr := json.Marshal(err)
		if want := `{"Kind":"server_error","Message":"m","Err":null}`; jsonErr != nil || string(encoded) != want {
			t.Errorf("JSON = %s, %v, want %s", encoded, jsonErr, want)
		}
	}
}
