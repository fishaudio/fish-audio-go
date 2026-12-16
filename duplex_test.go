package fishaudio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

// A protocol-level fake of /v1/duplex/converse, following
// duplex-api-asyncapi.yml; its session.started is the AsyncAPI example, which
// a live session of 2026-12-14 matched field for field. The real client
// connects to it over a real WebSocket.

type fakeDuplexServer struct {
	*httptest.Server

	mu      sync.Mutex
	headers []http.Header
	wg      sync.WaitGroup
}

func newFakeDuplexServer(t *testing.T, script func(c *fakeDuplexConn)) *fakeDuplexServer {
	t.Helper()
	f := &fakeDuplexServer{}
	upgrader := websocket.Upgrader{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != duplexConversePath {
			http.NotFound(w, r)
			return
		}
		f.mu.Lock()
		f.headers = append(f.headers, r.Header.Clone())
		f.mu.Unlock()
		f.wg.Add(1)
		defer f.wg.Done()
		conn, err := upgrader.Upgrade(w, r, http.Header{"X-Fish-Trace-Id": {"trace-duplex"}})
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		script(&fakeDuplexConn{t: t, conn: conn})
	}))
	t.Cleanup(func() {
		f.CloseClientConnections()
		f.Close()
		f.wg.Wait()
	})
	return f
}

func (f *fakeDuplexServer) client() *Client {
	return NewClient(WithAPIKey("test-key"), WithBaseURL(f.URL))
}

func (f *fakeDuplexServer) handshakes() []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]http.Header(nil), f.headers...)
}

type fakeDuplexConn struct {
	t    *testing.T
	conn *websocket.Conn
	seq  int
}

// recv reads the next client frame as a map, with the time it arrived. ok is
// false when the client has gone or closed.
func (c *fakeDuplexConn) recv() (m msg, raw []byte, ok bool) {
	for {
		messageType, data, err := c.conn.ReadMessage()
		if err != nil {
			return nil, nil, false
		}
		if messageType != websocket.BinaryMessage {
			c.t.Errorf("server: got a non-binary frame: %q", data)
			continue
		}
		if err := msgpack.Unmarshal(data, &m); err != nil {
			c.t.Errorf("server: frame is not a MessagePack map: %v", err)
			continue
		}
		return m, data, true
	}
}

// send writes a server message, adding seq.
func (c *fakeDuplexConn) send(m msg) bool {
	if _, ok := m["seq"]; !ok {
		m["seq"] = c.seq
	}
	c.seq++
	data, err := msgpack.Marshal(m)
	if err != nil {
		c.t.Errorf("server: marshal: %v", err)
		return false
	}
	return c.conn.WriteMessage(websocket.BinaryMessage, data) == nil
}

func (c *fakeDuplexConn) close(code int, reason string) {
	_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(time.Second))
	c.waitClosed(2 * time.Second)
}

// waitClosed reports whether the client closed the connection within d.
func (c *fakeDuplexConn) waitClosed(d time.Duration) bool {
	_ = c.conn.SetReadDeadline(time.Now().Add(d))
	for {
		if _, _, err := c.conn.ReadMessage(); err != nil {
			netErr, isTimeout := err.(interface{ Timeout() bool })
			return !isTimeout || !netErr.Timeout()
		}
	}
}

// start reads session.start, which must be the first frame, and answers with
// started (duplexStarted() if nil). It returns session.start.
func (c *fakeDuplexConn) start(started msg) msg {
	m, _, ok := c.recv()
	if !ok {
		return nil
	}
	if m["type"] != "session.start" {
		c.t.Errorf("server: first frame type = %v, want session.start", m["type"])
	}
	if started == nil {
		started = duplexStarted()
	}
	c.send(started)
	return m
}

// duplexStarted is the AsyncAPI example of session.started, at 16 kHz.
func duplexStarted() msg {
	return msg{
		"type":       "session.started",
		"session_id": "20261214-052942-def061",
		"limits": msg{"max_session_s": 1800, "idle_s": 30, "max_text_bytes": 4096,
			"max_held_bytes": 8192, "max_held_s": 15, "max_message_bytes": 131072},
		"text_rules":         msg{"numbers": "written", "ack_in_t": false, "avoid": []string{"colon", "semicolon", "spaced_dash"}},
		"audio":              msg{"encoding": "pcm_s16le", "sample_rate": 16000, "output_sample_rate": 16000},
		"noise_cancellation": msg{"on": false, "delay_ms": 0},
	}
}

// startedWith returns duplexStarted with limits and audio replaced.
func startedWith(limits, audio msg) msg {
	m := duplexStarted()
	if limits != nil {
		m["limits"] = limits
	}
	if audio != nil {
		m["audio"] = audio
	}
	return m
}

func pcm16Params() *DuplexParams {
	return &DuplexParams{Audio: DuplexAudioConfig{Encoding: DuplexEncodingPCMS16LE, SampleRate: 16000}}
}

func noFill() *DuplexParams {
	p := pcm16Params()
	p.DisableSilenceFill = true
	return p
}

func mustConverse(t *testing.T, f *fakeDuplexServer, ctx context.Context, audio <-chan []byte, params *DuplexParams) *DuplexStream {
	t.Helper()
	stream, err := f.client().Duplex.Converse(ctx, audio, params, nil)
	if err != nil {
		t.Fatalf("Converse() error = %v", err)
	}
	t.Cleanup(func() {
		_ = stream.Close()
		assertNoDuplexGoroutines(t)
	})
	return stream
}

func collectDuplex(t *testing.T, stream *DuplexStream) []DuplexEvent {
	t.Helper()
	var events []DuplexEvent
	within(t, "reading the stream", func() {
		for stream.Next() {
			events = append(events, stream.Event())
		}
	})
	return events
}

func duplexTypes(events []DuplexEvent) []string {
	types := make([]string, len(events))
	for i, e := range events {
		types[i] = e.EventType()
	}
	return types
}

// assertNoDuplexGoroutines fails if a goroutine of a session is still running.
func assertNoDuplexGoroutines(t *testing.T) {
	t.Helper()
	const marker = "(*DuplexStream)."
	buf := make([]byte, 1<<20)
	deadline := time.Now().Add(asrTestWait)
	for {
		stacks := string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(stacks, marker) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("session goroutines leaked:\n%s", stacks)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func asDuplexError(t *testing.T, err error) *DuplexError {
	t.Helper()
	var dErr *DuplexError
	if !errors.As(err, &dErr) {
		t.Fatalf("error = %T (%v), want *DuplexError", err, err)
	}
	return dErr
}

func shortDuplexWaits(t *testing.T) {
	t.Helper()
	oldStart, oldEnd, oldClose, oldGrace, oldFatal := duplexStartTimeout, duplexEndWait, duplexCloseWait, asrCloseGrace, duplexFatalWait
	duplexStartTimeout, duplexEndWait, duplexCloseWait, asrCloseGrace, duplexFatalWait = 300*time.Millisecond, 200*time.Millisecond, 200*time.Millisecond, 100*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() {
		duplexStartTimeout, duplexEndWait, duplexCloseWait, asrCloseGrace, duplexFatalWait = oldStart, oldEnd, oldClose, oldGrace, oldFatal
	})
}

// Opening a session.

func TestDuplex_TranscribedSessionStartBytes(t *testing.T) {
	const fields = "\xa4type\xadsession.start\xa5audio\x82\xa8encoding\xa9pcm_s16le\xabsample_rate\xcd\x3e\x80"
	for _, tc := range []struct {
		turns *DuplexTurns
		want  string
	}{
		{nil, "\x82" + fields},
		{&DuplexTurns{Eager: true, Backchannel: true, Interim: true, SpeechStarted: true},
			"\x83" + fields + "\xa5turns\x84\xa5eager\xc3\xabbackchannel\xc3\xa7interim\xc3\xaespeech_started\xc3"},
	} {
		p := pcm16Params()
		p.Turns = tc.turns
		got, err := msgpack.Marshal(newDuplexStartMessage(p))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("session.start with turns %+v = %x, want %x", tc.turns, got, tc.want)
		}
	}
}

func TestDuplex_SessionStartSendsTranscriptionAndEagerness(t *testing.T) {
	asrTestDeadline(t)
	for _, tc := range []struct {
		turns DuplexTurns
		want  msg
	}{
		{DuplexTurns{Transcription: Bool(false), Eagerness: DuplexEagernessLow, Eager: true}, msg{"transcription": false, "eagerness": "low", "eager": true}},
		{DuplexTurns{Transcription: Bool(false)}, msg{"transcription": false}},
		{DuplexTurns{Transcription: Bool(true)}, msg{"transcription": true}},
		{DuplexTurns{Transcription: nil, Eager: true}, msg{"eager": true}},
		{DuplexTurns{Eagerness: DuplexEagernessDefault}, msg{"eagerness": "default"}},
	} {
		starts := make(chan msg, 1)
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			starts <- c.start(nil)
			c.waitClosed(2 * time.Second)
		})
		p := pcm16Params()
		p.Turns = &tc.turns
		stream := mustConverse(t, f, context.Background(), make(chan []byte), p)
		_ = stream.Close()
		if got := (<-starts)["turns"]; !reflect.DeepEqual(got, tc.want) {
			t.Errorf("turns = %v, want %v", got, tc.want)
		}
	}
}

func TestDuplex_SessionStartIsTheFirstFrameWithOnlyGivenFields(t *testing.T) {
	asrTestDeadline(t)
	tests := []struct {
		name   string
		params *DuplexParams
		want   msg
	}{
		{
			name: "every field",
			params: &DuplexParams{
				Audio:         DuplexAudioConfig{Encoding: DuplexEncodingPCMS16LE, SampleRate: 24000, OutputSampleRate: 16000, NoiseCancellation: true},
				Voice:         &DuplexVoice{ReferenceID: "1c8ce946e6c847e6a3b32a88cce2a1e4"},
				Language:      "de",
				Keyterms:      []string{"Fish Audio", "小鱼"},
				Turns:         &DuplexTurns{Eager: true, Backchannel: true, Interim: true, SpeechStarted: true},
				OwnSpeech:     DuplexOwnSpeechQuiet,
				Backchannel:   &DuplexBackchannel{Strength: 5},
				Playback:      &DuplexPlayback{DelayMS: 260},
				SessionEnding: true,
			},
			want: msg{
				"type":           "session.start",
				"audio":          msg{"encoding": "pcm_s16le", "sample_rate": int64(24000), "output_sample_rate": int64(16000), "noise_cancellation": true},
				"voice":          msg{"reference_id": "1c8ce946e6c847e6a3b32a88cce2a1e4"},
				"language":       "de",
				"keyterms":       []any{"Fish Audio", "小鱼"},
				"turns":          msg{"eager": true, "backchannel": true, "interim": true, "speech_started": true},
				"own_speech":     "quiet",
				"backchannel":    msg{"strength": int64(5)},
				"playback":       msg{"delay_ms": int64(260)},
				"session_ending": true,
			},
		},
		{
			name: "nested objects with nothing to send",
			params: &DuplexParams{
				Audio:       DuplexAudioConfig{Encoding: DuplexEncodingMulaw, SampleRate: 8000},
				Voice:       &DuplexVoice{},
				Keyterms:    []string{},
				Turns:       &DuplexTurns{},
				Backchannel: &DuplexBackchannel{},
				Playback:    &DuplexPlayback{},
			},
			want: msg{"type": "session.start", "audio": msg{"encoding": "mulaw", "sample_rate": int64(8000)}},
		},
		{
			name:   "one turn event",
			params: &DuplexParams{Audio: DuplexAudioConfig{Encoding: DuplexEncodingPCMS16LE, SampleRate: 16000}, Turns: &DuplexTurns{Eager: true}},
			want:   msg{"type": "session.start", "audio": msg{"encoding": "pcm_s16le", "sample_rate": int64(16000)}, "turns": msg{"eager": true}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := make(chan msg, 1)
			f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
				got <- c.start(nil)
				c.waitClosed(5 * time.Second)
			})
			opts := DefaultWebSocketOptions()
			opts.Header = http.Header{"Model": {"live-9"}, "Traceparent": {"00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"}}
			stream, err := f.client().Duplex.Converse(context.Background(), make(chan []byte), tt.params, opts)
			if err != nil {
				t.Fatalf("Converse() error = %v", err)
			}
			_ = stream.Close()
			if start := normalize(<-got); !reflect.DeepEqual(start, tt.want) {
				t.Errorf("session.start = %v\nwant %v", start, tt.want)
			}
			header := f.handshakes()[0]
			if _, ok := header["Model"]; ok {
				t.Errorf("handshake sent a model header: %v", header["Model"])
			}
			if header.Get("Authorization") != "Bearer test-key" || header.Get("Traceparent") == "" {
				t.Errorf("handshake headers = %v", header)
			}
			if stream.Header.Get("X-Fish-Trace-Id") != "trace-duplex" {
				t.Errorf("stream.Header = %v", stream.Header)
			}
			assertNoDuplexGoroutines(t)
		})
	}
}

