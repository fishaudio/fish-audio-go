package fishaudio

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const formatSecret = "sk-live-secret-7f3a"

// verbs are the ways a response is printed by hand or by a logger.
var verbs = []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%10v", "%-v"}

func printed(v any) map[string]string {
	out := map[string]string{
		"Sprint":   fmt.Sprint(v),
		"Sprintln": fmt.Sprintln(v),
	}
	for _, verb := range verbs {
		out[verb] = fmt.Sprintf(verb, v)
	}
	return out
}

// noSecret fails when the secret, or its hex form (%x of the raw body),
// shows in any printed form of v.
func noSecret(t *testing.T, name string, v any) {
	t.Helper()
	hex := fmt.Sprintf("%x", formatSecret)
	for how, text := range printed(v) {
		if strings.Contains(text, formatSecret) || strings.Contains(text, hex) {
			t.Errorf("%s printed with %s shows the secret: %s", name, how, text)
		}
	}
}

func decode[T any](t *testing.T, body string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestFormatHidesTokenAndKeepsIt(t *testing.T) {
	body := `{"session_id":"s1","room_name":"r","token":"` + formatSecret + `","url":"wss://x","agent_id":"a","expires_at":"2026-12-10T00:00:00Z"}`
	session := decode[AgentSessionToken](t, body)
	noSecret(t, "AgentSessionToken", session)
	noSecret(t, "*AgentSessionToken", &session)
	if got := fmt.Sprintf("%+v", session); !strings.Contains(got, "Token:[redacted]") || !strings.Contains(got, "SessionID:s1") {
		t.Errorf("%%+v = %s", got)
	}
	if got := fmt.Sprintf("%#v", session); !strings.HasPrefix(got, "fishaudio.AgentSessionToken{") || !strings.Contains(got, `SessionID:"s1"`) {
		t.Errorf("%%#v = %s", got)
	}
	if session.Token != formatSecret {
		t.Errorf("Token = %q", session.Token)
	}
	out, err := json.Marshal(session)
	if err != nil || !strings.Contains(string(out), formatSecret) {
		t.Errorf("MarshalJSON = %s, %v", out, err)
	}
	if !strings.Contains(string(session.RawJSON()), formatSecret) {
		t.Error("RawJSON lost the token")
	}
}

func TestFormatHidesNestedRecordingURLs(t *testing.T) {
	track := `{"role":"agent","status":"ready","url":"https://r.example/a?sig=` + formatSecret + `"}`
	body := `{"session_id":"s1","status":"complete","tracks":[` + track + `,` + track + `],` +
		`"transfers":[{"transfer_id":"t1","status":"complete","tracks":[` + track + `]}]}`
	recording := decode[AgentSessionRecording](t, body)
	noSecret(t, "AgentSessionRecording", recording)
	noSecret(t, "[]AgentSessionRecordingTrack", recording.Tracks)
	noSecret(t, "map of tracks", map[string]AgentSessionRecordingTrack{"a": recording.Tracks[0]})
	noSecret(t, "[]*AgentSessionRecording", []*AgentSessionRecording{&recording})
	noSecret(t, "Opt transfers", recording.Transfers)

	page := Page[AgentSessionRecording]{Items: []AgentSessionRecording{recording}, raw: json.RawMessage(`{"items":[` + body + `]}`)}
	noSecret(t, "Page", page)
	noSecret(t, "*Page", &page)

	if url, _ := recording.Tracks[0].URL.Get(); !strings.Contains(url, formatSecret) {
		t.Errorf("URL = %q", url)
	}
	transfers, _ := recording.Transfers.Get()
	if url, _ := transfers[0].Tracks[0].URL.Get(); !strings.Contains(url, formatSecret) {
		t.Errorf("transfer URL = %q", url)
	}
	if got := fmt.Sprintf("%+v", recording.Tracks[0]); !strings.Contains(got, "URL:[redacted]") || !strings.Contains(got, "Role:agent") {
		t.Errorf("%%+v = %s", got)
	}
	out, _ := json.Marshal(recording)
	if strings.Count(string(out), formatSecret) != 3 {
		t.Errorf("MarshalJSON = %s", out)
	}
}

func TestFormatSensitiveFieldWithoutValue(t *testing.T) {
	absent := AgentSessionRecordingTrack{Role: "agent"}
	if got := fmt.Sprintf("%+v", absent); !strings.Contains(got, "URL:<absent>") {
		t.Errorf("absent: %s", got)
	}
	null := AgentSessionRecordingTrack{URL: Null[string]()}
	if got := fmt.Sprintf("%+v", null); !strings.Contains(got, "URL:null") {
		t.Errorf("null: %s", got)
	}
	empty := AgentToolSigningSecret{}
	if got := fmt.Sprintf("%+v", empty); !strings.Contains(got, "Secret: ") {
		t.Errorf("empty: %s", got)
	}
	set := AgentToolSigningSecret{Secret: formatSecret}
	noSecret(t, "AgentToolSigningSecret", set)
}

func TestFormatLikeFmt(t *testing.T) {
	// The layout fmt gives a struct, with the exported fields only; an Opt
	// shows its value, or <absent>.
	track := AgentSessionRecordingTrack{Role: "agent", Status: "ready", DurationMs: Value(1500), Error: Null[string]()}
	for verb, want := range map[string]string{
		"%v":  "{agent ready <absent> <absent> 1500 <absent> <absent> null <absent>}",
		"%+v": "{Role:agent Status:ready URL:<absent> ExpiresAt:<absent> DurationMs:1500 StartedAt:<absent> EndedAt:<absent> Error:null ErrorCode:<absent>}",
		"%#v": `fishaudio.AgentSessionRecordingTrack{Role:"agent", Status:"ready", URL:<absent>, ExpiresAt:<absent>, DurationMs:1500, StartedAt:<absent>, EndedAt:<absent>, Error:null, ErrorCode:<absent>}`,
	} {
		if got := fmt.Sprintf(verb, track); got != want {
			t.Errorf("%s = %s, want %s", verb, got, want)
		}
	}
	if got := fmt.Sprint(Value("x")); got != "x" {
		t.Errorf("Value = %q", got)
	}
	if got := fmt.Sprintf("%#v", Value("x")); got != `"x"` {
		t.Errorf("%%#v Value = %q", got)
	}
}

func TestFormatUnion(t *testing.T) {
	known := decode[AgentSessionItem](t, `{"type":"message","role":"user","content":"hi"}`)
	if got := fmt.Sprintf("%+v", known); !strings.Contains(got, "Content:hi") {
		t.Errorf("known member: %s", got)
	}
	unknown := decode[AgentSessionItem](t, `{"type":"new_kind","token":"`+formatSecret+`"}`)
	noSecret(t, "unknown member", unknown)
	for verb, want := range map[string]string{
		"%v":  "{new_kind}",
		"%+v": "{type:new_kind}",
		"%#v": `fishaudio.AgentSessionItem{type:"new_kind"}`,
	} {
		if got := fmt.Sprintf(verb, unknown); got != want {
			t.Errorf("%s = %s, want %s", verb, got, want)
		}
	}
	if got := fmt.Sprint(AgentSessionItem{}); got != "{}" {
		t.Errorf("empty union = %s", got)
	}
}
