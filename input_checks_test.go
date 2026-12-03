package fishaudio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// pathRecordingServer answers every request with a JSON object holding only
// an _id, and records the escaped path of each.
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
		_, _ = w.Write([]byte(`{"_id":"recorded"}`))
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

// Every ID that keeps to the voice route is sent, path-escaped; the API
// decides whether it exists.
func TestVoices_IDsAreSentEscaped(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ id, path string }{
		{"0123456789abcdef0123456789abcdef", "/model/0123456789abcdef0123456789abcdef"}, // the form the API issues
		{"demo.v2", "/model/demo.v2"},
		{"...", "/model/..."},
		{"a?b", "/model/a%3Fb"},
		{"a#b", "/model/a%23b"},
		{"a%2Fb", "/model/a%252Fb"},
		{`a\b`, "/model/a%5Cb"},
		{"a b", "/model/a%20b"},
		{"a\nb", "/model/a%0Ab"},
		{"é", "/model/%C3%A9"},
		{strings.Repeat("a", 300), "/model/" + strings.Repeat("a", 300)},
	} {
		c, paths := pathRecordingServer(t)
		if _, err := c.Voices.Get(ctx, tc.id); err != nil {
			t.Errorf("Get(%q) error = %v", tc.id, err)
		}
		if err := c.Voices.Update(ctx, tc.id, &UpdateVoiceParams{Title: "t"}); err != nil {
			t.Errorf("Update(%q) error = %v", tc.id, err)
		}
		if err := c.Voices.Delete(ctx, tc.id); err != nil {
			t.Errorf("Delete(%q) error = %v", tc.id, err)
		}
		if got := paths(); len(got) != 3 || got[0] != tc.path || got[1] != tc.path || got[2] != tc.path {
			t.Errorf("id %q: paths = %q, want %q three times", tc.id, got, tc.path)
		}
	}
}

// An ID that would reach another route is an error that names the problem
// and the length, not the ID, and no request is sent.
func TestVoices_RouteChangingIDSendsNothing(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ id, problem string }{
		{"", "empty"},
		{".", `"." or ".."`},
		{"..", `"." or ".."`},
		{"a/b", `"/"`},
		{"../wallet/self/api-credit", `"/"`},
		{"secret-" + strings.Repeat("x", 1<<20) + "/", `"/"`},
	} {
		c, paths := pathRecordingServer(t)
		_, getErr := c.Voices.Get(ctx, tc.id)
		updateErr := c.Voices.Update(ctx, tc.id, &UpdateVoiceParams{Title: "t"})
		deleteErr := c.Voices.Delete(ctx, tc.id)
		for name, err := range map[string]error{"Get": getErr, "Update": updateErr, "Delete": deleteErr} {
			if err == nil {
				t.Errorf("%s(%.20q) error = nil, want an error", name, tc.id)
				continue
			}
			// The error names the problem, is short, and does not quote an
			// ID longer than the dots it names.
			msg := err.Error()
			if !strings.Contains(msg, "voice ID") || !strings.Contains(msg, tc.problem) {
				t.Errorf("%s(%.20q) error = %.200q, want it to name the voice ID and %s", name, tc.id, msg, tc.problem)
			}
			if len(msg) > 200 {
				t.Errorf("%s(%.20q) error is %d bytes, want a short one", name, tc.id, len(msg))
			}
			if len(tc.id) > 2 && strings.Contains(msg, tc.id) {
				t.Errorf("%s(%.20q) error = %.200q quotes the ID", name, tc.id, msg)
			}
		}
		if got := paths(); len(got) != 0 {
			t.Errorf("id %.20q: requests sent = %q, want none", tc.id, got)
		}
	}
}

// Get of an ID that names another operation of the API, whose answer is
// not a voice (here shaped like the API's GET /model/web, a page of voices),
// is an error that does not quote the response, not an empty Voice.
func TestVoices_GetOfAResponseThatIsNotAVoice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"total":1,"has_more":false,"items":[{"_id":"secret-voice-in-body","title":"t"}]}`))
	}))
	t.Cleanup(server.Close)
	c := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	voice, err := c.Voices.Get(context.Background(), "web")
	if err == nil {
		t.Fatalf("Get() = %+v, nil; want an error", voice)
	}
	if voice != nil {
		t.Errorf("Get() voice = %+v, want nil", voice)
	}
	msg := err.Error()
	if !strings.Contains(msg, "_id") || !strings.Contains(msg, "another API endpoint") {
		t.Errorf("Get() error = %q, want it to say the response has no _id and the ID may name another endpoint", msg)
	}
	if strings.Contains(msg, "secret-voice-in-body") || strings.Contains(msg, "items") {
		t.Errorf("Get() error = %q quotes the response", msg)
	}
	if len(msg) > 200 {
		t.Errorf("Get() error is %d bytes, want a short one", len(msg))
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
