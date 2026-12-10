package fishaudio

import (
	"fmt"
	"strings"
	"testing"
)

// TestFormat_HidesAPIKey prints a client, its value and its services with
// every common verb: none may show the API key.
func TestFormat_HidesAPIKey(t *testing.T) {
	const key = "sk-FAKE-SECRET-123"
	c := NewClient(WithAPIKey(key))
	values := map[string]any{
		"*Client": c, "Client": *c, "TTS": c.TTS, "ASR": c.ASR, "Voices": c.Voices, "Account": c.Account,
		"TTS value": *c.TTS, "in a struct": struct{ C *Client }{c}, "in a slice": []*Client{c},
	}
	for name, v := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
			if got := fmt.Sprintf(verb, v); strings.Contains(got, "SECRET") || strings.Contains(got, fmt.Sprintf("%x", key)) {
				t.Errorf("%s with %s shows the API key: %s", name, verb, got)
			}
		}
	}
}
