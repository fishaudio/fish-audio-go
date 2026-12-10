//go:build go1.23

package fishaudio

import (
	"context"
	"testing"
)

func TestPage_All(t *testing.T) {
	rec, client := newRecorder(t,
		reply(200, `{"agents":[`+agentJSON+`,`+agentJSON+`],"has_more":true,"next_cursor":"c1"}`),
		reply(500, `{}`))
	page, err := client.Agents.List(context.Background(), nil, RequestOptions{MaxRetries: Value(0)})
	if err != nil {
		t.Fatal(err)
	}
	items, errs := 0, 0
	for _, err := range page.All() {
		if err != nil {
			errs++
			continue
		}
		items++
	}
	if items != 2 || errs != 1 {
		t.Errorf("%d items %d errors", items, errs)
	}
	// Leaving the loop early stops the iteration: no page is asked for.
	before := rec.n()
	for _, err := range page.All() {
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	if rec.n() != before {
		t.Errorf("%d requests after an early break", rec.n()-before)
	}
}
