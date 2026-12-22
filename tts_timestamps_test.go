package fishaudio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

// sseFrame is one `message` event as POST /v1/tts/stream/with-timestamp sends it.
func sseFrame(t *testing.T, fields map[string]any) string {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return "event: message\ndata: " + string(data) + "\n\n"
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func segs(words ...any) []map[string]any {
	var out []map[string]any
	for i := 0; i < len(words); i += 3 {
		out = append(out, map[string]any{"text": words[i], "start": words[i+1], "end": words[i+2]})
	}
	return out
}

// twoChunks: two text chunks; the second starts at 2 s. The first has two
// snapshots, the second one.
func twoChunks(t *testing.T) []string {
	return []string{
		sseFrame(t, map[string]any{"audio_base64": b64("aa"), "content": "Hello world.", "alignment": nil, "chunk_seq": 0, "chunk_audio_offset_sec": 0}),
		sseFrame(t, map[string]any{"audio_base64": b64("bb"), "content": "Hello world.", "alignment": map[string]any{"segments": segs("Hello", 0, 0.4), "audio_duration": 0.5}, "chunk_seq": 0, "chunk_audio_offset_sec": 0}),
		sseFrame(t, map[string]any{"audio_base64": b64("cc"), "content": "Hello world.", "alignment": map[string]any{"segments": segs("Hello", 0, 0.4, "world", 0.5, 1.9), "audio_duration": 2}, "chunk_seq": 0, "chunk_audio_offset_sec": 0}),
		sseFrame(t, map[string]any{"audio_base64": b64("dd"), "content": "Bye.", "alignment": map[string]any{"segments": segs("Bye", 0.1, 0.6), "audio_duration": 0.8}, "chunk_seq": 1, "chunk_audio_offset_sec": 2}),
	}
}

// sseServer answers with frames, each flushed on its own. With hold, it keeps
// the response open afterwards until the client goes away. closed is closed
// when the handler returns, that is when the client has gone or the body ended.
type sseServer struct {
	*httptest.Server
	mu      sync.Mutex
	reqs    []*http.Request
	bodies  [][]byte
	closed  chan struct{}
	frames  []string
	hold    bool
	breakup bool
}

func newSSEServer(t *testing.T, frames []string, hold bool) *sseServer {
	s := &sseServer{frames: frames, hold: hold, closed: make(chan struct{}, 8)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { s.closed <- struct{}{} }()
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, r)
		s.bodies = append(s.bodies, body)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Fish-Trace-Id", "trace-1")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for _, f := range s.frames {
			if _, err := io.WriteString(w, f); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(2 * time.Millisecond)
		}
		if s.breakup {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		if s.hold {
			<-r.Context().Done()
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// waitClosed fails the test unless the server saw the client go away.
func (s *sseServer) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-s.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("the connection was not closed")
	}
}

func tsClient(url string) *Client {
	return NewClient(WithAPIKey("test-key"), WithBaseURL(url))
}

func collectAudio(t *testing.T, stream *TTSTimestampStream) ([]string, [][]string) {
	t.Helper()
	var audio []string
	var seen [][]string
	for stream.Next() {
		audio = append(audio, string(stream.Event().Audio))
		var words []string
		for _, s := range stream.Segments() {
			words = append(words, s.Text)
		}
		seen = append(seen, words)
	}
	return audio, seen
}

func TestTTSTimestamps_Request(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), false)
	params := &ConvertParams{Text: "Hello world. Bye.", ReferenceID: "voice-1", Format: AudioFormatOpus, Model: ModelS21Pro}
	if _, err := tsClient(srv.URL).TTS.ConvertWithTimestamps(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	r := srv.reqs[0]
	if r.Method != http.MethodPost || r.URL.Path != "/v1/tts/stream/with-timestamp" {
		t.Errorf("request = %s %s", r.Method, r.URL.Path)
	}
	for name, want := range map[string]string{"Model": "s2.1-pro", "Accept": "text/event-stream", "Content-Type": "application/json", "Authorization": "Bearer test-key"} {
		if got := r.Header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	want := `{"text":"Hello world. Bye.","format":"opus","reference_id":"voice-1"}`
	if string(srv.bodies[0]) != want {
		t.Errorf("body = %s, want %s", srv.bodies[0], want)
	}
}

func TestTTSTimestamps_DefaultModelAndReferencesAsMessagePack(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), false)
	params := &StreamParams{Text: "Hi", References: []ReferenceAudio{{Audio: []byte{1, 2}, Text: "ref"}}}
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), params)
	if err != nil {
		t.Fatal(err)
	}
	_ = stream.Close()
	if got := srv.reqs[0].Header.Get("Model"); got != "s3-pro" {
		t.Errorf("model = %q, want s3-pro", got)
	}
	if got := srv.reqs[0].Header.Get("Content-Type"); got != "application/msgpack" {
		t.Errorf("content type = %q, want application/msgpack", got)
	}
	var body map[string]any
	if err := msgpack.Unmarshal(srv.bodies[0], &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"text": "Hi", "references": []any{map[string]any{"audio": []byte{1, 2}, "text": "ref"}}}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body = %#v, want %#v", body, want)
	}
}

