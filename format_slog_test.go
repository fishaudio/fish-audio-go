package fishaudio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// slogged returns what slog's JSON and text handlers write for v.
func slogged(v any) map[string]string {
	out := map[string]string{}
	for name, handler := range map[string]func(*bytes.Buffer) slog.Handler{
		"JSONHandler": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
		"TextHandler": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
	} {
		var b bytes.Buffer
		slog.New(handler(&b)).Info("m", "r", v)
		out[name] = b.String()
		b.Reset()
		slog.New(handler(&b)).Info("m", slog.Any("r", v))
		out[name+" slog.Any"] = b.String()
		b.Reset()
		slog.New(handler(&b)).Info("m", slog.Group("g", "r", v))
		out[name+" group"] = b.String()
	}
	return out
}

// sloggedWithout fails when slog writes the secret for v, or leaves out a
// field that is not a secret.
func sloggedWithout(t *testing.T, name string, v any, shown ...string) {
	t.Helper()
	for how, line := range slogged(v) {
		if strings.Contains(line, formatSecret) {
			t.Errorf("%s through %s shows the secret: %s", name, how, line)
		}
		for _, s := range shown {
			if !strings.Contains(line, s) {
				t.Errorf("%s through %s lacks %q: %s", name, how, s, line)
			}
		}
	}
}

func TestSlogHidesSessionToken(t *testing.T) {
	body := `{"session_id":"s1","expires_at":"2026-12-10T00:00:00Z","max_duration_seconds":600,"transport":"livekit","livekit_url":"wss://x","token":"` + formatSecret + `"}`
	session := decode[AgentSessionToken](t, body)
	shown := []string{"SessionID:s1", "MaxDurationSeconds:600", "LivekitURL:wss://x", "Token:[redacted]"}
	sloggedWithout(t, "AgentSessionToken", session, shown...)
	sloggedWithout(t, "*AgentSessionToken", &session, shown...)
	// The wire form is unchanged.
	out, _ := json.Marshal(session)
	if !strings.Contains(string(out), formatSecret) {
		t.Errorf("MarshalJSON = %s", out)
	}
}

func TestSlogHidesNestedRecordingURLs(t *testing.T) {
	track := `{"role":"agent","status":"ready","url":"https://r.example/a?sig=` + formatSecret + `"}`
	body := `{"session_id":"s1","status":"complete","tracks":[` + track + `],` +
		`"transfers":[{"transfer_id":"t1","status":"complete","tracks":[` + track + `]}]}`
	recording := decode[AgentSessionRecording](t, body)
	shown := []string{"SessionID:s1", "Role:agent", "TransferID:t1", "URL:[redacted]"}
	sloggedWithout(t, "AgentSessionRecording", recording, shown...)
	sloggedWithout(t, "*AgentSessionRecording", &recording, shown...)

	page := Page[AgentSessionRecording]{Items: []AgentSessionRecording{recording}, raw: json.RawMessage(`{"items":[` + body + `]}`)}
	sloggedWithout(t, "Page", page, append(shown, "HasMore:false")...)
	sloggedWithout(t, "*Page", &page, append(shown, "HasMore:false")...)
}

func TestSlogHidesSigningSecret(t *testing.T) {
	secret := AgentToolSigningSecret{Secret: formatSecret}
	sloggedWithout(t, "AgentToolSigningSecret", secret, "Secret:[redacted]")
	sloggedWithout(t, "*AgentToolSigningSecret", &secret, "Secret:[redacted]")
	var none *AgentToolSigningSecret
	sloggedWithout(t, "nil *AgentToolSigningSecret", none)
}

func TestFormatUnknownTagWithControlCharacters(t *testing.T) {
	u := decode[AgentSessionItem](t, `{"type":"future\nFORGED","token":"`+formatSecret+`"}`)
	noSecret(t, "unknown member", u)
	for verb, want := range map[string]string{
		"%v":  `{"future\nFORGED"}`,
		"%+v": `{type:"future\nFORGED"}`,
		"%q":  `{"future\nFORGED"}`,
		"%#v": `fishaudio.AgentSessionItem{type:"future\nFORGED"}`,
	} {
		if got := fmt.Sprintf(verb, u); got != want {
			t.Errorf("%s = %s, want %s", verb, got, want)
		}
	}
	for _, verb := range verbs {
		if got := fmt.Sprintf(verb, u); strings.ContainsAny(got, "\n\r") {
			t.Errorf("%s = %q has a line break", verb, got)
		}
	}
}
