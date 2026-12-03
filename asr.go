package fishaudio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
)

// ASRSegment represents a timestamped segment of transcribed text.
type ASRSegment struct {
	// Text is the transcribed text for this segment.
	Text string `json:"text"`
	// Start is the segment start time in seconds.
	Start float64 `json:"start"`
	// End is the segment end time in seconds.
	End float64 `json:"end"`
}

// ASRSpeakerTurn is one turn of one speaker in a Pro model transcript.
type ASRSpeakerTurn struct {
	// Speaker is the label "speaker:N", where N matches the "<|speaker:N|>"
	// marker in the transcript. Labels hold within one response only.
	Speaker string `json:"speaker"`
	// Text is the turn's speech without speaker markers. It keeps sound
	// tags such as "[laughter]" unless ASRProOptions.TagAudioEvents is Bool(false).
	Text string `json:"text"`
	// Start is the turn start time in seconds.
	Start float64 `json:"start"`
	// End is the turn end time in seconds.
	End float64 `json:"end"`
}

// ASRResponse contains the result of speech-to-text transcription.
type ASRResponse struct {
	// Text is the complete transcription of the audio.
	Text string `json:"text"`
	// Duration is the total audio duration in seconds.
	Duration float64 `json:"duration"`
	// Segments contains timestamped text segments.
	Segments []ASRSegment `json:"segments"`
	// SpeakerTurns lists who spoke when, in order. The Pro models return it
	// when timestamps are included and ASRProOptions.Diarize is not
	// Bool(false), as an empty list if no speech was found; otherwise it is
	// nil. Encoded back to JSON, nil is left out and an empty list is [].
	SpeakerTurns []ASRSpeakerTurn `json:"speaker_turns"`
	// RequestID identifies this request; quote it when reporting a problem
	// with a transcription. Empty if the API did not return one.
	RequestID string `json:"request_id,omitempty"`
	// Header holds the headers of the HTTP response, for example
	// x-fish-trace-id.
	Header http.Header `json:"-"`
}

// MarshalJSON encodes the response as the API sent it: speaker_turns is left
// out when SpeakerTurns is nil and is [] when it is empty, so "no speech
// found" stays distinct from "no turns requested".
func (r ASRResponse) MarshalJSON() ([]byte, error) {
	type plain ASRResponse // the same fields, without this method
	var turns *[]ASRSpeakerTurn
	if r.SpeakerTurns != nil {
		turns = &r.SpeakerTurns
	}
	return json.Marshal(struct {
		plain
		SpeakerTurns *[]ASRSpeakerTurn `json:"speaker_turns,omitempty"`
	}{plain(r), turns})
}

// ASRModel specifies a speech-to-text model.
type ASRModel string

const (
	// ASRModelTranscribe1 is the API's default model for file transcription
	// until it is retired on 2026-12-31.
	//
	// Deprecated: transcribe-1 is retired on 2026-12-31; after that date, the
	// requests it serves, including those with no model header, are served by
	// transcribe-2-pro. Use ASRModelTranscribe2Pro instead. The string
	// "transcribe-1" passed directly gets no compile-time notice.
	ASRModelTranscribe1 ASRModel = "transcribe-1"
	// ASRModelTranscribe1Pro is the Transcribe 1 Pro model for file transcription.
	ASRModelTranscribe1Pro ASRModel = "transcribe-1-pro"
	// ASRModelTranscribe2Pro is the recommended model for file transcription.
	ASRModelTranscribe2Pro ASRModel = "transcribe-2-pro"
	// ASRModelTranscribeStream1 is the realtime model (Preview), used by
	// ASRService.StreamWebSocket.
	ASRModelTranscribeStream1 ASRModel = "transcribe-stream-1"
)

// ASRTextFormat chooses how transcribe-2-pro writes numbers, dates, times
// and amounts.
type ASRTextFormat string

const (
	// ASRTextFormatWritten writes them in digits and symbols, such as "3:30"
	// and "20%". The API's default.
	ASRTextFormatWritten ASRTextFormat = "written"
	// ASRTextFormatSpoken writes them in words, the way they were said, such
	// as "twenty-five dollars".
	ASRTextFormatSpoken ASRTextFormat = "spoken"
)

// TranscribeParams contains parameters for ASR transcription.
type TranscribeParams struct {
	// Model is the ASR model, e.g. ASRModelTranscribe2Pro (recommended). It is
	// sent as the "model" header. If empty, no header is sent and the request
	// runs on the API's default model. The default is transcribe-1 until it is
	// retired on 2026-12-31. After that date, requests without a model are
	// served and billed as transcribe-2-pro, and transcripts can include
	// speaker markers and audio-event tags. Set Model, for example to
	// ASRModelTranscribe2Pro, to choose the model yourself. The SDK prints no
	// warning for an empty Model.
	Model ASRModel
	// Language is the language code (e.g., "en", "zh"). Auto-detected if empty.
	Language string
	// IncludeTimestamps indicates whether to include timestamp information. Default: true.
	IncludeTimestamps *bool
	// Pro holds the options of the Pro models. nil sends none of them.
	Pro *ASRProOptions
}

