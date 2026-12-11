package fishaudio

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Header values the API returns as stored (a custom LLM's headers, a SIP
// transfer's headers, a webhook tool's readable header values) or as
// received (a tool test's response headers) print as [redacted], with the
// header names shown.

func TestHeaderValuesArePrintedRedacted(t *testing.T) {
	config := decode[AgentConfig](t, `{"llm":{"model":"custom","custom":{"base_url":"https://llm.test/v1","model":"m","api_key":null,`+
		`"headers":{"x-vercel-protection-bypass":"`+formatSecret+`"}}},`+
		`"conversation":{"transfer_destinations":[{"type":"sip","sip_uri":"sip:a@b","headers":{"X-Token":"`+formatSecret+`"}}]}}`)
	tool := decode[AgentTool](t, `{"tool_id":"t1","headers":[{"name":"x-tenant","kind":"custom","value":"`+formatSecret+`"},`+
		`{"name":"Authorization","kind":"authorization_bearer","value":null,"has_secret":true}]}`)
	result := decode[AgentToolTestResult](t, `{"status_code":200,"latency_ms":5,"response_headers":{"set-cookie":"`+formatSecret+`"}}`)

	cases := []struct {
		name  string
		v     any
		shown []string
	}{
		{"AgentConfig", config, []string{"x-vercel-protection-bypass:[redacted]", "X-Token:[redacted]"}},
		{"AgentTool", tool, []string{"Name:x-tenant", "Value:[redacted]", "HasSecret:true"}},
		{"AgentToolTestResult", result, []string{"set-cookie:[redacted]", "StatusCode:200"}},
	}
	for _, c := range cases {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
			if out := fmt.Sprintf(verb, c.v); strings.Contains(out, formatSecret) {
				t.Errorf("%s with %s shows the secret: %s", c.name, verb, out)
			}
		}
		plus := fmt.Sprintf("%+v", c.v)
		for _, s := range c.shown {
			if !strings.Contains(plus, s) {
				t.Errorf("%s with %%+v lacks %q: %s", c.name, s, plus)
			}
		}
		sloggedWithout(t, c.name, c.v, c.shown...)
	}

	// The value stays for the caller, and on the wire.
	custom, _ := config.LLM.Custom.Get()
	if headers, _ := custom.Headers.Get(); headers["x-vercel-protection-bypass"] != formatSecret {
		t.Errorf("Headers = %v", headers)
	}
	headers, _ := tool.Headers.Get()
	if got, _ := headers[0].Value.Get(); got != formatSecret {
		t.Errorf("Value = %q", got)
	}
	out, _ := json.Marshal(result)
	if !strings.Contains(string(out), formatSecret) {
		t.Errorf("MarshalJSON = %s", out)
	}
}
