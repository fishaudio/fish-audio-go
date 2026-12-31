package fishaudio

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
)

// AuthService holds client.Auth: tokens for clients that must not hold an
// API key.
type AuthService struct {
	// Tokens mints one-time tokens.
	Tokens *AuthTokensService
}

// AuthTokensService mints one-time ek-fish- tokens.
type AuthTokensService struct {
	client *Client
}

// Format prints the service without the client's API key.
func (s AuthTokensService) Format(f fmt.State, _ rune) {
	formatService(f, "AuthTokensService", s.client)
}

// CreateEphemeralTokenParams is what to mint: the fields of POST /v1/auth/tokens.
type CreateEphemeralTokenParams struct {
	// Scopes is what the token may do: tts:write, stt:write,
	// voice_design:write, realtime:write or agents:session.
	Scopes []string `json:"scopes"`
	// TTLSeconds is how long the token can wait to be used, 30 to 900. The
	// API's default is 900.
	TTLSeconds Opt[int] `json:"ttl_seconds"`
	// MaxSessionDurationSeconds is how long a WebSocket session on the token
	// can last, 60 to 14400. The API's default is 3600.
	MaxSessionDurationSeconds Opt[int] `json:"max_session_duration_seconds"`
	// AllowedOrigins are the browser origins the token works from, such as
	// https://app.example.com. Leave it out for a client that sends no Origin
	// header, such as a mobile app.
	AllowedOrigins Opt[[]string] `json:"allowed_origins"`
	// EndUserID is your identifier for the end user, for audit.
	EndUserID Opt[string] `json:"end_user_id"`
}

// EphemeralToken is a one-time ek-fish- token, for a browser, mobile or
// desktop client to connect to Fish Audio directly. Printing it with fmt,
// or logging it with log/slog, shows Token as [redacted]; the field and
// RawJSON hold the value, and so does its JSON encoding, which slog's JSON
// handler uses for a value inside a map, slice or struct.
type EphemeralToken struct {
	// Token is the token (ek-fish-...). The API returns it once.
	Token string `json:"token" fishaudio:"sensitive"`
	// TokenID identifies the token (etk_...); it is not secret.
	TokenID string `json:"token_id"`
	// ExpiresAt is when the token can no longer be redeemed (UTC, RFC 3339).
	ExpiresAt string `json:"expires_at"`
	// ExpiresIn is the number of seconds from minting until ExpiresAt.
	ExpiresIn int `json:"expires_in"`
	// Scopes are the scopes the token carries.
	Scopes []string `json:"scopes"`
	// SingleUse is whether the token is used up by its first request or
	// connection.
	SingleUse bool `json:"single_use"`
	// MaxSessionDurationSeconds is how long a WebSocket session on the token
	// can last.
	MaxSessionDurationSeconds int `json:"max_session_duration_seconds"`
	// Header holds the headers of the HTTP response.
	Header http.Header `json:"-"`

	raw json.RawMessage
}

// RawJSON returns the object as the API sent it, with every field, the
// token included.
func (t EphemeralToken) RawJSON() json.RawMessage { return t.raw }

// Format prints the fields, as fmt would, with Token shown as [redacted].
func (t EphemeralToken) Format(f fmt.State, verb rune) { formatObject(f, verb, t) }

// LogValue gives log/slog the text %+v prints, with Token shown as
// [redacted] and without the response headers; slog would otherwise write
// the object as JSON, with the token.
func (t EphemeralToken) LogValue() slog.Value {
	t.Header = nil
	return slog.StringValue(fmt.Sprintf("%+v", t))
}

// UnmarshalJSON keeps the object in RawJSON, and leaves a field of an
// unexpected type at its zero value, as the types of the Agent API do, so
// that the answer never fails as a whole and never puts its body, with the
// token, into an error. Token is the string at the exact key "token":
// encoding/json would also take "Token" or "TOKEN".
func (t *EphemeralToken) UnmarshalJSON(data []byte) error {
	type plain EphemeralToken
	if err := unmarshalObject(data, (*plain)(t), &t.raw); err != nil {
		return err
	}
	t.Token, _ = unionTag(data, "token")
	return nil
}

// Create mints a one-time ek-fish- token for a browser, mobile or desktop
// client, so it connects to Fish Audio without your API key. Call it on
// your server, with a Scoped API key that has tokens:mint and every scope
// in Scopes; a Classic key gets a *PermissionDeniedError (403,
// classic_key_cannot_mint). Each token works for one request or one
// WebSocket connection. The SDK never sends it again.
//
// Example:
//
//	// On your server, with a Scoped key that has tokens:mint
//	minted, err := client.Auth.Tokens.Create(ctx, &fishaudio.CreateEphemeralTokenParams{
//		Scopes:         []string{"stt:write"},
//		TTLSeconds:     fishaudio.Value(120),
//		AllowedOrigins: fishaudio.Value([]string{"https://app.example.com"}),
//	})
//	if err != nil {
//		return err
//	}
//	// Hand minted.Token to the browser.
func (s *AuthTokensService) Create(ctx context.Context, params *CreateEphemeralTokenParams, opts ...RequestOptions) (*EphemeralToken, error) {
	var out EphemeralToken
	// Not in agentWriteNotes, so a lost connection says to check before
	// sending again: a second mint makes a second token, and a token
	// cannot be listed.
	header, err := s.client.sendOpHeader(ctx, &operation{
		method:     "POST",
		path:       "/v1/auth/tokens",
		params:     params,
		body:       "json",
		retry:      retryNever,
		credential: "token",
	}, opts, &out)
	if err != nil {
		return nil, err
	}
	out.Header = header
	return &out, nil
}