func TestDuplex_MissingAudioFormatIsRefusedBeforeConnecting(t *testing.T) {
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) { t.Error("the client connected") })
	for name, params := range map[string]*DuplexParams{
		"nil params":     nil,
		"no encoding":    {Audio: DuplexAudioConfig{SampleRate: 16000}},
		"no sample rate": {Audio: DuplexAudioConfig{Encoding: DuplexEncodingPCMS16LE}},
	} {
		stream, err := f.client().Duplex.Converse(context.Background(), make(chan []byte), params, nil)
		if err == nil || stream != nil {
			t.Errorf("%s: Converse() = %v, %v; want an error", name, stream, err)
		}
	}
	if n := len(f.handshakes()); n != 0 {
		t.Errorf("%d handshakes, want none", n)
	}
}

func TestDuplex_NoAudioBeforeSessionStarted(t *testing.T) {
	asrTestDeadline(t)
	audio := make(chan []byte)
	taken := make(chan struct{})
	go func() {
		audio <- bytes.Repeat([]byte{1}, 640)
		close(taken)
	}()
	first := make(chan string, 1)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		if _, _, ok := c.recv(); !ok {
			return
		}
		// With the fill off, audio comes only from the channel: nothing
		// may be taken from it before session.started.
		time.Sleep(300 * time.Millisecond)
		select {
		case <-taken:
			t.Error("the audio channel was read before session.started")
		default:
		}
		c.send(duplexStarted())
		m, _, _ := c.recv()
		first <- m["type"].(string)
		c.waitClosed(5 * time.Second)
	})
	mustConverse(t, f, context.Background(), audio, noFill())
	if got := <-first; got != "audio" {
		t.Errorf("first frame after session.started = %q, want audio", got)
	}
}

func TestDuplex_SessionStartedTimeout(t *testing.T) {
	asrTestDeadline(t)
	if duplexStartTimeout != 30*time.Second {
		t.Errorf("duplexStartTimeout = %v, want 30s", duplexStartTimeout)
	}
	shortDuplexWaits(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.recv()
		c.waitClosed(5 * time.Second) // never answers
	})
	begun := time.Now()
	stream, err := f.client().Duplex.Converse(context.Background(), make(chan []byte), pcm16Params(), nil)
	if stream != nil {
		t.Fatal("Converse() returned a stream")
	}
	dErr := asDuplexError(t, err)
	if dErr.Code != "" || dErr.CloseCode != 0 || dErr.Recoverable != nil {
		t.Errorf("DuplexError = %+v, want no code and no close code", dErr)
	}
	if took := time.Since(begun); took < duplexStartTimeout || took > duplexStartTimeout+5*time.Second {
		t.Errorf("Converse returned after %v, want about %v", took, duplexStartTimeout)
	}
	assertNoDuplexGoroutines(t)
}

// Framing.

func TestDuplex_AudioIsBinOneMapPerChunk(t *testing.T) {
	asrTestDeadline(t)
	type frame struct {
		typ    interface{}
		data   interface{}
		keys   int
		binary bool
	}
	frames := make(chan frame, 10)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		for {
			m, raw, ok := c.recv()
			if !ok {
				close(frames)
				return
			}
			// bin 8/16 header codes: c4, c5.
			frames <- frame{m["type"], m["data"], len(m), bytes.Contains(raw, []byte{0xc5}) || bytes.Contains(raw, []byte{0xc4})}
		}
	})
	chunks := [][]byte{bytes.Repeat([]byte{7}, 640), {}, bytes.Repeat([]byte{9}, 3200)}
	audio := make(chan []byte)
	stream := mustConverse(t, f, context.Background(), audio, noFill())
	go func() {
		defer close(audio)
		for _, chunk := range chunks {
			audio <- chunk
		}
	}()
	collectDuplex(t, stream)
	var got []frame
	for fr := range frames {
		got = append(got, fr)
	}
	if len(got) != 2 {
		t.Fatalf("got %d audio frames, want 2 (the empty chunk skipped)", len(got))
	}
	for i, want := range [][]byte{chunks[0], chunks[2]} {
		data, isBin := got[i].data.([]byte)
		if got[i].typ != "audio" || !isBin || !got[i].binary || !bytes.Equal(data, want) || got[i].keys != 2 {
			t.Errorf("frame %d = %T of %d bytes, %d keys; want bin of %d bytes, the chunk as it is", i, got[i].data, len(data), got[i].keys, len(want))
		}
	}
}

// replyServer starts a session with started and sends every frame after
// session.start to frames.
func replyServer(t *testing.T, started msg, frames chan<- msg) *fakeDuplexServer {
	return newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(started)
		for {
			m, _, ok := c.recv()
			if !ok {
				close(frames)
				return
			}
			frames <- normalize(m)
		}
	})
}

func TestDuplex_ForOnlyOnTheFirstFrameOfAReplyID(t *testing.T) {
	asrTestDeadline(t)
	frames := make(chan msg, 10)
	f := replyServer(t, startedWith(msg{"max_text_bytes": 8}, nil), frames)
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("ReplyText() error = %v", err)
		}
	}
	must(stream.ReplyText("r1", "Hi. ", &DuplexReplyTextOptions{For: "e1"}))
	must(stream.ReplyText("r1", "More.", &DuplexReplyTextOptions{For: "e1"}))
	// A first frame refused locally does not count as the first.
	if err := stream.ReplyText("r2", "far too long", &DuplexReplyTextOptions{For: "e2"}); err == nil {
		t.Fatal("ReplyText() of 12 bytes over a limit of 8 = nil")
	}
	must(stream.ReplyText("r2", "Sure.", &DuplexReplyTextOptions{For: "e2"}))
	// A different For, or one where the first frame had none, is refused,
	// and the session goes on.
	for _, tt := range []struct{ id, for_ string }{{"r2", "e9"}, {"r3", "e3"}} {
		if tt.id == "r3" {
			must(stream.ReplyText("r3", "Hm.", nil))
		}
		err := stream.ReplyText(tt.id, "x", &DuplexReplyTextOptions{For: tt.for_})
		if dErr := asDuplexError(t, err); !strings.Contains(dErr.Message, "nothing was sent") {
			t.Errorf("ReplyText(%s, for %s) = %v", tt.id, tt.for_, err)
		}
	}
	must(stream.ReplyText("r3", "", &DuplexReplyTextOptions{Last: true}))
	must(stream.ReplyText("r2", "", &DuplexReplyTextOptions{For: "e2", Last: true}))
	_ = stream.Close()

	want := []msg{
		{"type": "reply.text", "reply_id": "r1", "text": "Hi. ", "for": "e1"},
		{"type": "reply.text", "reply_id": "r1", "text": "More."},
		{"type": "reply.text", "reply_id": "r2", "text": "Sure.", "for": "e2"},
		{"type": "reply.text", "reply_id": "r3", "text": "Hm."},
		{"type": "reply.text", "reply_id": "r3", "text": "", "last": true},
		{"type": "reply.text", "reply_id": "r2", "text": "", "last": true},
	}
	var got []msg
	for m := range frames {
		got = append(got, m)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("frames = %v\nwant %v", got, want)
	}
}

func TestDuplex_SetKeytermsDeadlineWhileWaitingForWriter(t *testing.T) {
	asrTestDeadline(t)
	// The session is open, but no writer can accept the message.
	s := &DuplexStream{control: make(chan duplexControl), done: make(chan struct{}), fatal: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := s.SetKeyterms(ctx, []string{"Fish Audio"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("SetKeyterms() = %v, want context.DeadlineExceeded", err)
	}
	if !s.open() {
		t.Error("the update deadline ended the session")
	}
}

func TestDuplex_SetKeytermsReplacesAndClears(t *testing.T) {
	asrTestDeadline(t)
	frames := make(chan msg, 4)
	f := replyServer(t, nil, frames)
	params := noFill()
	params.Keyterms = []string{"Fish Audio"}
	stream := mustConverse(t, f, context.Background(), make(chan []byte), params)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := stream.SetKeyterms(ctx, []string{"cancelled"}); !errors.Is(err, context.Canceled) {
		t.Errorf("SetKeyterms() = %v, want context.Canceled", err)
	}
	for _, terms := range [][]string{{"小鱼", "New York"}, {}, nil} {
		if err := stream.SetKeyterms(context.Background(), terms); err != nil {
			t.Fatal(err)
		}
	}
	_ = stream.Close()
	want := []msg{
		{"type": "session.keyterms", "keyterms": []any{"小鱼", "New York"}},
		{"type": "session.keyterms", "keyterms": []any{}},
		{"type": "session.keyterms", "keyterms": []any{}},
	}
	var got []msg
	for m := range frames {
		got = append(got, m)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("frames = %v\nwant %v", got, want)
	}
}

func TestDuplex_FlushAndLastOnlyWhenTrue(t *testing.T) {
	asrTestDeadline(t)
	frames := make(chan msg, 10)
	f := replyServer(t, nil, frames)
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	for _, opts := range []*DuplexReplyTextOptions{nil, {}, {Flush: true}, {Flush: true, Last: true}} {
		if err := stream.ReplyText("r1", "a", opts); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.CancelReply("r1"); err != nil {
		t.Fatal(err)
	}
	_ = stream.Close()
	want := []msg{
		{"type": "reply.text", "reply_id": "r1", "text": "a"},
		{"type": "reply.text", "reply_id": "r1", "text": "a"},
		{"type": "reply.text", "reply_id": "r1", "text": "a", "flush": true},
		{"type": "reply.text", "reply_id": "r1", "text": "a", "flush": true, "last": true},
		{"type": "reply.cancel", "reply_id": "r1"},
	}
	var got []msg
	for m := range frames {
		got = append(got, m)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("frames = %v\nwant %v", got, want)
	}
}

func TestDuplex_OversizeReplyTextIsRefusedAndTheSessionGoesOn(t *testing.T) {
	asrTestDeadline(t)
	for _, tt := range []struct {
		name   string
		limits msg
		limit  int
	}{
		{"limit from session.started", msg{"max_text_bytes": 10}, 10},
		{"default limit", msg{}, 4096},
	} {
		t.Run(tt.name, func(t *testing.T) {
			frames := make(chan msg, 10)
			f := replyServer(t, startedWith(tt.limits, nil), frames)
			stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
			// Bytes, not characters: é is two bytes in UTF-8.
			over := strings.Repeat("é", tt.limit/2) + "x"
			err := stream.ReplyText("r1", over, nil)
			if dErr := asDuplexError(t, err); dErr.SessionID != "20261214-052942-def061" || dErr.CloseCode != 0 {
				t.Errorf("DuplexError = %+v", dErr)
			}
			fits := strings.Repeat("é", tt.limit/2)
			if err := stream.ReplyText("r1", fits, nil); err != nil {
				t.Errorf("ReplyText() of %d bytes = %v", len(fits), err)
			}
			_ = stream.Close()
			var got []msg
			for m := range frames {
				got = append(got, m)
			}
			if len(got) != 1 || got[0]["text"] != fits {
				t.Errorf("server got %d frames, want only the text that fits", len(got))
			}
		})
	}
}

func TestDuplex_OversizeAudioChunkEndsTheSession(t *testing.T) {
	asrTestDeadline(t)
	closeCode := make(chan int, 1)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(startedWith(msg{"max_message_bytes": 1000}, nil))
		for {
			if _, _, err := c.conn.ReadMessage(); err != nil {
				var ce *websocket.CloseError
				if errors.As(err, &ce) {
					closeCode <- ce.Code
				} else {
					closeCode <- 0
				}
				return
			}
		}
	})
	audio := make(chan []byte)
	stream := mustConverse(t, f, context.Background(), audio, noFill())
	audio <- make([]byte, 900) // a frame of about 920 bytes
	audio <- make([]byte, 1000)
	collectDuplex(t, stream)
	dErr := asDuplexError(t, stream.Err())
	if dErr.Code != "" || dErr.CloseCode != 0 || dErr.SessionID == "" {
		t.Errorf("DuplexError = %+v, want no code and no close code", dErr)
	}
	if code := <-closeCode; code != websocket.CloseNormalClosure {
		t.Errorf("server saw close code %d, want 1000", code)
	}
	select {
	case <-stream.Done(): // the source is stopped
	case <-time.After(asrTestWait):
		t.Error("Done is not closed")
	}
}

func TestDuplex_SendersRaiseWhenTheSessionIsNotOpen(t *testing.T) {
	asrTestDeadline(t)
	senders := func(s *DuplexStream) map[string]error {
		return map[string]error{
			"ReplyText":       s.ReplyText("r1", "hi", nil),
			"CancelReply":     s.CancelReply("r1"),
			"SetKeyterms":     s.SetKeyterms(context.Background(), nil),
			"PauseListening":  s.PauseListening(),
			"ResumeListening": s.ResumeListening(),
		}
	}
	check := func(when string, s *DuplexStream) {
		t.Helper()
		for name, err := range senders(s) {
			var dErr *DuplexError
			if !errors.As(err, &dErr) || dErr.Message != "the duplex session is not open" {
				t.Errorf("%s: %s() = %v, want the DuplexError of a closed session", when, name, err)
			}
		}
	}
	check("never started", &DuplexStream{})

	var received atomic.Int64
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.close(websocket.CloseNormalClosure, "")
		for {
			if _, _, ok := c.recv(); !ok {
				return
			}
			received.Add(1)
		}
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	collectDuplex(t, stream)
	check("after the end", stream)

	f2 := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.waitClosed(5 * time.Second)
	})
	stream2 := mustConverse(t, f2, context.Background(), make(chan []byte), noFill())
	_ = stream2.Close()
	check("after Close", stream2)
	if n := received.Load(); n != 0 {
		t.Errorf("server received %d frames after the end", n)
	}
}

