package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
// it reads and the JSON it logs are unchanged.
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
	if got, want := err.Error(), "HTTP 401: Invalid Token"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	encoded, jsonErr := json.Marshal(apiErr)
	if want := `{"StatusCode":401,"Message":"Invalid Token","Body":"{\"status\":401,\"message\":\"Invalid Token\"}"}`; jsonErr != nil || string(encoded) != want {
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
