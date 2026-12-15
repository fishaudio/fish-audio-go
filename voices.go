package fishaudio

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Sample represents a sample audio for a voice model.
type Sample struct {
	Title  string `json:"title"`
	Text   string `json:"text"`
	TaskID string `json:"task_id"`
	Audio  string `json:"audio"`
}

// Author represents voice model author information.
type Author struct {
	ID       string `json:"_id"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
}

// Voice represents a voice model.
type Voice struct {
	ID             string     `json:"_id"`
	Type           string     `json:"type"`
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	CoverImage     string     `json:"cover_image"`
	TrainMode      TrainMode  `json:"train_mode"`
	State          ModelState `json:"state"`
	Tags           []string   `json:"tags"`
	Samples        []Sample   `json:"samples"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	Languages      []string   `json:"languages"`
	Visibility     Visibility `json:"visibility"`
	LockVisibility bool       `json:"lock_visibility"`
	LikeCount      int        `json:"like_count"`
	MarkCount      int        `json:"mark_count"`
	SharedCount    int        `json:"shared_count"`
	TaskCount      int        `json:"task_count"`
	Liked          bool       `json:"liked"`
	Marked         bool       `json:"marked"`
	Author         Author     `json:"author"`
}

// ListVoicesParams contains parameters for listing voices.
type ListVoicesParams struct {
	// PageSize is the number of results per page. Default: 10.
	PageSize int
	// PageNumber is the page number (1-indexed). Default: 1.
	PageNumber int
	// Title is the search term, matched against title, description and tags
	// (with SelfOnly, the title only).
	Title string
	// Tags filters by tags.
	Tags []string
	// SelfOnly returns only the user's own voices.
	SelfOnly bool
	// AuthorID filters by author ID.
	AuthorID string
	// Language filters by language(s).
	Language []string
	// TitleLanguage filters by title language(s).
	TitleLanguage []string
	// SortBy is the sort order: "score" (best match first in a title search of
	// the public library, which then gives at most 200 matches), "task_count"
	// (most used first) or "created_at" (newest first). Default: "score" when
	// Title is set without SelfOnly or AuthorID, else "task_count".
	SortBy string
}

// CreateVoiceParams contains parameters for creating a voice.
type CreateVoiceParams struct {
	// Title is the voice model name (required).
	Title string
	// Voices is a list of audio file bytes for training (required).
	Voices [][]byte
	// Description is the voice description.
	Description string
	// Texts are the transcripts of the samples in Voices, one per sample, in
	// the same order. A transcript may contain commas.
	Texts []string
	// Tags are tags for categorization, each stored as its own tag.
	Tags []string
	// CoverImage is the cover image bytes.
	CoverImage []byte
	// Visibility is the visibility setting. Default: "private".
	Visibility Visibility
	// TrainMode is the training mode. Default: "fast".
	TrainMode TrainMode
	// EnhanceAudioQuality indicates whether to enhance audio quality. Default: true.
	EnhanceAudioQuality *bool
}

// UpdateVoiceParams contains parameters for updating a voice.
type UpdateVoiceParams struct {
	// Title is the new title.
	Title string
	// Description is the new description.
	Description string
	// CoverImage is the new cover image bytes.
	CoverImage []byte
	// Visibility is the new visibility setting.
	Visibility Visibility
	// Tags are the new tags.
	Tags []string
}

// VoicesService provides voice management operations.
type VoicesService struct {
	client *Client
}

