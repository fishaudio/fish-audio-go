package fishaudio

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

// largeMessageServer sends one audio message whose audio payload is size bytes
// (the MessagePack message around it is a few bytes larger), then finishes.
// It reads the client's start and stop messages first, so no client send is
// in progress when the client refuses the message.
func largeMessageServer(t *testing.T, size int) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for i := 0; i < 2; i++ {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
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

// collectWith reads the whole stream with opts and returns the audio that
// arrived and the error. It reads chunk by chunk, because Collect returns no
// audio when the stream ends with an error.
func collectWith(t *testing.T, client *Client, opts *WebSocketOptions) ([]byte, error) {
	t.Helper()
	text := make(chan string)
	close(text)
	stream, err := client.TTS.StreamWebSocket(context.Background(), text, nil, opts)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	defer func() { _ = stream.Close() }()
	var audio []byte
	for stream.Next() {
		audio = append(audio, stream.Bytes()...)
	}
	return audio, stream.Err()
}

// encodedSize is the size of the WebSocket message that carries payload bytes of audio.
func encodedSize(t *testing.T, payload int) int {
	t.Helper()
	data, err := msgpack.Marshal(wsResponse{Event: "audio", Audio: make([]byte, payload)})
	if err != nil {
		t.Fatal(err)
	}
	return len(data)
}

// mustReceive asserts the whole audio arrived and the stream ended without error.
func mustReceive(t *testing.T, label string, audio []byte, err error, want int) {
	t.Helper()
	if err != nil || len(audio) != want {
		t.Errorf("%s: received %d bytes, err %v; want %d bytes and no error", label, len(audio), err, want)
	}
}

// mustRefuse asserts the oversized message did not arrive and the stream
// ended with the read-limit error.
func mustRefuse(t *testing.T, label string, audio []byte, err error) {
	t.Helper()
	if len(audio) != 0 {
		t.Errorf("%s: received %d bytes, want the message refused", label, len(audio))
	}
	if !errors.Is(err, websocket.ErrReadLimit) {
		t.Errorf("%s: err = %v, want websocket.ErrReadLimit", label, err)
	}
}

const defaultLimit = 10 * 1024 * 1024

// A WebSocketOptions without MaxMessageSize gets the 10 MiB default, not "no
// limit": a message of exactly 10 MiB arrives, one byte more is refused, as
// with DefaultWebSocketOptions.
func TestStreamWebSocket_ZeroMaxMessageSizeUsesTheDefault(t *testing.T) {
	// The MessagePack overhead is the same for every payload of this size.
	atLimit := defaultLimit - (encodedSize(t, defaultLimit) - defaultLimit)
	if encodedSize(t, atLimit) != defaultLimit {
		t.Fatalf("payload %d encodes to %d bytes, want %d", atLimit, encodedSize(t, atLimit), defaultLimit)
	}

	for _, opts := range []struct {
		label string
		opts  func() *WebSocketOptions
	}{
		{"MaxMessageSize 0", func() *WebSocketOptions { return &WebSocketOptions{ReadBufferSize: 32 * 1024} }},
		{"empty WebSocketOptions", func() *WebSocketOptions { return &WebSocketOptions{} }},
		{"DefaultWebSocketOptions", DefaultWebSocketOptions},
		{"nil options", func() *WebSocketOptions { return nil }},
	} {
		audio, err := collectWith(t, largeMessageServer(t, atLimit), opts.opts())
		mustReceive(t, opts.label+", message of exactly 10 MiB", audio, err, atLimit)

		audio, err = collectWith(t, largeMessageServer(t, atLimit+1), opts.opts())
		mustRefuse(t, opts.label+", message one byte over 10 MiB", audio, err)
	}

	partial := &WebSocketOptions{ReadBufferSize: 32 * 1024}
	_, _ = collectWith(t, largeMessageServer(t, 16), partial)
	if partial.MaxMessageSize != 0 {
		t.Errorf("caller's options changed: MaxMessageSize = %d", partial.MaxMessageSize)
	}
}

// A negative limit means no limit.
func TestStreamWebSocket_NegativeMaxMessageSizeHasNoLimit(t *testing.T) {
	const size = 11 * 1024 * 1024
	audio, err := collectWith(t, largeMessageServer(t, size), &WebSocketOptions{MaxMessageSize: -1})
	mustReceive(t, "MaxMessageSize -1, 11 MiB", audio, err, size)
}

// An explicit limit still applies, and a message within the limit arrives.
func TestStreamWebSocket_ExplicitMaxMessageSize(t *testing.T) {
	client := largeMessageServer(t, 2048)
	audio, err := collectWith(t, client, &WebSocketOptions{MaxMessageSize: 1024})
	mustRefuse(t, "limit 1 KiB, 2 KiB payload", audio, err)
	audio, err = collectWith(t, client, &WebSocketOptions{MaxMessageSize: 4096})
	mustReceive(t, "limit 4 KiB, 2 KiB payload", audio, err, 2048)
}

func TestWebSocketOptions_ReadLimit(t *testing.T) {
	for _, tc := range []struct {
		maxMessageSize int64
		want           int64
	}{
		{0, defaultLimit},
		{-1, 0},
		{-defaultLimit, 0},
		{1, 1},
		{1024, 1024},
		{64 * 1024 * 1024, 64 * 1024 * 1024},
	} {
		opts := &WebSocketOptions{MaxMessageSize: tc.maxMessageSize}
		if got := opts.readLimit(); got != tc.want {
			t.Errorf("readLimit() with MaxMessageSize %d = %d, want %d", tc.maxMessageSize, got, tc.want)
		}
	}
	if got := DefaultWebSocketOptions().readLimit(); got != defaultLimit {
		t.Errorf("DefaultWebSocketOptions().readLimit() = %d, want %d", got, defaultLimit)
	}
}
