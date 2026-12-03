package fishaudio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// pathRecordingServer answers every request with an empty JSON object and
// records the escaped path of each.
func pathRecordingServer(t *testing.T) (*Client, func() []string) {
	t.Helper()
	var (
		mu    sync.Mutex
		paths []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.EscapedPath())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	return NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL)), func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...)
	}
}

// A nil params pointer is an error, not a panic, and sends nothing.
func TestTTS_NilParams(t *testing.T) {
	c, paths := pathRecordingServer(t)
	ctx := context.Background()

	if _, err := c.TTS.Convert(ctx, nil); err == nil {
		t.Error("Convert(ctx, nil) error = nil, want an error")
	}
	if _, err := c.TTS.Stream(ctx, nil); err == nil {
		t.Error("Stream(ctx, nil) error = nil, want an error")
	}
	if got := paths(); len(got) != 0 {
		t.Errorf("requests sent = %q, want none", got)
	}
}

// A voice ID is one path segment: it cannot reach another endpoint.
func TestVoices_IDIsEscaped(t *testing.T) {
	ctx := context.Background()
	const id = "../wallet/self/api-credit?x=1#y"
	const want = "/model/..%2Fwallet%2Fself%2Fapi-credit%3Fx=1%23y"

	calls := map[string]func(*Client) error{
		"Get": func(c *Client) error {
			_, err := c.Voices.Get(ctx, id)
			return err
		},
		"Update": func(c *Client) error {
			return c.Voices.Update(ctx, id, &UpdateVoiceParams{Title: "t"})
		},
		"Delete": func(c *Client) error {
			return c.Voices.Delete(ctx, id)
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			c, paths := pathRecordingServer(t)
			if err := call(c); err != nil {
				t.Fatalf("error = %v", err)
			}
			if got := paths(); len(got) != 1 || got[0] != want {
				t.Errorf("paths = %q, want [%q]", got, want)
			}
		})
	}
}

// An ID that cannot be one path segment is an error and sends nothing.
func TestVoices_IDThatIsNotASegment(t *testing.T) {
	ctx := context.Background()
	for _, id := range []string{"", ".", ".."} {
		c, paths := pathRecordingServer(t)
		if _, err := c.Voices.Get(ctx, id); err == nil {
			t.Errorf("Get(%q) error = nil, want an error", id)
		}
		if err := c.Voices.Update(ctx, id, &UpdateVoiceParams{Title: "t"}); err == nil {
			t.Errorf("Update(%q) error = nil, want an error", id)
		}
		if err := c.Voices.Delete(ctx, id); err == nil {
			t.Errorf("Delete(%q) error = nil, want an error", id)
		}
		if got := paths(); len(got) != 0 {
			t.Errorf("id %q: requests sent = %q, want none", id, got)
		}
	}
}

// Calls that took nil params before keep doing so.
func TestNilParamsStillAccepted(t *testing.T) {
	c, paths := pathRecordingServer(t)
	ctx := context.Background()

	if _, err := c.Account.GetCredits(ctx, nil); err != nil {
		t.Errorf("GetCredits(ctx, nil) error = %v", err)
	}
	if _, err := c.Voices.List(ctx, nil); err != nil {
		t.Errorf("Voices.List(ctx, nil) error = %v", err)
	}
	if _, err := c.ASR.Transcribe(ctx, []byte("a"), nil); err != nil {
		t.Errorf("ASR.Transcribe(ctx, audio, nil) error = %v", err)
	}
	if err := c.Voices.Update(ctx, "id", nil); err != nil {
		t.Errorf("Voices.Update(ctx, id, nil) error = %v", err)
	}
	if got := paths(); len(got) != 3 {
		t.Errorf("requests = %q, want 3 (Update with nil params sends none)", got)
	}
}
