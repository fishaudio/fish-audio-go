package fishaudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestVoicesService_List_DefaultParams(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("Method = %q, want %q", r.Method, http.MethodGet)
		}

		// Check default query params
		query := r.URL.Query()
		if query.Get("page_size") != "10" {
			t.Errorf("page_size = %q, want %q", query.Get("page_size"), "10")
		}
		if query.Get("page_number") != "1" {
			t.Errorf("page_number = %q, want %q", query.Get("page_number"), "1")
		}
		if query.Get("sort_by") != "task_count" {
			t.Errorf("sort_by = %q, want %q", query.Get("sort_by"), "task_count")
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(PaginatedResponse[Voice]{
			Total: 0,
			Items: []Voice{},
		})
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	_, err := client.Voices.List(context.Background(), nil)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
}

func TestVoicesService_List_WithParams(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()

		if query.Get("page_size") != "20" {
			t.Errorf("page_size = %q, want %q", query.Get("page_size"), "20")
		}
		if query.Get("page_number") != "3" {
			t.Errorf("page_number = %q, want %q", query.Get("page_number"), "3")
		}
		if query.Get("title") != "Test Voice" {
			t.Errorf("title = %q, want %q", query.Get("title"), "Test Voice")
		}
		if query.Get("self") != "true" {
			t.Errorf("self = %q, want %q", query.Get("self"), "true")
		}
		if query.Get("author_id") != "author-123" {
			t.Errorf("author_id = %q, want %q", query.Get("author_id"), "author-123")
		}
		if query.Get("sort_by") != "created_at" {
			t.Errorf("sort_by = %q, want %q", query.Get("sort_by"), "created_at")
		}

		// Check multi-value params
		tags := query["tag"]
		if len(tags) != 2 || tags[0] != "english" || tags[1] != "female" {
			t.Errorf("tags = %v, want [english, female]", tags)
		}

		languages := query["language"]
		if len(languages) != 2 || languages[0] != "en" || languages[1] != "zh" {
			t.Errorf("languages = %v, want [en, zh]", languages)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(PaginatedResponse[Voice]{
			Total: 0,
			Items: []Voice{},
		})
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	_, err := client.Voices.List(context.Background(), &ListVoicesParams{
		PageSize:   20,
		PageNumber: 3,
		Title:      "Test Voice",
		Tags:       []string{"english", "female"},
		SelfOnly:   true,
		AuthorID:   "author-123",
		Language:   []string{"en", "zh"},
		SortBy:     "created_at",
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
}

func TestVoicesService_List_SortOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params *ListVoicesParams
		want   string
	}{
		{"title", &ListVoicesParams{Title: "narrator"}, "score"},
		{"title in own voices", &ListVoicesParams{Title: "narrator", SelfOnly: true}, "task_count"},
		{"title in one author's voices", &ListVoicesParams{Title: "narrator", AuthorID: "a"}, "task_count"},
		{"title and sort order", &ListVoicesParams{Title: "narrator", SortBy: "task_count"}, "task_count"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.URL.Query().Get("sort_by")
				_, _ = io.WriteString(w, `{"total":0,"items":[]}`)
			}))
			defer server.Close()

			client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
			if _, err := client.Voices.List(context.Background(), tc.params); err != nil {
				t.Fatalf("List() error = %v", err)
			}
			if got != tc.want {
				t.Errorf("sort_by = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVoicesService_List_Response(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(PaginatedResponse[Voice]{
			Total: 2,
			Items: []Voice{
				{ID: "voice-1", Title: "Voice One"},
				{ID: "voice-2", Title: "Voice Two"},
			},
		})
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	result, err := client.Voices.List(context.Background(), nil)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}

	if result.Total != 2 {
		t.Errorf("Total = %d, want %d", result.Total, 2)
	}
	if len(result.Items) != 2 {
		t.Errorf("Items length = %d, want %d", len(result.Items), 2)
	}
	if result.Items[0].ID != "voice-1" {
		t.Errorf("Items[0].ID = %q, want %q", result.Items[0].ID, "voice-1")
	}
}