// List returns one page of voices: your own (SelfOnly) or those of the
// public voice library. Request the next page while HasMore is non-nil and
// true; read Total as a count only when TotalIsExact is non-nil and true.
func (s *VoicesService) List(ctx context.Context, params *ListVoicesParams) (*PaginatedResponse[Voice], error) {
	if params == nil {
		params = &ListVoicesParams{}
	}

	// Build query parameters
	query := url.Values{}

	pageSize := params.PageSize
	if pageSize == 0 {
		pageSize = 10
	}
	query.Set("page_size", strconv.Itoa(pageSize))

	pageNumber := params.PageNumber
	if pageNumber == 0 {
		pageNumber = 1
	}
	query.Set("page_number", strconv.Itoa(pageNumber))

	if params.Title != "" {
		query.Set("title", params.Title)
	}
	if len(params.Tags) > 0 {
		for _, tag := range params.Tags {
			query.Add("tag", tag)
		}
	}
	if params.SelfOnly {
		query.Set("self", "true")
	}
	if params.AuthorID != "" {
		query.Set("author_id", params.AuthorID)
	}
	if len(params.Language) > 0 {
		for _, lang := range params.Language {
			query.Add("language", lang)
		}
	}
	if len(params.TitleLanguage) > 0 {
		for _, lang := range params.TitleLanguage {
			query.Add("title_language", lang)
		}
	}

	sortBy := params.SortBy
	if sortBy == "" {
		sortBy = "task_count"
		if params.Title != "" && !params.SelfOnly && params.AuthorID == "" {
			// A title search of the public library also matches descriptions
			// and tags. Sorted by use, the most used voices come first, however
			// weakly they match. The API does not rank a search of one's own
			// or one author's voices.
			sortBy = "score"
		}
	}
	query.Set("sort_by", sortBy)

	// Make request
	path := "/model?" + query.Encode()
	var result PaginatedResponse[Voice]
	if err := s.client.doJSONRequest(ctx, http.MethodGet, path, nil, &result, nil); err != nil {
		return nil, err
	}

	return &result, nil
}

// voicePath returns the API path of one voice, with the ID path-escaped so
// that it stays one path segment, or an error, before any request is made,
// for an ID that would not: an empty ID, "." or "..", or an ID containing
// "/". The server decodes "%2F" and resolves "." and ".." before it picks a
// route, so escaping alone does not keep those IDs in one segment. Every
// other ID is sent and the API decides; a segment can still name another
// operation of the API (see Get). The error does not quote the ID, only says
// what is wrong and its length, so a large input is not copied into it.
func voicePath(voiceID string) (string, error) {
	var problem string
	switch {
	case voiceID == "":
		problem = "it is empty"
	case voiceID == "." || voiceID == "..":
		problem = `it is "." or ".."`
	case strings.Contains(voiceID, "/"):
		problem = `it contains "/"`
	default:
		return "/model/" + url.PathEscape(voiceID), nil
	}
	return "", fmt.Errorf("fishaudio: invalid voice ID (%d bytes): %s", len(voiceID), problem)
}

// Get returns a voice by ID. A response without the voice's ID is an error:
// some IDs name another operation of the API rather than a voice.
func (s *VoicesService) Get(ctx context.Context, voiceID string) (*Voice, error) {
	path, err := voicePath(voiceID)
	if err != nil {
		return nil, err
	}
	var result Voice
	if err := s.client.doJSONRequest(ctx, http.MethodGet, path, nil, &result, nil); err != nil {
		return nil, err
	}
	if result.ID == "" {
		return nil, fmt.Errorf("fishaudio: Get got a response without a voice _id; the voice ID (%d bytes) may name another API endpoint", len(voiceID))
	}
	return &result, nil
}

