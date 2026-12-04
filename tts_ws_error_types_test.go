package fishaudio

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/gorilla/websocket"
)

// refusedBaseURL is the address of a TCP port that nothing listens on.
func refusedBaseURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return "http://" + addr
}

// requireWrapped checks that err is a *WebSocketError around the error the SDK
// returned before it was one: the same text, and every errors.As and
// errors.Is that matched before still matches.
func requireWrapped(t *testing.T, err error, wantPrefix string) {
	t.Helper()
	wsErr, ok := err.(*WebSocketError)
	if !ok {
		t.Fatalf("error = %T %v, want a *WebSocketError", err, err)
	}
	if wsErr.Err == nil {
		t.Fatalf("WebSocketError.Err = nil, want the underlying error")
	}
	if want := wantPrefix + ": " + wsErr.Err.Error(); err.Error() != want {
		t.Errorf("Error() = %q, want %q (the text of the error before it was wrapped)", err.Error(), want)
	}
	if errors.Unwrap(err) != wsErr.Err {
		t.Errorf("Unwrap() = %v, want the underlying error %v", errors.Unwrap(err), wsErr.Err)
	}
}

func TestTTSService_StreamWebSocket_RefusedConnectionIsWebSocketError(t *testing.T) {
	baseURL := refusedBaseURL(t)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(baseURL))

	_, ttsErr := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if ttsErr == nil {
		t.Fatal("StreamWebSocket() error = nil, want the dial error")
	}
	requireWrapped(t, ttsErr, "websocket dial failed")

	// Code written against the error as it was keeps working.
	var opErr *net.OpError
	if !errors.As(ttsErr, &opErr) {
		t.Errorf("errors.As(*net.OpError) = false for %v", ttsErr)
	}
	if !errors.Is(ttsErr, syscall.ECONNREFUSED) {
		t.Errorf("errors.Is(ECONNREFUSED) = false for %v", ttsErr)
	}

	// Realtime ASR reports the same failure with the same type and text.
	_, asrErr := client.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, nil)
	if asrErr == nil {
		t.Fatal("ASR StreamWebSocket() error = nil, want the dial error")
	}
	if reflect.TypeOf(ttsErr) != reflect.TypeOf(asrErr) {
		t.Errorf("TTS error type %T, ASR error type %T: want the same", ttsErr, asrErr)
	}
	if ttsErr.Error() != asrErr.Error() {
		t.Errorf("TTS error %q, ASR error %q: want the same text", ttsErr, asrErr)
	}
}

func TestTTSService_StreamWebSocket_HandshakeNotUpgradedIsWebSocketError(t *testing.T) {
	// A proxy or server that answers the upgrade with a plain 200.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hello"))
	}))
	defer server.Close()
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	_, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if err == nil {
		t.Fatal("StreamWebSocket() error = nil, want the handshake error")
	}
	requireWrapped(t, err, "websocket dial failed")
	if !errors.Is(err, websocket.ErrBadHandshake) {
		t.Errorf("errors.Is(websocket.ErrBadHandshake) = false for %v", err)
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		t.Errorf("errors.As(*APIError) = true for %v: a 200 is not an API error", err)
	}
}

func TestWebSocketStream_FailedSendIsWebSocketError(t *testing.T) {
	tests := []struct {
		name   string
		text   func() chan string
		prefix string
	}{
		{"text", func() chan string { return oneText("hello") }, "failed to send text"},
		{"stop event", closedTextChan, "failed to send stop event"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, _ := wsEndServer(t, func(conn *websocket.Conn) {})
			textChan := make(chan string)
			stream, netConn := startStreamWithFailingWrites(t, client, textChan)
			netConn.fail.Store(true)
			go func() {
				source := tt.text()
				for text := range source {
					textChan <- text
					if len(source) == 0 {
						return
					}
				}
				close(textChan)
			}()

			_, err := collectWithin(t, stream)
			if err == nil {
				t.Fatal("Collect() error = nil, want the send error")
			}
			requireWrapped(t, err, tt.prefix)
			var opErr *net.OpError
			if !errors.As(err, &opErr) {
				t.Errorf("errors.As(*net.OpError) = false for %v", err)
			}
			if !errors.Is(err, syscall.EPIPE) {
				t.Errorf("errors.Is(EPIPE) = false for %v", err)
			}
			requireNoStreamGoroutines(t, wsEndTimeout)
		})
	}
}

func TestTTSService_StreamWebSocket_UndecodableMessageIsWebSocketError(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte{0xc1}) // not MessagePack
	})
	stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	_, err = collectWithin(t, stream)
	if err == nil {
		t.Fatal("Collect() error = nil, want the decode error")
	}
	requireWrapped(t, err, "failed to decode response")
	requireNoStreamGoroutines(t, wsEndTimeout)
}

// The connection's own read error is deliberately not wrapped (see the
// WebSocketError doc): gorilla's websocket.IsCloseError and
// IsUnexpectedCloseError check the error's type directly, so a wrapper would
// make them return false on code that uses them today.
func TestTTSService_StreamWebSocket_ConnectionEndStaysTheConnectionsError(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = conn.WriteMessage(websocket.CloseMessage, []byte{})
	})
	stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	_, err = collectWithin(t, stream)
	if !websocket.IsCloseError(err, websocket.CloseNoStatusReceived) {
		t.Errorf("Collect() error = %T %v, want the connection's *websocket.CloseError 1005", err, err)
	}
	if strings.Contains(err.Error(), ": websocket:") {
		t.Errorf("Collect() error = %q, want it unwrapped", err)
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}
