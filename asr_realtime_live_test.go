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
// the real API: two short TTS clips, then three transcribe-stream-2 sessions
// of about 15 s of audio in all, one of them with the paid pro add-on. It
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
	speakers := map[string]bool{}
	for _, m := range regexp.MustCompile(`<\|speaker:(\d+)\|>`).FindAllStringSubmatch(text, -1) {
		speakers[m[1]] = true
	}
	if echoed["diarization_mode"] != "pro" || len(speakers) < 2 {
		t.Errorf("pro: diarization_mode = %v, speakers %v, want pro and at least two", echoed["diarization_mode"], speakers)
	}

	filler := regexp.MustCompile(`(?i)\b(um|uh)\b`)
	echoed, text = transcribe(disfluent, nil)
	t.Logf("default: verbatim=%v, committed: %s", echoed["verbatim"], text)
	if !filler.MatchString(text) {
		t.Errorf("default: no um or uh in %q", text)
	}
	echoed, text = transcribe(disfluent, &ASRResults{Verbatim: Bool(false)})
	t.Logf("verbatim false: verbatim=%v, committed: %s", echoed["verbatim"], text)
	if echoed["verbatim"] != false || filler.MatchString(text) {
		t.Errorf("verbatim false: verbatim = %v, text %q, want false and no um or uh", echoed["verbatim"], text)
	}
}
