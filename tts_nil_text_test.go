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

	done := make(chan struct{})
	var (
		stream *WebSocketAudioStream
		err    error
	)
	go func() {
		defer close(done)
		stream, err = client.TTS.StreamWebSocket(context.Background(), nil, nil, nil)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StreamWebSocket with a nil text channel did not return")
	}
	if stream != nil {
		// Release the connection of a stream that should not exist, so the
		// failure does not leak it into later tests.
		_ = stream.Close()
		t.Error("StreamWebSocket() returned a stream, want nil")
	}
	if err == nil || err.Error() != "fishaudio: text channel is nil" {
		t.Errorf("StreamWebSocket() error = %v, want %q", err, "fishaudio: text channel is nil")
	}
	if n := connects.Load(); n != 0 {
		t.Errorf("server saw %d connections, want 0", n)
	}
}
