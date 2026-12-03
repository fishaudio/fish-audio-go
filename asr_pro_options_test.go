package fishaudio

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// formPart is one part of a multipart request, in the order it was sent.
type formPart struct {
	name, file, value string
}

// transcribeParts sends one Transcribe and returns the request's parts in
// order (the audio part's value is left out). The server answers with
// response.
func transcribeParts(t *testing.T, params *TranscribeParams, response string) ([]formPart, *ASRResponse) {
	t.Helper()
	var parts []formPart
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, mt, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			t.Errorf("Content-Type: %v", err)
			return
		}
		reader := multipart.NewReader(r.Body, mt["boundary"])
		for {
			p, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("NextPart: %v", err)
				return
			}
			value, _ := io.ReadAll(p)
			part := formPart{name: p.FormName(), file: p.FileName()}
			if part.file == "" {
				part.value = string(value)
			}
			parts = append(parts, part)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response)
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	result, err := client.ASR.Transcribe(context.Background(), []byte("audio"), params)
	if err != nil {
		t.Fatalf("Transcribe() error = %v", err)
	}
	return parts, result
}

// Each Pro option reaches the wire in the multipart encoding the API
// accepts: booleans as "true"/"false", integers in decimal, one keyterms
// field per term.
func TestASRService_Transcribe_ProOptions(t *testing.T) {
	parts, _ := transcribeParts(t, &TranscribeParams{
		Model:          ASRModelTranscribe2Pro,
		Diarize:        Bool(true),
		TagAudioEvents: Bool(false),
		NumSpeakers:    2,
		MinSpeakers:    1,
		MaxSpeakers:    3,
		TextFormat:     ASRTextFormatSpoken,
		Verbatim:       Bool(false),
		Keyterms:       []string{"Kubernetes", "Fish Audio"},
	}, `{"text":"ok"}`)

	want := []formPart{
		{name: "audio", file: "audio.mp3"},
		{name: "ignore_timestamps", value: "false"},
		{name: "diarize", value: "true"},
		{name: "tag_audio_events", value: "false"},
		{name: "num_speakers", value: "2"},
		{name: "min_speakers", value: "1"},
		{name: "max_speakers", value: "3"},
		{name: "text_format", value: "spoken"},
		{name: "verbatim", value: "false"},
		{name: "keyterms", value: "Kubernetes"},
		{name: "keyterms", value: "Fish Audio"},
	}
	if !reflect.DeepEqual(parts, want) {
		t.Errorf("parts =\n%v\nwant\n%v", parts, want)
	}
}

// Each boolean option sends "false" for Bool(false) and "true" for
// Bool(true), so "not set" (nil, the server default) differs from false.
func TestASRService_Transcribe_ProBooleans(t *testing.T) {
	fields := map[string]func(*TranscribeParams, *bool){
		"diarize":          func(p *TranscribeParams, v *bool) { p.Diarize = v },
		"tag_audio_events": func(p *TranscribeParams, v *bool) { p.TagAudioEvents = v },
		"verbatim":         func(p *TranscribeParams, v *bool) { p.Verbatim = v },
	}
	for name, set := range fields {
		for _, v := range []bool{false, true} {
			params := &TranscribeParams{}
			set(params, Bool(v))
			parts, _ := transcribeParts(t, params, `{"text":"ok"}`)
			want := formPart{name: name, value: map[bool]string{true: "true", false: "false"}[v]}
			if last := parts[len(parts)-1]; last != want {
				t.Errorf("%s = %v: last part = %+v, want %+v", name, v, last, want)
			}
		}
	}
}

// A request that sets none of the Pro options is the request main sends:
// the same parts, in the same order, with the same values.
func TestASRService_Transcribe_WithoutProOptionsUnchanged(t *testing.T) {
	tests := []struct {
		name   string
		params *TranscribeParams
		want   []formPart
	}{
		{"nil params", nil, []formPart{
			{name: "audio", file: "audio.mp3"},
			{name: "ignore_timestamps", value: "false"},
		}},
		{"language, no timestamps, model", &TranscribeParams{
			Model:             ASRModelTranscribe2Pro,
			Language:          "en",
			IncludeTimestamps: boolPtr(false),
		}, []formPart{
			{name: "audio", file: "audio.mp3"},
			{name: "language", value: "en"},
			{name: "ignore_timestamps", value: "true"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parts, _ := transcribeParts(t, tt.params, `{"text":"ok"}`)
			if !reflect.DeepEqual(parts, tt.want) {
				t.Errorf("parts = %v, want %v", parts, tt.want)
			}
		})
	}
}

// An empty Keyterms slice sends no keyterms field.
func TestASRService_Transcribe_EmptyKeyterms(t *testing.T) {
	parts, _ := transcribeParts(t, &TranscribeParams{Keyterms: []string{}}, `{"text":"ok"}`)
	for _, p := range parts {
		if p.name == "keyterms" {
			t.Errorf("parts = %v, want no keyterms field", parts)
		}
	}
}

// speaker_turns is parsed as the API returns it, and is nil when absent.
func TestASRService_Transcribe_SpeakerTurns(t *testing.T) {
	// Shaped as a live transcribe-2-pro response with timestamps.
	const withTurns = `{"text":"<|speaker:0|> Hi. <|speaker:1|> [laughing] Hello.","duration":3.2,
		"segments":[{"text":"Hi","start":0,"end":0.4}],
		"speaker_turns":[
			{"end":0.4,"speaker":"speaker:0","start":0,"text":"Hi."},
			{"end":3.2,"speaker":"speaker:1","start":1.1,"text":"[laughing] Hello."}],
		"language_code":"en","language":"English","request_id":"r1"}`
	_, result := transcribeParts(t, nil, withTurns)
	want := []ASRSpeakerTurn{
		{Speaker: "speaker:0", Text: "Hi.", Start: 0, End: 0.4},
		{Speaker: "speaker:1", Text: "[laughing] Hello.", Start: 1.1, End: 3.2},
	}
	if !reflect.DeepEqual(result.SpeakerTurns, want) {
		t.Errorf("SpeakerTurns = %+v, want %+v", result.SpeakerTurns, want)
	}

	_, result = transcribeParts(t, &TranscribeParams{Diarize: Bool(false)}, `{"text":"Hi. Hello.","segments":[]}`)
	if result.SpeakerTurns != nil {
		t.Errorf("SpeakerTurns = %+v, want nil when the API sends none", result.SpeakerTurns)
	}

	// An ASRResponse encodes without an empty speaker_turns key.
	b, _ := json.Marshal(ASRResponse{Text: "x"})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if _, ok := m["speaker_turns"]; ok {
		t.Errorf("json.Marshal(ASRResponse{}) = %s, want no speaker_turns", b)
	}
}