// Create creates/clones a new voice.
func (s *VoicesService) Create(ctx context.Context, params *CreateVoiceParams) (*Voice, error) {
	if params == nil || len(params.Voices) == 0 {
		return nil, fmt.Errorf("voices are required")
	}

	visibility := params.Visibility
	if visibility == "" {
		visibility = VisibilityPrivate
	}
	trainMode := params.TrainMode
	if trainMode == "" {
		trainMode = TrainModeFast
	}
	enhanceQuality := true
	if params.EnhanceAudioQuality != nil {
		enhanceQuality = *params.EnhanceAudioQuality
	}

	req, err := s.client.newFormRequest(ctx, http.MethodPost, "/model", func(f *form) {
		f.field("title", params.Title)
		if params.Description != "" {
			f.field("description", params.Description)
		}
		f.field("visibility", string(visibility))
		f.field("type", "tts")
		f.field("train_mode", string(trainMode))
		f.field("enhance_audio_quality", strconv.FormatBool(enhanceQuality))
		// Lists are sent as one field per item: the API does not split a
		// value on commas, and a transcript can contain one.
		f.list("texts", params.Texts)
		f.list("tags", params.Tags)
		for i, voice := range params.Voices {
			f.file("voices", fmt.Sprintf("voice_%d.wav", i), voice)
		}
		if len(params.CoverImage) > 0 {
			f.file("cover_image", "cover.png", params.CoverImage)
		}
	})
	if err != nil {
		return nil, err
	}

	req, note := traceWrite(req, "/model", created("voice", "voices"))
	resp, err := s.client.httpClient.Do(req)
	if err != nil {
		return nil, s.client.connectionFailedURL(req.Context(), resp, note.withNote(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, newAPIError(resp.StatusCode, resp.Status, string(bodyBytes), resp.Header, s.client.apiKey)
	}

	var result Voice
	if err := decodeObject(resp, &result, s.client.apiKey); err != nil {
		return nil, err
	}

	return &result, nil
}

// Update updates voice metadata.
func (s *VoicesService) Update(ctx context.Context, voiceID string, params *UpdateVoiceParams) error {
	if params == nil {
		return nil
	}
	path, err := voicePath(voiceID)
	if err != nil {
		return err
	}

	req, err := s.client.newFormRequest(ctx, http.MethodPatch, path, func(f *form) {
		if params.Title != "" {
			f.field("title", params.Title)
		}
		if params.Description != "" {
			f.field("description", params.Description)
		}
		if params.Visibility != "" {
			f.field("visibility", string(params.Visibility))
		}
		f.list("tags", params.Tags)
		if len(params.CoverImage) > 0 {
			f.file("cover_image", "cover.png", params.CoverImage)
		}
	})
	if err != nil {
		return err
	}

	req, note := traceWrite(req, "/model/{voice_id}", updated)
	resp, err := s.client.httpClient.Do(req)
	if err != nil {
		return s.client.connectionFailedURL(req.Context(), resp, note.withNote(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return newAPIError(resp.StatusCode, resp.Status, string(bodyBytes), resp.Header, s.client.apiKey)
	}

	return nil
}

// Delete deletes a voice.
func (s *VoicesService) Delete(ctx context.Context, voiceID string) error {
	path, err := voicePath(voiceID)
	if err != nil {
		return err
	}
	req, err := s.client.newRequest(ctx, http.MethodDelete, path, nil, nil)
	if err != nil {
		return err
	}
	req, note := traceWrite(req, "/model/{voice_id}", deleted)
	resp, err := s.client.send(s.client.httpClient, req, note)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

// form writes a multipart form and keeps the first error, as bufio.Writer
// does: after an error every call does nothing, and finish reports the error.
type form struct {
	writer *multipart.Writer
	err    error
}

func newForm(w io.Writer) *form {
	return &form{writer: multipart.NewWriter(w)}
}

// field writes one form field.
func (f *form) field(name, value string) {
	if f.err == nil {
		f.err = f.writer.WriteField(name, value)
	}
}

// list writes one form field named name for each value, in order.
func (f *form) list(name string, values []string) {
	for _, v := range values {
		f.field(name, v)
	}
}

// file writes a file part.
func (f *form) file(field, filename string, data []byte) {
	if f.err != nil {
		return
	}
	part, err := f.writer.CreateFormFile(field, filename)
	if err == nil {
		_, err = part.Write(data)
	}
	f.err = err
}

// finish closes the form and returns its content type and the first error.
func (f *form) finish() (string, error) {
	if f.err == nil {
		f.err = f.writer.Close()
	}
	return f.writer.FormDataContentType(), f.err
}

// newFormRequest returns a request to path whose body is the multipart form
// that build writes, with the SDK's headers.
func (c *Client) newFormRequest(ctx context.Context, method, path string, build func(*form)) (*http.Request, error) {
	var body bytes.Buffer
	f := newForm(&body)
	build(f)
	contentType, err := f.finish()
	var req *http.Request
	if err == nil {
		req, err = http.NewRequestWithContext(ctx, method, c.baseURL+path, &body)
	}
	if err != nil {
		return nil, maskURLError(err, c.apiKey)
	}
	setAuthorization(req.Header, c.apiKey)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", userAgent)
	return req, checkHeaderValues(req.Header)
}
