package fishaudio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vmihailenco/msgpack/v5"
)

// sentTTSBody is what a fake /v1/tts server received.
type sentTTSBody struct {
	contentType string
	fields      map[string]any
}

// ttsBodyServer answers /v1/tts like the API does for reference audio
// (checked live on 2026-12-02): a JSON body with references gets 400
// "Reference Audio is not valid", because in JSON the audio bytes are base64;
// a MessagePack body is accepted.
func ttsBodyServer(t *testing.T) (*httptest.Server, *sentTTSBody) {
	t.Helper()
	sent := &sentTTSBody{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sent.contentType = r.Header.Get("Content-Type")
		sent.fields = nil
		var err error
		switch sent.contentType {
		case "application/msgpack":
			err = msgpack.Unmarshal(raw, &sent.fields)
		case "application/json":
			err = json.Unmarshal(raw, &sent.fields)
			if _, ok := sent.fields["references"]; ok {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"Reference Audio is not valid, please check your reference audio","status":400}`))
				return
			}
		default:
			t.Errorf("Content-Type = %q", sent.contentType)
		}
		if err != nil {
			t.Errorf("decode %s body: %v", sent.contentType, err)
		}
		_, _ = w.Write([]byte("audio"))
	}))
	t.Cleanup(server.Close)
	return server, sent
}

// The README's instant cloning example: inline reference audio through
// Convert and Stream, given directly or through Config.
func TestTTSService_InlineReferencesAreSentAsMessagePack(t *testing.T) {
	audio := []byte{0x52, 0x49, 0x46, 0x46, 0x00, 0xff, 0x10} // not valid UTF-8
	refs := []ReferenceAudio{{Audio: audio, Text: "the reference transcript"}}

	for _, tc := range []struct {
		name   string
		params StreamParams
		wantID string
	}{
		{"references", StreamParams{References: refs}, ""},
		{"references and reference_id", StreamParams{References: refs, ReferenceID: "voice-1"}, "voice-1"},
		{"references from config", StreamParams{Config: &TTSConfig{References: refs}}, ""},
	} {
		for _, entry := range []string{"Convert", "Stream"} {
			t.Run(entry+"/"+tc.name, func(t *testing.T) {
				server, sent := ttsBodyServer(t)
				client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
				params := tc.params
				params.Text = "Good morning."
				params.Format = AudioFormatWAV
				params.Latency = LatencyLow

				data, err := callTTS(client, entry, &params)
				if err != nil {
					t.Fatalf("%s() error = %v", entry, err)
				}
				if string(data) != "audio" {
					t.Errorf("audio = %q", data)
				}
				if sent.contentType != "application/msgpack" {
					t.Fatalf("Content-Type = %q, want application/msgpack", sent.contentType)
				}
				for field, want := range map[string]any{"text": "Good morning.", "format": "wav", "latency": "low"} {
					if sent.fields[field] != want {
						t.Errorf("%s = %#v, want %q", field, sent.fields[field], want)
					}
				}
				got, _ := sent.fields["references"].([]any)
				if len(got) != 1 {
					t.Fatalf("references = %#v, want one entry", sent.fields["references"])
				}
				ref, _ := got[0].(map[string]any)
				if b, ok := ref["audio"].([]byte); !ok || !bytes.Equal(b, audio) {
					t.Errorf("references[0].audio = %#v, want the bytes %v", ref["audio"], audio)
				}
				if ref["text"] != "the reference transcript" {
					t.Errorf("references[0].text = %#v", ref["text"])
				}
				if id, present := sent.fields["reference_id"]; tc.wantID == "" && present || tc.wantID != "" && id != tc.wantID {
					t.Errorf("reference_id = %#v, want %q", id, tc.wantID)
				}
			})
		}
	}
}

// A reference without audio is still a reference: it goes as MessagePack
// too, and the API decides (it answers 400 "Reference Audio is not valid" in
// either encoding).
func TestTTSService_ReferenceWithoutAudioIsSentAsMessagePack(t *testing.T) {
	server, sent := ttsBodyServer(t)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	if _, err := client.TTS.Convert(context.Background(), &ConvertParams{
		Text:       "Hi",
		References: []ReferenceAudio{{Text: "no audio"}},
	}); err != nil {
		t.Fatalf("Convert() error = %v", err)
	}
	if sent.contentType != "application/msgpack" {
		t.Errorf("Content-Type = %q, want application/msgpack", sent.contentType)
	}
}

// Requests without references are sent as before, as JSON.
func TestTTSService_RequestsWithoutReferencesStayJSON(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params StreamParams
	}{
		{"plain", StreamParams{}},
		{"reference_id only", StreamParams{ReferenceID: "voice-1"}},
		{"empty references", StreamParams{References: []ReferenceAudio{}, ReferenceID: "voice-1"}},
	} {
		for _, entry := range []string{"Convert", "Stream"} {
			t.Run(entry+"/"+tc.name, func(t *testing.T) {
				server, sent := ttsBodyServer(t)
				client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
				params := tc.params
				params.Text = "Hi"
				if _, err := callTTS(client, entry, &params); err != nil {
					t.Fatalf("%s() error = %v", entry, err)
				}
				if sent.contentType != "application/json" {
					t.Errorf("Content-Type = %q, want application/json", sent.contentType)
				}
				if _, present := sent.fields["references"]; present {
					t.Errorf("references sent: %#v", sent.fields["references"])
				}
				if params.ReferenceID != "" && sent.fields["reference_id"] != params.ReferenceID {
					t.Errorf("reference_id = %#v, want %q", sent.fields["reference_id"], params.ReferenceID)
				}
			})
		}
	}
}

// callTTS runs one HTTP TTS request through Convert or Stream and returns the
// audio.
func callTTS(client *Client, entry string, params *StreamParams) ([]byte, error) {
	if entry == "Stream" {
		stream, err := client.TTS.Stream(context.Background(), params)
		if err != nil {
			return nil, err
		}
		return stream.Collect()
	}
	return client.TTS.Convert(context.Background(), &ConvertParams{
		Text:        params.Text,
		ReferenceID: params.ReferenceID,
		References:  params.References,
		Format:      params.Format,
		Latency:     params.Latency,
		Config:      params.Config,
	})
}