// Events.

// everyDuplexEvent is one message of each type, with every field, and what
// it decodes to.
func everyDuplexEvent() ([]msg, []DuplexEvent) {
	agent := msg{"reply_id": "r-1-9f3a", "state": "pending", "heard_text": "", "basis": "aligned"}
	agentWant := DuplexAgentSnapshot{ReplyID: "r-1-9f3a", State: "pending", Basis: "aligned"}
	lead, end, delay := 280, 4120, 28
	started := startedWith(nil, msg{"encoding": "pcm_s16le", "sample_rate": 16000, "output_sample_rate": 24000})
	started["noise_cancellation"] = msg{"on": true, "delay_ms": 28}
	wire := []msg{
		started,
		{"type": "audio", "data": []byte{1, 2, 3, 4}},
		{"type": "turn.eager", "eager_id": "e_01", "turn_id": "t_01", "text": "Can I get a burger meal", "language": "en", "audio_start_ms": nil, "audio_end_ms": nil, "agent": agent},
		{"type": "turn.resumed", "eager_id": "e_01"},
		{"type": "turn.committed", "turn_id": "t_01", "text": "Can I get a burger meal", "language": "en", "audio_start_ms": nil, "audio_end_ms": nil, "kind": "turn", "approved_eager_id": "e_01", "lead_ms": 280, "agent": agent},
		{"type": "turn.dropped", "turn_id": "t_02", "reason": "echo", "agent": agent},
		{"type": "turn.backchannel", "text": "mm-hm", "at_ms": 5120},
		{"type": "turn.interim", "turn_id": "t_03", "text": "and a", "language": "en"},
		{"type": "turn.speech_started", "turn_id": "t_03", "at_ms": 6000, "audio_start_ms": nil},
		{"type": "turn.speech_ended", "turn_id": "t_03"},
		{"type": "reply.started", "reply_id": "r-1-9f3a", "at_ms": 3100},
		{"type": "reply.progress", "reply_id": "r-1-9f3a", "spoken_chars": 12, "basis": "estimated"},
		{"type": "reply.interrupted", "reply_id": "r-1-9f3a", "by": "caller", "heard_text": "Got it, adding a burger meal.", "basis": "aligned", "final": true},
		{"type": "reply.done", "reply_id": "r-1-9f3a", "status": "interrupted", "reason": "barge_in", "by": "caller",
			"heard_text": "Got it, adding a burger meal.", "unheard_text": " What drink would you like with that?", "heard_chars": 30, "basis": "aligned", "audio_end_ms": 4120},
		{"type": "agent.speech", "kind": "own", "start_ms": 372, "end_ms": 1115},
		{"type": "session.ending", "in_s": 120},
		{"type": "error", "code": "invalid_message", "message": "unknown key", "recoverable": true, "lane": "caller"},
	}
	want := []DuplexEvent{
		&DuplexSessionStartedEvent{
			SessionID:         "20261214-052942-def061",
			Limits:            DuplexLimits{MaxSessionS: 1800, IdleS: 30, MaxTextBytes: 4096, MaxHeldBytes: 8192, MaxHeldS: 15, MaxMessageBytes: 131072},
			TextRules:         DuplexTextRules{Numbers: "written", AckInT: Bool(false), Avoid: []string{"colon", "semicolon", "spaced_dash"}},
			Audio:             DuplexStartedAudio{Encoding: DuplexEncodingPCMS16LE, SampleRate: 16000, OutputSampleRate: 24000},
			NoiseCancellation: DuplexNoiseCancellation{On: Bool(true), DelayMS: &delay},
		},
		&DuplexAudioEvent{Seq: 1, Data: []byte{1, 2, 3, 4}},
		&DuplexTurnEagerEvent{Seq: 2, EagerID: "e_01", TurnID: "t_01", Text: "Can I get a burger meal", Language: "en", AudioStartMS: nil, AudioEndMS: nil, Agent: agentWant},
		&DuplexTurnResumedEvent{Seq: 3, EagerID: "e_01"},
		&DuplexTurnCommittedEvent{Seq: 4, TurnID: "t_01", Text: "Can I get a burger meal", Language: "en", AudioStartMS: nil, AudioEndMS: nil, Kind: "turn", ApprovedEagerID: "e_01", LeadMS: &lead, Agent: agentWant},
		&DuplexTurnDroppedEvent{Seq: 5, TurnID: "t_02", Reason: "echo", Agent: agentWant},
		&DuplexTurnBackchannelEvent{Seq: 6, Text: "mm-hm", AtMS: 5120},
		&DuplexTurnInterimEvent{Seq: 7, TurnID: "t_03", Text: "and a", Language: "en"},
		&DuplexTurnSpeechStartedEvent{Seq: 8, TurnID: "t_03", AtMS: 6000, AudioStartMS: nil},
		&DuplexTurnSpeechEndedEvent{Seq: 9, TurnID: "t_03"},
		&DuplexReplyStartedEvent{Seq: 10, ReplyID: "r-1-9f3a", AtMS: 3100},
		&DuplexReplyProgressEvent{Seq: 11, ReplyID: "r-1-9f3a", SpokenChars: 12, Basis: "estimated"},
		&DuplexReplyInterruptedEvent{Seq: 12, ReplyID: "r-1-9f3a", By: "caller", HeardText: "Got it, adding a burger meal.", Basis: "aligned", Final: true},
		&DuplexReplyDoneEvent{Seq: 13, ReplyID: "r-1-9f3a", Status: "interrupted", Reason: "barge_in", By: "caller",
			HeardText: "Got it, adding a burger meal.", UnheardText: " What drink would you like with that?", HeardChars: 30, Basis: "aligned", AudioEndMS: &end},
		&DuplexAgentSpeechEvent{Seq: 14, Kind: "own", StartMS: 372, EndMS: 1115},
		&DuplexSessionEndingEvent{Seq: 15, InS: 120},
		&DuplexErrorEvent{Seq: 16, Code: "invalid_message", Message: "unknown key", Recoverable: true, Lane: "caller"},
	}
	return wire, want
}

// sendAndEnd serves a session that sends wire, starting with session.started,
// then closes with 1000.
func sendAndEnd(t *testing.T, wire ...msg) *fakeDuplexServer {
	return newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(wire[0])
		for _, m := range wire[1:] {
			c.send(m)
		}
		c.close(websocket.CloseNormalClosure, "")
	})
}

func TestDuplex_EveryServerEventDecodesIntoItsType(t *testing.T) {
	asrTestDeadline(t)
	wire, want := everyDuplexEvent()
	if len(want) != 17 {
		t.Fatalf("%d event types, want 17", len(want))
	}
	stream := mustConverse(t, sendAndEnd(t, wire...), context.Background(), make(chan []byte), noFill())
	got := collectDuplex(t, stream)
	if err := stream.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("events = %v", duplexTypes(got))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("%s = %+v\nwant %+v", wire[i]["type"], got[i], want[i])
		}
		if got[i].EventType() != wire[i]["type"] {
			t.Errorf("EventType() = %q, want %q", got[i].EventType(), wire[i]["type"])
		}
	}
}

func TestDuplex_AudioOnlyTurnEventsDecode(t *testing.T) {
	asrTestDeadline(t)
	p := noFill()
	p.Turns = &DuplexTurns{Transcription: Bool(false), Eager: true, Backchannel: true, SpeechStarted: true}
	stream := mustConverse(t, sendAndEnd(t,
		duplexStarted(),
		msg{"seq": 41, "type": "turn.speech_started", "turn_id": "t_01", "at_ms": 2000, "audio_start_ms": 1920},
		msg{"seq": 42, "type": "turn.eager", "eager_id": "e_01", "turn_id": "t_01",
			"text": nil, "language": nil, "audio_start_ms": 1920, "audio_end_ms": 10720,
			"agent": msg{"reply_id": nil, "state": "idle", "heard_text": "", "basis": "aligned"}},
		msg{"seq": 49, "type": "turn.committed", "turn_id": "t_01",
			"text": nil, "language": nil, "audio_start_ms": 1920, "audio_end_ms": 11200,
			"kind": "turn", "approved_eager_id": "e_01", "lead_ms": 480,
			"agent": msg{"reply_id": "r-1-9f3a", "state": "pending", "heard_text": "", "basis": "aligned"}},
		msg{"seq": 50, "type": "turn.backchannel", "text": nil, "at_ms": 12000},
	), context.Background(), make(chan []byte), p)
	got := collectDuplex(t, stream)
	if len(got) != 5 || stream.Err() != nil {
		t.Fatalf("events = %v, err = %v", duplexTypes(got), stream.Err())
	}
	s := got[1].(*DuplexTurnSpeechStartedEvent)
	e := got[2].(*DuplexTurnEagerEvent)
	c := got[3].(*DuplexTurnCommittedEvent)
	b := got[4].(*DuplexTurnBackchannelEvent)
	if s.AudioStartMS == nil || *s.AudioStartMS != 1920 || s.AtMS != 2000 {
		t.Errorf("turn.speech_started = %+v", s)
	}
	if e.Text != "" || e.Language != "" || e.AudioStartMS == nil || *e.AudioStartMS != 1920 || e.AudioEndMS == nil || *e.AudioEndMS != 10720 {
		t.Errorf("turn.eager = %+v", e)
	}
	if c.Text != "" || c.Language != "" || c.AudioStartMS == nil || *c.AudioStartMS != 1920 || c.AudioEndMS == nil || *c.AudioEndMS != 11200 {
		t.Errorf("turn.committed = %+v", c)
	}
	if b.Text != "" {
		t.Errorf("turn.backchannel text = %q", b.Text)
	}
}

func TestDuplex_OmittedAndNullFieldsAreNone(t *testing.T) {
	asrTestDeadline(t)
	agent := msg{"reply_id": nil, "state": "idle", "heard_text": "", "basis": "aligned"}
	started := msg{"type": "session.started", "session_id": "s", "limits": msg{}, "text_rules": msg{}, "audio": msg{}, "noise_cancellation": msg{}}
	stream := mustConverse(t, sendAndEnd(t,
		started,
		msg{"type": "turn.committed", "turn_id": "t", "text": "x", "language": nil, "kind": "turn", "approved_eager_id": nil, "lead_ms": nil, "agent": agent},
		msg{"type": "turn.committed", "turn_id": "t", "text": "x", "kind": "turn", "agent": msg{"state": "idle", "heard_text": "", "basis": "aligned"}},
		msg{"type": "reply.done", "reply_id": "r", "status": "completed", "reason": nil, "by": nil, "heard_text": "x", "unheard_text": "", "heard_chars": 1, "basis": "aligned", "audio_end_ms": nil},
		msg{"type": "reply.done", "reply_id": "r", "status": "completed", "heard_text": "x", "unheard_text": "", "heard_chars": 1, "basis": "aligned"},
		msg{"type": "turn.eager", "eager_id": "e", "turn_id": "t", "text": "x", "language": nil, "agent": agent},
		msg{"type": "error", "code": "invalid_message", "message": "m", "recoverable": true, "lane": nil},
	), context.Background(), make(chan []byte), pcm16Params())
	got := collectDuplex(t, stream)
	if len(got) != 7 {
		t.Fatalf("events = %v", duplexTypes(got))
	}
	s := got[0].(*DuplexSessionStartedEvent)
	if s.Limits != (DuplexLimits{}) || s.TextRules.AckInT != nil || s.NoiseCancellation.On != nil || s.NoiseCancellation.DelayMS != nil || s.Audio != (DuplexStartedAudio{}) {
		t.Errorf("session.started = %+v, want every omitted field none", s)
	}
	for _, e := range got[1:3] {
		c := e.(*DuplexTurnCommittedEvent)
		if c.LeadMS != nil || c.ApprovedEagerID != "" || c.Language != "" || c.Agent.ReplyID != "" {
			t.Errorf("turn.committed = %+v, want lead_ms, approved_eager_id, language and agent.reply_id none", c)
		}
	}
	for _, e := range got[3:5] {
		d := e.(*DuplexReplyDoneEvent)
		if d.Reason != "" || d.By != "" || d.AudioEndMS != nil {
			t.Errorf("reply.done = %+v, want reason, by and audio_end_ms none", d)
		}
	}
	if e := got[5].(*DuplexTurnEagerEvent); e.Language != "" {
		t.Errorf("turn.eager language = %q", e.Language)
	}
	if e := got[6].(*DuplexErrorEvent); e.Lane != "" {
		t.Errorf("error lane = %q", e.Lane)
	}
	// With silence fill on and limits left out, the session used the
	// requested format and the default limits.
	if stream.maxTextBytes != 4096 || stream.maxMessageBytes != 131072 || stream.bytesPerSecond != 32000 {
		t.Errorf("limits = %d, %d, rate %d", stream.maxTextBytes, stream.maxMessageBytes, stream.bytesPerSecond)
	}
	for _, null := range []bool{false, true} {
		eager := msg{"type": "turn.eager", "eager_id": "e", "turn_id": "t", "text": nil, "agent": agent}
		committed := msg{"type": "turn.committed", "turn_id": "t", "kind": "turn", "text": nil, "agent": agent}
		speech := msg{"type": "turn.speech_started", "turn_id": "t", "at_ms": 0}
		if null {
			eager["audio_start_ms"], eager["audio_end_ms"] = nil, nil
			committed["audio_start_ms"], committed["audio_end_ms"] = nil, nil
			speech["audio_start_ms"] = nil
		}
		stream := mustConverse(t, sendAndEnd(t, duplexStarted(), speech, eager, committed), context.Background(), make(chan []byte), noFill())
		events := collectDuplex(t, stream)
		if len(events) != 4 || stream.Err() != nil {
			t.Fatalf("events = %v, err = %v", duplexTypes(events), stream.Err())
		}
		start := events[1].(*DuplexTurnSpeechStartedEvent)
		e := events[2].(*DuplexTurnEagerEvent)
		c := events[3].(*DuplexTurnCommittedEvent)
		if start.AudioStartMS != nil || e.Text != "" || e.AudioStartMS != nil || e.AudioEndMS != nil || c.Text != "" || c.AudioStartMS != nil || c.AudioEndMS != nil {
			t.Errorf("null offsets = %t, got %+v, %+v, %+v", null, start, e, c)
		}
	}
}

