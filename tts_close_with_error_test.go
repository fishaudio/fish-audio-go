package fishaudio

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// audioThenWait sends one chunk of audio and then nothing, as the API does
// while it waits for more text.
func audioThenWait(conn *websocket.Conn) {
	_ = wsSend(conn, wsResponse{Event: "audio", Audio: []byte("audio_chunk")})
}

// A producer whose source fails ends the stream with that error: the caller
// gets it, not a normal finish with part of the audio.
func TestWebSocketAudioStream_CloseWithErrorReportsSourceFailure(t *testing.T) {
	client, clientGone := wsEndServer(t, audioThenWait)
	srcErr := errors.New("llm failed")

	textChan := make(chan string)
	stream, err := client.TTS.StreamWebSocket(context.Background(), textChan, nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	go func() {
		select {
		case textChan <- "Hello, ":
		case <-stream.Done():
			return
		}
		_ = stream.CloseWithError(srcErr)
	}()

	_, err = collectWithin(t, stream)
	if !errors.Is(err, srcErr) {
		t.Fatalf("Collect() error = %v, want the source's error", err)
	}
	if !errors.Is(stream.Err(), srcErr) {
		t.Errorf("Err() = %v, want the source's error", stream.Err())
	}
	if n, err := stream.Read(make([]byte, 8)); n != 0 || !errors.Is(err, srcErr) {
		t.Errorf("Read() = %d, %v, want 0 and the source's error", n, err)
	}
	requireClientGone(t, clientGone)
	requireNoStreamGoroutines(t, wsEndTimeout)
}

// Ending the stream with ctx, as the guide (docs/guide.md) shows: Next returns, and Err is
// ctx's cause.
func TestWebSocketAudioStream_CloseWithErrorOnContextCancel(t *testing.T) {
	client, _ := wsEndServer(t, audioThenWait)
	cause := errors.New("caller hung up")

	ctx, cancel := context.WithCancelCause(context.Background())
	textChan, stopText := activeTextChan("text")
	defer stopText()
	stream, err := client.TTS.StreamWebSocket(ctx, textChan, nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = stream.CloseWithError(context.Cause(ctx)) })
	defer stop()

	if !stream.Next() {
		t.Fatalf("Next() = false before cancel, Err() = %v", stream.Err())
	}
	cancel(cause)

	_, err = collectWithin(t, stream)
	if !errors.Is(err, cause) {
		t.Fatalf("Collect() error = %v, want ctx's cause", err)
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

// A result committed before CloseWithError stays the stream's result.
func TestWebSocketAudioStream_CloseWithErrorKeepsEarlierResult(t *testing.T) {
	late := errors.New("too late")

	t.Run("server error", func(t *testing.T) {
		client, _ := wsEndServer(t, func(conn *websocket.Conn) {
			_ = wsSend(conn, wsResponse{Event: "finish", Reason: "error"})
		})
		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		waitForEnd(t, stream)
		_ = stream.CloseWithError(late)
		var wsErr *WebSocketError
		if _, err := collectWithin(t, stream); !errors.As(err, &wsErr) || errors.Is(err, late) {
			t.Errorf("Collect() error = %v, want the server's error", err)
		}
		if err := stream.Err(); !errors.As(err, &wsErr) || errors.Is(err, late) {
			t.Errorf("Err() = %v, want the server's error", err)
		}
	})

	t.Run("normal finish", func(t *testing.T) {
		client, _ := wsEndServer(t, func(conn *websocket.Conn) {
			_ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"})
		})
		stream, err := client.TTS.StreamWebSocket(context.Background(), closedTextChan(), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		waitForEnd(t, stream)
		_ = stream.CloseWithError(late)
		if err := stream.Err(); err != nil {
			t.Errorf("Err() = %v, want nil: the stream had finished", err)
		}
		if n, err := stream.Read(make([]byte, 8)); n != 0 || err != io.EOF {
			t.Errorf("Read() = %d, %v, want 0 and io.EOF", n, err)
		}
	})

	t.Run("first CloseWithError", func(t *testing.T) {
		client, _ := wsEndServer(t, audioThenWait)
		stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		first := errors.New("first")
		_ = stream.CloseWithError(first)
		_ = stream.CloseWithError(late)
		_ = stream.Close()
		if err := stream.Err(); !errors.Is(err, first) {
			t.Errorf("Err() = %v, want the first error", err)
		}
	})
}

// CloseWithError(nil) is Close: the stream ends without an error.
func TestWebSocketAudioStream_CloseWithNilError(t *testing.T) {
	client, _ := wsEndServer(t, audioThenWait)
	stream, err := client.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	if err := stream.CloseWithError(nil); err != nil {
		t.Fatalf("CloseWithError(nil) = %v", err)
	}
	if stream.Next() {
		t.Error("Next() = true after CloseWithError(nil)")
	}
	if err := stream.Err(); err != nil {
		t.Errorf("Err() = %v, want nil", err)
	}
	requireNoStreamGoroutines(t, 0)
}

// Done closes on every way a stream ends, and not before. The server acts
// only after the test has seen Done open.
func TestWebSocketAudioStream_DoneOnEveryEnd(t *testing.T) {
	cases := map[string]struct {
		serve func(*websocket.Conn)
		end   func(*WebSocketAudioStream)
	}{
		"finish": {
			serve: func(conn *websocket.Conn) { _ = wsSend(conn, wsResponse{Event: "finish", Reason: "stop"}) },
			end:   func(*WebSocketAudioStream) {},
		},
		"server error": {
			serve: func(conn *websocket.Conn) { _ = wsSend(conn, wsResponse{Event: "error"}) },
			end:   func(*WebSocketAudioStream) {},
		},
		"connection dropped": {
			serve: func(conn *websocket.Conn) { _ = conn.UnderlyingConn().Close() },
			end:   func(*WebSocketAudioStream) {},
		},
		"Close": {
			serve: audioThenWait,
			end:   func(s *WebSocketAudioStream) { _ = s.Close() },
		},
		"CloseWithError": {
			serve: audioThenWait,
			end:   func(s *WebSocketAudioStream) { _ = s.CloseWithError(errors.New("x")) },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			gate := make(chan struct{})
			client, _ := wsEndServer(t, func(conn *websocket.Conn) {
				<-gate
				tc.serve(conn)
			})
			textChan, stopText := activeTextChan("text")
			defer stopText()
			stream, err := client.TTS.StreamWebSocket(context.Background(), textChan, nil, nil)
			if err != nil {
				t.Fatalf("StreamWebSocket() error = %v", err)
			}
			defer func() { _ = stream.Close() }()
			select {
			case <-stream.Done():
				t.Fatal("Done closed before the stream ended")
			case <-time.After(10 * time.Millisecond):
			}
			close(gate)
			tc.end(stream)
			select {
			case <-stream.Done():
			case <-time.After(wsEndTimeout):
				t.Fatal("Done not closed after the stream ended")
			}
		})
	}
}

// Once Done is closed the SDK takes nothing more from the text channel. The
// server ends each stream at a different moment while a producer keeps
// offering text.
func TestWebSocketAudioStream_DoneMeansChannelReleased(t *testing.T) {
	client, _ := wsEndServer(t, func(conn *websocket.Conn) {
		_ = wsSend(conn, wsResponse{Event: "error"})
	})
	for i := 0; i < raceRuns; i++ {
		textChan := make(chan string)
		stream, err := client.TTS.StreamWebSocket(context.Background(), textChan, nil, nil)
		if err != nil {
			t.Fatalf("StreamWebSocket() error = %v", err)
		}
		// Offer text until Done, as a producer does.
		for done := false; !done; {
			select {
			case textChan <- "text":
			case <-stream.Done():
				done = true
			}
		}
		// Give the SDK time to take one more item, if it still could.
		select {
		case textChan <- "text":
			t.Fatalf("stream %d: the SDK took text after Done was closed", i)
		case <-time.After(time.Millisecond):
		}
		_ = stream.Close()
	}
	requireNoStreamGoroutines(t, wsEndTimeout)
}

// A stream without a session (the zero value) is done.
func TestWebSocketAudioStream_DoneOnZeroValue(t *testing.T) {
	var s WebSocketAudioStream
	select {
	case <-s.Done():
	default:
		t.Error("Done() of a zero WebSocketAudioStream is not closed")
	}
	if err := s.CloseWithError(errors.New("x")); err != nil {
		t.Errorf("CloseWithError() = %v", err)
	}
}
