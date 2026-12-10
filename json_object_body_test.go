package fishaudio

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestJSONCalls_BodyNotAnObject: a call that returns a result fails with an
// *APIError when a 200 body is not a JSON object, such as a proxy's HTML page
// or an empty body. A call without a result accepts any 200 body.
func TestJSONCalls_BodyNotAnObject(t *testing.T) {
	ctx := context.Background()
	calls := []struct {
		name   string
		result bool
		call   func(*Client) error
	}{
		{"Account.GetCredits", true, func(c *Client) error { _, err := c.Account.GetCredits(ctx, nil); return err }},
		{"Account.GetPackage", true, func(c *Client) error { _, err := c.Account.GetPackage(ctx); return err }},
		{"Voices.List", true, func(c *Client) error { _, err := c.Voices.List(ctx, nil); return err }},
		{"Voices.Get", true, func(c *Client) error { _, err := c.Voices.Get(ctx, "abc"); return err }},
		{"Voices.Create", true, func(c *Client) error {
			_, err := c.Voices.Create(ctx, &CreateVoiceParams{Title: "t", Voices: [][]byte{{1}}})
			return err
		}},
		{"ASR.Transcribe", true, func(c *Client) error { _, err := c.ASR.Transcribe(ctx, []byte{1}, nil); return err }},
		{"Voices.Update", false, func(c *Client) error {
			return c.Voices.Update(ctx, "abc", &UpdateVoiceParams{Title: "t"})
		}},
		{"Voices.Delete", false, func(c *Client) error { return c.Voices.Delete(ctx, "abc") }},
	}
	bodies := []struct{ contentType, body string }{
		{"text/html", "<html><body>Bad gateway</body></html>"},
		{"", ""},
		{"application/json", "null"},
		{"application/json", "[]"},
		{"application/json", `"ok"`},
	}
	for _, body := range bodies {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body.contentType != "" {
				w.Header().Set("Content-Type", body.contentType)
			}
			_, _ = w.Write([]byte(body.body))
		}))
		c := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL))
		for _, call := range calls {
			err := call.call(c)
			if !call.result {
				if err != nil {
					t.Errorf("%s with body %q: %v, want no error", call.name, body.body, err)
				}
				continue
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Errorf("%s with body %q: %v (%T), want an *APIError", call.name, body.body, err, err)
				continue
			}
			if apiErr.StatusCode != 200 || apiErr.Body != body.body ||
				!strings.Contains(err.Error(), "not a JSON object") {
				t.Errorf("%s with body %q: status %d, body %q, %q", call.name, body.body, apiErr.StatusCode, apiErr.Body, err)
			}
		}
		srv.Close()
	}
}
