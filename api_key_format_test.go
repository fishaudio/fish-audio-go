package fishaudio

import (
	"fmt"
	"reflect"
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

// TestFormat_AgentServicesHideAPIKey walks client.Agents and every service
// under it: each prints without the API key, as a pointer and as a value.
func TestFormat_AgentServicesHideAPIKey(t *testing.T) {
	const key = "sk-FAKE-SECRET-123"
	c := NewClient(WithAPIKey(key))
	seen := map[reflect.Type]bool{}
	var walk func(name string, v reflect.Value)
	walk = func(name string, v reflect.Value) {
		if v.IsNil() || seen[v.Type()] {
			return
		}
		seen[v.Type()] = true
		for _, x := range []any{v.Interface(), v.Elem().Interface()} {
			for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
				if got := fmt.Sprintf(verb, x); strings.Contains(got, "SECRET") {
					t.Errorf("%s with %s shows the API key: %s", name, verb, got)
				}
			}
		}
		e := v.Elem()
		for i := 0; i < e.NumField(); i++ {
			if f := e.Field(i); e.Type().Field(i).IsExported() && f.Kind() == reflect.Pointer && strings.HasSuffix(f.Type().Elem().Name(), "Service") {
				walk(name+"."+e.Type().Field(i).Name, f)
			}
		}
	}
	walk("Agents", reflect.ValueOf(c.Agents))
	if got := len(seen); got != 25 {
		t.Errorf("walked %d services under client.Agents, want 25", got)
	}
}
