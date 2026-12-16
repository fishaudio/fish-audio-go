package webhooks

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"
)

// The same file, byte for byte, as in fish-audio-python and
// fish-audio-typescript. A change to it is a change to all three.
const vectorsSHA256 = "d26fa0ebde358ea0767f37306f8060e9853b743779293ca21ecf7292208f945b"

type vector struct {
	Name    string            `json:"name"`
	Call    string            `json:"call"`
	Now     int64             `json:"now"`
	Secret  json.RawMessage   `json:"secret"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body"`
	Expect  struct {
		Kind    *string         `json:"kind"`
		Payload json.RawMessage `json:"payload"`
		Body    json.RawMessage `json:"body"`
		Error   string          `json:"error"`
	} `json:"expect"`
}

func TestVectors(t *testing.T) {
	file, err := os.ReadFile("testdata/webhook-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(file); hex.EncodeToString(sum[:]) != vectorsSHA256 {
		t.Fatalf("testdata/webhook-vectors.json is not the shared file (SHA-256 %x)", sum)
	}
	var doc struct{ Vectors []vector }
	if err := json.Unmarshal(file, &doc); err != nil {
		t.Fatal(err)
	}
	defer func(saved func() time.Time) { now = saved }(now)
	ran := 0
	for _, v := range doc.Vectors {
		var body string
		if json.Unmarshal(v.Body, &body) != nil {
			// A parsed body passed by mistake: Go takes []byte, so the
			// compiler refuses it.
			continue
		}
		ran++
		t.Run(v.Name, func(t *testing.T) {
			now = func() time.Time { return time.Unix(v.Now, 0) }
			// As the vector spells them, not in canonical form.
			header := http.Header{}
			for k, value := range v.Headers {
				header[k] = []string{value}
			}
			var secrets []string
			var one *string
			if json.Unmarshal(v.Secret, &one) == nil {
				secrets = []string{deref(one)}
			} else {
				var list []*string
				if err := json.Unmarshal(v.Secret, &list); err != nil {
					t.Fatal(err)
				}
				secrets = []string{}
				for _, s := range list {
					secrets = append(secrets, deref(s))
				}
			}
			var got []byte
			var kind string
			if v.Call == "unwrap" {
				event, err2 := Unwrap([]byte(body), header, secrets...)
				err, kind, got = err2, event.Kind, event.Payload.RawJSON()
			} else {
				got, err = Verify([]byte(body), header, secrets...)
			}
			switch v.Expect.Error {
			case "signature":
				var e *SignatureError
				if !errors.As(err, &e) {
					t.Fatalf("got %v, want a SignatureError", err)
				}
				return
			case "payload":
				var e *PayloadError
				if !errors.As(err, &e) {
					t.Fatalf("got %v, want a PayloadError", err)
				}
				return
			case "usage":
				var s *SignatureError
				var p *PayloadError
				if err == nil || errors.As(err, &s) || errors.As(err, &p) {
					t.Fatalf("got %v, want a plain usage error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if v.Call == "unwrap" {
				if kind != *v.Expect.Kind {
					t.Fatalf("kind %q, want %q", kind, *v.Expect.Kind)
				}
				sameJSON(t, got, v.Expect.Payload)
				return
			}
			var text string
			switch {
			case string(v.Expect.Body) == "null":
				if len(got) != 0 {
					t.Fatalf("body %q, want none", got)
				}
			case json.Unmarshal(v.Expect.Body, &text) == nil:
				if string(got) != text {
					t.Fatalf("body %q, want %q", got, text)
				}
			default:
				sameJSON(t, got, v.Expect.Body)
			}
		})
	}
	if ran < 50 {
		t.Fatalf("only %d vectors ran", ran)
	}
}

// The verified body is a copy: changing it does not change the caller's.
func TestVerifyReturnsACopy(t *testing.T) {
	defer func(saved func() time.Time) { now = saved }(now)
	now = func() time.Time { return time.Unix(1796741400, 0) }
	body := []byte(`{"a":1}`)
	mac := hmac.New(sha256.New, []byte("x"))
	mac.Write([]byte("1796741400." + string(body)))
	header := http.Header{}
	header.Set(SignatureHeader, "t=1796741400,v1="+hex.EncodeToString(mac.Sum(nil)))
	got, err := Verify(body, header, "x")
	if err != nil {
		t.Fatal(err)
	}
	got[0] = '['
	if !bytes.Equal(body, []byte(`{"a":1}`)) {
		t.Fatal("the caller's body changed")
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func sameJSON(t *testing.T, got []byte, want json.RawMessage) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("got %q: %v", got, err)
	}
	if err := json.Unmarshal(want, &b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

// The event name is a string at the key "event" exactly, as in the other
// SDKs, and the payload's member is chosen by the same key.
func TestUnwrapReadsTheEventKeyExactly(t *testing.T) {
	defer func(saved func() time.Time) { now = saved }(now)
	now = func() time.Time { return time.Unix(1796741400, 0) }
	signed := func(body string) http.Header {
		mac := hmac.New(sha256.New, []byte("x"))
		mac.Write([]byte("1796741400." + body))
		header := http.Header{}
		header.Set(SignatureHeader, "t=1796741400,v1="+hex.EncodeToString(mac.Sum(nil)))
		return header
	}
	for _, body := range []string{`{"EVENT":"call.ended"}`, `{"event":null}`} {
		var e *PayloadError
		if _, err := Unwrap([]byte(body), signed(body), "x"); !errors.As(err, &e) {
			t.Errorf("%s: got %v, want a PayloadError", body, err)
		}
	}
	body := `{"event":"future","EVENT":"call.ended"}`
	event, err := Unwrap([]byte(body), signed(body), "x")
	if err != nil || event.Kind != "future" || event.Payload.OfCallEnded != nil {
		t.Errorf("kind %q call ended %v err %v", event.Kind, event.Payload.OfCallEnded != nil, err)
	}
	// An event this version has no type for is written back as it came,
	// such as to a queue or a log.
	again, err := json.Marshal(event)
	if err != nil || !bytes.Contains(again, []byte(`"Payload":`+body)) {
		t.Errorf("%s %v", again, err)
	}
}

func TestUnwrapGivesAModelSwitchItsType(t *testing.T) {
	defer func(saved func() time.Time) { now = saved }(now)
	now = func() time.Time { return time.Unix(1796741400, 0) }
	body := `{"event":"call.llm_fallback","event_id":"evt_1","session":{"session_id":"sess_1","status":"active",` +
		`"campaign":{"id":"campaign_1","contact_id":"contact_1","attempt":2,"callback":true}},` +
		`"fallback":{"occurred_at":"2026-07-23T12:02:05.310000+00:00","turn_id":2,"from":{"model":null,"custom":{"model":"my-model"}},"to":{"model":"google/gemini-3.5-flash-lite","custom":null},"reason":"error"}}`
	mac := hmac.New(sha256.New, []byte("x"))
	mac.Write([]byte("1796741400." + body))
	header := http.Header{}
	header.Set(SignatureHeader, "t=1796741400,v1="+hex.EncodeToString(mac.Sum(nil)))
	event, err := Unwrap([]byte(body), header, "x")
	if err != nil || event.Kind != KindCallLLMFallback || event.Payload.OfCallLLMFallback == nil {
		t.Fatalf("kind %q err %v", event.Kind, err)
	}
	campaign, ok := event.Payload.OfCallLLMFallback.Session.Campaign.Get()
	if !ok || campaign.ID != "campaign_1" || campaign.ContactID != "contact_1" || campaign.Attempt != 2 || !campaign.Callback {
		t.Errorf("campaign %+v", campaign)
	}
	fallback := event.Payload.OfCallLLMFallback.Fallback
	custom, _ := fallback.From.Custom.Get()
	to, _ := fallback.To.Model.Get()
	if fallback.Reason != "error" || custom.Model != "my-model" || to != "google/gemini-3.5-flash-lite" ||
		event.Payload.OfCallLLMFallback.Session.SessionID != "sess_1" {
		t.Errorf("payload %+v", event.Payload.OfCallLLMFallback)
	}
}
