package fishaudio

import (
	"errors"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

// largeASRMessage is a committed event whose text is n bytes, with the seq it
// gets as the first message after session_started.
func largeASRMessage(n int) msg {
	return msg{"type": "committed", "turn_index": 0, "text": strings.Repeat("a", n),
		"audio_start_ms": 0, "audio_end_ms": 0, "reason": "eot",
		"degraded": false, "user_turn": true, "turn_kind": "user", "seq": 1}
}

// encodedASRSize is the size of the WebSocket message that carries
// largeASRMessage(n).
func encodedASRSize(t *testing.T, n int) int {
	t.Helper()
	data, err := msgpack.Marshal(largeASRMessage(n))
	if err != nil {
		t.Fatal(err)
	}
	return len(data)
}

// largeASRServer starts a session, sends one committed event with n bytes of
// text, then ends the session normally.
func largeASRServer(t *testing.T, n int) *fakeASRServer {
	t.Helper()
	return newFakeASRServer(t, func(c *fakeASRConn) {
		if c.start() == nil {
			return
		}
		if !c.send(largeASRMessage(n)) {
			return
		}
		c.done()
	})
}

// readASRText reads the whole session with opts and returns the length of the
// committed text it received (-1 if none) and the session's error.
func readASRText(t *testing.T, n int, opts *WebSocketOptions) (int, error) {
	t.Helper()
	stream := mustStreamWith(t, largeASRServer(t, n), opts)
	got := -1
	for stream.Next() {
		if e, ok := stream.Event().(*ASRCommittedEvent); ok {
			got = len(e.Text)
		}
	}
	return got, stream.Err()
}

// A realtime session reads with the same limit as the TTS stream: MaxMessageSize
// 0, nil options and DefaultWebSocketOptions all give 10 MiB. A message of
// exactly 10 MiB arrives; one byte more ends the session with
// websocket.ErrReadLimit.
func TestASRRealtime_ZeroMaxMessageSizeUsesTheDefault(t *testing.T) {
	asrTestDeadline(t)
	// The MessagePack overhead is the same for every text of this size.
	const probe = defaultMaxMessageSize - 1024
	atLimit := defaultMaxMessageSize - (encodedASRSize(t, probe) - probe)
	if got := encodedASRSize(t, atLimit); got != defaultMaxMessageSize {
		t.Fatalf("text of %d bytes encodes to %d bytes, want %d", atLimit, got, defaultMaxMessageSize)
	}

	for _, tc := range []struct {
		label string
		opts  func() *WebSocketOptions
	}{
		{"MaxMessageSize 0", func() *WebSocketOptions { return &WebSocketOptions{ReadBufferSize: 32 * 1024} }},
		{"DefaultWebSocketOptions", DefaultWebSocketOptions},
		{"nil options", func() *WebSocketOptions { return nil }},
	} {
		got, err := readASRText(t, atLimit, tc.opts())
		if err != nil || got != atLimit {
			t.Errorf("%s, message of exactly 10 MiB: received %d bytes, err %v; want %d bytes and no error",
				tc.label, got, err, atLimit)
		}

		got, err = readASRText(t, atLimit+1, tc.opts())
		if got != -1 {
			t.Errorf("%s, message one byte over 10 MiB: received %d bytes, want it refused", tc.label, got)
		}
		if !errors.Is(err, websocket.ErrReadLimit) {
			t.Errorf("%s, message one byte over 10 MiB: err = %v, want websocket.ErrReadLimit", tc.label, err)
		}
	}
}

// A MaxMessageSize that is set is the limit; a negative one means no limit.
func TestASRRealtime_ExplicitMaxMessageSize(t *testing.T) {
	asrTestDeadline(t)
	const text = 2048
	got, err := readASRText(t, text, &WebSocketOptions{MaxMessageSize: 1024})
	if got != -1 || !errors.Is(err, websocket.ErrReadLimit) {
		t.Errorf("limit 1 KiB, 2 KiB text: received %d bytes, err %v; want it refused with websocket.ErrReadLimit", got, err)
	}

	got, err = readASRText(t, text, &WebSocketOptions{MaxMessageSize: 4096})
	if err != nil || got != text {
		t.Errorf("limit 4 KiB, 2 KiB text: received %d bytes, err %v; want %d bytes and no error", got, err, text)
	}

	const large = defaultMaxMessageSize + 1024*1024
	got, err = readASRText(t, large, &WebSocketOptions{MaxMessageSize: -1})
	if err != nil || got != large {
		t.Errorf("MaxMessageSize -1, 11 MiB text: received %d bytes, err %v; want %d bytes and no error", got, err, large)
	}
}