func TestDuplex_UnknownEventTypeIsYieldedAsUnknown(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.send(msg{"type": "turn.resumed", "eager_id": "e_01"})
		c.send(msg{"type": "turn.future", "x": 1, "nested": msg{"a": "b"}})
		c.send(msg{"type": "turn.resumed", "eager_id": "e_02"})
		c.close(websocket.CloseNormalClosure, "")
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	got := collectDuplex(t, stream)
	if want := []string{"session.started", "turn.resumed", "turn.future", "turn.resumed"}; !reflect.DeepEqual(duplexTypes(got), want) || stream.Err() != nil {
		t.Fatalf("events = %v, Err() = %v; want %v", duplexTypes(got), stream.Err(), want)
	}
	unknown, ok := got[2].(*DuplexUnknownEvent)
	if !ok {
		t.Fatalf("event = %T, want *DuplexUnknownEvent", got[2])
	}
	// fmt prints map keys sorted.
	if unknown.Type != "turn.future" || fmt.Sprint(unknown.Raw) != "map[nested:map[a:b] seq:2 type:turn.future x:1]" {
		t.Errorf("unknown event = %+v, want the wire type and the whole map", unknown)
	}
}

func TestDuplex_TextAndNonMapFramesAreSkipped(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		_ = c.conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"turn.resumed","eager_id":"text"}`))
		for _, v := range []interface{}{[]interface{}{"turn.resumed", "e"}, 42, "turn.resumed", msg{"eager_id": "no type"}, msg{"type": 7}} {
			data, _ := msgpack.Marshal(v)
			_ = c.conn.WriteMessage(websocket.BinaryMessage, data)
		}
		_ = c.conn.WriteMessage(websocket.BinaryMessage, []byte{0xc1}) // never used in MessagePack
		_ = c.conn.WriteMessage(websocket.BinaryMessage, []byte{})     // empty
		_ = c.conn.WriteMessage(websocket.BinaryMessage, []byte{0x81}) // a map cut short
		// A map with a key that is not a string, inside an unknown type.
		nested, _ := msgpack.Marshal(map[any]any{"type": "turn.other", "x": map[any]any{1: 2}})
		_ = c.conn.WriteMessage(websocket.BinaryMessage, nested)
		c.send(msg{"type": "turn.resumed", "eager_id": "e_01"})
		c.close(websocket.CloseNormalClosure, "")
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	got := collectDuplex(t, stream)
	if err := stream.Err(); err != nil || len(got) != 2 || got[1].(*DuplexTurnResumedEvent).EagerID != "e_01" {
		t.Errorf("events = %v, Err() = %v; want session.started and the one known event", duplexTypes(got), err)
	}
}

func TestDuplex_UnknownFields(t *testing.T) {
	asrTestDeadline(t)
	started := duplexStarted()
	started["region"] = "us"
	stream := mustConverse(t, sendAndEnd(t, started,
		msg{"type": "turn.resumed", "eager_id": "e_01", "confidence": 0.9, "extra": msg{"a": 1}},
	), context.Background(), make(chan []byte), noFill())
	got := collectDuplex(t, stream)
	if err := stream.Err(); err != nil || len(got) != 2 {
		t.Fatalf("events = %v, Err() = %v", duplexTypes(got), err)
	}
	if e := got[1].(*DuplexTurnResumedEvent); *e != (DuplexTurnResumedEvent{Seq: 1, EagerID: "e_01"}) {
		t.Errorf("turn.resumed = %+v, want the known fields only", e)
	}
}

func TestDuplex_MalformedKnownEvent(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.send(msg{"type": "turn.resumed", "eager_id": "e_01"})
		c.send(msg{"type": "reply.started", "reply_id": "r1", "at_ms": "soon"})
		c.waitClosed(5 * time.Second)
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	got := collectDuplex(t, stream)
	if len(got) != 2 {
		t.Errorf("events = %v, want those before the malformed one", duplexTypes(got))
	}
	dErr := asDuplexError(t, stream.Err())
	if dErr.Code != "" || dErr.CloseCode != 0 || !strings.Contains(dErr.Message, "reply.started") {
		t.Errorf("DuplexError = %+v", dErr)
	}
}

// Errors and endings.

func TestDuplex_RecoverableErrorIsYielded(t *testing.T) {
	asrTestDeadline(t)
	stream := mustConverse(t, sendAndEnd(t, duplexStarted(),
		msg{"type": "error", "code": "invalid_message", "message": "unknown key: colour", "recoverable": true, "lane": nil},
		msg{"type": "turn.resumed", "eager_id": "e_01"},
	), context.Background(), make(chan []byte), noFill())
	got := collectDuplex(t, stream)
	if err := stream.Err(); err != nil {
		t.Fatalf("Err() = %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("events = %v", duplexTypes(got))
	}
	if e := got[1].(*DuplexErrorEvent); e.Code != "invalid_message" || !e.Recoverable {
		t.Errorf("error event = %+v", e)
	}
}

func TestDuplex_FatalErrorThenCloseGivesDuplexError(t *testing.T) {
	asrTestDeadline(t)
	fatal := func(code string) msg {
		return msg{"type": "error", "code": code, "message": "bad " + code, "recoverable": false}
	}
	t.Run("at session.start", func(t *testing.T) {
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.recv()
			c.send(fatal("invalid_session_start"))
			c.close(4400, "invalid_session_start")
		})
		stream, err := f.client().Duplex.Converse(context.Background(), make(chan []byte), pcm16Params(), nil)
		if stream != nil {
			t.Fatal("Converse() returned a stream")
		}
		dErr := asDuplexError(t, err)
		if dErr.Code != "invalid_session_start" || dErr.Message != "bad invalid_session_start" || dErr.Recoverable == nil || *dErr.Recoverable || dErr.CloseCode != 4400 || dErr.SessionID != "" {
			t.Errorf("DuplexError = %+v", dErr)
		}
		assertNoDuplexGoroutines(t)
	})
	t.Run("mid-session", func(t *testing.T) {
		afterFatal := make(chan int, 1)
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.start(nil)
			c.send(msg{"type": "turn.eager", "eager_id": "e", "turn_id": "t", "text": "x", "agent": msg{"state": "idle", "heard_text": "", "basis": "aligned"}})
			c.send(fatal("asr_failed"))
			c.send(fatal("second"))
			c.send(msg{"type": "reply.done", "reply_id": "r", "status": "failed", "heard_text": "", "unheard_text": "x", "heard_chars": 0, "basis": "aligned"})
			// Frames already on their way are drained; then nothing more
			// may come.
			_ = c.conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			for {
				if _, _, err := c.conn.ReadMessage(); err != nil {
					break
				}
			}
			// A timed-out gorilla connection cannot read again: count on a
			// raw read of the socket.
			raw := c.conn.UnderlyingConn()
			_ = raw.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
			n, _ := raw.Read(make([]byte, 1<<16))
			afterFatal <- n
			_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4500, "asr_failed"), time.Now().Add(time.Second))
			c.waitClosed(2 * time.Second)
		})
		stream := mustConverse(t, f, context.Background(), make(chan []byte), pcm16Params()) // fill on
		got := collectDuplex(t, stream)
		if want := []string{"session.started", "turn.eager", "reply.done"}; !reflect.DeepEqual(duplexTypes(got), want) {
			t.Errorf("events = %v, want %v", duplexTypes(got), want)
		}
		dErr := asDuplexError(t, stream.Err())
		if dErr.Code != "asr_failed" || dErr.CloseCode != 4500 || dErr.Recoverable == nil || *dErr.Recoverable || dErr.SessionID != "20261214-052942-def061" {
			t.Errorf("DuplexError = %+v", dErr)
		}
		if n := <-afterFatal; n != 0 {
			t.Errorf("client sent %d bytes after the fatal error", n)
		}
	})
	t.Run("then close 1000", func(t *testing.T) {
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.start(nil)
			c.send(fatal("internal"))
			c.close(websocket.CloseNormalClosure, "")
		})
		stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
		collectDuplex(t, stream)
		if dErr := asDuplexError(t, stream.Err()); dErr.Code != "internal" || dErr.CloseCode != 1000 {
			t.Errorf("DuplexError = %+v, want internal with close code 1000", dErr)
		}
	})
	t.Run("the wait runs out", func(t *testing.T) {
		if duplexFatalWait != 5*time.Second {
			t.Errorf("duplexFatalWait = %v, want 5s", duplexFatalWait)
		}
		shortDuplexWaits(t)
		fatalSent := make(chan time.Time, 1)
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.start(nil)
			c.send(fatal("internal"))
			fatalSent <- time.Now()
			c.waitClosed(5 * time.Second) // never closes
		})
		stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
		collectDuplex(t, stream)
		if took := time.Since(<-fatalSent); took < duplexFatalWait-50*time.Millisecond || took > duplexFatalWait+time.Second {
			t.Errorf("the session ended %v after the fatal error, want about %v", took, duplexFatalWait)
		}
		if dErr := asDuplexError(t, stream.Err()); dErr.Code != "internal" || dErr.CloseCode != 0 {
			t.Errorf("DuplexError = %+v", dErr)
		}
	})
}

func TestDuplex_CloseCodes(t *testing.T) {
	asrTestDeadline(t)
	for _, code := range []int{1000, 1002, 4400, 1009, 1012, 4002, 4408, 4409, 4413, 4429, 4500, 4999} {
		for _, reason := range []string{"", "why"} {
			f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
				c.start(nil)
				c.close(code, reason)
			})
			stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
			collectDuplex(t, stream)
			err := stream.Err()
			if code == 1000 {
				if err != nil {
					t.Errorf("close 1000: Err() = %v, want nil", err)
				}
				continue
			}
			dErr := asDuplexError(t, err)
			wantMessage := reason
			if reason == "" {
				wantMessage = "the connection closed unexpectedly (code " + strconv.Itoa(code) + ")"
			}
			if dErr.CloseCode != code || dErr.Code != "" || dErr.Recoverable != nil || dErr.Message != wantMessage {
				t.Errorf("close %d %q: DuplexError = %+v", code, reason, dErr)
			}
		}
	}

}

func TestDuplex_RecoverableErrorBeforeCloseIsNotTheCause(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.send(msg{"type": "error", "code": "invalid_message", "message": "bad", "recoverable": true})
		c.close(4002, "")
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	got := collectDuplex(t, stream)
	if want := []string{"session.started", "error"}; !reflect.DeepEqual(duplexTypes(got), want) {
		t.Errorf("events = %v, want %v", duplexTypes(got), want)
	}
	dErr := asDuplexError(t, stream.Err())
	if dErr.CloseCode != 4002 || dErr.Code != "" || dErr.Recoverable != nil || dErr.Message != "the connection closed unexpectedly (code 4002)" {
		t.Errorf("DuplexError = %+v, want close code 4002 and no code", dErr)
	}
}

func TestDuplex_ConnectionLost(t *testing.T) {
	asrTestDeadline(t)
	for _, fatalFirst := range []bool{false, true} {
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.start(nil)
			if fatalFirst {
				c.send(msg{"type": "error", "code": "internal", "message": "m", "recoverable": false})
			}
			_ = c.conn.UnderlyingConn().Close() // no close frame
		})
		stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
		collectDuplex(t, stream)
		err := stream.Err()
		if fatalFirst {
			if dErr := asDuplexError(t, err); dErr.Code != "internal" || dErr.CloseCode != 0 {
				t.Errorf("DuplexError = %+v", dErr)
			}
			continue
		}
		var wsErr *WebSocketError
		if !errors.As(err, &wsErr) {
			t.Errorf("Err() = %T (%v), want *WebSocketError", err, err)
		}
	}
}

func TestDuplex_RefusedHandshakeUsesStatusClasses(t *testing.T) {
	asrTestDeadline(t)
	for _, status := range []int{401, 402, 403, 429} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"refused"}`))
		}))
		client := NewClient(WithAPIKey("k"), WithBaseURL(server.URL))
		_, err := client.Duplex.Converse(context.Background(), make(chan []byte), pcm16Params(), nil)
		server.Close()
		var ok bool
		switch status {
		case 401:
			var e *AuthenticationError
			ok = errors.As(err, &e)
		case 402:
			var e *PaymentRequiredError
			ok = errors.As(err, &e)
		case 403:
			var e *PermissionError
			ok = errors.As(err, &e)
		case 429:
			var e *RateLimitError
			if ok = errors.As(err, &e); ok {
				wait, set := e.RetryAfter.Get()
				ok = set && wait == 7*time.Second
			}
		}
		if !ok {
			t.Errorf("HTTP %d: error = %T (%v)", status, err, err)
		}
	}
	assertNoDuplexGoroutines(t)
}

