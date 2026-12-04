package fishaudio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A nil text channel never delivers text and is never closed, so the stream
// could never send its stop event. StreamWebSocket rejects it at once, as
// ASR.StreamWebSocket rejects a nil audio channel, and does not connect.
func TestTTSService_StreamWebSocket_NilTextChannel(t *testing.T) {
	var connects atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connects.Add(1)
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	type result struct {
		stream *WebSocketAudioStream
		err    error
	}
	done := make(chan result, 1)
	go func() {
		stream, err := client.TTS.StreamWebSocket(context.Background(), nil, nil, nil)
		if stream != nil {
			// What the caller would do today: read, and wait for ever.
			for stream.Next() {
			}
			err = stream.Err()
		}
		done <- result{stream, err}
	}()

	select {
	case r := <-done:
		if r.stream != nil {
			t.Errorf("StreamWebSocket() stream = %v, want nil", r.stream)
		}
		if r.err == nil || r.err.Error() != "fishaudio: text channel is nil" {
			t.Errorf("StreamWebSocket() error = %v, want %q", r.err, "fishaudio: text channel is nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StreamWebSocket with a nil text channel blocked: no audio, no error")
	}
	if n := connects.Load(); n != 0 {
		t.Errorf("server saw %d connections, want 0", n)
	}
}
