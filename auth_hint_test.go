package fishaudio

import (
	"context"
	"errors"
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

// The code invalid_api_key is enough. Any other code with another remedy, such as those of a one-time
// token given as the key, gets no hint.
func TestWrongKeyHint_ByCode(t *testing.T) {
	for code, hint := range map[string]bool{
		"invalid_api_key": true, "unauthorized": false,
		"missing_api_key": false, "invalid_ephemeral_token": false, "ephemeral_token_already_used": false,
		"ephemeral_token_expired": false, "ephemeral_token_not_allowed": false, "account_pending_closure": false,
	} {
		for _, in := range []string{"header", "body"} {
			t.Run(code+" in the "+in, func(t *testing.T) {
				body, header := `{"message":"no"}`, map[string]string{}
				if in == "header" {
					header["x-fish-error-code"] = code
				} else {
					body = `{"message":"no","code":"` + code + `"}`
				}
				server := refusingWith(t, 401, body, header)
				_, err := NewClient(WithAPIKey("bad-key"), WithBaseURL(server.URL)).Account.GetCredits(context.Background(), nil)
				want := "HTTP 401: no"
				if hint {
					want += ". " + wrongKeyHint
				}
				if err == nil || err.Error() != want {
					t.Errorf("err = %v, want %q", err, want)
				}
			})
		}
	}
}

// The platform endpoints answer a wrong key without a code or with
// "unauthorized", as they answer a banned account; their text tells which.
func TestWrongKeyHint_ByText(t *testing.T) {
	for reason, hint := range map[string]bool{
		"Invalid token": true, "Invalid CLI access token": true, "API key is disabled": true, "Token expired": true,
		"This endpoint requires a Fish Audio API key.": true, "CLI device key revoked": true,
		"This endpoint requires an API key with the audit_log:read scope.": true,
		"User is banned: resold an API key":                                false, "Basic authentication required": false,
		"Missing proxy access token": false, "Invalid proxy access token": false, "Invalid token audience": false, missingKeyReason: false,
	} {
		plain := refusingWith(t, 401, `{"message":"`+reason+`"}`, nil)
		general := refusingWith(t, 401, `{"message":"`+reason+`","code":"unauthorized","reason":"unauthorized"}`, nil)
		for i, p := range append(keyCalls(), keyCalls()...) {
			server := plain
			if i >= len(keyCalls()) {
				server = general
			}
			err := p.call(NewClient(WithAPIKey("bad-key"), WithBaseURL(server.URL)), nil)
			want := p.prefix + "HTTP 401: " + reason
			if hint {
				want = p.prefix + "HTTP 401: " + strings.TrimSuffix(reason, ".") + ". " + wrongKeyHint
			}
			if err == nil || err.Error() != want {
				t.Errorf("%s: err = %v, want %q", p.name, err, want)
			}
		}
	}
}

// secondAuthorization is a caller's transport that adds a credential next to
// the client's.
type secondAuthorization struct{ name string }

func (s secondAuthorization) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header[s.name] = append(req.Header[s.name], "Bearer from-transport")
	return http.DefaultTransport.RoundTrip(req)
}

func TestWrongKeyHint_NotWithASecondAuthorization(t *testing.T) {
	server := refusingWith(t, 401, `{"message":"Invalid token"}`, nil)
	for _, name := range []string{"Authorization", "authorization"} {
		c := NewClient(WithAPIKey("bad-key"), WithBaseURL(server.URL), WithHTTPClient(&http.Client{Transport: secondAuthorization{name}}))
		if _, err := c.Account.GetCredits(context.Background(), nil); err == nil || err.Error() != "HTTP 401: Invalid token" {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// A refused handshake whose body has no Content-Length has no ErrorCode, but its
// reason still tells a wrong key from another cause.
func TestWrongKeyHint_ChunkedHandshakeRefusal(t *testing.T) {
	for reason, want := range map[string]string{
		"invalid_api_key":         "HTTP 401: no. " + wrongKeyHint,
		"account_pending_closure": "HTTP 401: no",
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(401)
			w.(http.Flusher).Flush()
			_, _ = w.Write([]byte(`{"message":"no","reason":"` + reason + `"}`))
		}))
		for _, p := range keyCalls() {
			if !strings.Contains(p.name, "WebSocket") && p.name != "Duplex.Converse" {
				continue
			}
			err := p.call(NewClient(WithAPIKey("bad-key"), WithBaseURL(server.URL)), nil)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.ErrorCode != "" || err.Error() != p.prefix+want {
				t.Errorf("%s, %s: err = %v, want %q", p.name, reason, err, p.prefix+want)
			}
		}
		server.Close()
	}
}

// A one-time token given as the key is not an API key, also when the 401 has
// no code; and without the request, what was sent is unknown.
func TestWrongKeyHint_NotForAOneTimeToken(t *testing.T) {
	server := refusingWith(t, 401, `{"message":"Invalid token"}`, nil)
	for _, p := range keyCalls() {
		err := p.call(NewClient(WithAPIKey("ek-fish-token"), WithBaseURL(server.URL)), nil)
		if want := p.prefix + "HTTP 401: Invalid token"; err == nil || err.Error() != want {
			t.Errorf("%s: err = %v, want %q", p.name, err, want)
		}
	}
	resp := &http.Response{StatusCode: 401, Header: http.Header{}}
	if err := responseAPIError(resp, []byte(`{"message":"Invalid token"}`), nil, "bad-key"); err.Error() != "HTTP 401: Invalid token" {
		t.Errorf("without the request: err = %v", err)
	}
}

// When the caller sent a credential of their own, the client's key may not be
// the one that was refused, so the message does not point to it.
func TestWrongKeyHint_NotForTheCallersCredential(t *testing.T) {
	server := refusingWith(t, 401, `{"message":"Invalid Token"}`, map[string]string{"x-fish-error-code": "invalid_api_key"})
	for _, p := range keyCalls() {
		if !p.takes {
			continue
		}
		headers := []http.Header{{"Authorization": {"Bearer callers"}}, {"api-key": {"callers"}}, {"xi-api-key": {"callers"}}}
		if strings.Contains(p.name, "WebSocket") || p.name == "Duplex.Converse" {
			headers = append(headers, http.Header{"Sec-WebSocket-Protocol": {"bearer, ek-fish-token"}})
		}
		for _, h := range headers {
			err := p.call(NewClient(WithAPIKey("the-key"), WithBaseURL(server.URL)), h)
			if want := p.prefix + "HTTP 401: Invalid Token"; err == nil || err.Error() != want {
				t.Errorf("%s with %v: err = %v, want %q", p.name, h, err, want)
			}
		}
	}
	_, err := NewClient(WithAPIKey("the-key"), WithBaseURL(server.URL)).Request(context.Background(), http.MethodPost, "/v1/tts",
		&RequestParams{Query: map[string]any{"token": "ek-fish-token"}})
	if err == nil || err.Error() != "HTTP 401: Invalid Token" {
		t.Errorf("with a token in the query: err = %v", err)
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
		{"another credential", "nope", "0123456789abcdef", 403},
		{"holds the key", "nope", "secret-key:write", 403},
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
