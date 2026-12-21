package fishaudio

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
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
	// The body is the one Stream sends.
	want, _ := json.Marshal(tsClient(srv.URL).TTS.buildRequest((*StreamParams)(params)))
	if !bytes.Equal(srv.bodies[0], want) {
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
	if !errors.As(stream.Err(), &streamErr) || streamErr.Message != "text-to-speech stream failed: synthesis failed" {
		t.Fatalf("err = %v; want a *TTSStreamError", stream.Err())
	}
	var fishErr FishAudioError
	if !errors.As(stream.Err(), &fishErr) {
		t.Error("not a FishAudioError")
	}
	if streamErr.Header.Get("X-Fish-Trace-Id") != "trace-1" {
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
		"a negative chunk_seq":          `data: {"audio_base64":"","chunk_seq":-1}` + "\n\n",
		"a fractional chunk_seq":        `data: {"audio_base64":"","chunk_seq":1.5}` + "\n\n",
		"an offset that is a string":    `data: {"audio_base64":"","chunk_seq":0,"chunk_audio_offset_sec":"1"}` + "\n\n",
		"null instead of an object":     "data: null\n\n",
		"a number instead of an object": "data: 1\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			srv := newSSEServer(t, []string{twoChunks(t)[0], frame, twoChunks(t)[1]}, true)
			_, err := tsClient(srv.URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
			var streamErr *TTSStreamError
			if !errors.As(err, &streamErr) || !strings.HasPrefix(streamErr.Message, "unexpected event in text-to-speech stream: ") {
				t.Fatalf("err = %v; want a *TTSStreamError for an unexpected event", err)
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
	} {
		t.Run(name, func(t *testing.T) {
			srv := newSSEServer(t, []string{twoChunks(t)[0], last}, false)
			_, err := tsClient(srv.URL).TTS.ConvertWithTimestamps(context.Background(), &ConvertParams{Text: "Hi"})
			var streamErr *TTSStreamError
			if !errors.As(err, &streamErr) || !strings.Contains(err.Error(), "ended in the middle of an event") {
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
	err = stream.Err()
	var streamErr *TTSStreamError
	if err == nil || errors.As(err, &streamErr) {
		t.Fatalf("err = %v; want the read error of the lost connection", err)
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
	if !errors.Is(stream.Err(), context.Canceled) {
		t.Errorf("Err = %v, want context.Canceled", stream.Err())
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
}
