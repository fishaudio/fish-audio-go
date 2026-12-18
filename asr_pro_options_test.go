package fishaudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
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

// fieldValues groups the values of the request's form fields by name, in the
// order each name was sent. Only the order of a repeated field matters to
// the API.
func fieldValues(parts []formPart) map[string][]string {
	values := map[string][]string{}
	for _, p := range parts {
		if p.file == "" {
			values[p.name] = append(values[p.name], p.value)
		}
	}
	return values
}

// Each Pro option reaches the wire in the multipart encoding the API
// accepts: booleans as "true"/"false", integers in decimal, one keyterms
// field per term in the caller's order. The speaker count and the speaker
// bounds go in two requests, since the API refuses them together.
func TestASRService_Transcribe_ProOptions(t *testing.T) {
	tests := []struct {
		name string
		pro  *ASRProOptions
		want map[string][]string
	}{
		{"count, formatting and key terms", &ASRProOptions{
			Diarize:        Bool(true),
			TagAudioEvents: Bool(false),
			NumSpeakers:    2,
			TextFormat:     ASRTextFormatSpoken,
			Verbatim:       Bool(false),
			Keyterms:       []string{"Kubernetes", "Fish Audio", "鱼声"},
		}, map[string][]string{
			"ignore_timestamps": {"false"},
			"diarize":           {"true"},
			"tag_audio_events":  {"false"},
			"num_speakers":      {"2"},
			"text_format":       {"spoken"},
			"verbatim":          {"false"},
			"keyterms":          {"Kubernetes", "Fish Audio", "鱼声"},
		}},
		{"speaker bounds", &ASRProOptions{MinSpeakers: 1, MaxSpeakers: 3}, map[string][]string{
			"ignore_timestamps": {"false"},
			"min_speakers":      {"1"},
			"max_speakers":      {"3"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parts, _ := transcribeParts(t, &TranscribeParams{Model: ASRModelTranscribe2Pro, Pro: tt.pro}, `{"text":"ok"}`)
			if got := fieldValues(parts); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("fields =\n%v\nwant\n%v", got, tt.want)
			}
		})
	}
}

// Each boolean option sends "false" for Bool(false) and "true" for
// Bool(true), so "not set" (nil, the server default) differs from false.
func TestASRService_Transcribe_ProBooleans(t *testing.T) {
	fields := map[string]func(*ASRProOptions, *bool){
		"diarize":          func(p *ASRProOptions, v *bool) { p.Diarize = v },
		"tag_audio_events": func(p *ASRProOptions, v *bool) { p.TagAudioEvents = v },
		"verbatim":         func(p *ASRProOptions, v *bool) { p.Verbatim = v },
	}
	for name, set := range fields {
		for _, v := range []bool{false, true} {
			pro := &ASRProOptions{}
			set(pro, Bool(v))
			parts, _ := transcribeParts(t, &TranscribeParams{Pro: pro}, `{"text":"ok"}`)
			want := []string{map[bool]string{true: "true", false: "false"}[v]}
			if got := fieldValues(parts)[name]; !reflect.DeepEqual(got, want) {
				t.Errorf("%s = %v: sent %q, want %q", name, v, got, want)
			}
		}
	}
}

// A request without Pro options, or with an empty ASRProOptions, is the
// request main sends: the same parts, in the same order, with the same
// values.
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
		{"empty Pro options and key terms", &TranscribeParams{
			Pro: &ASRProOptions{Keyterms: []string{}},
		}, []formPart{
			{name: "audio", file: "audio.mp3"},
			{name: "ignore_timestamps", value: "false"},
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

// speaker_turns is parsed as the API returns it. On the decoded value, an
// empty list (speakers looked for, no speech found) is a non-nil empty slice
// and an absent field is nil.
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
	if result.LanguageCode != "en" || result.Language != "English" || result.RequestID != "r1" {
		t.Errorf("LanguageCode, Language, RequestID = %q, %q, %q; want en, English, r1",
			result.LanguageCode, result.Language, result.RequestID)
	}

	tests := []struct {
		name, response string
		wantNil        bool
	}{
		{"empty list", `{"text":"","segments":[],"speaker_turns":[]}`, false},
		{"absent", `{"text":"Hi.","segments":[]}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, result := transcribeParts(t, nil, tt.response)
			if (result.SpeakerTurns == nil) != tt.wantNil || len(result.SpeakerTurns) != 0 {
				t.Errorf("SpeakerTurns = %#v, want an empty slice that is nil: %v", result.SpeakerTurns, tt.wantNil)
			}
		})
	}
}

// A caller's struct that embeds ASRResponse encodes with its own fields too:
// ASRResponse has no MarshalJSON for the wrapper to inherit.
func TestASRResponse_EmbeddedKeepsCallerFields(t *testing.T) {
	type job struct {
		ASRResponse
		JobID string `json:"job_id"`
	}
	b, err := json.Marshal(job{ASRResponse: ASRResponse{Text: "Hi."}, JobID: "123"})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	if got["job_id"] != "123" || got["text"] != "Hi." {
		t.Errorf("json.Marshal(wrapper) = %s, want job_id and text", b)
	}

	type jobByPointer struct {
		*ASRResponse
		JobID string `json:"job_id"`
	}
	b, err = json.Marshal(jobByPointer{JobID: "123"})
	if err != nil || !strings.Contains(string(b), `"job_id":"123"`) {
		t.Errorf("json.Marshal(wrapper with nil *ASRResponse) = %s, %v; want job_id", b, err)
	}
}

// failingWriter accepts n bytes, then refuses every write.
type failingWriter struct{ n int }

func (w *failingWriter) Write(p []byte) (int, error) {
	if len(p) > w.n {
		return 0, errors.New("disk full")
	}
	w.n -= len(p)
	return len(p), nil
}

// writeFields stops at the first field the writer refuses and names it.
func TestWriteFields_FirstErrorNamesField(t *testing.T) {
	var first bytes.Buffer
	_ = multipart.NewWriter(&first).WriteField("language", "en")

	// Room for the first field only.
	writer := multipart.NewWriter(&failingWriter{n: first.Len()})
	err := writeFields(writer, [][2]string{
		{"language", "en"},
		{"ignore_timestamps", "false"},
		{"diarize", "true"},
	})
	if err == nil || err.Error() != "failed to write ignore_timestamps: disk full" {
		t.Errorf("writeFields() error = %v, want the ignore_timestamps write error", err)
	}
}
