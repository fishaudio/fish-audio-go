package fishaudio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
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

// IDs the API's rule allows are sent as they are.
func TestVoices_ValidIDsAreSent(t *testing.T) {
	ctx := context.Background()
	for _, id := range []string{
		"0123456789abcdef0123456789abcdef", // the form the API issues
		"ABCdef_-9",
		strings.Repeat("a", 128),
	} {
		c, paths := pathRecordingServer(t)
		if _, err := c.Voices.Get(ctx, id); err != nil {
			t.Errorf("Get(%q) error = %v", id, err)
		}
		if err := c.Voices.Update(ctx, id, &UpdateVoiceParams{Title: "t"}); err != nil {
			t.Errorf("Update(%q) error = %v", id, err)
		}
		if err := c.Voices.Delete(ctx, id); err != nil {
			t.Errorf("Delete(%q) error = %v", id, err)
		}
		want := "/model/" + id
		if got := paths(); len(got) != 3 || got[0] != want || got[1] != want || got[2] != want {
			t.Errorf("paths = %q, want %q three times", got, want)
		}
	}
}

// An ID outside the API's rule is an error, and no request is sent.
func TestVoices_InvalidIDSendsNothing(t *testing.T) {
	ctx := context.Background()
	for _, id := range []string{
		"", ".", "..", "a/b", "../wallet/self/api-credit", `a\b`, "a?b", "a#b",
		"a%2Fb", "a.b", "a b", "é", strings.Repeat("a", 129),
	} {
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

// Update refuses a bad ID before it builds the request body, so a large
// cover image is not copied first.
func TestVoices_UpdateRefusesIDBeforeBuildingBody(t *testing.T) {
	c, _ := pathRecordingServer(t)
	cover := make([]byte, 8<<20)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	err := c.Voices.Update(context.Background(), "a/b", &UpdateVoiceParams{CoverImage: cover})
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("Update error = nil, want an error")
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 {
		t.Errorf("Update allocated %d bytes before refusing the ID, want < 1 MiB", grew)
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
