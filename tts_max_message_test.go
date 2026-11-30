package fishaudio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

// largeMessageServer sends one audio message of size bytes, then finishes.
func largeMessageServer(t *testing.T, size int) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		for _, msg := range []wsResponse{{Event: "audio", Audio: make([]byte, size)}, {Event: "finish", Reason: "stop"}} {
			data, _ := msgpack.Marshal(msg)
			if err := conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
				return
			}
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return NewClient(WithAPIKey("k"), WithBaseURL(server.URL))
}

func collectWith(t *testing.T, client *Client, opts *WebSocketOptions) []byte {
	t.Helper()
	text := make(chan string)
	close(text)
	stream, err := client.TTS.StreamWebSocket(context.Background(), text, nil, opts)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	audio, _ := stream.Collect() // a read-limit error may be lost in this version; check the audio
	return audio
}

// A WebSocketOptions without MaxMessageSize gets the 10 MiB default, not "no
// limit": an 11 MiB message is refused, as with DefaultWebSocketOptions.
func TestStreamWebSocket_ZeroMaxMessageSizeUsesTheDefault(t *testing.T) {
	const size = 11 * 1024 * 1024
	client := largeMessageServer(t, size)

	partial := &WebSocketOptions{ReadBufferSize: 32 * 1024}
	if got := len(collectWith(t, client, partial)); got != 0 {
		t.Errorf("MaxMessageSize 0: received %d bytes, want the 11 MiB message refused", got)
	}
	if got := len(collectWith(t, client, DefaultWebSocketOptions())); got != 0 {
		t.Errorf("default options: received %d bytes, want the 11 MiB message refused", got)
	}
	if partial.MaxMessageSize != 0 {
		t.Errorf("caller's options changed: MaxMessageSize = %d", partial.MaxMessageSize)
	}
}

// An explicit limit still applies, and a message within the limit arrives.
func TestStreamWebSocket_ExplicitMaxMessageSize(t *testing.T) {
	client := largeMessageServer(t, 2048)
	if got := len(collectWith(t, client, &WebSocketOptions{MaxMessageSize: 1024})); got != 0 {
		t.Errorf("limit 1 KiB: received %d bytes, want the 2 KiB message refused", got)
	}
	if got := len(collectWith(t, client, &WebSocketOptions{MaxMessageSize: 4096})); got != 2048 {
		t.Errorf("limit 4 KiB: received %d bytes, want 2048", got)
	}
}
