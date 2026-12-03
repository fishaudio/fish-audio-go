package fishaudio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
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

// ASRResponse contains the result of speech-to-text transcription.
type ASRResponse struct {
	// Text is the complete transcription of the audio.
	Text string `json:"text"`
	// Duration is the total audio duration in seconds.
	Duration float64 `json:"duration"`
	// Segments contains timestamped text segments.
	Segments []ASRSegment `json:"segments"`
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
	// ASRModelTranscribeStream1 is the realtime model (Preview), used by
	// ASRService.StreamWebSocket.
	ASRModelTranscribeStream1 ASRModel = "transcribe-stream-1"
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
