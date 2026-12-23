package fishaudio

import (
	"context"
	"errors"
	"io"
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
		{"application/json", "{invalid json"},
		{"text/html", strings.Repeat("<", 10<<20)},
	}
	for _, body := range bodies {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Probe", "probe")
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
					t.Errorf("%s with a %d-byte body: %v, want no error", call.name, len(body.body), err)
				}
				continue
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Errorf("%s with a %d-byte body: %v (%T), want an *APIError", call.name, len(body.body), err, err)
				continue
			}
			// A large body is kept only up to the cap.
			wantBody := body.body[:min(len(body.body), maxNotObjectBody)]
			if apiErr.StatusCode != 200 || apiErr.Body != wantBody ||
				apiErr.Message != "the response body is not a JSON object" ||
				apiErr.Header.Get("X-Probe") != "probe" {
				t.Errorf("%s with a %d-byte body: status %d, %d-byte Body, Message %q, X-Probe %q",
					call.name, len(body.body), apiErr.StatusCode, len(apiErr.Body), apiErr.Message, apiErr.Header.Get("X-Probe"))
			}
		}
		srv.Close()
	}
}

// errAfter yields its data, then fails with err.
type errAfter struct {
	data string
	err  error
}

func (r *errAfter) Read(p []byte) (int, error) {
	if r.data == "" {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

// TestDecodeObject_Edges: only whitespace past the cap is not an object, a
// failed read and an object of the wrong shape stay decode errors.
func TestDecodeObject_Edges(t *testing.T) {
	respond := func(body io.Reader) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(body)}
	}
	var out struct{ N int }

	err := decodeObject(context.Background(), respond(strings.NewReader(strings.Repeat(" ", maxNotObjectBody+10)+"{}")), &out)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || len(apiErr.Body) != maxNotObjectBody {
		t.Errorf("whitespace past the cap: %v, want an *APIError with a %d-byte Body", err, maxNotObjectBody)
	}

	broken := errors.New("connection reset")
	for _, data := range []string{"", `{"N": 1`} {
		err = decodeObject(context.Background(), respond(&errAfter{data: data, err: broken}), &out)
		if !errors.Is(err, broken) || errors.As(err, &apiErr) {
			t.Errorf("read failing after %q: %v, want the read error, not an *APIError", data, err)
		}
	}

	err = decodeObject(context.Background(), respond(strings.NewReader(`{"N": "one"}`)), &out)
	if err == nil || errors.As(err, &apiErr) || !strings.Contains(err.Error(), "failed to decode response") {
		t.Errorf("object of the wrong shape: %v, want a decode error", err)
	}
}