func TestDuplex_EndOfSourceClosesNormally(t *testing.T) {
	asrTestDeadline(t)
	t.Run("the server answers", func(t *testing.T) {
		gotClose := make(chan int, 1)
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.start(nil)
			// Read until the client's close frame, without answering it
			// at once, then send what the server still has.
			c.conn.SetCloseHandler(func(code int, _ string) error { gotClose <- code; return nil })
			for {
				if _, _, err := c.conn.ReadMessage(); err != nil {
					break
				}
			}
			c.send(msg{"type": "reply.done", "reply_id": "r", "status": "completed", "heard_text": "Bye.", "unheard_text": "", "heard_chars": 4, "basis": "aligned"})
			_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1000, ""), time.Now().Add(time.Second))
		})
		audio := make(chan []byte, 1)
		audio <- make([]byte, 640)
		close(audio)
		stream := mustConverse(t, f, context.Background(), audio, pcm16Params())
		got := collectDuplex(t, stream)
		if err := stream.Err(); err != nil {
			t.Errorf("Err() = %v, want nil", err)
		}
		if want := []string{"session.started", "reply.done"}; !reflect.DeepEqual(duplexTypes(got), want) {
			t.Errorf("events = %v, want %v", duplexTypes(got), want)
		}
		if code := <-gotClose; code != 1000 {
			t.Errorf("client close code = %d", code)
		}
	})
	t.Run("the server does not answer", func(t *testing.T) {
		if duplexEndWait != 5*time.Second {
			t.Errorf("duplexEndWait = %v, want 5s", duplexEndWait)
		}
		shortDuplexWaits(t)
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.start(nil)
			c.conn.SetCloseHandler(func(int, string) error { return nil })
			c.waitClosed(5 * time.Second) // the client's close frame
			time.Sleep(3 * time.Second)   // holds the connection, never answers
		})
		audio := make(chan []byte)
		close(audio)
		begun := time.Now()
		stream := mustConverse(t, f, context.Background(), audio, pcm16Params())
		collectDuplex(t, stream)
		if err := stream.Err(); err != nil {
			t.Errorf("Err() = %v, want nil", err)
		}
		if took := time.Since(begun); took < duplexEndWait-50*time.Millisecond || took > duplexEndWait+500*time.Millisecond {
			t.Errorf("the session ended after %v, want about %v", took, duplexEndWait)
		}
	})
}

func TestDuplex_CloseDropsUnreadEvents(t *testing.T) {
	asrTestDeadline(t)
	sent := make(chan struct{})
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		for i := 0; i < 10; i++ {
			c.send(msg{"type": "turn.resumed", "eager_id": "e"})
		}
		close(sent)
		c.waitClosed(5 * time.Second)
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	if !stream.Next() {
		t.Fatal("no first event")
	}
	<-sent
	time.Sleep(50 * time.Millisecond)
	_ = stream.Close()
	if stream.Next() || stream.Err() != nil {
		t.Errorf("after Close: Next() = true or Err() = %v", stream.Err())
	}

	// A read blocked in Next ends without an error.
	f2 := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.waitClosed(5 * time.Second)
	})
	stream2 := mustConverse(t, f2, context.Background(), make(chan []byte), noFill())
	stream2.Next()
	result := make(chan bool, 1)
	go func() { result <- stream2.Next() }()
	time.Sleep(50 * time.Millisecond)
	_ = stream2.Close()
	select {
	case more := <-result:
		if more || stream2.Err() != nil {
			t.Errorf("pending Next() = %v, Err() = %v", more, stream2.Err())
		}
	case <-time.After(asrTestWait):
		t.Fatal("pending Next did not return")
	}

	// Close waits for the server's close.
	answered := make(chan time.Time, 1)
	f4 := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.conn.SetCloseHandler(func(int, string) error { return nil })
		c.start(nil)
		c.waitClosed(2 * time.Second) // the client's close frame
		time.Sleep(300 * time.Millisecond)
		answered <- time.Now()
		_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1000, ""), time.Now().Add(time.Second))
		time.Sleep(time.Second)
	})
	stream4 := mustConverse(t, f4, context.Background(), make(chan []byte), noFill())
	_ = stream4.Close()
	select {
	case at := <-answered:
		if time.Now().Before(at) {
			t.Error("Close returned before the server's close")
		}
	default:
		t.Error("Close returned before the server's close")
	}

	// A server that never answers the close: Close returns within 1 s.
	if duplexCloseWait != time.Second {
		t.Errorf("duplexCloseWait = %v, want 1s", duplexCloseWait)
	}
	f3 := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		time.Sleep(3 * time.Second) // reads nothing, answers nothing
	})
	stream3 := mustConverse(t, f3, context.Background(), make(chan []byte), noFill())
	begun := time.Now()
	_ = stream3.Close()
	if took := time.Since(begun); took > duplexCloseWait+300*time.Millisecond {
		t.Errorf("Close() took %v, want at most about %v", took, duplexCloseWait)
	}
	if stream3.Err() != nil {
		t.Errorf("Err() = %v, want nil", stream3.Err())
	}
}

func TestDuplex_LeavingTheLoopCloses(t *testing.T) {
	asrTestDeadline(t)
	closed := make(chan bool, 1)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		for i := 0; i < 5; i++ {
			c.send(msg{"type": "turn.resumed", "eager_id": "e"})
		}
		_, _, err := c.conn.ReadMessage()
		var ce *websocket.CloseError
		closed <- errors.As(err, &ce) && ce.Code == 1000
	})
	var stream *DuplexStream
	func() {
		var err error
		stream, err = f.client().Duplex.Converse(context.Background(), make(chan []byte), noFill(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = stream.Close() }() // break closes nothing in Go
		for stream.Next() {
			break
		}
	}()
	if !<-closed {
		t.Error("the server did not get close 1000")
	}
	select {
	case <-stream.Done():
	default:
		t.Error("Done() is not closed after Close")
	}
	assertNoDuplexGoroutines(t)
}

func TestDuplex_CloseConcurrentlyAndTwice(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		for {
			if _, _, ok := c.recv(); !ok {
				return
			}
		}
	})
	audio := make(chan []byte)
	stream := mustConverse(t, f, context.Background(), audio, pcm16Params())
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; ; j++ {
				var err error
				switch j % 3 {
				case 0:
					err = stream.ReplyText("r", "hi", &DuplexReplyTextOptions{For: "e"})
				case 1:
					err = stream.PauseListening()
				default:
					err = stream.ResumeListening()
				}
				if err != nil {
					var dErr *DuplexError
					if !errors.As(err, &dErr) {
						t.Errorf("sender error = %T (%v), want *DuplexError", err, err)
					}
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case audio <- make([]byte, 640):
			case <-stream.Done():
				return
			}
		}
	}()
	time.Sleep(100 * time.Millisecond)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = stream.Close() }()
	}
	within(t, "everything after Close", wg.Wait)
	_ = stream.Close()
	if stream.Err() != nil {
		t.Errorf("Err() = %v", stream.Err())
	}
}

func TestDuplex_CloseReturnsWhenTheServerStopsReading(t *testing.T) {
	asrTestDeadline(t)
	big := msg{"max_message_bytes": 1 << 30}
	// A write is stuck and the source then ends: the SDK cannot see the end
	// yet, so its 5 s bound has not started. Close and a cancelled context
	// still return at once.
	for _, how := range []string{"Close", "ctx cancel"} {
		t.Run("source ended during a blocked audio write, then "+how, func(t *testing.T) {
			release := make(chan struct{})
			f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
				c.start(startedWith(big, nil))
				<-release // never reads again
			})
			defer close(release)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			audio := make(chan []byte)
			stream := mustConverse(t, f, ctx, audio, noFill())
			stop := make(chan struct{})
			var pushed atomic.Int64
			go func() {
				defer close(audio) // the source ends
				chunk := make([]byte, 256<<10)
				for {
					select {
					case audio <- chunk:
						pushed.Add(1)
					case <-stop:
						return
					}
				}
			}()
			deadline := time.Now().Add(10 * time.Second)
			for {
				before := pushed.Load()
				time.Sleep(200 * time.Millisecond)
				if pushed.Load() == before && before > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the sender never stalled")
				}
			}
			close(stop)
			// Close waits up to duplexCloseWait (1 s) for the server's close.
			withinDuration(t, 1500*time.Millisecond, how+" while a write is blocked", func() {
				if how == "Close" {
					_ = stream.Close()
					return
				}
				cancel()
				for stream.Next() {
				}
			})
			if how == "ctx cancel" && !errors.Is(stream.Err(), context.Canceled) {
				t.Errorf("Err() = %v, want context.Canceled", stream.Err())
			}
		})
	}
	t.Run("on audio and the close frame", func(t *testing.T) {
		release := make(chan struct{})
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.start(startedWith(big, nil))
			<-release // never reads again
		})
		defer close(release)
		audio := make(chan []byte)
		stream := mustConverse(t, f, context.Background(), audio, noFill())
		var pushed atomic.Int64
		go func() {
			chunk := make([]byte, 256<<10)
			for {
				select {
				case audio <- chunk:
					pushed.Add(1)
				case <-stream.Done():
					return
				}
			}
		}()
		deadline := time.Now().Add(10 * time.Second)
		for {
			before := pushed.Load()
			time.Sleep(200 * time.Millisecond)
			if pushed.Load() == before && before > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the sender never stalled")
			}
		}
		within(t, "Close while a write is blocked", func() { _ = stream.Close() })
	})
	t.Run("on session.start", func(t *testing.T) {
		shortDuplexWaits(t)
		release := make(chan struct{})
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) { <-release })
		defer close(release)
		params := pcm16Params()
		params.Voice = &DuplexVoice{ReferenceID: strings.Repeat("x", 64<<20)}
		within(t, "Converse with session.start blocked", func() {
			_, err := f.client().Duplex.Converse(context.Background(), make(chan []byte), params, nil)
			_ = asDuplexError(t, err)
		})
		assertNoDuplexGoroutines(t)
	})
}

