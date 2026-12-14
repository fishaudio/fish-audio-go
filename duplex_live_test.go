package fishaudio

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestDuplex_Live runs one short session against the real API: about 5 s of
// session time. It runs only when FISH_LIVE_TESTS=1 and FISH_API_KEY are set.
func TestDuplex_Live(t *testing.T) {
	key := os.Getenv("FISH_API_KEY")
	if os.Getenv("FISH_LIVE_TESTS") != "1" || key == "" {
		t.Skip("set FISH_LIVE_TESTS=1 and FISH_API_KEY to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	audio := make(chan []byte) // a source that waits: the silence fill keeps the clock
	stream, err := NewClient(WithAPIKey(key)).Duplex.Converse(ctx, audio, &DuplexParams{
		Audio:     DuplexAudioConfig{Encoding: DuplexEncodingPCMS16LE, SampleRate: 16000},
		OwnSpeech: DuplexOwnSpeechQuiet,
	}, nil)
	if err != nil {
		t.Fatalf("Converse() error = %v", err)
	}
	defer func() { _ = stream.Close() }()

	if !stream.Next() {
		t.Fatalf("no event: %v", stream.Err())
	}
	started, ok := stream.Event().(*DuplexSessionStartedEvent)
	if !ok || started.SessionID == "" || started.Limits.MaxMessageBytes != 131072 || started.Audio.OutputSampleRate != 16000 {
		t.Fatalf("first event = %+v", stream.Event())
	}
	if err := stream.ReplyText("r1", "Hello there. ", nil); err != nil {
		t.Fatal(err)
	}
	if err := stream.ReplyText("r1", "", &DuplexReplyTextOptions{Last: true}); err != nil {
		t.Fatal(err)
	}

	var replyStarted, audioWithData bool
	var done *DuplexReplyDoneEvent
	for stream.Next() {
		switch e := stream.Event().(type) {
		case *DuplexReplyStartedEvent:
			replyStarted = true
		case *DuplexAudioEvent:
			audioWithData = audioWithData || len(e.Data) > 0
		case *DuplexReplyDoneEvent:
			done = e
			close(audio) // the end of the call
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("Err() = %v, want a normal end", err)
	}
	if !replyStarted || !audioWithData || done == nil || done.Status != "completed" || done.HeardText != "Hello there. " {
		t.Errorf("reply.started %v, audio %v, reply.done %+v", replyStarted, audioWithData, done)
	}
	t.Logf("session %s, trace %s", started.SessionID, stream.Header.Get("X-Fish-Trace-Id"))
}
