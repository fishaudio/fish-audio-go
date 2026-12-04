package fishaudio

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// resetAfterUpgradeServer completes the WebSocket upgrade and then resets the
// TCP connection at once, as a proxy or server that drops the connection right
// after accepting it does. The client's first write, the TTS start event or
// the ASR config, then fails, unless the client writes before the reset
// arrives; then its first read fails instead.
func resetAfterUpgradeServer(t *testing.T) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		if tcp, ok := conn.NetConn().(*net.TCPConn); ok {
			_ = tcp.SetLinger(0)
		}
		_ = conn.Close()
	}))
	t.Cleanup(server.Close)
	return NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
}

// startSendAttempts bounds the tries for the reset to arrive before the first
// write. On loopback it arrives first nearly every time.
const startSendAttempts = 50

func TestTTSService_StreamWebSocket_StartEventSendFailsIsWebSocketError(t *testing.T) {
	client := resetAfterUpgradeServer(t)
	for i := 0; i < startSendAttempts; i++ {
		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err == nil {
			// The start event was written before the reset arrived: the
			// stream fails on its first read instead.
			if _, err := collectWithin(t, stream); err == nil {
				t.Fatal("Collect() error = nil on a connection that was reset")
			}
			continue
		}
		if stream != nil {
			t.Fatalf("StreamWebSocket() stream = %v with error %v, want nil", stream, err)
		}
		requireWrapped(t, err, "failed to send start event")
		var opErr *net.OpError
		if !errors.As(err, &opErr) {
			t.Errorf("errors.As(*net.OpError) = false for %v", err)
		}
		requireNoStreamGoroutines(t, wsEndTimeout)
		return
	}
	t.Skipf("the start event was written before the reset arrived in all %d attempts", startSendAttempts)
}

// Realtime ASR's config is its first write, as the start event is for TTS:
// the same failure gives the same type and the same kind of text.
func TestASRService_StreamWebSocket_ConfigSendFailsIsWebSocketError(t *testing.T) {
	client := resetAfterUpgradeServer(t)
	for i := 0; i < startSendAttempts; i++ {
		_, err := client.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, nil)
		if err == nil {
			t.Fatal("ASR StreamWebSocket() error = nil on a connection that was reset")
		}
		if !strings.HasPrefix(err.Error(), "failed to send config: ") {
			// The config was written before the reset arrived: the session
			// failed on its first read instead.
			continue
		}
		requireWrapped(t, err, "failed to send config")
		var opErr *net.OpError
		if !errors.As(err, &opErr) {
			t.Errorf("errors.As(*net.OpError) = false for %v", err)
		}
		return
	}
	t.Skipf("the config was written before the reset arrived in all %d attempts", startSendAttempts)
}
