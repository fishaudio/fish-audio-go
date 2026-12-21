package fishaudio

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestASRRealtime_Stream2OptionsLive checks DiarizationMode and Verbatim on
// the real API: five short TTS calls, then three transcribe-stream-2
// sessions, one of them with the paid pro add-on. It
// runs only when FISH_LIVE_TESTS=1 and FISH_API_KEY are set.
func TestASRRealtime_Stream2OptionsLive(t *testing.T) {
	key := os.Getenv("FISH_API_KEY")
	if os.Getenv("FISH_LIVE_TESTS") != "1" || key == "" {
		t.Skip("set FISH_LIVE_TESTS=1 and FISH_API_KEY to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	client := NewClient(WithAPIKey(key))

	// One fixed voice per speaker.
	const speakerA, speakerB = "90e65eaaf50e4470b8e6d43ee6afd7d5", "933563129e564b19a115bedd57b7406a"
	silence := func(seconds float64) []byte { return make([]byte, int(seconds*16000)*2) }
	speak := func(voice, text string) []byte {
		pcm, err := client.TTS.Convert(ctx, &ConvertParams{Text: text, ReferenceID: voice,
			Config: &TTSConfig{Format: AudioFormatPCM, SampleRate: 16000}})
		if err != nil {
			t.Fatalf("TTS.Convert(%q) error = %v", text, err)
		}
		return pcm
	}
	var dialog []byte
	for i, line := range []struct{ voice, text string }{
		{speakerA, "Hi, thanks for calling. How can I help you today?"},
		{speakerB, "Hello, I would like to change my delivery address, please."},
		{speakerA, "Sure. What is the new address?"},
		{speakerB, "It is twelve Oak Street, in Boston."},
	} {
		if i > 0 {
			dialog = append(dialog, silence(0.8)...)
		}
		dialog = append(dialog, speak(line.voice, line.text)...)
	}
	dialog = append(dialog, silence(1.6)...)
	disfluent := append(speak(speakerB, "Um, so, uh, I I think we should, uh, we should go to the, the store, you know, um, tomorrow morning."), silence(1.6)...)

	// transcribe runs one session and returns the results echoed in
	// session_started and the committed texts.
	transcribe := func(pcm []byte, results *ASRResults) (map[string]interface{}, string) {
		audio := make(chan []byte)
		stream, err := client.ASR.StreamWebSocket(ctx, audio, &ASRRealtimeParams{
			Model:         ASRModelTranscribeStream2,
			TurnDetection: &ASRTurnDetection{Mode: ASRTurnDetectionVAD},
			Results:       results,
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
		var echoed map[string]interface{}
		var texts []string
		for stream.Next() {
			switch e := stream.Event().(type) {
			case *ASRSessionStartedEvent:
				echoed, _ = e.Config["results"].(map[string]interface{})
			case *ASRCommittedEvent:
				texts = append(texts, e.Text)
			}
		}
		if err := stream.Err(); err != nil {
			t.Fatalf("Err() = %v", err)
		}
		return echoed, strings.Join(texts, " | ")
	}

	echoed, text := transcribe(dialog, &ASRResults{DiarizationMode: ASRDiarizationModePro})
	t.Logf("pro: diarization_mode=%v, committed: %s", echoed["diarization_mode"], text)
	if echoed["diarization_mode"] != "pro" {
		t.Errorf("pro: diarization_mode = %v, want pro", echoed["diarization_mode"])
	}
	// A's two lines share one label and B's two lines another; which number
	// each voice gets is up to the server.
	var segments [][]string
	for _, turn := range strings.Split(text, " | ") {
		segments = append(segments, regexp.MustCompile(`<\|speaker:(\d+)\|>([^<]*)`).FindAllStringSubmatch(turn, -1)...)
	}
	speakerOf := func(word string) string {
		for _, m := range segments {
			if strings.Contains(strings.ToLower(m[2]), word) {
				return m[1]
			}
		}
		return ""
	}
	a, b := speakerOf("calling"), speakerOf("delivery")
	if a == "" || b == "" || a == b || speakerOf("new address") != a || speakerOf("oak") != b {
		t.Errorf("pro: speakers of A's lines %q %q, of B's lines %q %q; want one label per voice, different",
			a, speakerOf("new address"), b, speakerOf("oak"))
	}

	filler := regexp.MustCompile(`(?i)\b(um|uh)\b`)
	echoed, text = transcribe(disfluent, nil)
	t.Logf("default: verbatim=%v, committed: %s", echoed["verbatim"], text)
	if echoed["verbatim"] != true || !filler.MatchString(text) {
		t.Errorf("default: verbatim = %v, text %q, want true and um or uh", echoed["verbatim"], text)
	}
	echoed, text = transcribe(disfluent, &ASRResults{Verbatim: Bool(false)})
	t.Logf("verbatim false: verbatim=%v, committed: %s", echoed["verbatim"], text)
	lower := strings.ToLower(text)
	if echoed["verbatim"] != false || filler.MatchString(text) ||
		!strings.Contains(lower, "store") || !strings.Contains(lower, "tomorrow") {
		t.Errorf("verbatim false: verbatim = %v, text %q, want false, no um or uh, and the words kept", echoed["verbatim"], text)
	}
}
