package fishaudio

import (
	"context"
	"reflect"
	"testing"
)

func float64Ptr(v float64) *float64 { return &v }

// Results.SpeakerTurns is sent in config and Configure, and the speaker_turns
// lists of draft, eager_end_of_turn and committed arrive typed. What the
// server leaves out stays nil, not 0; a zero start or confidence stays 0.
// Turn 1: speaker:0 spoke in turn 0 (New false), speaker:1 first appears in
// the draft (New true there only). Turn 2: speaker:2 first appears in the
// eager event. Turn 3: empty lists. Turn 4: no list.
func TestASRRealtime_SpeakerTurns(t *testing.T) {
	asrTestDeadline(t)
	const text = "<|speaker:0|> Hi. <|speaker:1|> Hello."
	const text2 = "<|speaker:2|> Okay."
	messages := []msg{
		{"type": "draft", "turn_index": 1, "text": text, "settled_text": "",
			"speaker_turns": []msg{{"speaker": "speaker:0", "confidence": 0.0, "new": false}, {"speaker": "speaker:1", "confidence": 0.91, "new": true}}},
		{"type": "eager_end_of_turn", "turn_index": 1, "text": text,
			"speaker_turns": []msg{{"speaker": "speaker:0", "text": "Hi.", "confidence": 0.0, "new": false}, {"speaker": "speaker:1", "text": "Hello.", "confidence": 0.91, "new": false}}},
		{"type": "committed", "turn_index": 1, "text": text, "reason": "eot", "user_turn": true,
			"speaker_turns": []msg{
				{"speaker": "speaker:0", "text": "Hi.", "start": 0.0, "end": 0.62, "confidence": 0.0, "new": false},
				{"speaker": "speaker:1", "text": "Hello.", "start": 1.125, "end": 1.875, "confidence": 0.91, "new": false}}},
		{"type": "eager_end_of_turn", "turn_index": 2, "text": text2,
			"speaker_turns": []msg{{"speaker": "speaker:2", "text": "Okay.", "new": true}}},
		// Timed but not scored.
		{"type": "committed", "turn_index": 2, "text": text2, "reason": "eot", "user_turn": true,
			"speaker_turns": []msg{{"speaker": "speaker:2", "text": "Okay.", "start": 2.5, "end": 2.75, "new": true}}},
		// Text without speaker tags: an empty list, which is not nil.
		{"type": "draft", "turn_index": 3, "text": "Okay.", "settled_text": "", "speaker_turns": []msg{}},
		{"type": "eager_end_of_turn", "turn_index": 3, "text": "Okay.", "speaker_turns": []msg{}},
		{"type": "committed", "turn_index": 3, "text": "Okay.", "reason": "eot", "user_turn": true, "speaker_turns": []msg{}},
		// Not requested, or diarize off: no list.
		{"type": "committed", "turn_index": 4, "text": "Okay.", "reason": "eot", "user_turn": true},
		// Turn 5: neither scored nor timed.
		{"type": "draft", "turn_index": 5, "text": "<|speaker:0|> Bye.", "settled_text": "",
			"speaker_turns": []msg{{"speaker": "speaker:0", "new": false}}},
		{"type": "committed", "turn_index": 5, "text": "<|speaker:0|> Bye.", "reason": "eot", "user_turn": true,
			"speaker_turns": []msg{{"speaker": "speaker:0", "text": "Bye.", "new": false}}},
	}
	sent := make(chan msg, 4)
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
	for _, results := range []*ASRResults{
		{SpeakerTurns: Bool(true)},
		{SpeakerTurns: Bool(false)},
		{Diarize: Bool(false), SpeakerTurns: Bool(true)},
	} {
		if err := stream.Configure(&ASRConfigureParams{Results: results}); err != nil {
			t.Fatalf("Configure() error = %v", err)
		}
	}
	close(audio)
	events := collect(t, stream)
	if err := stream.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	for _, want := range []msg{{"speaker_turns": false}, {"speaker_turns": true}, {"speaker_turns": false},
		{"diarize": false, "speaker_turns": true}} {
		if got := <-sent; !reflect.DeepEqual(got, want) {
			t.Errorf("results sent = %v, want %v", got, want)
		}
	}

	want := []ASREvent{
		&ASRDraftEvent{Seq: 1, TurnIndex: 1, Text: text, SpeakerTurns: []ASRDraftSpeakerTurn{
			{Speaker: "speaker:0", Confidence: float64Ptr(0)},
			{Speaker: "speaker:1", Confidence: float64Ptr(0.91), New: true},
		}},
		&ASREagerEndOfTurnEvent{Seq: 2, TurnIndex: 1, Text: text, SpeakerTurns: []ASREagerSpeakerTurn{
			{Speaker: "speaker:0", Text: "Hi.", Confidence: float64Ptr(0)},
			{Speaker: "speaker:1", Text: "Hello.", Confidence: float64Ptr(0.91)},
		}},
		&ASRCommittedEvent{Seq: 3, TurnIndex: 1, Text: text, Reason: "eot", UserTurn: true, SpeakerTurns: []ASRCommittedSpeakerTurn{
			{Speaker: "speaker:0", Text: "Hi.", Start: float64Ptr(0), End: float64Ptr(0.62), Confidence: float64Ptr(0)},
			{Speaker: "speaker:1", Text: "Hello.", Start: float64Ptr(1.125), End: float64Ptr(1.875), Confidence: float64Ptr(0.91)},
		}},
		&ASREagerEndOfTurnEvent{Seq: 4, TurnIndex: 2, Text: text2, SpeakerTurns: []ASREagerSpeakerTurn{
			{Speaker: "speaker:2", Text: "Okay.", New: true},
		}},
		&ASRCommittedEvent{Seq: 5, TurnIndex: 2, Text: text2, Reason: "eot", UserTurn: true, SpeakerTurns: []ASRCommittedSpeakerTurn{
			{Speaker: "speaker:2", Text: "Okay.", Start: float64Ptr(2.5), End: float64Ptr(2.75), New: true},
		}},
		&ASRDraftEvent{Seq: 6, TurnIndex: 3, Text: "Okay.", SpeakerTurns: []ASRDraftSpeakerTurn{}},
		&ASREagerEndOfTurnEvent{Seq: 7, TurnIndex: 3, Text: "Okay.", SpeakerTurns: []ASREagerSpeakerTurn{}},
		&ASRCommittedEvent{Seq: 8, TurnIndex: 3, Text: "Okay.", Reason: "eot", UserTurn: true, SpeakerTurns: []ASRCommittedSpeakerTurn{}},
		&ASRCommittedEvent{Seq: 9, TurnIndex: 4, Text: "Okay.", Reason: "eot", UserTurn: true},
		&ASRDraftEvent{Seq: 10, TurnIndex: 5, Text: "<|speaker:0|> Bye.", SpeakerTurns: []ASRDraftSpeakerTurn{{Speaker: "speaker:0"}}},
		&ASRCommittedEvent{Seq: 11, TurnIndex: 5, Text: "<|speaker:0|> Bye.", Reason: "eot", UserTurn: true, SpeakerTurns: []ASRCommittedSpeakerTurn{
			{Speaker: "speaker:0", Text: "Bye."},
		}},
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
