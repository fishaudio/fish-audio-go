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

// refusingWith answers every request with status, body and header, as the API
// refuses a key or a scope.
func refusingWith(t *testing.T, status int, body string, header map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

// A 401 that refuses the client's key says so in the user's words, on every
// path, the realtime handshakes included, whichever way the key was given.
func TestWrongKeyHint_EveryPath(t *testing.T) {
	body := `{"status":401,"message":"Invalid Token"}`
	const want = "HTTP 401: Invalid Token. Check your API key, set with FISH_API_KEY or fishaudio.WithAPIKey."
	for _, p := range keyCalls() {
		for _, from := range []string{"WithAPIKey", "FISH_API_KEY"} {
			t.Run(p.name+"/"+from, func(t *testing.T) {
				server := refusingWith(t, 401, body, map[string]string{"x-fish-error-code": "invalid_api_key"})
				opts := []ClientOption{WithBaseURL(server.URL)}
				if from == "WithAPIKey" {
					t.Setenv("FISH_API_KEY", "")
					opts = append(opts, WithAPIKey("bad-key"))
				} else {
					t.Setenv("FISH_API_KEY", "bad-key")
				}
				err := p.call(NewClient(opts...), nil)
				var auth *AuthenticationError
				if !errors.As(err, &auth) {
					t.Fatalf("err = %v, want an *AuthenticationError", err)
				}
				if err.Error() != p.prefix+want {
					t.Errorf("Error() = %q\nwant      %q", err.Error(), p.prefix+want)
				}
				if auth.StatusCode != 401 || auth.Body != body || auth.ErrorCode != "invalid_api_key" {
					t.Errorf("fields: status %d, body %q, code %q", auth.StatusCode, auth.Body, auth.ErrorCode)
				}
			})
		}
	}
}

// Only what the API answers decides: its code, or its text for an invalid key.
// Every other 401 to a request with a key keeps the API's text alone, on every path.
func TestWrongKeyHint_ByAnswer(t *testing.T) {
	t.Setenv("FISH_API_KEY", "")
	for _, tc := range []struct {
		reason, code string
		hint         bool
	}{
		{"no", "invalid_api_key", true},
		{"Invalid token", "", true},
		{"INVALID TOKEN", "unauthorized", true},
		{"Invalid CLI access token", "", true},
		{"no", "unauthorized", false},
		{"User is banned: resold an API key", "", false},
		{"User is banned: resold an API key", "unauthorized", false},
		{"Account is pending closure", "account_pending_closure", false},
		{"invalid or expired ephemeral token", "invalid_ephemeral_token", false},
		{"this ephemeral token has already been used", "ephemeral_token_already_used", false},
		{"this ephemeral token has expired", "", false},
		{"Invalid proxy access token", "", false},
		{missingKeyReason, "missing_api_key", false},
	} {
		header := map[string]string{}
		if tc.code != "" {
			header["x-fish-error-code"] = tc.code
		}
		server := refusingWith(t, 401, `{"message":"`+tc.reason+`"}`, header)
		for _, p := range keyCalls() {
			want := p.prefix + "HTTP 401: " + tc.reason
			if tc.hint {
				want += ". " + wrongKeyHint
			}
			err := p.call(NewClient(WithAPIKey("bad-key"), WithBaseURL(server.URL)), nil)
			if err == nil || err.Error() != want {
				t.Errorf("%s, code %q: err = %v, want %q", p.name, tc.code, err, want)
			}
			// What was sent does not matter: the answer is the same without a key.
			if tc.hint {
				err = p.call(NewClient(WithBaseURL(server.URL)), nil)
				if err == nil || err.Error() != want {
					t.Errorf("%s without a key, code %q: err = %v, want %q", p.name, tc.code, err, want)
				}
			}
		}
	}
}

// client.Agents and Client.Request mask the key in the text. A key that is a
// word of that text, such as a placeholder, does not cost the hint.
func TestWrongKeyHint_KeyMaskedInTheText(t *testing.T) {
	server := refusingWith(t, 401, `{"message":"Invalid token"}`, nil)
	_, err := NewClient(WithAPIKey("token"), WithBaseURL(server.URL)).Request(context.Background(), http.MethodGet, "/model", nil)
	if want := "HTTP 401: Invalid " + redacted + ". " + wrongKeyHint; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
	server = refusingWith(t, 401, `{}`, map[string]string{"x-fish-error-code": "invalid_api_key"})
	_, err = NewClient(WithAPIKey("api_key"), WithBaseURL(server.URL)).Request(context.Background(), http.MethodGet, "/model", nil)
	if want := "HTTP 401: Unauthorized. " + wrongKeyHint; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// The key is masked in the API's text only, never in the SDK's own sentence:
// also not for WithAPIKey("FISH_API_KEY"), the variable's name instead of its
// value. err and the *APIError in it say the same.
func TestHint_NeverMasked(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, key, reason, text, hint string
		status                        int
	}{
		{"the variable's name", "FISH_API_KEY", "Invalid token", "Invalid token", wrongKeyHint, 401},
		{"the option's name", "fishaudio.WithAPIKey", "Invalid token", "Invalid token", wrongKeyHint, 401},
		{"a word of it", "key", "Invalid token", "Invalid token", wrongKeyHint, 401},
		{"echoed by the API", "FISH_API_KEY", "bad key FISH_API_KEY", "bad key " + redacted, wrongKeyHint, 401},
		{"a word of the scope", "tts", "nope", "nope", "Missing scope: tts:write.", 403},
	} {
		server := refusingWith(t, tc.status, `{"message":"`+tc.reason+`"}`, map[string]string{
			"x-fish-error-code": "invalid_api_key", "x-fish-required-scope": "tts:write"})
		client := NewClient(WithAPIKey(tc.key), WithBaseURL(server.URL))
		_, request := client.Request(ctx, http.MethodGet, "/model", nil)
		_, agents := client.Agents.Get(ctx, "a1")
		for call, err := range map[string]error{"Request": request, "Agents.Get": agents} {
			want := fmt.Sprintf("HTTP %d: %s. %s", tc.status, tc.text, tc.hint)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || err.Error() != want || apiErr.Error() != want {
				t.Errorf("%s, %s: err = %v, APIError = %v, want %q", tc.name, call, err, apiErr, want)
			}
		}
	}
	// A key that is in the text before the reason is still masked there, and the hint is kept.
	server := refusingWith(t, 401, `{"message":"Invalid token"}`, nil)
	_, err := NewClient(WithAPIKey("HTTP"), WithBaseURL(server.URL)).Request(ctx, http.MethodGet, "/model", nil)
	if want := redacted + " 401: Invalid token. " + wrongKeyHint; err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// A refused handshake whose body has no Content-Length has no ErrorCode from the
// body; the code there still tells an invalid key.
func TestWrongKeyHint_ChunkedHandshakeRefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		w.(http.Flusher).Flush()
		_, _ = w.Write([]byte(`{"message":"no","reason":"invalid_api_key"}`))
	}))
	defer server.Close()
	for _, p := range keyCalls() {
		if !strings.Contains(p.name, "WebSocket") && p.name != "Duplex.Converse" {
			continue
		}
		err := p.call(NewClient(WithAPIKey("bad-key"), WithBaseURL(server.URL)), nil)
		if want := p.prefix + "HTTP 401: no. " + wrongKeyHint; err == nil || err.Error() != want {
			t.Errorf("%s: err = %v, want %q", p.name, err, want)
		}
	}
}

