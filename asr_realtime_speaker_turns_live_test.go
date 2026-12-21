package fishaudio

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestASRRealtime_SpeakerTurnsLive checks Results.SpeakerTurns on the real
// API: three short TTS clips in two fixed voices, then one transcribe-stream-2
// session of about 12 s of audio. It runs only when FISH_LIVE_TESTS=1 and
// FISH_API_KEY are set.
func TestASRRealtime_SpeakerTurnsLive(t *testing.T) {
	key := os.Getenv("FISH_API_KEY")
	if os.Getenv("FISH_LIVE_TESTS") != "1" || key == "" {
		t.Skip("set FISH_LIVE_TESTS=1 and FISH_API_KEY to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client := NewClient(WithAPIKey(key))

	// One fixed voice per speaker.
	const speakerA, speakerB = "90e65eaaf50e4470b8e6d43ee6afd7d5", "933563129e564b19a115bedd57b7406a"
	silence := func(seconds float64) []byte { return make([]byte, int(seconds*16000)*2) }
	var pcm []byte
	for i, line := range []struct{ voice, text string }{
		{speakerA, "Hi, thanks for calling. How can I help you today?"},
		{speakerB, "Hello, I would like to change my delivery address, please."},
		{speakerA, "Sure. What is the new address?"},
	} {
		if i > 0 {
			pcm = append(pcm, silence(0.8)...)
		}
		clip, err := client.TTS.Convert(ctx, &ConvertParams{Text: line.text, ReferenceID: line.voice,
			Config: &TTSConfig{Format: AudioFormatPCM, SampleRate: 16000}})
		if err != nil {
			t.Fatalf("TTS.Convert(%q) error = %v", line.text, err)
		}
		pcm = append(pcm, clip...)
	}
	pcm = append(pcm, silence(1.6)...)

	audio := make(chan []byte)
	stream, err := client.ASR.StreamWebSocket(ctx, audio, &ASRRealtimeParams{
		Model:         ASRModelTranscribeStream2,
		TurnDetection: &ASRTurnDetection{Mode: ASRTurnDetectionVAD},
		Results:       &ASRResults{SpeakerTurns: Bool(true), IgnoreTimestamps: Bool(false), Drafts: Bool(true)},
	}, nil)
	if err != nil {
		t.Fatalf("StreamWebSocket() error = %v", err)
	}
	defer func() { _ = stream.Close() }()
	go func() {
		defer close(audio)
		for start := 0; start < len(pcm); start += 1280 { // 40 ms chunks
			chunk := append([]byte(nil), pcm[start:min(start+1280, len(pcm))]...)
			select {
			case audio <- chunk:
			case <-stream.Done():
				return
			}
		}
	}()

	tag := regexp.MustCompile(`<\|(speaker:\d+)\|>`)
	tags := func(text string) []string {
		var out []string
		for _, m := range tag.FindAllStringSubmatch(text, -1) {
			out = append(out, m[1])
		}
		return out
	}
	// New is true the first time a speaker number appears in any text of the
	// session, drafts included.
	seen := map[string]bool{}
	check := func(kind, text string, speakers []string, news []bool) {
		if got := tags(text); strings.Join(got, ",") != strings.Join(speakers, ",") {
			t.Errorf("%s %q: speakers %v, want the tags %v", kind, text, speakers, got)
		}
		for i, s := range speakers {
			if news[i] != !seen[s] {
				t.Errorf("%s %q: %s new = %v, seen before = %v", kind, text, s, news[i], seen[s])
			}
			seen[s] = true
		}
	}
	var echoed interface{}
	committed, timed := 0, false
	for stream.Next() {
		switch e := stream.Event().(type) {
		case *ASRSessionStartedEvent:
			results, _ := e.Config["results"].(map[string]interface{})
			echoed = results["speaker_turns"]
		case *ASRDraftEvent:
			var speakers []string
			var news []bool
			for _, st := range e.SpeakerTurns {
				speakers, news = append(speakers, st.Speaker), append(news, st.New)
			}
			check("draft", e.Text, speakers, news)
		case *ASRCommittedEvent:
			committed++
			t.Logf("committed %q: %d speaker turns", e.Text, len(e.SpeakerTurns))
			if e.Degraded || e.SpeakerTurns == nil {
				t.Errorf("committed %q: degraded %v, speaker turns %v", e.Text, e.Degraded, e.SpeakerTurns)
			}
			var speakers []string
			var news []bool
			segments := tag.Split(e.Text, -1)[1:]
			for i, st := range e.SpeakerTurns {
				speakers, news = append(speakers, st.Speaker), append(news, st.New)
				if i < len(segments) && st.Text != strings.Join(strings.Fields(segments[i]), " ") {
					t.Errorf("committed: turn text %q, want %q", st.Text, segments[i])
				}
				if (st.Start == nil) != (st.End == nil) {
					t.Errorf("committed: start %v, end %v, want both or neither", st.Start, st.End)
				}
				if st.Start != nil {
					timed = true
				}
				if st.Confidence != nil && (*st.Confidence < 0 || *st.Confidence > 1) {
					t.Errorf("committed: confidence %v", *st.Confidence)
				}
			}
			check("committed", e.Text, speakers, news)
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	if echoed != true || committed == 0 || !timed {
		t.Errorf("speaker_turns echoed %v, %d committed, timings %v; want true, at least one, true", echoed, committed, timed)
	}
}
