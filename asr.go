package fishaudio

import (
	"bytes"
	"context"
	"fmt"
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
	// Bool(false). SpeakerTurns == nil means the API sent no turns, and a
	// non-nil empty slice means it looked for speakers and found no speech;
	// re-encoding with encoding/json does not keep that difference.
	SpeakerTurns []ASRSpeakerTurn `json:"speaker_turns,omitempty"`
	// Language is the English name of the transcript's language, such as
	// "English", for display; use LanguageCode in code. Empty if the API did
	// not return one.
	Language string `json:"language,omitempty"`
	// LanguageCode is the transcript's language as a two-letter ISO 639-1
	// code, such as "en": the detected language, or the request's Language
	// hint when none was detected. With transcribe-2-pro, a hint the model
	// recognizes is reported as its language, such as "pt" for "pt-BR", when
	// the transcript agrees with it. A response reports one language, even
	// for a recording that switches languages. Empty if the API did not
	// return one.
	LanguageCode string `json:"language_code,omitempty"`
	// RequestID identifies this request; quote it when reporting a problem
	// with a transcription. Empty if the API did not return one.
	RequestID string `json:"request_id,omitempty"`
	// Header holds the headers of the HTTP response, for example
	// x-fish-trace-id.
	Header http.Header `json:"-"`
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
	// ASRModelTranscribeStream1 is the earlier realtime model. It is what
	// the API serves when the model name is not one it knows.
	ASRModelTranscribeStream1 ASRModel = "transcribe-stream-1"
	// ASRModelTranscribeStream2 is the recommended realtime model, and the
	// default of ASRService.StreamWebSocket. It also takes ASRResults.TextFormat,
	// ASRResults.PrimarySpeaker, ASRResults.Verbatim,
	// ASRResults.DiarizationMode and ASRRealtimeParams.LanguageHints.
	ASRModelTranscribeStream2 ASRModel = "transcribe-stream-2"
)

// ASRTextFormat chooses how transcribe-2-pro (file transcription) and
// transcribe-stream-2 (realtime) write numbers, dates, times and amounts.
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
	// MinSpeakers and MaxSpeakers bound the number of speakers, a best-effort
	// hint. Either may be given alone, or both with MinSpeakers <=
	// MaxSpeakers; neither may be combined with NumSpeakers, nor with
	// Diarize set to Bool(false). 0 sends nothing.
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
//	audio, err := os.ReadFile("audio.mp3")
//	if err != nil {
//	    return err
//	}
//	result, err := client.ASR.Transcribe(ctx, audio, &fishaudio.TranscribeParams{
//	    Model:    fishaudio.ASRModelTranscribe2Pro,
//	    Language: "en",
//	})
//	if err != nil {
//	    return err
//	}
//	fmt.Println(result.Text)
//
// A plain transcript on transcribe-2-pro, without speaker markers or sound
// tags:
//
//	plain, err := client.ASR.Transcribe(ctx, audio, &fishaudio.TranscribeParams{
//	    Model: fishaudio.ASRModelTranscribe2Pro,
//	    Pro: &fishaudio.ASRProOptions{
//	        Diarize:        fishaudio.Bool(false),
//	        TagAudioEvents: fishaudio.Bool(false),
//	    },
//	})
//	if err != nil {
//	    return err
//	}
//	fmt.Println(plain.Text)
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

	// Form fields, in the order they are sent
	var fields [][2]string

	// Add language if specified
	if params.Language != "" {
		fields = append(fields, [2]string{"language", params.Language})
	}

	// Add ignore_timestamps field
	includeTimestamps := true
	if params.IncludeTimestamps != nil {
		includeTimestamps = *params.IncludeTimestamps
	}
	fields = append(fields, [2]string{"ignore_timestamps", fmt.Sprintf("%t", !includeTimestamps)})

	fields = append(fields, proFields(params.Pro)...)
	if err := writeFields(writer, fields); err != nil {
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

	setAuthorization(req.Header, s.client.apiKey)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("User-Agent", userAgent)
	if params.Model != "" {
		req.Header.Set("model", string(params.Model))
	}

	// Execute request
	req, note := traceWrite(req, "/v1/asr", billedTranscript)
	resp, err := s.client.send(s.client.httpClient, req, note)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	var result ASRResponse
	if err := decodeObject(ctx, resp, &result); err != nil {
		return nil, err
	}
	result.Header = resp.Header

	return &result, nil
}

// writeFields writes the form fields in order and returns the first error.
func writeFields(writer *multipart.Writer, fields [][2]string) error {
	for _, f := range fields {
		if err := writer.WriteField(f[0], f[1]); err != nil {
			return fmt.Errorf("failed to write %s: %w", f[0], err)
		}
	}
	return nil
}

// proFields returns the Pro model fields that are set. In multipart forms
// the API reads booleans as "true" or "false", and a list as one field per
// item.
func proFields(params *ASRProOptions) [][2]string {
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
	return fields
}
