package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const mintedSecret = "ek-fish-secretTokenValue"

const mintedBody = `{"token":"` + mintedSecret + `","token_id":"etk_4c9f8b2e","expires_at":"2026-12-04T04:02:00Z",` +
	`"expires_in":120,"scopes":["stt:write"],"single_use":true,"max_session_duration_seconds":1800}`

// mintServer answers every request with status and body, and records the
// requests' bodies.
func mintServer(t *testing.T, status int, body string, header http.Header) (*Client, *[]map[string]any, *atomic.Int32) {
	t.Helper()
	var bodies []map[string]any
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/auth/tokens" {
			t.Errorf("request = %s %s, want POST /v1/auth/tokens", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-fish-parent" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		raw, _ := io.ReadAll(r.Body)
		var sent map[string]any
		if err := json.Unmarshal(raw, &sent); err != nil {
			t.Errorf("body %q is not a JSON object: %v", raw, err)
		}
		bodies = append(bodies, sent)
		for k, v := range header {
			w.Header()[k] = v
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return NewClient(WithAPIKey("sk-fish-parent"), WithBaseURL(server.URL)), &bodies, &calls
}

func TestAuthTokensCreate_SendsTheFieldsAndReturnsTheToken(t *testing.T) {
	client, bodies, _ := mintServer(t, http.StatusCreated, mintedBody, http.Header{"X-Fish-Trace-Id": {"t-1"}})
	minted, err := client.Auth.Tokens.Create(context.Background(), &CreateEphemeralTokenParams{
		Scopes:                    []string{"stt:write"},
		TTLSeconds:                Value(120),
		MaxSessionDurationSeconds: Value(1800),
		AllowedOrigins:            Value([]string{"https://app.example.com"}),
		EndUserID:                 Value("user_42"),
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	want := map[string]any{
		"scopes":                       []any{"stt:write"},
		"ttl_seconds":                  float64(120),
		"max_session_duration_seconds": float64(1800),
		"allowed_origins":              []any{"https://app.example.com"},
		"end_user_id":                  "user_42",
	}
	if len(*bodies) != 1 || !reflect.DeepEqual((*bodies)[0], want) {
		t.Errorf("sent %v, want one request with %v", *bodies, want)
	}
	if minted.Token != mintedSecret || minted.TokenID != "etk_4c9f8b2e" || minted.ExpiresAt != "2026-12-04T04:02:00Z" ||
		minted.ExpiresIn != 120 || !reflect.DeepEqual(minted.Scopes, []string{"stt:write"}) || !minted.SingleUse ||
		minted.MaxSessionDurationSeconds != 1800 {
		t.Errorf("token = %#v", *minted)
	}
	if got := minted.Header.Get("X-Fish-Trace-Id"); got != "t-1" {
		t.Errorf("Header X-Fish-Trace-Id = %q, want t-1", got)
	}
}

func TestAuthTokensCreate_AFieldLeftOutIsNotSent(t *testing.T) {
	client, bodies, _ := mintServer(t, http.StatusCreated, mintedBody, nil)
	if _, err := client.Auth.Tokens.Create(context.Background(), &CreateEphemeralTokenParams{Scopes: []string{"tts:write"}}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if want := map[string]any{"scopes": []any{"tts:write"}}; !reflect.DeepEqual((*bodies)[0], want) {
		t.Errorf("sent %v, want %v", (*bodies)[0], want)
	}
}

func TestAuthTokensCreate_ARefusalIsItsErrorAndIsNotSentAgain(t *testing.T) {
	cases := []struct {
		status int
		body   string
		target any
		reason string
	}{
		{401, `{"status":401,"message":"Invalid token"}`, new(*AuthenticationError), ""},
		// As the API answered a Classic key on 2026-12-14.
		{403, `{"code":"classic_key_cannot_mint","message":"Classic API keys cannot mint ephemeral tokens. ` +
			`Create a scoped API key with the 'tokens:mint' scope instead."}`, new(*PermissionError), "classic_key_cannot_mint"},
		{422, `{"status":422,"message":"ttl_seconds: too large"}`, new(*ValidationError), ""},
		{429, `{"code":"rate_limit_exceeded","message":"slow down"}`, new(*RateLimitError), "rate_limit_exceeded"},
	}
	for _, c := range cases {
		t.Run(fmt.Sprint(c.status), func(t *testing.T) {
			client, _, calls := mintServer(t, c.status, c.body, http.Header{"Retry-After": {"1"}})
			_, err := client.Auth.Tokens.Create(context.Background(), &CreateEphemeralTokenParams{Scopes: []string{"stt:write"}},
				RequestOptions{MaxRetries: Value(5)})
			if !errors.As(err, c.target) {
				t.Fatalf("error = %T %v, want %T", err, err, c.target)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != c.status || apiErr.Reason != c.reason {
				t.Errorf("error = %v, want an *APIError with status %d and reason %q", err, c.status, c.reason)
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("sent %d times, want once", got)
			}
		})
	}
}

func TestAuthTokensCreate_TheTokenIsRedactedWhenPrinted(t *testing.T) {
	client, _, _ := mintServer(t, http.StatusCreated, mintedBody, http.Header{"Set-Cookie": {"session=cookie-secret"}})
	minted, err := client.Auth.Tokens.Create(context.Background(), &CreateEphemeralTokenParams{Scopes: []string{"stt:write"}})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		got := fmt.Sprintf(format, minted)
		if strings.Contains(got, mintedSecret) || !strings.Contains(got, redacted) || !strings.Contains(got, "etk_4c9f8b2e") {
			t.Errorf("%s printed %s", format, got)
		}
	}
	var logged strings.Builder
	slog.New(slog.NewTextHandler(&logged, nil)).Info("minted", "token", minted, "value", *minted)
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("minted", "token", minted, "value", *minted)
	if strings.Contains(logged.String(), mintedSecret) || strings.Contains(logged.String(), "cookie-secret") {
		t.Errorf("slog printed %s", logged.String())
	}
	for _, service := range []any{client.Auth, client.Auth.Tokens, *client.Auth.Tokens} {
		if got := fmt.Sprintf("%+v %#v %s", service, service, service); strings.Contains(got, "sk-fish-parent") {
			t.Errorf("a service printed the API key: %s", got)
		}
	}
	if minted.Token != mintedSecret {
		t.Errorf("Token = %q, want the value", minted.Token)
	}
}

// Against the real API. Minting needs a Scoped key with tokens:mint and
// stt:write, in FISH_MINT_API_KEY; a Classic key is refused with 403.
// Without it the test is skipped.
func TestAuthTokensCreate_Live(t *testing.T) {
	key := os.Getenv("FISH_MINT_API_KEY")
	if key == "" {
		t.Skip("no Scoped key with tokens:mint (set FISH_MINT_API_KEY)")
	}
	client := NewClient(WithAPIKey(key))
	minted, err := client.Auth.Tokens.Create(context.Background(), &CreateEphemeralTokenParams{
		Scopes:     []string{"stt:write"},
		TTLSeconds: Value(30),
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if !strings.HasPrefix(minted.Token, "ek-fish-") || minted.ExpiresIn != 30 || !reflect.DeepEqual(minted.Scopes, []string{"stt:write"}) ||
		!minted.SingleUse || minted.MaxSessionDurationSeconds != 3600 {
		// Not the value: %v of the result shows the token masked, but keep it out of test logs anyway.
		t.Errorf("token: prefix %t, expires_in %d, scopes %v, single_use %t, max_session_duration_seconds %d",
			strings.HasPrefix(minted.Token, "ek-fish-"), minted.ExpiresIn, minted.Scopes, minted.SingleUse, minted.MaxSessionDurationSeconds)
	}
	if strings.Contains(fmt.Sprintf("%+v", minted), minted.Token) {
		t.Error("the token is printed")
	}
	var raw struct {
		TokenID string `json:"token_id"`
	}
	if json.Unmarshal(minted.RawJSON(), &raw) != nil || raw.TokenID != minted.TokenID {
		t.Errorf("RawJSON does not hold the body (token_id %q, want %q)", raw.TokenID, minted.TokenID)
	}
}

func TestAuthTokensCreate_ASuccessWithoutAUsableTokenIsAnErrorWithoutTheBody(t *testing.T) {
	for _, tc := range []struct {
		name, body, problem string
		status              int
	}{
		{"null token", `{"token":null,"token_id":"etk_1"}`, `no "token"`, 201},
		{"no token", `{"token_id":"etk_1"}`, `no "token"`, 201},
		{"empty token", `{"token":""}`, `no "token"`, 201},
		{"number", `{"token":7}`, `no "token"`, 201},
		{"object", `{"token":{"value":"` + mintedSecret + `"}}`, `no "token"`, 201},
		{"another case only", `{"Token":"` + mintedSecret + `"}`, `no "token"`, 201},
		{"array", `["` + mintedSecret + `"]`, "a body that is not a JSON object", 201},
		{"JSON string", `"` + mintedSecret + `"`, "a body that is not a JSON object", 201},
		{"text", `token=` + mintedSecret, "a body that is not a JSON object", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _, calls := mintServer(t, tc.status, tc.body, nil)
			minted, err := client.Auth.Tokens.Create(context.Background(), &CreateEphemeralTokenParams{Scopes: []string{"stt:write"}})
			if minted != nil {
				t.Fatalf("Create() = %+v, want an error", minted)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status {
				t.Fatalf("err = %v, want an *APIError with status %d", err, tc.status)
			}
			want := fmt.Sprintf("POST /v1/auth/tokens answered %d with %s", tc.status, tc.problem)
			if apiErr.Message != want || apiErr.Body != "" {
				t.Errorf("Message = %q, Body = %q; want %q and no body", apiErr.Message, apiErr.Body, want)
			}
			for _, format := range []string{"%v", "%+v", "%#v"} {
				if got := fmt.Sprintf(format, err); strings.Contains(got, mintedSecret) {
					t.Errorf("%s printed %s", format, got)
				}
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("sent %d times, want once", got)
			}
		})
	}
}

func TestAuthTokensCreate_TheTokenIsTheExactKey(t *testing.T) {
	for _, body := range []string{
		`{"token":"ek-fish-A","Token":""}`,
		`{"token":"ek-fish-A","TOKEN":"ek-fish-B"}`,
		`{"TOKEN":"ek-fish-B","token":"ek-fish-A"}`,
	} {
		client, _, _ := mintServer(t, http.StatusCreated, body, nil)
		minted, err := client.Auth.Tokens.Create(context.Background(), &CreateEphemeralTokenParams{Scopes: []string{"stt:write"}})
		if err != nil || minted.Token != "ek-fish-A" {
			t.Errorf("%s: Token = %q, err = %v; want ek-fish-A", body, minted.Token, err)
		}
	}
}

func TestAuthTokensCreate_RawJSONKeepsEveryFieldAndPrintingStillRedacts(t *testing.T) {
	body := strings.TrimSuffix(mintedBody, "}") + `,"token_kind":"ephemeral"}`
	client, _, _ := mintServer(t, http.StatusCreated, body, nil)
	minted, err := client.Auth.Tokens.Create(context.Background(), &CreateEphemeralTokenParams{Scopes: []string{"stt:write"}})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if got := string(minted.RawJSON()); got != body {
		t.Errorf("RawJSON() = %s, want the body as sent", got)
	}
	var logged strings.Builder
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("minted", "token", minted)
	for _, got := range []string{fmt.Sprintf("%+v", minted), fmt.Sprintf("%#v", *minted), logged.String()} {
		if strings.Contains(got, mintedSecret) || strings.Contains(got, "token_kind") {
			t.Errorf("printed %s", got)
		}
	}
}

func TestEphemeralToken_UnmarshalJSONRefusesWhatIsNotJSON(t *testing.T) {
	var token EphemeralToken
	if err := token.UnmarshalJSON([]byte(`{"token":"` + mintedSecret)); err == nil {
		t.Error("UnmarshalJSON() of a broken object = nil, want an error")
	}
	if token.Token != "" || token.RawJSON() != nil {
		t.Errorf("token = %+v after a failure, want it empty", token)
	}
}