// ASRProOptions are the request options of the Pro models (transcribe-1-pro
// and transcribe-2-pro); TextFormat, Verbatim and Keyterms are for
// transcribe-2-pro only. Other models ignore the options they do not use. An
// option left at its zero value is not sent, and the API's default applies.
type ASRProOptions struct {
	// Diarize controls speaker identification: the "<|speaker:N|>" markers
	// in Text and SpeakerTurns. Default (nil): on. Bool(false) removes both;
	// the rest of the transcript does not change.
	Diarize *bool
	// TagAudioEvents controls sound and emotion tags such as "[laughter]" in
	// Text and SpeakerTurns. Default (nil): on. Bool(false) removes them.
	TagAudioEvents *bool
	// NumSpeakers is the expected number of speakers, a best-effort hint.
	// It cannot be combined with MinSpeakers or MaxSpeakers, nor with
	// Diarize set to Bool(false). 0 sends nothing.
	NumSpeakers int
	// MinSpeakers and MaxSpeakers bound the number of speakers, with the
	// same rules as NumSpeakers. 0 sends nothing.
	MinSpeakers int
	MaxSpeakers int
	// TextFormat chooses how numbers, dates, times and amounts are written
	// (transcribe-2-pro only). Empty: the API's default, ASRTextFormatWritten.
	// With Keyterms set, ASRTextFormatSpoken is not always followed.
	TextFormat ASRTextFormat
	// Verbatim keeps filler words, stutters and false starts
	// (transcribe-2-pro only). Default (nil): kept. Bool(false) leaves them
	// out.
	Verbatim *bool
	// Keyterms are words or short phrases likely to be spoken, such as names
	// and products, to spell as listed (transcribe-2-pro only): up to 128,
	// each without an ASCII comma. Each term is sent as its own form field,
	// in order.
	Keyterms []string
}

// ASRService provides speech-to-text operations.
type ASRService struct {
	client *Client
}

// Transcribe converts audio to text.
//
// Example:
//
//	audio, _ := os.ReadFile("audio.mp3")
//	result, err := client.ASR.Transcribe(ctx, audio, &fishaudio.TranscribeParams{
//	    Model:    fishaudio.ASRModelTranscribe2Pro,
//	    Language: "en",
//	})
//	fmt.Println(result.Text)
//
// A plain transcript on transcribe-2-pro, without speaker markers or sound
// tags:
//
//	result, err := client.ASR.Transcribe(ctx, audio, &fishaudio.TranscribeParams{
//	    Model: fishaudio.ASRModelTranscribe2Pro,
//	    Pro: &fishaudio.ASRProOptions{
//	        Diarize:        fishaudio.Bool(false),
//	        TagAudioEvents: fishaudio.Bool(false),
//	    },
//	})
func (s *ASRService) Transcribe(ctx context.Context, audio []byte, params *TranscribeParams) (*ASRResponse, error) {
	if params == nil {
		params = &TranscribeParams{}
	}

	// Build multipart form
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	// Add audio file
	part, err := writer.CreateFormFile("audio", "audio.mp3")
	if err != nil {
		return nil, fmt.Errorf("failed to create form file: %w", err)
	}
	if _, err := part.Write(audio); err != nil {
		return nil, fmt.Errorf("failed to write audio: %w", err)
	}

	// Add language if specified
	if params.Language != "" {
		if err := writer.WriteField("language", params.Language); err != nil {
			return nil, fmt.Errorf("failed to write language: %w", err)
		}
	}

	// Add ignore_timestamps field
	includeTimestamps := true
	if params.IncludeTimestamps != nil {
		includeTimestamps = *params.IncludeTimestamps
	}
	if err := writer.WriteField("ignore_timestamps", fmt.Sprintf("%t", !includeTimestamps)); err != nil {
		return nil, fmt.Errorf("failed to write ignore_timestamps: %w", err)
	}

	if err := writeProFields(writer, params.Pro); err != nil {
		return nil, err
	}

	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("failed to close writer: %w", err)
	}

	// Create request
	url := s.client.baseURL + "/v1/asr"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &buf)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+s.client.apiKey)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("User-Agent", userAgent)
	if params.Model != "" {
		req.Header.Set("model", string(params.Model))
	}

	// Execute request
	resp, err := s.client.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, newAPIError(resp.StatusCode, resp.Status, string(bodyBytes), resp.Header)
	}

	// Parse response
	var result ASRResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}
	result.Header = resp.Header

	return &result, nil
}

// writeProFields adds the Pro model fields that are set. In multipart forms
// the API reads booleans as "true" or "false", and a list as one field per
// item.
func writeProFields(writer *multipart.Writer, params *ASRProOptions) error {
	if params == nil {
		return nil
	}
	var fields [][2]string
	if params.Diarize != nil {
		fields = append(fields, [2]string{"diarize", strconv.FormatBool(*params.Diarize)})
	}
	if params.TagAudioEvents != nil {
		fields = append(fields, [2]string{"tag_audio_events", strconv.FormatBool(*params.TagAudioEvents)})
	}
	for _, n := range []struct {
		name  string
		value int
	}{{"num_speakers", params.NumSpeakers}, {"min_speakers", params.MinSpeakers}, {"max_speakers", params.MaxSpeakers}} {
		if n.value != 0 {
			fields = append(fields, [2]string{n.name, strconv.Itoa(n.value)})
		}
	}
	if params.TextFormat != "" {
		fields = append(fields, [2]string{"text_format", string(params.TextFormat)})
	}
	if params.Verbatim != nil {
		fields = append(fields, [2]string{"verbatim", strconv.FormatBool(*params.Verbatim)})
	}
	for _, term := range params.Keyterms {
		fields = append(fields, [2]string{"keyterms", term})
	}
	for _, f := range fields {
		if err := writer.WriteField(f[0], f[1]); err != nil {
			return fmt.Errorf("failed to write %s: %w", f[0], err)
		}
	}
	return nil
}