func TestDuplex_CancelAtEachStage(t *testing.T) {
	asrTestDeadline(t)
	errCause := errors.New("call hung up")
	check := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, context.Canceled) || !errors.Is(err, errCause) {
			t.Errorf("error = %v, want context.Canceled and the cause", err)
		}
	}
	converse := func(t *testing.T, url string, ctx context.Context, params *DuplexParams) error {
		client := NewClient(WithAPIKey("k"), WithBaseURL(url))
		var err error
		within(t, "Converse", func() {
			var stream *DuplexStream
			stream, err = client.Duplex.Converse(ctx, make(chan []byte), params, nil)
			if stream != nil {
				t.Error("Converse() returned a stream")
			}
		})
		assertNoDuplexGoroutines(t)
		return err
	}
	cancelAfter := func(d time.Duration) context.Context {
		ctx, cancel := context.WithCancelCause(context.Background())
		time.AfterFunc(d, func() { cancel(errCause) })
		return ctx
	}

	t.Run("before connect", func(t *testing.T) {
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {})
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(errCause)
		check(t, converse(t, f.URL, ctx, pcm16Params()))
	})
	t.Run("handshake", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
		defer server.Close()
		defer close(release)
		check(t, converse(t, server.URL, cancelAfter(100*time.Millisecond), pcm16Params()))
	})
	t.Run("waiting for session.started", func(t *testing.T) {
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) { c.recv(); c.waitClosed(5 * time.Second) })
		check(t, converse(t, f.URL, cancelAfter(100*time.Millisecond), pcm16Params()))
	})
	t.Run("first write", func(t *testing.T) {
		release := make(chan struct{})
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) { <-release })
		defer close(release)
		params := pcm16Params()
		params.Voice = &DuplexVoice{ReferenceID: strings.Repeat("x", 64<<20)}
		check(t, converse(t, f.URL, cancelAfter(300*time.Millisecond), params))
	})
	t.Run("mid-stream", func(t *testing.T) {
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) { c.start(nil); c.waitClosed(5 * time.Second) })
		ctx, cancel := context.WithCancelCause(context.Background())
		stream := mustConverse(t, f, ctx, make(chan []byte), pcm16Params())
		stream.Next()
		time.AfterFunc(50*time.Millisecond, func() { cancel(errCause) })
		collectDuplex(t, stream)
		check(t, stream.Err())
	})
	t.Run("after a normal end", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		stream := mustConverse(t, sendAndEnd(t, duplexStarted()), ctx, make(chan []byte), noFill())
		collectDuplex(t, stream)
		cancel(errCause)
		if err := stream.Err(); err != nil {
			t.Errorf("Err() = %v, want nil", err)
		}
	})
}

func TestDuplex_SourceThatFailsNeverEndsOrBlocks(t *testing.T) {
	asrTestDeadline(t)
	serve := func(c *fakeDuplexConn) {
		c.start(nil)
		for {
			if _, _, ok := c.recv(); !ok {
				return
			}
		}
	}
	t.Run("a source that fails", func(t *testing.T) {
		errMic := errors.New("microphone unplugged")
		ctx, cancel := context.WithCancelCause(context.Background())
		audio := make(chan []byte)
		stream := mustConverse(t, newFakeDuplexServer(t, serve), ctx, audio, noFill())
		var stops atomic.Int64
		go func() {
			for i := 0; ; i++ {
				if i == 5 {
					cancel(errMic) // the source's own error ends the session
				}
				select {
				case audio <- make([]byte, 640):
				case <-stream.Done():
					stops.Add(1)
					return
				}
			}
		}()
		collectDuplex(t, stream)
		if !errors.Is(stream.Err(), errMic) {
			t.Errorf("Err() = %v, want the source's error", stream.Err())
		}
		within(t, "the producer stopping", func() {
			for stops.Load() == 0 {
				time.Sleep(5 * time.Millisecond)
			}
		})
		if n := stops.Load(); n != 1 {
			t.Errorf("stopped %d times", n)
		}
	})
	t.Run("a source that never ends", func(t *testing.T) {
		audio := make(chan []byte)
		stream := mustConverse(t, newFakeDuplexServer(t, serve), context.Background(), audio, noFill())
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			for {
				select {
				case audio <- make([]byte, 640):
				case <-stream.Done():
					return
				}
			}
		}()
		time.Sleep(100 * time.Millisecond)
		_ = stream.Close()
		within(t, "the producer stopping", func() { <-stopped })
	})
}

// Silence fill.

type timedFrame struct {
	at   time.Time
	data []byte
}

// fillServer starts a session with started and records the audio frames it
// gets, until the client closes.
func fillServer(t *testing.T, started msg, frames chan<- timedFrame, others chan<- string) *fakeDuplexServer {
	return newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(started)
		for {
			m, _, ok := c.recv()
			if !ok {
				close(frames)
				return
			}
			if m["type"] == "audio" {
				frames <- timedFrame{time.Now(), m["data"].([]byte)}
			} else if others != nil {
				others <- m["type"].(string)
			}
		}
	})
}

func TestDuplex_SilenceFillAfter200MsLag(t *testing.T) {
	asrTestDeadline(t)
	for _, tt := range []struct {
		name        string
		params      DuplexAudioConfig
		started     msg
		bytesPerMS  int
		silenceByte byte
	}{
		{"pcm_s16le", DuplexAudioConfig{Encoding: DuplexEncodingPCMS16LE, SampleRate: 16000}, nil, 32, 0x00},
		{"mulaw", DuplexAudioConfig{Encoding: DuplexEncodingMulaw, SampleRate: 8000}, startedWith(nil, msg{"encoding": "mulaw", "sample_rate": 8000, "output_sample_rate": 8000}), 8, 0xFF},
		{"negotiated rate", DuplexAudioConfig{Encoding: DuplexEncodingPCMS16LE, SampleRate: 16000}, startedWith(nil, msg{"encoding": "pcm_s16le", "sample_rate": 24000, "output_sample_rate": 24000}), 48, 0x00},
	} {
		t.Run(tt.name, func(t *testing.T) {
			frames := make(chan timedFrame, 1000)
			f := fillServer(t, tt.started, frames, nil)
			stream := mustConverse(t, f, context.Background(), make(chan []byte), &DuplexParams{Audio: tt.params})
			begun := time.Now()
			time.Sleep(800 * time.Millisecond)
			elapsed := time.Since(begun)
			_ = stream.Close()
			var total time.Duration
			first := time.Time{}
			for fr := range frames {
				if first.IsZero() {
					first = fr.at
				}
				n := len(fr.data)
				if n%(20*tt.bytesPerMS) != 0 || n < 20*tt.bytesPerMS || n > 100*tt.bytesPerMS {
					t.Errorf("fill frame of %d bytes, want 20 to 100 ms in steps of 20 ms", n)
				}
				if bytes.Count(fr.data, []byte{tt.silenceByte}) != n {
					t.Errorf("fill frame holds other bytes than %#x", tt.silenceByte)
				}
				total += time.Duration(n/tt.bytesPerMS) * time.Millisecond
			}
			if first.IsZero() || first.Sub(begun) < 150*time.Millisecond {
				t.Errorf("first fill frame after %v, want after about 200 ms", first.Sub(begun))
			}
			// The server's clock stays within about 200 ms of real time.
			if behind := elapsed - total; behind < 100*time.Millisecond || behind > 400*time.Millisecond {
				t.Errorf("filled %v in %v: %v behind real time", total, elapsed, behind)
			}
		})
	}
	t.Run("a source that keeps up gets no fill", func(t *testing.T) {
		frames := make(chan timedFrame, 1000)
		f := fillServer(t, nil, frames, nil)
		audio := make(chan []byte)
		stream := mustConverse(t, f, context.Background(), audio, pcm16Params())
		ticker := time.NewTicker(20 * time.Millisecond)
		for i := 0; i < 40; i++ {
			audio <- bytes.Repeat([]byte{1}, 640)
			<-ticker.C
		}
		ticker.Stop()
		_ = stream.Close()
		for fr := range frames {
			if bytes.Count(fr.data, []byte{1}) != len(fr.data) {
				t.Errorf("a fill frame of %d bytes while the source kept up", len(fr.data))
			}
		}
	})
}

func TestDuplex_SilenceFillOff(t *testing.T) {
	asrTestDeadline(t)
	frames := make(chan timedFrame, 1000)
	f := fillServer(t, nil, frames, nil)
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	time.Sleep(600 * time.Millisecond)
	_ = stream.Close()
	if n := len(frames); n != 0 {
		t.Errorf("%d fill frames with the fill off", n)
	}
}

func TestDuplex_SilenceFillSuspendedWhilePausedAndRebasedOnResume(t *testing.T) {
	asrTestDeadline(t)
	frames := make(chan timedFrame, 1000)
	others := make(chan string, 10)
	f := fillServer(t, nil, frames, others)
	stream := mustConverse(t, f, context.Background(), make(chan []byte), pcm16Params())
	if err := stream.PauseListening(); err != nil {
		t.Fatal(err)
	}
	paused := time.Now()
	time.Sleep(600 * time.Millisecond)
	if err := stream.ResumeListening(); err != nil {
		t.Fatal(err)
	}
	resumed := time.Now()
	time.Sleep(600 * time.Millisecond)
	elapsed := time.Since(resumed)
	_ = stream.Close()
	var total time.Duration
	for fr := range frames {
		if fr.at.After(paused) && fr.at.Before(resumed) {
			t.Errorf("a fill frame %v after the pause", fr.at.Sub(paused))
		}
		if fr.at.After(resumed) {
			if fr.at.Sub(resumed) < 150*time.Millisecond {
				t.Errorf("a fill frame %v after resuming, want none before about 200 ms", fr.at.Sub(resumed))
			}
			total += time.Duration(len(fr.data)/32) * time.Millisecond
		}
	}
	if behind := elapsed - total; behind < 100*time.Millisecond || behind > 400*time.Millisecond {
		t.Errorf("filled %v in the %v after resuming: the pause was filled or the fill stopped", total, elapsed)
	}
	if a, b := <-others, <-others; a != "listen.pause" || b != "listen.resume" {
		t.Errorf("control frames %q, %q", a, b)
	}
}

func TestDuplex_NothingLeftRunning(t *testing.T) {
	asrTestDeadline(t)
	shortDuplexWaits(t)
	idle := func(c *fakeDuplexConn) { c.start(nil); c.waitClosed(5 * time.Second) }
	endings := map[string]func(t *testing.T){
		"normal end": func(t *testing.T) {
			audio := make(chan []byte)
			close(audio)
			s, err := newFakeDuplexServer(t, idle).client().Duplex.Converse(context.Background(), audio, pcm16Params(), nil)
			if err != nil {
				t.Fatal(err)
			}
			for s.Next() {
			}
		},
		"Close": func(t *testing.T) {
			s, err := newFakeDuplexServer(t, idle).client().Duplex.Converse(context.Background(), make(chan []byte), pcm16Params(), nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = s.Close()
		},
		"ctx": func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			s, err := newFakeDuplexServer(t, idle).client().Duplex.Converse(ctx, make(chan []byte), pcm16Params(), nil)
			if err != nil {
				t.Fatal(err)
			}
			cancel()
			for s.Next() {
			}
		},
		"server error": func(t *testing.T) {
			s, err := newFakeDuplexServer(t, func(c *fakeDuplexConn) { c.start(nil); c.close(4500, "") }).client().Duplex.Converse(context.Background(), make(chan []byte), pcm16Params(), nil)
			if err != nil {
				t.Fatal(err)
			}
			for s.Next() {
			}
		},
		"lost connection": func(t *testing.T) {
			s, err := newFakeDuplexServer(t, func(c *fakeDuplexConn) { c.start(nil); _ = c.conn.UnderlyingConn().Close() }).client().Duplex.Converse(context.Background(), make(chan []byte), pcm16Params(), nil)
			if err != nil {
				t.Fatal(err)
			}
			for s.Next() {
			}
		},
		"oversize audio": func(t *testing.T) {
			audio := make(chan []byte, 1)
			audio <- make([]byte, 200000)
			s, err := newFakeDuplexServer(t, idle).client().Duplex.Converse(context.Background(), audio, pcm16Params(), nil)
			if err != nil {
				t.Fatal(err)
			}
			for s.Next() {
			}
		},
		"start timeout": func(t *testing.T) {
			_, _ = newFakeDuplexServer(t, func(c *fakeDuplexConn) { c.recv(); c.waitClosed(5 * time.Second) }).client().Duplex.Converse(context.Background(), make(chan []byte), pcm16Params(), nil)
		},
	}
	for name, end := range endings {
		t.Run(name, func(t *testing.T) {
			within(t, name, func() { end(t) })
			assertNoDuplexGoroutines(t)
		})
	}
}

