package fishaudio

import (
	"context"
	"reflect"
	"testing"
)

func float64Ptr(v float64) *float64 { return &v }

// Results.SpeakerTurns is sent in config and Configure, and the speaker_turns
// lists of draft, eager_end_of_turn and committed arrive typed. What the
// server leaves out stays nil, not 0; a zero start or confidence stays 0, and
// a returning speaker (speaker:0 spoke in an earlier turn) has New false.
func TestASRRealtime_SpeakerTurns(t *testing.T) {
	asrTestDeadline(t)
	const text = "<|speaker:0|> Hi. <|speaker:1|> Hello."
	messages := []msg{
		{"type": "draft", "turn_index": 0, "text": text, "settled_text": "",
			"speaker_turns": []msg{{"speaker": "speaker:0", "confidence": 0.91, "new": false}, {"speaker": "speaker:1", "new": true}}},
		{"type": "eager_end_of_turn", "turn_index": 0, "text": text,
			"speaker_turns": []msg{{"speaker": "speaker:0", "text": "Hi.", "confidence": 0.0, "new": false}, {"speaker": "speaker:1", "text": "Hello.", "new": true}}},
		{"type": "committed", "turn_index": 0, "text": text, "reason": "eot", "user_turn": true,
			"speaker_turns": []msg{{"speaker": "speaker:0", "text": "Hi.", "start": 0.0, "end": 0.62, "confidence": 0.753, "new": false}, {"speaker": "speaker:1", "text": "Hello.", "new": true}}},
		// Nonzero, distinct timings and confidence.
		{"type": "committed", "turn_index": 1, "text": "<|speaker:1|> Okay.", "reason": "eot", "user_turn": true,
			"speaker_turns": []msg{{"speaker": "speaker:1", "text": "Okay.", "start": 1.125, "end": 1.875, "confidence": 0.5, "new": false}}},
		// Text without speaker tags: an empty list, which is not nil.
		{"type": "committed", "turn_index": 2, "text": "Okay.", "reason": "eot", "user_turn": true, "speaker_turns": []msg{}},
		// Not requested, or diarize off: no list.
		{"type": "committed", "turn_index": 3, "text": "Okay.", "reason": "eot", "user_turn": true},
	}
	sent := make(chan msg, 3)
	f := newFakeASRServer(t, func(c *fakeASRConn) {
		config := c.start()
		if config == nil {
			return
		}
		sent <- normalize(config["results"])
		for {
			m, _, ok := c.recv()
			if !ok {
				return
			}
			switch m["type"] {
			case "configure":
				sent <- normalize(m["results"])
			case "audio_done":
				for _, m := range messages {
					c.send(m)
				}
				c.done()
				return
			}
		}
	})

	audio := make(chan []byte)
	stream := mustStream(t, f, context.Background(), audio, &ASRRealtimeParams{
		Model: ASRModelTranscribeStream1, Results: &ASRResults{SpeakerTurns: Bool(false)},
	})
	for _, on := range []bool{true, false} {
		if err := stream.Configure(&ASRConfigureParams{Results: &ASRResults{SpeakerTurns: Bool(on)}}); err != nil {
			t.Fatalf("Configure() error = %v", err)
		}
	}
	close(audio)
	events := collect(t, stream)
	if err := stream.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	for _, want := range []msg{{"speaker_turns": false}, {"speaker_turns": true}, {"speaker_turns": false}} {
		if got := <-sent; !reflect.DeepEqual(got, want) {
			t.Errorf("results sent = %v, want %v", got, want)
		}
	}

	want := []ASREvent{
		&ASRDraftEvent{Seq: 1, Text: text, SpeakerTurns: []ASRDraftSpeakerTurn{
			{Speaker: "speaker:0", Confidence: float64Ptr(0.91)},
			{Speaker: "speaker:1", New: true},
		}},
		&ASREagerEndOfTurnEvent{Seq: 2, Text: text, SpeakerTurns: []ASREagerSpeakerTurn{
			{Speaker: "speaker:0", Text: "Hi.", Confidence: float64Ptr(0)},
			{Speaker: "speaker:1", Text: "Hello.", New: true},
		}},
		&ASRCommittedEvent{Seq: 3, Text: text, Reason: "eot", UserTurn: true, SpeakerTurns: []ASRCommittedSpeakerTurn{
			{Speaker: "speaker:0", Text: "Hi.", Start: float64Ptr(0), End: float64Ptr(0.62), Confidence: float64Ptr(0.753)},
			{Speaker: "speaker:1", Text: "Hello.", New: true},
		}},
		&ASRCommittedEvent{Seq: 4, TurnIndex: 1, Text: "<|speaker:1|> Okay.", Reason: "eot", UserTurn: true, SpeakerTurns: []ASRCommittedSpeakerTurn{
			{Speaker: "speaker:1", Text: "Okay.", Start: float64Ptr(1.125), End: float64Ptr(1.875), Confidence: float64Ptr(0.5)},
		}},
		&ASRCommittedEvent{Seq: 5, TurnIndex: 2, Text: "Okay.", Reason: "eot", UserTurn: true, SpeakerTurns: []ASRCommittedSpeakerTurn{}},
		&ASRCommittedEvent{Seq: 6, TurnIndex: 3, Text: "Okay.", Reason: "eot", UserTurn: true},
	}
	if len(events) != len(want)+2 {
		t.Fatalf("got %d events (%v), want %d", len(events), eventTypes(events), len(want)+2)
	}
	for i, w := range want {
		if got := events[i+1]; !reflect.DeepEqual(got, w) {
			t.Errorf("event %d =\n %+v\nwant\n %+v", i+1, got, w)
		}
	}
}