// Without the request, what was sent is unknown: no sentence says that no key was.
func TestHint_WithoutTheRequest(t *testing.T) {
	resp := &http.Response{StatusCode: 401, Header: http.Header{}}
	if err := responseAPIError(resp, []byte(`{"message":"no"}`), nil); err.Error() != "HTTP 401: no" {
		t.Errorf("err = %v", err)
	}
}

// A 403 that names the required scope in its header has it in the message, on
// every path, the realtime handshakes included.
func TestMissingScope_EveryPath(t *testing.T) {
	const reason = "this API key or ephemeral token does not have the required scope for this endpoint"
	body := `{"status":403,"message":"` + reason + `"}`
	server := refusingWith(t, 403, body, map[string]string{
		"x-fish-error-code": "insufficient_scope", "x-fish-required-scope": "tts:write"})
	for _, p := range keyCalls() {
		t.Run(p.name, func(t *testing.T) {
			err := p.call(NewClient(WithAPIKey("scoped-key"), WithBaseURL(server.URL)), nil)
			var denied *PermissionError
			if !errors.As(err, &denied) {
				t.Fatalf("err = %v, want a *PermissionError", err)
			}
			if want := p.prefix + "HTTP 403: " + reason + ". Missing scope: tts:write."; err.Error() != want {
				t.Errorf("Error() = %q\nwant      %q", err.Error(), want)
			}
			if denied.StatusCode != 403 || denied.Body != body || denied.ErrorCode != "insufficient_scope" ||
				denied.Header.Get("x-fish-required-scope") != "tts:write" {
				t.Errorf("fields: status %d, body %q, code %q", denied.StatusCode, denied.Body, denied.ErrorCode)
			}
		})
	}
}

// The message stays as the API sent it when there is no usable scope in the
// header, or the reason names it already.
func TestMissingScope_NotAdded(t *testing.T) {
	for _, tc := range []struct {
		name, reason, scope string
		status              int
	}{
		{"no header", "nope", "", 403},
		{"not a plain token", "nope", "<b>tts write</b>", 403},
		{"too long", "nope", strings.Repeat("a", 33) + ":write", 403},
		{"a credential", "nope", "0123456789abcdef0123456789abcdef", 403},
		{"a credential and an action", "nope", "0123456789abcdef0123456789abcdef:read", 403},
		{"named by the reason", "This API key is missing required scope: billing:read.", "billing:read", 403},
		{"another status", "nope", "tts:write", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := map[string]string{}
			if tc.scope != "" {
				header["x-fish-required-scope"] = tc.scope
			}
			server := refusingWith(t, tc.status, `{"message":"`+tc.reason+`"}`, header)
			_, err := NewClient(WithAPIKey("secret-key"), WithBaseURL(server.URL)).Account.GetCredits(context.Background(), nil)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status || apiErr.Message != tc.reason {
				t.Errorf("err = %v, want the reason %q", err, tc.reason)
			}
		})
	}
}