// A session.started that comes once the wait for it has run out, or once
// ctx has ended the session, does not start the session.
func TestDuplex_SessionStartedTooLateIsNotTaken(t *testing.T) {
	asrTestDeadline(t)
	t.Run("the decision", func(t *testing.T) {
		s := &DuplexStream{started: make(chan struct{})}
		if s.refuseStart() == nil {
			t.Fatal("refuseStart() = nil before session.started")
		}
		if taken, _ := s.takeStart(&DuplexSessionStartedEvent{}); taken {
			t.Error("takeStart() = true after refuseStart")
		}
		s = &DuplexStream{started: make(chan struct{})}
		if taken, _ := s.takeStart(&DuplexSessionStartedEvent{}); !taken {
			t.Fatal("takeStart() = false")
		}
		if err := s.refuseStart(); err != nil {
			t.Errorf("refuseStart() = %v after session.started", err)
		}
		// ctx or the bound ended the session, their callbacks not yet run.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s = &DuplexStream{started: make(chan struct{}), ctx: ctx}
		if taken, err := s.takeStart(&DuplexSessionStartedEvent{}); taken || !errors.Is(err, context.Canceled) {
			t.Errorf("takeStart() after ctx = %v, %v; want false, context.Canceled", taken, err)
		}
		s = &DuplexStream{started: make(chan struct{}), startBy: time.Now().Add(-time.Millisecond)}
		if taken, err := s.takeStart(&DuplexSessionStartedEvent{}); taken || err == nil {
			t.Errorf("takeStart() after the bound = %v, %v; want false and an error", taken, err)
		}
	})
	for _, tt := range []struct {
		name   string
		cancel bool
	}{{"after the timeout", false}, {"after ctx", true}} {
		t.Run(tt.name, func(t *testing.T) {
			shortDuplexWaits(t)
			f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
				c.recv()
				time.Sleep(duplexStartTimeout + 150*time.Millisecond)
				c.send(duplexStarted())
				c.waitClosed(2 * time.Second)
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancel {
				time.AfterFunc(duplexStartTimeout/2, cancel)
			}
			audio := make(chan []byte, 1)
			audio <- []byte{1, 2}
			stream, err := f.client().Duplex.Converse(ctx, audio, pcm16Params(), nil)
			if stream != nil || err == nil {
				t.Fatalf("Converse() = %v, %v; want an error", stream, err)
			}
			if tt.cancel && !errors.Is(err, context.Canceled) {
				t.Errorf("error = %v, want context.Canceled", err)
			}
			time.Sleep(300 * time.Millisecond)
			if len(audio) != 1 {
				t.Error("the audio channel was read")
			}
			assertNoDuplexGoroutines(t)
		})
	}
}

// startedThenAudio answers session.start and sends n audio events. A
// consumer that reads nothing then has a full buffer: session.started and
// 255 audio events.
func startedThenAudio(c *fakeDuplexConn, n int) {
	// The client's close frame is not answered with 1000, so that the
	// script can answer with its own code.
	c.conn.SetCloseHandler(func(int, string) error { return nil })
	c.start(nil)
	for i := 0; i < n; i++ {
		c.send(msg{"type": "audio", "data": []byte{byte(i)}})
	}
}

// Once the session waits for the server's close, a full buffer does not keep
// the SDK from reading it: every event is delivered, and the close code
// gives the result.
func TestDuplex_FullBufferWhileEnding(t *testing.T) {
	asrTestDeadline(t)
	t.Run("end of the audio, then close 4413", func(t *testing.T) {
		shortDuplexWaits(t)
		sent := make(chan struct{})
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			startedThenAudio(c, 260)
			close(sent)
			for {
				if _, _, ok := c.recv(); !ok {
					break // the client's close frame
				}
			}
			c.close(4413, "session limit")
		})
		audio := make(chan []byte)
		stream := mustConverse(t, f, context.Background(), audio, noFill())
		<-sent
		time.Sleep(100 * time.Millisecond) // the reader is blocked on the full buffer
		close(audio)
		events := collectDuplex(t, stream)
		if len(events) != 261 {
			t.Errorf("got %d events, want 261: session.started and 260 audio", len(events))
		}
		for i, e := range events[1:] {
			if a, ok := e.(*DuplexAudioEvent); !ok || len(a.Data) != 1 || a.Data[0] != byte(i) {
				t.Fatalf("event %d = %+v, want audio %d: out of order", i+1, e, i)
			}
		}
		if dErr := asDuplexError(t, stream.Err()); dErr.CloseCode != 4413 || dErr.Message != "session limit" {
			t.Errorf("DuplexError = %+v, want close code 4413, session limit", dErr)
		}
	})
	t.Run("fatal error, then an event and the close", func(t *testing.T) {
		shortDuplexWaits(t)
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			startedThenAudio(c, 255)
			c.send(msg{"type": "error", "code": "internal_error", "message": "boom", "recoverable": false})
			c.send(msg{"type": "reply.done", "reply_id": "r1", "status": "completed", "heard_text": "", "unheard_text": ""})
			c.close(4500, "")
		})
		stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
		select {
		case <-stream.Done():
		case <-time.After(duplexFatalWait + time.Second):
			t.Fatal("the session did not end while its buffer was full")
		}
		events := collectDuplex(t, stream)
		if len(events) != 257 || events[256].EventType() != "reply.done" {
			t.Errorf("got %d events, want 257 ending with reply.done", len(events))
		}
		if dErr := asDuplexError(t, stream.Err()); dErr.Code != "internal_error" || dErr.CloseCode != 4500 {
			t.Errorf("DuplexError = %+v, want internal_error with close code 4500", dErr)
		}
	})
}

// ctx canceled, then Close at once: the result is ctx's, not Close's.
func TestDuplex_CancelThenClose(t *testing.T) {
	asrTestDeadline(t)
	for i := 0; i < 20; i++ {
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.start(nil)
			c.waitClosed(2 * time.Second)
		})
		ctx, cancel := context.WithCancelCause(context.Background())
		cause := errors.New("the microphone failed")
		stream := mustConverse(t, f, ctx, make(chan []byte), noFill())
		cancel(cause)
		_ = stream.Close()
		if err := stream.Err(); !errors.Is(err, cause) || !errors.Is(err, context.Canceled) {
			t.Fatalf("run %d: Err() = %v, want the cause and context.Canceled", i, err)
		}
	}
}

func TestDuplex_SilenceFillSizes(t *testing.T) {
	for _, tt := range []struct{ lag, want time.Duration }{
		{0, 0},
		{200 * time.Millisecond, 0},
		{201 * time.Millisecond, 20 * time.Millisecond},
		{239 * time.Millisecond, 20 * time.Millisecond},
		{260 * time.Millisecond, 60 * time.Millisecond},
		{279 * time.Millisecond, 60 * time.Millisecond},
		{300 * time.Millisecond, 100 * time.Millisecond},
		{5 * time.Second, 100 * time.Millisecond},
	} {
		if got := duplexFill(tt.lag); got != tt.want {
			t.Errorf("duplexFill(%v) = %v, want %v", tt.lag, got, tt.want)
		}
	}
}

func TestDuplex_ErrorText(t *testing.T) {
	for _, tt := range []struct {
		err  *DuplexError
		want string
	}{
		{&DuplexError{Code: "invalid_session_start", Message: "bad field", CloseCode: 4400}, "duplex session error (invalid_session_start): bad field [close code 4400]"},
		{&DuplexError{Message: "the duplex session is not open"}, "duplex session error: the duplex session is not open"},
		{&DuplexError{CloseCode: 4413}, "duplex session error [close code 4413]"},
	} {
		if got := tt.err.Error(); got != tt.want {
			t.Errorf("Error() = %q, want %q", got, tt.want)
		}
	}
	var fishErr interface{ IsFishAudioError() }
	if !errors.As(error(&DuplexError{}), &fishErr) {
		t.Fatal("DuplexError is not marked as an error of the SDK")
	}
	fishErr.IsFishAudioError()
}

// A DuplexStream that Converse did not return is a closed session.
func TestDuplex_ZeroValue(t *testing.T) {
	var s DuplexStream
	if s.Next() {
		t.Error("Next() = true")
	}
	select {
	case <-s.Done():
	default:
		t.Error("Done() is not closed")
	}
	if err := s.Close(); err != nil {
		t.Errorf("Close() = %v", err)
	}
	if s.Err() != nil || s.Event() != nil {
		t.Errorf("Err() = %v, Event() = %v", s.Err(), s.Event())
	}
	for name, err := range map[string]error{
		"ReplyText":       s.ReplyText("r1", "hi", nil),
		"CancelReply":     s.CancelReply("r1"),
		"SetKeyterms":     s.SetKeyterms(context.Background(), nil),
		"PauseListening":  s.PauseListening(),
		"ResumeListening": s.ResumeListening(),
	} {
		if dErr := asDuplexError(t, err); dErr.Message != "the duplex session is not open" {
			t.Errorf("%s() = %v", name, err)
		}
	}
}

func TestDuplex_PingIsAnswered(t *testing.T) {
	asrTestDeadline(t)
	pong := make(chan string, 1)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.conn.SetPongHandler(func(data string) error {
			pong <- data
			return nil
		})
		_ = c.conn.WriteControl(websocket.PingMessage, []byte("p1"), time.Now().Add(time.Second))
		c.waitClosed(2 * time.Second) // reads, so the pong handler runs
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	select {
	case data := <-pong:
		if data != "p1" {
			t.Errorf("pong = %q, want p1", data)
		}
	case <-time.After(2 * time.Second):
		t.Error("no pong")
	}
	_ = stream.Close()
}

// A write that fails ends the session with the reason the reader finds, or
// with the write's error.
func TestDuplex_FailedWriteEndsTheSession(t *testing.T) {
	asrTestDeadline(t)
	shortDuplexWaits(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.recv() // the first audio frame
		_ = c.conn.UnderlyingConn().Close()
	})
	audio := make(chan []byte)
	stream := mustConverse(t, f, context.Background(), audio, noFill())
	go func() {
		chunk := bytes.Repeat([]byte{1}, 640)
		for {
			select {
			case audio <- append([]byte(nil), chunk...):
			case <-stream.Done():
				return
			}
		}
	}()
	collectDuplex(t, stream)
	var wsErr *WebSocketError
	if !errors.As(stream.Err(), &wsErr) {
		t.Errorf("Err() = %T (%v), want *WebSocketError", stream.Err(), stream.Err())
	}
	if err := stream.ReplyText("r1", "hi", nil); err == nil {
		t.Error("ReplyText() after the end = nil")
	}
}

// While the session waits for the server's close, an event is delivered at
// once when the buffer has room.
func TestDuplex_EventsWhileEndingAreNotHeldBack(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.conn.SetCloseHandler(func(int, string) error { return nil })
		c.start(nil)
		for {
			if _, _, ok := c.recv(); !ok {
				break // the client's close frame
			}
		}
		c.send(msg{"type": "reply.done", "reply_id": "r1", "status": "completed", "heard_text": "Bye.", "unheard_text": ""})
		time.Sleep(time.Second)
		c.close(websocket.CloseNormalClosure, "")
	})
	audio := make(chan []byte)
	stream := mustConverse(t, f, context.Background(), audio, noFill())
	if !stream.Next() {
		t.Fatal("no session.started")
	}
	close(audio)
	begun := time.Now()
	if !stream.Next() || stream.Event().EventType() != "reply.done" {
		t.Fatal("no reply.done")
	}
	if took := time.Since(begun); took > 500*time.Millisecond {
		t.Errorf("reply.done came after %v, held until the close", took)
	}
	collectDuplex(t, stream)
}

func TestDuplex_SilenceFillPauseForwardsAudioAndResumeWhileListening(t *testing.T) {
	asrTestDeadline(t)
	t.Run("audio is forwarded while paused", func(t *testing.T) {
		frames := make(chan timedFrame, 1000)
		f := fillServer(t, nil, frames, nil)
		audio := make(chan []byte)
		stream := mustConverse(t, f, context.Background(), audio, pcm16Params())
		if err := stream.PauseListening(); err != nil {
			t.Fatal(err)
		}
		audio <- bytes.Repeat([]byte{7}, 640)
		time.Sleep(100 * time.Millisecond)
		_ = stream.Close()
		forwarded := false
		for fr := range frames {
			forwarded = forwarded || bytes.Equal(fr.data, bytes.Repeat([]byte{7}, 640))
		}
		if !forwarded {
			t.Error("the caller's audio was not sent while paused")
		}
	})
	t.Run("a resume while listening keeps the baseline", func(t *testing.T) {
		frames := make(chan timedFrame, 1000)
		f := fillServer(t, nil, frames, nil)
		stream := mustConverse(t, f, context.Background(), make(chan []byte), pcm16Params())
		time.Sleep(500 * time.Millisecond)
		if err := stream.ResumeListening(); err != nil {
			t.Fatal(err)
		}
		resumed := time.Now()
		time.Sleep(300 * time.Millisecond)
		_ = stream.Close()
		soon := 0
		for fr := range frames {
			// Past the frames already on their way at the resume.
			if d := fr.at.Sub(resumed); d > 40*time.Millisecond && d < 150*time.Millisecond {
				soon++
			}
		}
		if soon == 0 {
			t.Error("no fill right after a resume while listening: the baseline was reset")
		}
	})
}

func TestDuplex_CloseBeforeSessionStartedIsAnError(t *testing.T) {
	asrTestDeadline(t)
	for _, code := range []int{1000, 4400} {
		f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
			c.recv()
			c.close(code, "")
		})
		stream, err := f.client().Duplex.Converse(context.Background(), make(chan []byte), pcm16Params(), nil)
		if stream != nil {
			t.Fatalf("close %d: Converse() returned a stream", code)
		}
		if dErr := asDuplexError(t, err); dErr.CloseCode != code {
			t.Errorf("close %d: DuplexError = %+v", code, dErr)
		}
	}
	// The caller's own cancellation: its error, not a DuplexError.
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.recv()
		c.waitClosed(2 * time.Second)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := f.client().Duplex.Converse(ctx, make(chan []byte), pcm16Params(), nil)
	var dErr *DuplexError
	if errors.As(err, &dErr) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Converse() = %v, want the context's error", err)
	}
	assertNoDuplexGoroutines(t)
}

