package fishaudio

import (
	"context"
	"testing"
)

// The stream keeps the handshake response headers, also after it has ended.
func TestASRRealtime_HeaderFromHandshake(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeASRServer(t, func(c *fakeASRConn) {
		if c.start() != nil {
			c.serve2()
		}
	})
	audio := make(chan []byte)
	stream := mustStream(t, f, context.Background(), audio, nil)
	if got := stream.Header.Get("x-fish-trace-id"); got != fakeASRTraceID {
		t.Errorf("Header x-fish-trace-id = %q, want %q", got, fakeASRTraceID)
	}
	close(audio)
	for stream.Next() {
	}
	_ = stream.Close()
	if got := stream.Header.Get("x-fish-trace-id"); got != fakeASRTraceID {
		t.Errorf("after the end: Header x-fish-trace-id = %q, want %q", got, fakeASRTraceID)
	}
}