func TestTTSTimestamps_NilParams(t *testing.T) {
	if _, err := NewClient(WithAPIKey("k")).TTS.StreamWithTimestamps(context.Background(), nil); !errors.Is(err, errNilParams) {
		t.Errorf("err = %v, want errNilParams", err)
	}
}

func TestTTSTimestamps_StatusErrorFromTheCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"message":"Reference not found","status":400}`)
	}))
	defer srv.Close()
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi", ReferenceID: "nope"})
	var bad *BadRequestError
	if stream != nil || !errors.As(err, &bad) || !strings.Contains(err.Error(), "Reference not found") {
		t.Fatalf("stream = %v, err = %v; want a *BadRequestError", stream, err)
	}
}

func TestTTSTimestamps_EventsAndTimeline(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), false)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if got := stream.Header.Get("X-Fish-Trace-Id"); got != "trace-1" {
		t.Errorf("trace id = %q", got)
	}
	audio, seen := collectAudio(t, stream)
	if err := stream.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(audio, []string{"aa", "bb", "cc", "dd"}) {
		t.Errorf("audio = %v", audio)
	}
	// Each snapshot replaces the one before for its chunk, never appends to it.
	want := [][]string{nil, {"Hello"}, {"Hello", "world"}, {"Hello", "world", "Bye"}}
	if !reflect.DeepEqual(seen, want) {
		t.Errorf("segments seen = %v, want %v", seen, want)
	}
	wantSegs := []TTSTimestampSegment{{"Hello", 0, 0.4}, {"world", 0.5, 1.9}, {"Bye", 2.1, 2.6}}
	if got := stream.Segments(); !reflect.DeepEqual(got, wantSegs) {
		t.Errorf("Segments() = %v, want %v", got, wantSegs)
	}
	if stream.Next() {
		t.Error("Next after the end returned true")
	}
}

func TestTTSTimestamps_ConvertResult(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), false)
	result, err := tsClient(srv.URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Audio) != "aabbccdd" {
		t.Errorf("audio = %q", result.Audio)
	}
	if d, ok := result.Duration.Get(); !ok || d != 2.8 {
		t.Errorf("duration = %v, %v; want 2.8", d, ok)
	}
	if len(result.Segments) != 3 || result.Segments[2].Start != 2.1 {
		t.Errorf("segments = %v", result.Segments)
	}
	if result.Header.Get("X-Fish-Trace-Id") != "trace-1" {
		t.Error("result has no response headers")
	}
}

func TestTTSTimestamps_NoTimings(t *testing.T) {
	frames := []string{sseFrame(t, map[string]any{"audio_base64": b64("aa"), "content": "[sigh]", "alignment": nil, "chunk_seq": 0, "chunk_audio_offset_sec": 0})}
	result, err := tsClient(newSSEServer(t, frames, false).URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "[sigh]"})
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Audio) != "aa" || len(result.Segments) != 0 || result.Segments == nil || result.Duration.IsSet() {
		t.Errorf("result = %+v; want the audio, empty segments, no duration", result)
	}
}

func TestTTSTimestamps_LastChunkWithoutTimingsHasNoDuration(t *testing.T) {
	frames := []string{twoChunks(t)[1], sseFrame(t, map[string]any{"audio_base64": b64("zz"), "content": "[sigh]", "alignment": nil, "chunk_seq": 1, "chunk_audio_offset_sec": 0.5})}
	result, err := tsClient(newSSEServer(t, frames, false).URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Segments) != 1 || result.Duration.IsSet() {
		t.Errorf("segments = %v, duration set = %v", result.Segments, result.Duration.IsSet())
	}
}

func TestTTSTimestamps_EmptyBody(t *testing.T) {
	result, err := tsClient(newSSEServer(t, nil, false).URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
	if err != nil || len(result.Audio) != 0 || len(result.Segments) != 0 || result.Duration.IsSet() {
		t.Errorf("result = %+v, err = %v", result, err)
	}
}

func TestTTSTimestamps_SkipsCommentsAndOtherEvents(t *testing.T) {
	frames := append([]string{": keep-alive\n\n", "event: ping\ndata: {}\n\n"}, twoChunks(t)[0])
	result, err := tsClient(newSSEServer(t, frames, false).URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
	if err != nil || string(result.Audio) != "aa" {
		t.Errorf("result = %+v, err = %v", result, err)
	}
}

func TestTTSTimestamps_CollectAfterNextIsRefused(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), false)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	stream.Next()
	if _, err := stream.Collect(); err == nil || !strings.Contains(err.Error(), "Collect must be called before Next") {
		t.Errorf("err = %v", err)
	}
}

func TestTTSTimestamps_ErrorEvent(t *testing.T) {
	frames := []string{twoChunks(t)[0], "event: error\ndata: synthesis failed\n\n", twoChunks(t)[1]}
	srv := newSSEServer(t, frames, true)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	audio, _ := collectAudio(t, stream)
	var streamErr *TTSStreamError
	if !errors.As(stream.Err(), &streamErr) || streamErr.Kind != TTSStreamServerError || streamErr.Message != "text-to-speech stream failed: synthesis failed" {
		t.Fatalf("err = %v; want a *TTSStreamError", stream.Err())
	}
	var fishErr FishAudioError
	if !errors.As(stream.Err(), &fishErr) {
		t.Error("not a FishAudioError")
	}
	if streamErr.Header.Get("X-Fish-Trace-Id") != "trace-1" || streamErr.TraceID != "trace-1" {
		t.Error("the error has no trace id")
	}
	if !reflect.DeepEqual(audio, []string{"aa"}) {
		t.Errorf("audio before the error = %v", audio)
	}
	srv.waitClosed(t)
}

func TestTTSTimestamps_MalformedEvents(t *testing.T) {
	for name, frame := range map[string]string{
		"data that is not JSON":         "data: {not json\n\n",
		"JSON that is not an object":    "data: [1]\n\n",
		"no audio":                      `data: {"content":"x","chunk_seq":0}` + "\n\n",
		"audio that is not base64":      `data: {"audio_base64":"%%%","chunk_seq":0}` + "\n\n",
		"a malformed alignment":         `data: {"audio_base64":"","alignment":{"segments":"x"},"chunk_seq":0}` + "\n\n",
		"an alignment without times":    `data: {"audio_base64":"","alignment":{"segments":[]},"chunk_seq":0}` + "\n\n",
		"a segment without times":       `data: {"audio_base64":"","alignment":{"segments":[{"text":"a"}],"audio_duration":1},"chunk_seq":0}` + "\n\n",
		"a null chunk_seq":              `data: {"audio_base64":"","chunk_seq":null}` + "\n\n",
		"a null offset":                 `data: {"audio_base64":"","chunk_seq":0,"chunk_audio_offset_sec":null}` + "\n\n",
		"a null content":                `data: {"audio_base64":"","content":null,"chunk_seq":0}` + "\n\n",
		"a null audio":                  `data: {"audio_base64":null,"chunk_seq":0}` + "\n\n",
		"base64 without padding":        `data: {"audio_base64":"QQ","chunk_seq":0}` + "\n\n",
		"base64 with a line break":      `data: {"audio_base64":"QQ\\n==","chunk_seq":0}` + "\n\n",
		"a fractional chunk_seq":        `data: {"audio_base64":"","chunk_seq":1.5}` + "\n\n",
		"an offset that is a string":    `data: {"audio_base64":"","chunk_seq":0,"chunk_audio_offset_sec":"1"}` + "\n\n",
		"null instead of an object":     "data: null\n\n",
		"a number instead of an object": "data: 1\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			srv := newSSEServer(t, []string{twoChunks(t)[0], frame, twoChunks(t)[1]}, true)
			_, err := tsClient(srv.URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
			var streamErr *TTSStreamError
			if !errors.As(err, &streamErr) || streamErr.Kind != TTSStreamMalformedEvent || !strings.HasPrefix(streamErr.Message, "unexpected event in text-to-speech stream: ") {
				t.Fatalf("err = %v; want a *TTSStreamError for an unexpected event", err)
			}
			if streamErr.Header.Get("X-Fish-Trace-Id") != "trace-1" || streamErr.TraceID != "trace-1" {
				t.Error("the error has no trace id")
			}
			srv.waitClosed(t)
		})
	}
}

func TestTTSTimestamps_EndsInsideAnEvent(t *testing.T) {
	full := twoChunks(t)[1]
	for name, last := range map[string]string{
		"inside a line":                  full[:40],
		"without the closing blank line": full[:len(full)-1],
		"after an event line only":       "event: message\n",
		"after an error event line only": "event: error\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			srv := newSSEServer(t, []string{twoChunks(t)[0], last}, false)
			_, err := tsClient(srv.URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
			var streamErr *TTSStreamError
			if !errors.As(err, &streamErr) || streamErr.Kind != TTSStreamIncomplete || !strings.Contains(err.Error(), "ended in the middle of an event") {
				t.Fatalf("err = %v; want a *TTSStreamError for a stream cut inside an event", err)
			}
		})
	}
}

func TestTTSTimestamps_LostConnection(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t)[:1], false)
	srv.breakup = true
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	audio, _ := collectAudio(t, stream)
	if !reflect.DeepEqual(audio, []string{"aa"}) {
		t.Errorf("audio = %v", audio)
	}
	var streamErr *TTSStreamError
	if !errors.As(stream.Err(), &streamErr) || streamErr.Kind != TTSStreamIncomplete || streamErr.Err == nil || streamErr.Header.Get("X-Fish-Trace-Id") != "trace-1" || streamErr.TraceID != "trace-1" {
		t.Fatalf("err = %v; want an incomplete *TTSStreamError wrapping the read error", stream.Err())
	}
}

// The review's case: Content-Length promises more than arrives.
func TestTTSTimestamps_TruncatedBodyKeepsTheHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Fish-Trace-Id", "tr")
		w.Header().Set("Content-Length", "500")
		_, _ = io.WriteString(w, twoChunks(t)[0])
	}))
	defer srv.Close()
	result, err := tsClient(srv.URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
	var streamErr *TTSStreamError
	if result != nil || !errors.As(err, &streamErr) || streamErr.Kind != TTSStreamIncomplete || !errors.Is(err, io.ErrUnexpectedEOF) || streamErr.Header.Get("X-Fish-Trace-Id") != "tr" || streamErr.TraceID != "tr" {
		t.Fatalf("result = %v, err = %v", result, err)
	}
}

func TestTTSTimestamps_CloseAfterFirstEvent(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), true)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Next() {
		t.Fatal(stream.Err())
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if stream.Next() || stream.Err() != nil {
		t.Errorf("after Close: Next true or Err = %v", stream.Err())
	}
	_ = stream.Close()
	srv.waitClosed(t)
}

func TestTTSTimestamps_CloseFromAnotherGoroutineEndsAWaitingNext(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t)[:1], true)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Next() {
		t.Fatal(stream.Err())
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = stream.Close()
	}()
	if stream.Next() {
		t.Fatal("Next returned true after Close")
	}
	if err := stream.Err(); err != nil {
		t.Errorf("Err = %v after Close, want nil", err)
	}
	srv.waitClosed(t)
}

func TestTTSTimestamps_ContextCancelStopsAWaitingNext(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t)[:1], true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(ctx, &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Next() {
		t.Fatal(stream.Err())
	}
	time.AfterFunc(20*time.Millisecond, cancel)
	if stream.Next() {
		t.Fatal("Next returned true after cancel")
	}
	var streamErr *TTSStreamError
	if !errors.Is(stream.Err(), context.Canceled) || !errors.As(stream.Err(), &streamErr) || streamErr.Kind != TTSStreamClosed || streamErr.Header.Get("X-Fish-Trace-Id") != "trace-1" || streamErr.TraceID != "trace-1" {
		t.Errorf("Err = %v, want a closed *TTSStreamError wrapping context.Canceled", stream.Err())
	}
	srv.waitClosed(t)
}

func TestTTSTimestamps_ContextCancelBeforeHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// Read first: the server notices a client that went away only after the body.
		_, _ = io.ReadAll(r.Body)
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	if _, err := tsClient(srv.URL).TTS.StreamWithTimestamps(ctx, &StreamParams{Text: "Hi"}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestSSEDecoder_Framing(t *testing.T) {
	const body = "event: message\ndata: {\"a\":1}\n\ndata: line 1\ndata: line 2\n\nevent: error\ndata: x\n\n"
	want := []sseEvent{{"message", `{"a":1}`}, {"message", "line 1\nline 2"}, {"error", "x"}}
	for _, newline := range []string{"\n", "\r\n", "\r"} {
		b := []byte(strings.ReplaceAll(body, "\n", newline))
		for i := 0; i <= len(b); i++ {
			var d sseDecoder
			got := append(d.feed(b[:i]), d.feed(b[i:])...)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("newline %q split at %d: %v", newline, i, got)
			}
		}
	}
	var d sseDecoder
	var got []sseEvent
	for _, c := range []byte(body) {
		got = append(got, d.feed([]byte{c})...)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("byte by byte: %v", got)
	}
}

func TestSSEDecoder_EdgeCases(t *testing.T) {
	var d sseDecoder
	if got := d.feed([]byte("data: x\r\r")); !reflect.DeepEqual(got, []sseEvent{{"message", "x"}}) {
		t.Errorf("a CR-terminated event waits for more bytes: %v", got)
	}
	d = sseDecoder{}
	if got := d.feed([]byte("\xef\xbb\xbf: hi\nid: 1\nretry: 5\ndata\n\ndata:no space\n\nevent: ping\n\n")); !reflect.DeepEqual(got, []sseEvent{{"message", ""}, {"message", "no space"}}) {
		t.Errorf("BOM, comments, fields without a colon: %v", got)
	}
	d = sseDecoder{}
	b := []byte("data: 你好\n\n")
	if got := append(d.feed(b[:8]), d.feed(b[8:])...); !reflect.DeepEqual(got, []sseEvent{{"message", "你好"}}) {
		t.Errorf("a character split across reads: %v", got)
	}
}

func TestParseTimestampEvent_MissingFieldsReadAsPython(t *testing.T) {
	event, err := parseTimestampEvent(`{"audio_base64":""}`)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(event, TTSTimestampEvent{Audio: []byte{}}) {
		t.Errorf("event = %+v", event)
	}
	// Values are not checked against ranges: that is the server's part.
	event, err = parseTimestampEvent(`{"audio_base64":"","chunk_seq":-1,"chunk_audio_offset_sec":-0.5}`)
	if err != nil || event.ChunkSeq != -1 || event.ChunkAudioOffsetSec != -0.5 {
		t.Errorf("event = %+v, err = %v", event, err)
	}
}

func TestSSEDecoder_CRLFSplitThenBlankLF(t *testing.T) {
	var d sseDecoder
	var got []sseEvent
	for _, part := range []string{`data: {"audio_base64":"QQ=="}` + "\r", "\n", "\n"} {
		got = append(got, d.feed([]byte(part))...)
	}
	if !reflect.DeepEqual(got, []sseEvent{{"message", `{"audio_base64":"QQ=="}`}}) || d.endedInsideEvent() {
		t.Errorf("got %v, inside an event: %v", got, d.endedInsideEvent())
	}
}

func TestSSEDecoder_MixedEndingsBytewise(t *testing.T) {
	body := []byte("event: message\r\ndata: a\r\r\ndata: b\n\r\nevent: error\rdata: x\n\ndata: y\r\n\n")
	want := []sseEvent{{"message", "a"}, {"message", "b"}, {"error", "x"}, {"message", "y"}}
	var d sseDecoder
	var got []sseEvent
	for _, c := range body {
		got = append(got, d.feed([]byte{c})...)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("byte by byte: %v", got)
	}
	for i := 0; i <= len(body); i++ {
		for j := i; j <= len(body); j += 3 {
			var d sseDecoder
			got := append(append(d.feed(body[:i]), d.feed(body[i:j])...), d.feed(body[j:])...)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("split at %d and %d: %v", i, j, got)
			}
		}
	}
}

func TestSSEDecoder_LargeEventInLinearTime(t *testing.T) {
	// 16 MiB of base64 in 4 KiB reads: a decoder that rescans the unfinished
	// line on every read needs many seconds for this.
	audio := strings.Repeat("A", 16<<20)
	body := []byte(`data: {"audio_base64":"` + audio + `"}` + "\n\n")
	started := time.Now()
	var d sseDecoder
	var events []sseEvent
	for i := 0; i < len(body); i += 4 << 10 {
		events = append(events, d.feed(body[i:min(i+4<<10, len(body))])...)
	}
	if len(events) != 1 {
		t.Fatalf("%d events", len(events))
	}
	event, err := parseTimestampEvent(events[0].data)
	if err != nil || len(event.Audio) != 12<<20 {
		t.Fatalf("audio = %d bytes, err = %v", len(event.Audio), err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Errorf("took %v", elapsed)
	}
}

// oneWriteServer sends all frames in one write and keeps the response open.
func oneWriteServer(t *testing.T, frames []string) *sseServer {
	s := &sseServer{closed: make(chan struct{}, 8)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { s.closed <- struct{}{} }()
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Fish-Trace-Id", "trace-1")
		_, _ = io.WriteString(w, strings.Join(frames, ""))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(s.Close)
	return s
}

func TestTTSTimestamps_NothingAfterClose(t *testing.T) {
	for name, frames := range map[string][]string{
		"a received event":       twoChunks(t),
		"a received error event": {twoChunks(t)[0], "event: error\ndata: x\n\n"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := oneWriteServer(t, frames)
			stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
			if err != nil {
				t.Fatal(err)
			}
			if !stream.Next() {
				t.Fatal(stream.Err())
			}
			_ = stream.Close()
			if stream.Next() || stream.Err() != nil {
				t.Errorf("after Close: Next true or Err = %v", stream.Err())
			}
			srv.waitClosed(t)
		})
	}
}

func TestTTSTimestamps_NothingAfterCancel(t *testing.T) {
	srv := oneWriteServer(t, twoChunks(t))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(ctx, &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Next() {
		t.Fatal(stream.Err())
	}
	cancel()
	if stream.Next() || !errors.Is(stream.Err(), context.Canceled) {
		t.Errorf("after cancel: Next true or Err = %v", stream.Err())
	}
	srv.waitClosed(t)
}

func TestTTSTimestamps_CollectInterruptedByClose(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t)[:1], true)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(50*time.Millisecond, func() { _ = stream.Close() })
	result, err := stream.Collect()
	var streamErr *TTSStreamError
	if result != nil || !errors.As(err, &streamErr) || streamErr.Kind != TTSStreamClosed {
		t.Fatalf("result = %v, err = %v; want a closed *TTSStreamError", result, err)
	}
	if streamErr.Header.Get("X-Fish-Trace-Id") != "trace-1" || streamErr.TraceID != "trace-1" {
		t.Error("the error has no trace id")
	}
	srv.waitClosed(t)
}

func TestTTSTimestamps_CollectAfterCloseIsAnError(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), true)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	_ = stream.Close()
	var streamErr *TTSStreamError
	if result, err := stream.Collect(); result != nil || !errors.As(err, &streamErr) || streamErr.Kind != TTSStreamClosed {
		t.Errorf("result = %v, err = %v; want a closed *TTSStreamError", result, err)
	}
}

func TestTTSTimestamps_CollectIsTheOnlyReader(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t)[:1], true)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	collected := make(chan error, 1)
	go func() {
		_, err := stream.Collect()
		collected <- err
	}()
	time.Sleep(30 * time.Millisecond)
	if stream.Next() {
		t.Error("Next returned true while Collect runs")
	}
	if _, err := stream.Collect(); err == nil || !strings.Contains(err.Error(), "Collect was already called") {
		t.Errorf("second Collect: err = %v", err)
	}
	_ = stream.Close()
	if err := <-collected; err == nil {
		t.Error("Collect succeeded")
	}
}

func TestTTSTimestamps_CollectWithNextRefused(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), false)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	stream.misused.Store(true) // as by a Next from another goroutine while Collect reads
	if _, err := stream.Collect(); err == nil || !strings.Contains(err.Error(), "Collect is then the only reader") {
		t.Errorf("err = %v", err)
	}
}

func TestTTSTimestamps_NotAnEventStream(t *testing.T) {
	for name, tc := range map[string]struct {
		status      int
		contentType string
		body        string
		hold        bool
		problem     string
	}{
		"200 application/json":       {200, "application/json", `{"message":"failed"}` + "\n", false, `content type "application/json"`},
		"200 text/html held open":    {200, "text/html", "<html>proxy error</html>\n", true, `content type "text/html"`},
		"200 with 1 MiB of text":     {200, "text/plain", strings.Repeat("x", 1<<20), false, `content type "text/plain"`},
		"200 headers, then no bytes": {200, "text/html", "", true, `content type "text/html"`},
		"204":                        {204, "", "", false, "no body"},
	} {
		t.Run(name, func(t *testing.T) {
			closed := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer func() { closed <- struct{}{} }()
				_, _ = io.ReadAll(r.Body)
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				}
				w.Header().Set("X-Request-Id", "req-1")
				w.Header().Set("X-Fish-Trace-Id", "trace-1")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
				w.(http.Flusher).Flush()
				if tc.hold {
					<-r.Context().Done() // held open: the SDK must not wait for it
				}
			}))
			defer srv.Close()
			started := time.Now()
			stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
			var apiErr *APIError
			if stream != nil || !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status {
				t.Fatalf("stream = %v, err = %v", stream, err)
			}
			want := fmt.Sprintf("POST /v1/tts/stream/with-timestamp answered %d with %s, not an event stream", tc.status, tc.problem)
			if apiErr.Message != want || apiErr.Body != "" || apiErr.RequestID != "req-1" || apiErr.Header.Get("X-Fish-Trace-Id") != "trace-1" {
				t.Errorf("error = %+v", apiErr)
			}
			if elapsed := time.Since(started); elapsed > time.Second {
				t.Errorf("took %v", elapsed)
			}
			select {
			case <-closed:
			case <-time.After(3 * time.Second):
				t.Fatal("the connection was not closed")
			}
		})
	}
}

// Statuses other than 2xx are handled as Stream handles them.
func TestTTSTimestamps_OtherStatusesAsStream(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		header map[string]string
	}{
		"304":                    {304, nil},
		"302 without Location":   {302, map[string]string{"Content-Type": "text/plain"}},
		"307 to an event stream": {307, map[string]string{"Location": "/sse"}},
		"302 to an event stream": {302, map[string]string{"Location": "/sse"}},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var methods []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				mu.Lock()
				methods = append(methods, r.Method)
				mu.Unlock()
				if r.URL.Path == "/sse" {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, strings.Join(twoChunks(t), ""))
					return
				}
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, "busy\n")
			}))
			defer srv.Close()
			_, streamErr := tsClient(srv.URL).TTS.Stream(context.Background(), &StreamParams{Text: "Hi"})
			mu.Lock()
			viaStream := append([]string(nil), methods...)
			methods = nil
			mu.Unlock()
			stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
			if (err == nil) != (streamErr == nil) {
				t.Fatalf("err = %v, Stream's err = %v", err, streamErr)
			}
			if stream != nil {
				_ = stream.Close()
			}
			mu.Lock()
			defer mu.Unlock()
			if !reflect.DeepEqual(methods, viaStream) {
				t.Errorf("requests = %v, Stream's = %v", methods, viaStream)
			}
		})
	}
}

// A client whose CheckRedirect refuses redirects sends the request once.
func TestTTSTimestamps_CheckRedirectStopsTheResend(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		posts.Add(1)
		w.Header().Set("Location", "/again")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	noRedirects := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), WithHTTPClient(noRedirects))
	stream, err := client.TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if stream != nil {
		_ = stream.Close()
	}
	if posts.Load() != 1 {
		t.Errorf("%d requests, err = %v", posts.Load(), err)
	}
}

func TestTTSTimestamps_MediaTypeParametersAndCase(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "Text/Event-Stream; charset=utf-8")
		_, _ = io.WriteString(w, strings.Join(twoChunks(t), ""))
	}))
	defer srv.Close()
	result, err := tsClient(srv.URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
	if err != nil || string(result.Audio) != "aabbccdd" {
		t.Errorf("result = %+v, err = %v", result, err)
	}
}

func TestTTSTimestamps_EventsAreTheCallers(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), false)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	for stream.Next() {
		if a := stream.Event().Alignment; a != nil {
			a.Segments[0].Text = "changed"
			a.Segments[0].Start = 99
		}
	}
	want := []TTSTimestampSegment{{"Hello", 0, 0.4}, {"world", 0.5, 1.9}, {"Bye", 2.1, 2.6}}
	if got := stream.Segments(); !reflect.DeepEqual(got, want) {
		t.Errorf("segments = %v, want %v", got, want)
	}
}

// bigEventServer sends one event with 16 MiB of base64 audio.
func bigEventServer(t *testing.T, audio string) *sseServer {
	return oneWriteServer(t, []string{`data: {"audio_base64":"` + audio + `"}` + "\n\n"})
}

func TestTTSTimestamps_CloseOrCancelDuringDecodeWins(t *testing.T) {
	valid := strings.Repeat("A", 16<<20)
	for name, tc := range map[string]struct {
		audio  string
		cancel bool
	}{
		"Close, valid event":     {valid, false},
		"Close, malformed event": {valid[:len(valid)-1] + "%", false},
		"cancel, valid event":    {valid, true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := bigEventServer(t, tc.audio)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(ctx, &StreamParams{Text: "Hi"})
			if err != nil {
				t.Fatal(err)
			}
			stream.afterParse = func() {
				if tc.cancel {
					cancel()
				} else {
					_ = stream.Close()
				}
			}
			if stream.Next() {
				t.Fatal("Next returned true after Close or cancel")
			}
			var streamErr *TTSStreamError
			switch {
			case tc.cancel && (!errors.As(stream.Err(), &streamErr) || streamErr.Kind != TTSStreamClosed):
				t.Errorf("Err = %v, want a closed *TTSStreamError", stream.Err())
			case !tc.cancel && stream.Err() != nil:
				t.Errorf("Err = %v after Close, want nil", stream.Err())
			}
			srv.waitClosed(t)
		})
	}
}

func TestTTSTimestamps_CloseDuringALargeEventRace(t *testing.T) {
	srv := bigEventServer(t, strings.Repeat("A", 16<<20))
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	// Under -race: Close from another goroutine while a 16 MiB event is read and decoded.
	go func() {
		time.Sleep(20 * time.Millisecond)
		_ = stream.Close()
	}()
	for stream.Next() {
		_ = stream.Event()
	}
	errAfter := stream.Err()
	time.Sleep(20 * time.Millisecond)
	if stream.Err() != errAfter {
		t.Error("Err changed after the stream ended")
	}
	srv.waitClosed(t)
}

func TestTTSTimestamps_ConcurrentCollectNextErr(t *testing.T) {
	srv := newSSEServer(t, twoChunks(t), true)
	stream, err := tsClient(srv.URL).TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	collected := make(chan error, 1)
	go func() {
		_, err := stream.Collect()
		collected <- err
	}()
	// Collect is the reader; the others only call what the docs allow from any goroutine.
	for stream.reader.Load() != readerCollect {
		time.Sleep(time.Millisecond)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = stream.Next()
				_ = stream.Err()
				_ = stream.Segments()
				_ = stream.Event()
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()
	_ = stream.Close()
	if err := <-collected; err == nil {
		t.Error("Collect succeeded although Next ran during it and the stream was closed")
	}
	_ = stream.Err()
}

// sseStuckCloseTransport answers with an event stream whose body holds one
// event, then blocks reads until Close or the end of the request (with eof,
// it ends after the event instead). Close unblocks a read, then waits until
// the request is cancelled, as the review's body does; with closeDelay it
// waits that long instead and ignores the request.
type sseStuckCloseTransport struct {
	contentType string
	eof         bool
	closeDelay  time.Duration
}

func (tr sseStuckCloseTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	h := http.Header{"X-Fish-Trace-Id": {"trace-1"}, "X-Request-Id": {"req-1"}}
	if tr.contentType != "" {
		h.Set("Content-Type", tr.contentType)
	}
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: h, Request: r,
		Body: &sseStuckCloseBody{tr: tr, ctx: r.Context(), first: []byte(`data: {"audio_base64":"YQ=="}` + "\n\n"), closing: make(chan struct{})}}, nil
}

type sseStuckCloseBody struct {
	tr      sseStuckCloseTransport
	ctx     context.Context
	first   []byte
	once    sync.Once
	closing chan struct{}
}

func (b *sseStuckCloseBody) Read(p []byte) (int, error) {
	if len(b.first) > 0 {
		n := copy(p, b.first)
		b.first = b.first[n:]
		return n, nil
	}
	if b.tr.eof {
		return 0, io.EOF
	}
	select {
	case <-b.closing:
		return 0, errors.New("read on closed body")
	case <-b.ctx.Done():
		return 0, b.ctx.Err()
	}
}

func (b *sseStuckCloseBody) Close() error {
	b.once.Do(func() { close(b.closing) })
	if b.tr.closeDelay > 0 {
		time.Sleep(b.tr.closeDelay)
		return nil
	}
	<-b.ctx.Done()
	return nil
}

// A body whose Close waits for its request to be cancelled holds neither
// Close nor Next, also with timeouts disabled and a ctx without deadline:
// whichever of them closes the body cancels the request first. (Stream's
// Close in the same case waits for the SDK's limit, and with WithTimeout(0)
// until ctx ends.)
func TestTTSTimestamps_StalledCloseHoldsNeitherCloseNorNext(t *testing.T) {
	for _, limit := range []string{"default limit", "WithTimeout(0)"} {
		for _, eof := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, Next reaches the end: %v", limit, eof), func(t *testing.T) {
				opts := []ClientOption{WithHTTPClient(&http.Client{Transport: sseStuckCloseTransport{contentType: "text/event-stream", eof: eof}})}
				if limit == "WithTimeout(0)" {
					opts = append(opts, WithTimeout(0))
				}
				c := audioTestClient(t, "http://fish.invalid", opts...)
				stream, err := c.TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
				if err != nil {
					t.Fatal(err)
				}
				if !stream.Next() {
					t.Fatal(stream.Err())
				}
				start := time.Now()
				nextDone := make(chan bool, 1)
				go func() { nextDone <- stream.Next() }()
				closeDone := make(chan error, 1)
				go func() { closeDone <- stream.Close() }()
				for i := 0; i < 2; i++ {
					select {
					case got := <-nextDone:
						if got {
							t.Error("Next returned true")
						}
					case err := <-closeDone:
						if err != nil {
							t.Errorf("Close = %v", err)
						}
					case <-time.After(2 * time.Second):
						t.Fatal("Close or Next waited for the stalled body Close")
					}
				}
				tookAtMost(t, start, testAudioLimit/2)
				if err := stream.Err(); err != nil {
					t.Errorf("Err = %v", err)
				}
			})
		}
	}
}

// A success response that is not an event stream is refused at once, and its
// body is closed by then, also when that Close waits for the request to end,
// timeouts are disabled and ctx has no deadline: no goroutine stays behind.
func TestTTSTimestamps_RefusalDoesNotWaitForAStalledClose(t *testing.T) {
	for name, opts := range map[string][]ClientOption{
		"default limit":  nil,
		"WithTimeout(0)": {WithTimeout(0)},
	} {
		t.Run(name, func(t *testing.T) {
			opts := append([]ClientOption{WithHTTPClient(&http.Client{Transport: sseStuckCloseTransport{}})}, opts...)
			c := audioTestClient(t, "http://fish.invalid", opts...)
			before := runtime.NumGoroutine()
			start := time.Now()
			for i := 0; i < 256; i++ {
				stream, err := c.TTS.StreamWithTimestamps(context.Background(), &StreamParams{Text: "Hi"})
				var apiErr *APIError
				if stream != nil || !errors.As(err, &apiErr) || apiErr.RequestID != "req-1" || apiErr.Header.Get("X-Fish-Trace-Id") != "trace-1" {
					t.Fatalf("stream = %v, err = %v", stream, err)
				}
			}
			tookAtMost(t, start, time.Second)
			deadline := time.Now().Add(2 * time.Second)
			for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if n := runtime.NumGoroutine(); n > before {
				t.Errorf("%d goroutines after 256 refusals, %d before", n, before)
			}
		})
	}
}

// This PR leaves the audio path of Stream as v1.14.0 has it. There, a body
// Close that overlaps a Read in flight is not limited once that Read returns:
// with an 80 ms limit and a body Close of 160 ms, Close returns nil after
// 160 ms. (The body is used directly: AudioStream is read by one goroutine.)
func TestTTSTimestamps_StreamOverlappingCloseAsInV1_14_0(t *testing.T) {
	const closeTakes = 160 * time.Millisecond
	c := audioTestClient(t, "http://fish.invalid", WithHTTPClient(&http.Client{Transport: sseStuckCloseTransport{closeDelay: closeTakes}}))
	c.audioLimit = 80 * time.Millisecond
	s, err := c.TTS.Stream(guardCtx(t), ttsParams())
	if err != nil {
		t.Fatal(err)
	}
	body := s.resp.Body
	if _, err := body.Read(make([]byte, 64)); err != nil {
		t.Fatal(err)
	}
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		_, _ = body.Read(make([]byte, 64)) // blocks until Close
	}()
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	err = body.Close()
	took := time.Since(start)
	<-readDone
	if err != nil {
		t.Errorf("Close = %v after %v, want nil as in v1.14.0", err, took)
	}
	if took < closeTakes-10*time.Millisecond {
		t.Errorf("Close took %v, want the body's %v as in v1.14.0", took, closeTakes)
	}
}

// Cancelling the request before closing the body costs no connection: a
// stream read to its end keeps it for the next call.
func TestTTSTimestamps_ReadToTheEndKeepsTheConnection(t *testing.T) {
	srv := newSSEServer(t, []string{sseFrame(t, map[string]any{"audio_base64": "YQ=="})}, false)
	c := audioTestClient(t, srv.URL)
	reused := 0
	for i := 0; i < 5; i++ {
		ctx := httptrace.WithClientTrace(guardCtx(t), &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) {
				if info.Reused {
					reused++
				}
			},
		})
		if _, err := c.TTS.ConvertWithTimestamps(ctx, &ConvertParams{Text: "Hi"}); err != nil {
			t.Fatal(err)
		}
		<-srv.closed
	}
	if reused != 4 {
		t.Errorf("%d of 4 later calls reused the connection", reused)
	}
}