func TestDuplex_ListedValuesAreCheckedOnlyInPython(t *testing.T) {
	asrTestDeadline(t)
	starts := make(chan msg, 1)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		starts <- c.start(nil)
		c.waitClosed(2 * time.Second)
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), &DuplexParams{
		Audio: DuplexAudioConfig{Encoding: DuplexEncodingMulaw, SampleRate: 16000}, Language: "xx", OwnSpeech: "loud",
	})
	_ = stream.Close()
	got := normalize(<-starts)
	want := msg{"type": "session.start", "audio": map[string]interface{}{"encoding": "mulaw", "sample_rate": int64(16000)}, "language": "xx", "own_speech": "loud"}
	if !reflect.DeepEqual(got, normalize(want)) {
		t.Errorf("session.start = %v, want %v", got, want)
	}

	p := pcm16Params()
	p.Turns = &DuplexTurns{Eagerness: "medium"}
	mustConverse(t, f, context.Background(), make(chan []byte), p)
	if turns := (<-starts)["turns"]; !reflect.DeepEqual(turns, msg{"eagerness": "medium"}) {
		t.Errorf("turns = %v, want eagerness medium", turns)
	}
}

// A fatal error during the wait after the audio does not extend it.
func TestDuplex_FatalErrorDuringTheEndWait(t *testing.T) {
	asrTestDeadline(t)
	shortDuplexWaits(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.conn.SetCloseHandler(func(int, string) error { return nil })
		c.start(nil)
		c.waitClosed(2 * time.Second) // the client's close frame
		time.Sleep(150 * time.Millisecond)
		c.send(msg{"type": "error", "code": "internal", "message": "m", "recoverable": false})
		time.Sleep(2 * time.Second)
	})
	audio := make(chan []byte)
	stream := mustConverse(t, f, context.Background(), audio, noFill())
	begun := time.Now()
	close(audio)
	collectDuplex(t, stream)
	if took := time.Since(begun); took > duplexEndWait+150*time.Millisecond {
		t.Errorf("the session ended %v after the audio, want within about %v", took, duplexEndWait)
	}
	if dErr := asDuplexError(t, stream.Err()); dErr.Code != "internal" || dErr.CloseCode != 0 {
		t.Errorf("DuplexError = %+v, want internal and no close code", dErr)
	}
}

// A fatal error before session.started keeps its code when its close does
// not come before the start bound.
func TestDuplex_FatalErrorBeforeTheStartBound(t *testing.T) {
	asrTestDeadline(t)
	shortDuplexWaits(t)
	duplexFatalWait = time.Second // longer than the start bound
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.recv()
		c.send(msg{"type": "error", "code": "invalid_session_start", "message": "bad", "recoverable": false})
		c.waitClosed(2 * time.Second)
	})
	_, err := f.client().Duplex.Converse(context.Background(), make(chan []byte), pcm16Params(), nil)
	if dErr := asDuplexError(t, err); dErr.Code != "invalid_session_start" || dErr.Message != "bad" {
		t.Errorf("DuplexError = %+v, want the fatal error's code", dErr)
	}
	assertNoDuplexGoroutines(t)
}

// After a fatal error event, while the SDK waits for the server's close,
// the senders send nothing.
func TestDuplex_SendersAfterAFatalError(t *testing.T) {
	asrTestDeadline(t)
	sent := make(chan struct{})
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.send(msg{"type": "error", "code": "internal", "message": "m", "recoverable": false})
		c.send(msg{"type": "turn.resumed", "eager_id": "e"})
		<-sent
		c.close(4500, "")
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	stream.Next() // session.started
	stream.Next() // turn.resumed: the fatal error came before it
	for name, err := range map[string]error{
		"ReplyText":       stream.ReplyText("r1", "hi", nil),
		"CancelReply":     stream.CancelReply("r1"),
		"SetKeyterms":     stream.SetKeyterms(context.Background(), nil),
		"PauseListening":  stream.PauseListening(),
		"ResumeListening": stream.ResumeListening(),
	} {
		if dErr := asDuplexError(t, err); dErr.Message != "the duplex session is not open" {
			t.Errorf("%s() = %v", name, err)
		}
	}
	close(sent)
	collectDuplex(t, stream)
	if dErr := asDuplexError(t, stream.Err()); dErr.Code != "internal" || dErr.CloseCode != 4500 {
		t.Errorf("DuplexError = %+v", dErr)
	}
}

func TestDuplex_NilAudioChannelIsRefusedBeforeConnecting(t *testing.T) {
	_, err := NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1:1")).Duplex.Converse(context.Background(), nil, pcm16Params(), nil)
	if err == nil || !strings.Contains(err.Error(), "audio channel is nil") {
		t.Errorf("Converse(nil audio) = %v", err)
	}
}

// A second session.started is delivered as it is; the first one set the
// session up.
func TestDuplex_SecondSessionStartedIsDelivered(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.send(startedWith(msg{"max_text_bytes": 2}, nil))
		c.close(websocket.CloseNormalClosure, "")
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	got := collectDuplex(t, stream)
	if want := []string{"session.started", "session.started"}; !reflect.DeepEqual(duplexTypes(got), want) {
		t.Errorf("events = %v, want %v", duplexTypes(got), want)
	}
	if stream.maxTextBytes != 4096 {
		t.Errorf("limit = %d, want the first session.started's 4096", stream.maxTextBytes)
	}
}

// passedDeadlineCtx is a context whose deadline passes when the test says so,
// before any callback of it can run: it never reports an error itself.
type passedDeadlineCtx struct {
	context.Context
	passed atomic.Bool
}

func (c *passedDeadlineCtx) Deadline() (time.Time, bool) {
	if c.passed.Load() {
		return time.Now().Add(-time.Second), true
	}
	return time.Time{}, false
}

func closedSignal() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

// The unexported pieces, each in a state that otherwise only a race reaches.
func TestDuplex_InternalStates(t *testing.T) {
	t.Run("nothing kept is read after an abort", func(t *testing.T) {
		s := &DuplexStream{aborted: closedSignal(), tail: []DuplexEvent{&DuplexUnknownEvent{Type: "x"}}}
		if s.nextKept() {
			t.Error("nextKept() = true after an abort")
		}
	})
	t.Run("a message after a fatal error is not handed over", func(t *testing.T) {
		s := &DuplexStream{control: make(chan duplexControl), done: make(chan struct{}), fatal: closedSignal()}
		if err := s.send(context.Background(), duplexControl{}); err == nil || !strings.Contains(err.Error(), "not open") {
			t.Errorf("send() = %v, want not open", err)
		}
	})
	t.Run("a message that does not encode", func(t *testing.T) {
		s := &DuplexStream{done: make(chan struct{}), fatal: make(chan struct{})}
		if err := s.sendMessage(context.Background(), func() {}, 0); err == nil || !strings.Contains(err.Error(), "marshal") {
			t.Errorf("sendMessage() = %v, want a marshal error", err)
		}
	})
	t.Run("a deadline passed before its callback ran", func(t *testing.T) {
		ctx := &passedDeadlineCtx{Context: context.Background()}
		ctx.passed.Store(true)
		s := &DuplexStream{started: make(chan struct{}), ctx: ctx}
		if taken, err := s.takeStart(&DuplexSessionStartedEvent{}); taken || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("takeStart() = %v, %v; want false, context.DeadlineExceeded", taken, err)
		}
	})
	full := func() chan DuplexEvent {
		events := make(chan DuplexEvent, 1)
		events <- &DuplexUnknownEvent{Type: "buffered"}
		return events
	}
	t.Run("an event while the buffer is full and the session aborted", func(t *testing.T) {
		s := &DuplexStream{events: full(), ending: make(chan struct{}), aborted: closedSignal(), done: make(chan struct{})}
		if !s.deliver(&DuplexUnknownEvent{Type: "late"}) {
			t.Error("deliver() = false, want true: reading goes on until the server's close")
		}
		if len(s.events) != 1 || len(s.tail) != 0 {
			t.Errorf("the event was kept (buffer %d, tail %d), want dropped", len(s.events), len(s.tail))
		}
	})
	t.Run("an event while the buffer is full and the session over", func(t *testing.T) {
		s := &DuplexStream{events: full(), ending: make(chan struct{}), aborted: make(chan struct{}), done: closedSignal()}
		if s.deliver(&DuplexUnknownEvent{Type: "late"}) {
			t.Error("deliver() = true, want false")
		}
		if len(s.tail) != 1 || s.tail[0].EventType() != "late" {
			t.Errorf("tail = %v, want the late event kept for Next", s.tail)
		}
	})
}

// The reader is held by a full buffer when the session ends: it keeps the
// event in hand for Next and stops.
func TestDuplex_ReaderStopsWhenTheSessionEndsWhileTheBufferIsFull(t *testing.T) {
	asrTestDeadline(t)
	filled := make(chan struct{})
	ended := make(chan struct{})
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil) // session.started is the first buffered event
		for i := 1; i < duplexEventBuffer; i++ {
			c.send(msg{"type": "turn.resumed", "eager_id": "e"})
		}
		// The client answers the ping only once it has read every frame
		// before it, so the buffer is full when the pong comes.
		pong := make(chan struct{}, 1)
		c.conn.SetPongHandler(func(string) error { pong <- struct{}{}; return nil })
		_ = c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second))
		reading := make(chan struct{})
		go func() { // reads, so the pong handler runs
			defer close(reading)
			c.waitClosed(5 * time.Second)
		}()
		<-pong
		close(filled)
		<-ended
		c.send(msg{"type": "turn.resumed", "eager_id": "last"})
		<-reading
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	go func() {
		<-filled
		stream.doneOnce.Do(func() { close(stream.done) }) // over, the connection still open
		close(ended)
	}()
	read := make(chan struct{})
	go func() { stream.wg.Wait(); close(read) }()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("the reader did not stop")
	}
	_ = stream.conn.Close()
	if len(stream.tail) != 1 || stream.tail[0].(*DuplexTurnResumedEvent).EagerID != "last" {
		t.Errorf("tail = %v, want the last event kept", stream.tail)
	}
}

// A session.started that comes once ctx's deadline has passed, its callback
// not yet run, does not start the session.
func TestDuplex_SessionStartedAfterTheDeadlineBeforeItsCallback(t *testing.T) {
	asrTestDeadline(t)
	ctx := &passedDeadlineCtx{Context: context.Background()}
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.recv()
		ctx.passed.Store(true)
		c.send(duplexStarted())
		c.waitClosed(2 * time.Second)
	})
	_, err := f.client().Duplex.Converse(ctx, make(chan []byte), pcm16Params(), nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Converse() = %v, want context.DeadlineExceeded", err)
	}
	assertNoDuplexGoroutines(t)
}

// A message handed over once the audio has ended is refused, even when it
// got past the senders' own check first.
func TestDuplex_MessageAfterTheCloseFrameIsRefused(t *testing.T) {
	asrTestDeadline(t)
	gotClose := make(chan struct{})
	release := make(chan struct{})
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.conn.SetCloseHandler(func(int, string) error { return nil }) // no answer
		for {
			if _, _, err := c.conn.ReadMessage(); err != nil {
				break
			}
		}
		close(gotClose)
		<-release
	})
	audio := make(chan []byte)
	stream := mustConverse(t, f, context.Background(), audio, noFill())
	close(audio)
	<-gotClose
	if err := stream.send(context.Background(), duplexControl{data: []byte{0x80}}); err == nil || !strings.Contains(err.Error(), "not open") {
		t.Errorf("send() after the close frame = %v, want not open", err)
	}
	close(release)
	collectDuplex(t, stream)
}

// A fatal error without a message, then a lost connection.
func TestDuplex_FatalErrorWithoutAMessageThenALostConnection(t *testing.T) {
	asrTestDeadline(t)
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.send(msg{"type": "error", "code": "internal", "message": "", "recoverable": false})
		_ = c.conn.NetConn().Close()
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	collectDuplex(t, stream)
	var de *DuplexError
	if !errors.As(stream.Err(), &de) || de.Code != "internal" || de.Message != "the connection closed unexpectedly" {
		t.Errorf("Err() = %#v, want code internal and the connection closed unexpectedly", stream.Err())
	}
}

// A failed write with nothing from the reader within the grace ends the
// session with the write's error.
func TestDuplex_FailedWriteWithNothingFromTheReader(t *testing.T) {
	asrTestDeadline(t)
	old := asrCloseGrace
	asrCloseGrace = 0
	t.Cleanup(func() { asrCloseGrace = old })
	f := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
		c.start(nil)
		c.waitClosed(2 * time.Second)
	})
	stream := mustConverse(t, f, context.Background(), make(chan []byte), noFill())
	failed := errors.New("write failed")
	stream.sendFailed(failed)
	collectDuplex(t, stream)
	if !errors.Is(stream.Err(), failed) {
		t.Errorf("Err() = %v, want the write's error", stream.Err())
	}
}