func TestVoicesService_List_PagingFields(t *testing.T) {
	// By page size: 30 has the paging fields the public voice library sends on
	// its last reachable page; 1 has none of the paging fields, 2 sends them as null.
	bodies := map[string]string{
		"30": `{"total":1020,"items":[],"has_more":false,"total_is_exact":false,"window_limited":true,"max_offset":1000,"accessible_upper_bound":1020}`,
		"1":  `{"total":1,"items":[]}`,
		"2":  `{"total":1,"items":[],"has_more":null,"total_is_exact":null,"window_limited":null,"max_offset":null,"accessible_upper_bound":null}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, bodies[r.URL.Query().Get("page_size")])
	}))
	defer server.Close()
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))

	page, err := client.Voices.List(context.Background(), &ListVoicesParams{PageSize: 30, PageNumber: 34})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if page.HasMore == nil || *page.HasMore || page.TotalIsExact == nil || *page.TotalIsExact ||
		page.WindowLimited == nil || !*page.WindowLimited ||
		page.MaxOffset == nil || *page.MaxOffset != 1000 ||
		page.AccessibleUpperBound == nil || *page.AccessibleUpperBound != 1020 {
		t.Errorf("paging fields = %+v, want has_more false, total_is_exact false, window_limited true, 1000, 1020", page)
	}

	for _, size := range []int{1, 2} {
		page, err := client.Voices.List(context.Background(), &ListVoicesParams{PageSize: size})
		if err != nil {
			t.Fatalf("List() error = %v", err)
		}
		if page.Total != 1 || page.HasMore != nil || page.TotalIsExact != nil || page.WindowLimited != nil ||
			page.MaxOffset != nil || page.AccessibleUpperBound != nil {
			t.Errorf("page size %d: got %+v, want Total 1 and nil paging fields", size, page)
		}
	}
}

func TestVoicesService_Get(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("Method = %q, want %q", r.Method, http.MethodGet)
		}
		if !strings.HasSuffix(r.URL.Path, "/voice-123") {
			t.Errorf("Path = %q, want suffix %q", r.URL.Path, "/voice-123")
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Voice{
			ID:    "voice-123",
			Title: "Test Voice",
		})
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	voice, err := client.Voices.Get(context.Background(), "voice-123")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	if voice.ID != "voice-123" {
		t.Errorf("ID = %q, want %q", voice.ID, "voice-123")
	}
	if voice.Title != "Test Voice" {
		t.Errorf("Title = %q, want %q", voice.Title, "Test Voice")
	}
}

func TestVoicesService_Create_RequiresVoices(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"))

	// Test with nil params
	_, err := client.Voices.Create(context.Background(), nil)
	if err == nil {
		t.Error("Create(nil) should return error")
	}

	// Test with empty voices
	_, err = client.Voices.Create(context.Background(), &CreateVoiceParams{
		Title:  "Test",
		Voices: [][]byte{},
	})
	if err == nil {
		t.Error("Create with empty voices should return error")
	}
}

func TestVoicesService_Create_Defaults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("Method = %q, want %q", r.Method, http.MethodPost)
		}

		// Parse multipart form
		err := r.ParseMultipartForm(10 << 20)
		if err != nil {
			t.Errorf("ParseMultipartForm error = %v", err)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}

		// Check defaults
		if r.FormValue("visibility") != "private" {
			t.Errorf("visibility = %q, want %q", r.FormValue("visibility"), "private")
		}
		if r.FormValue("train_mode") != "fast" {
			t.Errorf("train_mode = %q, want %q", r.FormValue("train_mode"), "fast")
		}
		if r.FormValue("enhance_audio_quality") != "true" {
			t.Errorf("enhance_audio_quality = %q, want %q", r.FormValue("enhance_audio_quality"), "true")
		}
		if r.FormValue("type") != "tts" {
			t.Errorf("type = %q, want %q", r.FormValue("type"), "tts")
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Voice{ID: "new-voice"})
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	_, err := client.Voices.Create(context.Background(), &CreateVoiceParams{
		Title:  "Test Voice",
		Voices: [][]byte{[]byte("audio data")},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
}

func TestVoicesService_Delete(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("Method = %q, want %q", r.Method, http.MethodDelete)
		}
		if !strings.HasSuffix(r.URL.Path, "/voice-123") {
			t.Errorf("Path = %q, want suffix %q", r.URL.Path, "/voice-123")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	err := client.Voices.Delete(context.Background(), "voice-123")
	if err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
}

func TestVoicesService_Update_NilParams(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"))
	err := client.Voices.Update(context.Background(), "voice-123", nil)
	if err != nil {
		t.Errorf("Update(nil) should not error, got %v", err)
	}
}

func TestVoicesService_Create_AllFields(t *testing.T) {
	enhanceQuality := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("Method = %q, want %q", r.Method, http.MethodPost)
		}

		err := r.ParseMultipartForm(10 << 20)
		if err != nil {
			t.Errorf("ParseMultipartForm error = %v", err)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}

		// Check all form fields
		if r.FormValue("title") != "My Voice" {
			t.Errorf("title = %q, want %q", r.FormValue("title"), "My Voice")
		}
		if r.FormValue("description") != "A test voice" {
			t.Errorf("description = %q, want %q", r.FormValue("description"), "A test voice")
		}
		if r.FormValue("visibility") != "public" {
			t.Errorf("visibility = %q, want %q", r.FormValue("visibility"), "public")
		}
		// One sample per file and one transcript per sample, paired by
		// position; a transcript keeps its commas.
		type sample struct{ file, audio, text string }
		var got []sample
		texts := r.MultipartForm.Value["texts"]
		for i, fh := range r.MultipartForm.File["voices"] {
			var audio []byte
			if f, err := fh.Open(); err == nil {
				audio, _ = io.ReadAll(f)
				_ = f.Close()
			}
			s := sample{file: fh.Filename, audio: string(audio)}
			if i < len(texts) {
				s.text = texts[i]
			}
			got = append(got, s)
		}
		want := []sample{
			{"voice_0.wav", "first audio", "Hello, world."},
			{"voice_1.wav", "second audio", "Yes, it is."},
		}
		if !reflect.DeepEqual(got, want) || len(texts) != len(want) {
			t.Errorf("samples = %q (texts %q), want %q", got, texts, want)
		}
		if got, want := r.MultipartForm.Value["tags"], []string{"english", "female"}; !reflect.DeepEqual(got, want) {
			t.Errorf("tags = %q, want %q", got, want)
		}
		if r.FormValue("enhance_audio_quality") != "false" {
			t.Errorf("enhance_audio_quality = %q, want %q", r.FormValue("enhance_audio_quality"), "false")
		}

		// Check cover image
		cover, coverHeader, err := r.FormFile("cover_image")
		if err != nil {
			t.Errorf("FormFile(cover_image) error = %v", err)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		defer func() { _ = cover.Close() }()

		if coverHeader.Filename != "cover.png" {
			t.Errorf("cover filename = %q, want %q", coverHeader.Filename, "cover.png")
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Voice{ID: "new-voice", Title: "My Voice"})
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	voice, err := client.Voices.Create(context.Background(), &CreateVoiceParams{
		Title:               "My Voice",
		Description:         "A test voice",
		Visibility:          VisibilityPublic,
		Voices:              [][]byte{[]byte("first audio"), []byte("second audio")},
		Texts:               []string{"Hello, world.", "Yes, it is."},
		Tags:                []string{"english", "female"},
		CoverImage:          []byte("image data"),
		EnhanceAudioQuality: &enhanceQuality,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if voice.ID != "new-voice" {
		t.Errorf("voice.ID = %q, want %q", voice.ID, "new-voice")
	}
}

func TestVoicesService_Create_MultipleVoices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := r.ParseMultipartForm(10 << 20)
		if err != nil {
			t.Errorf("ParseMultipartForm error = %v", err)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}

		// Check multiple voice files
		files := r.MultipartForm.File["voices"]
		if len(files) != 2 {
			t.Errorf("voices file count = %d, want %d", len(files), 2)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if files[0].Filename != "voice_0.wav" {
			t.Errorf("voices[0] filename = %q, want %q", files[0].Filename, "voice_0.wav")
		}
		if files[1].Filename != "voice_1.wav" {
			t.Errorf("voices[1] filename = %q, want %q", files[1].Filename, "voice_1.wav")
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Voice{ID: "multi-voice"})
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	voice, err := client.Voices.Create(context.Background(), &CreateVoiceParams{
		Title:  "Multi Voice",
		Voices: [][]byte{[]byte("audio1"), []byte("audio2")},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if voice.ID != "multi-voice" {
		t.Errorf("voice.ID = %q, want %q", voice.ID, "multi-voice")
	}
}

func TestVoicesService_Create_ErrorResponse(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
	}{
		{"unauthorized", 401},
		{"rate_limited", 429},
		{"server_error", 500},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.statusCode)
				_, _ = w.Write([]byte(`{"error": "test"}`))
			}))
			defer server.Close()

			client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
			_, err := client.Voices.Create(context.Background(), &CreateVoiceParams{
				Title:  "Test",
				Voices: [][]byte{[]byte("audio")},
			})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}

func TestVoicesService_Update_AllFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			t.Errorf("Method = %q, want %q", r.Method, http.MethodPatch)
		}
		if !strings.HasSuffix(r.URL.Path, "/model/voice-123") {
			t.Errorf("Path = %q, want suffix %q", r.URL.Path, "/model/voice-123")
		}

		err := r.ParseMultipartForm(10 << 20)
		if err != nil {
			t.Errorf("ParseMultipartForm error = %v", err)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}

		if r.FormValue("title") != "Updated Title" {
			t.Errorf("title = %q, want %q", r.FormValue("title"), "Updated Title")
		}
		if r.FormValue("description") != "Updated desc" {
			t.Errorf("description = %q, want %q", r.FormValue("description"), "Updated desc")
		}
		if r.FormValue("visibility") != "public" {
			t.Errorf("visibility = %q, want %q", r.FormValue("visibility"), "public")
		}
		if got, want := r.MultipartForm.Value["tags"], []string{"tag1", "tag2"}; !reflect.DeepEqual(got, want) {
			t.Errorf("tags = %q, want %q", got, want)
		}

		// Check cover image
		cover, _, err := r.FormFile("cover_image")
		if err != nil {
			t.Errorf("FormFile(cover_image) error = %v", err)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		defer func() { _ = cover.Close() }()

		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	err := client.Voices.Update(context.Background(), "voice-123", &UpdateVoiceParams{
		Title:       "Updated Title",
		Description: "Updated desc",
		Visibility:  VisibilityPublic,
		Tags:        []string{"tag1", "tag2"},
		CoverImage:  []byte("new image"),
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
}

func TestVoicesService_Update_PartialFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := r.ParseMultipartForm(10 << 20)
		if err != nil {
			t.Errorf("ParseMultipartForm error = %v", err)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}

		// Only title should be present
		if r.FormValue("title") != "New Title" {
			t.Errorf("title = %q, want %q", r.FormValue("title"), "New Title")
		}
		// Description should not be present (empty means not set)
		if r.FormValue("description") != "" {
			t.Errorf("description = %q, want empty", r.FormValue("description"))
		}
		if r.FormValue("visibility") != "" {
			t.Errorf("visibility = %q, want empty", r.FormValue("visibility"))
		}

		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	err := client.Voices.Update(context.Background(), "voice-123", &UpdateVoiceParams{
		Title: "New Title",
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
}

func TestVoicesService_Update_ErrorResponse(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
	}{
		{"unauthorized", 401},
		{"rate_limited", 429},
		{"server_error", 500},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.statusCode)
				_, _ = w.Write([]byte(`{"error": "test"}`))
			}))
			defer server.Close()

			client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
			err := client.Voices.Update(context.Background(), "voice-123", &UpdateVoiceParams{
				Title: "Test",
			})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}

var errDiskFull = errors.New("disk full")

// limitedWriter accepts room bytes, then refuses every write. It counts the
// writes it is asked for.
type limitedWriter struct{ room, writes int }

func (w *limitedWriter) Write(p []byte) (int, error) {
	w.writes++
	if len(p) > w.room {
		return 0, errDiskFull
	}
	w.room -= len(p)
	return len(p), nil
}

// The form keeps its first error: later calls write nothing, and finish
// reports that error.
func TestForm_KeepsFirstError(t *testing.T) {
	t.Run("field", func(t *testing.T) {
		w := &limitedWriter{}
		f := newForm(w)
		f.field("title", "T")
		f.list("tags", []string{"a", "b"})
		f.file("voices", "voice_0.wav", []byte("audio"))
		if _, err := f.finish(); !errors.Is(err, errDiskFull) {
			t.Errorf("finish() error = %v, want the first write error", err)
		}
		if w.writes != 1 {
			t.Errorf("writer was asked for %d writes, want 1: nothing after the error", w.writes)
		}
	})
	t.Run("file data", func(t *testing.T) {
		// Room for the file part's header only.
		var header bytes.Buffer
		_, _ = multipart.NewWriter(&header).CreateFormFile("voices", "voice_0.wav")
		w := &limitedWriter{room: header.Len()}
		f := newForm(w)
		f.file("voices", "voice_0.wav", []byte("audio"))
		f.field("title", "T")
		if _, err := f.finish(); !errors.Is(err, errDiskFull) {
			t.Errorf("finish() error = %v, want the audio write error", err)
		}
		if w.writes != 2 {
			t.Errorf("writer was asked for %d writes, want 2 (header, then the refused data)", w.writes)
		}
	})
}

// A request that cannot be built is not sent, and its error is returned.
func TestVoicesService_RequestThatCannotBeBuilt(t *testing.T) {
	var reached int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
	}))
	defer server.Close()

	// The voice ID is path-escaped, so the control character is in the base
	// URL.
	bad := NewClient(WithAPIKey("k"), WithBaseURL(server.URL+"/\x7f"))
	err := bad.Voices.Update(context.Background(), "id", &UpdateVoiceParams{Title: "t"})
	if err == nil || !strings.Contains(err.Error(), "invalid control character") {
		t.Errorf("Update() error = %v, want the URL error", err)
	}
	_, err = bad.Voices.Create(context.Background(), &CreateVoiceParams{Title: "t", Voices: [][]byte{[]byte("a")}})
	if err == nil || !strings.Contains(err.Error(), "invalid control character") {
		t.Errorf("Create() error = %v, want the URL error", err)
	}
	if reached != 0 {
		t.Errorf("server reached %d times, want 0", reached)
	}
}
