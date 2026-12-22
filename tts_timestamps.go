package fishaudio

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// timestampPath is the endpoint of StreamWithTimestamps and ConvertWithTimestamps.
const timestampPath = "/v1/tts/stream/with-timestamp"

// TTSTimestampSegment is the timing of one piece of text, usually a word
// without punctuation. Languages written without spaces, such as Chinese,
// come one character per segment.
type TTSTimestampSegment struct {
	// Text is the text the segment covers.
	Text string `json:"text"`
	// Start is the start time in seconds.
	Start float64 `json:"start"`
	// End is the end time in seconds.
	End float64 `json:"end"`
}

// TTSAlignment is the newest timing snapshot of one text chunk, with times
// from the start of that chunk's audio.
type TTSAlignment struct {
	// Segments are the timings produced so far for the chunk.
	Segments []TTSTimestampSegment `json:"segments"`
	// AudioDuration is the number of seconds of the chunk's audio rendered so far.
	AudioDuration float64 `json:"audio_duration"`
}

// TTSTimestampEvent is one event of a TTSTimestampStream.
//
// Audio and timing travel together but are not aligned to each other: Audio
// is the next piece of the audio file, while Alignment is the newest timing
// snapshot of text chunk ChunkSeq, which replaces the one before it. The
// stream does this bookkeeping for you: read TTSTimestampStream.Segments.
type TTSTimestampEvent struct {
	// Audio is the next audio bytes. Join them in arrival order for the
	// complete audio. It can be empty.
	Audio []byte
	// Content is the text of the chunk that Alignment describes. Long input
	// is split into several chunks.
	Content string
	// Alignment is the newest timing snapshot of chunk ChunkSeq, or nil when
	// there is none yet or the API cannot time the text.
	Alignment *TTSAlignment
	// ChunkSeq is the index of the text chunk that Content and Alignment describe.
	ChunkSeq int
	// ChunkAudioOffsetSec is where that chunk starts in the complete audio, in seconds.
	ChunkAudioOffsetSec float64
}

// TTSTimestampResult is the complete audio and the timing of its text.
//
// The API cannot always time the text, for example text that is only
// punctuation or a sound tag such as "[sigh]": the audio is complete then
// too, but Segments is empty and Duration is absent.
type TTSTimestampResult struct {
	// Audio is the complete audio.
	Audio []byte
	// Segments are the timings (usually words) in speaking order, in seconds
	// from the start of Audio.
	Segments []TTSTimestampSegment
	// Duration is the length of Audio in seconds as the API reports it with
	// the timings; absent when the end of the audio has no timings. It is
	// never measured from the audio.
	Duration Opt[float64]
	// Header holds the headers of the HTTP response, for example x-fish-trace-id.
	Header http.Header `json:"-"`
}

// TTSStreamErrorKind tells why a text-to-speech stream with timestamps
// failed. Compare it with the constants below; the message is for humans and
// may change.
type TTSStreamErrorKind string

const (
	// TTSStreamServerError: the API reported an error inside the stream (an
	// error event).
	TTSStreamServerError TTSStreamErrorKind = "server_error"
	// TTSStreamMalformedEvent: the API sent an event the SDK cannot read.
	TTSStreamMalformedEvent TTSStreamErrorKind = "malformed_event"
	// TTSStreamIncomplete: the stream stopped in the middle of an event, or
	// reading it failed (a lost connection, a time limit; Err holds the read
	// error), so the audio is incomplete.
	TTSStreamIncomplete TTSStreamErrorKind = "incomplete"
	// TTSStreamClosed: ctx was cancelled or passed its deadline (Err holds
	// ctx's error), or Collect could not return the whole result because the
	// stream was closed before its end.
	TTSStreamClosed TTSStreamErrorKind = "closed"
)

// TTSStreamError is returned by a TTSTimestampStream that failed after the
// response headers arrived; Kind tells why. Find it with errors.As.
type TTSStreamError struct {
	// Kind tells why the stream failed; stable, unlike Message.
	Kind TTSStreamErrorKind
	// Message is a short English description, for humans.
	Message string
	// Header holds the headers of the HTTP response that opened the stream,
	// for example x-fish-trace-id, to give Fish Audio support.
	Header http.Header `json:"-"`
	// Err is the underlying error, if any: why an event cannot be read, the
	// read error of a broken stream (such as io.ErrUnexpectedEOF), or ctx's
	// error. errors.Is and errors.As find it.
	Err error
	// TraceID is the x-fish-trace-id in Header, as APIError.TraceID is.
	// Include it when you contact support. Empty when the response has none.
	TraceID string `json:"-"`
}

func (e *TTSStreamError) Error() string { return e.Message }

// Unwrap returns the underlying error, if any.
func (e *TTSStreamError) Unwrap() error { return e.Err }

// IsFishAudioError marks it as an error of the SDK.
func (e *TTSStreamError) IsFishAudioError() {}

// StreamWithTimestamps generates speech from text and streams the audio
// together with the time each word is spoken, from
// POST /v1/tts/stream/with-timestamp. It takes the same params as Stream and
// sends the request as Stream does; params must not be nil.
//
// It returns when the response headers arrive. An HTTP error status is
// returned here as for Stream, as an *APIError (such as *BadRequestError for
// an unknown ReferenceID); so is a success status without an event stream,
// with its StatusCode and Header (its body is closed unread). Iterate the
// stream with Next and Event, and read the timings so far with Segments; or
// call Collect for the whole result.
//
// Like Stream, it is sent once: the SDK does not send it again on 408, 429,
// 5xx or a lost connection, whatever WithMaxRetries says. net/http itself
// follows a 307 or 308 redirect with the same body; to stop that, pass
// WithHTTPClient a client whose CheckRedirect returns http.ErrUseLastResponse.
// Sending it again after the synthesis began can bill it twice.
//
// Close the stream when you stop reading it; cancelling ctx stops it too.
// Either frees the connection, and no more events arrive after it.
//
// Example:
//
//	func speak(ctx context.Context, client *fishaudio.Client) ([]byte, error) {
//		stream, err := client.TTS.StreamWithTimestamps(ctx, &fishaudio.StreamParams{Text: "Hello, world!"})
//		if err != nil {
//			return nil, err
//		}
//		defer stream.Close()
//		var audio []byte
//		for stream.Next() {
//			audio = append(audio, stream.Event().Audio...) // or play it here
//			fmt.Println(len(stream.Segments()), "words timed so far")
//		}
//		return audio, stream.Err()
//	}
func (s *TTSService) StreamWithTimestamps(ctx context.Context, params *StreamParams) (*TTSTimestampStream, error) {
	// The request gets its own context, so that the stream can cancel it
	// before closing the body: a body whose Close waits for that then
	// returns, also when timeouts are disabled.
	reqCtx, cancel := context.WithCancel(ctx)
	resp, err := s.send(reqCtx, timestampPath, params)
	if err != nil {
		cancel()
		return nil, err
	}
	if err := checkEventStream(resp, cancel); err != nil {
		return nil, err
	}
	stream := &TTSTimestampStream{Header: resp.Header, body: resp.Body, ctx: ctx, cancel: cancel}
	stream.noTraceID = traceIDOf(resp.Header, sentCredentials(resp.Request, s.client.apiKey)) == ""
	return stream, nil
}

// checkEventStream returns an *APIError, and closes the body unread, when a
// success response is not an event stream: another content type, or no body
// (204). An empty 200 text/event-stream is a stream without events. Other
// statuses reach here as they reach Stream, and pass. cancel ends the request
// before its body is closed.
func checkEventStream(resp *http.Response, cancel context.CancelFunc) error {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if resp.StatusCode != http.StatusNoContent && strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream") {
		return nil
	}
	cancel()
	_ = resp.Body.Close()
	problem := "no body"
	if resp.StatusCode != http.StatusNoContent {
		problem = "no content type"
		if t := resp.Header.Get("Content-Type"); t != "" {
			problem = fmt.Sprintf("content type %q", t)
		}
	}
	err := newAPIError(resp.StatusCode, resp.Status, "", resp.Header)
	if e, ok := err.(*APIError); ok {
		e.Message = fmt.Sprintf("POST %s answered %d with %s, not an event stream", timestampPath, resp.StatusCode, problem)
	}
	return diagnosed(err, true, sentCredentials(resp.Request, ""))
}

// ConvertWithTimestamps generates speech from text and returns the complete
// audio with the time each word is spoken, in seconds from the start of the
// audio, also for long text that is generated in several chunks. It reads the
// whole stream of StreamWithTimestamps and returns what that call and the
// stream return; it is sent once, as StreamWithTimestamps is. params must not
// be nil.
func (s *TTSService) ConvertWithTimestamps(ctx context.Context, params *ConvertParams) (*TTSTimestampResult, error) {
	stream, err := s.StreamWithTimestamps(ctx, (*StreamParams)(params))
	if err != nil {
		return nil, err
	}
	return stream.Collect()
}

// Who reads a TTSTimestampStream.
const (
	readerNone int32 = iota
	readerNext
	readerCollect
)

// TTSTimestampStream is text-to-speech audio with word timings, as the API
// produces them, from TTSService.StreamWithTimestamps.
//
// Next advances to the next event and Event returns it. When Next returns
// false, Err tells why: nil after the end of the stream or Close; otherwise a
// *TTSStreamError with the response Header, whose Kind says what happened
// (see TTSStreamErrorKind). A lost connection is TTSStreamIncomplete and a
// cancelled ctx TTSStreamClosed; both wrap the cause, so errors.Is(err,
// io.ErrUnexpectedEOF) or errors.Is(err, context.Canceled) still hold.
//
// A stream is read by one goroutine at a time. Close may be called from
// another goroutine: a waiting Next then returns false. Once Close has
// returned or ctx is done, Next never returns true again, also for events
// already received, and Err does not change after Close.
type TTSTimestampStream struct {
	// Header holds the headers of the HTTP response that opened the stream,
	// for example x-fish-trace-id. It stays readable after the stream is
	// closed or has failed.
	Header http.Header `json:"-"`

	body   io.ReadCloser
	ctx    context.Context // the caller's: only its end stops the stream as TTSStreamClosed
	cancel context.CancelFunc
	// noTraceID says that the response had no trace id an error can carry: none,
	// or one that echoes the API key.
	noTraceID bool

	// Used only by the reading goroutine.
	decoder sseDecoder
	pending []sseEvent
	readErr error

	reader  atomic.Int32
	misused atomic.Bool

	// mu guards the outcome, which Close and other goroutines also touch.
	mu       sync.Mutex
	done     bool
	ended    bool // reached the natural end of the stream
	err      error
	event    TTSTimestampEvent
	timeline timeline

	bodyClosed atomic.Bool

	// afterParse, in tests, runs after an event is decoded, before it is delivered.
	afterParse func()
}

// Next advances to the next event. It returns false at the end of the
// stream, after Close, on an error, and while Collect reads the stream;
// check Err then.
func (s *TTSTimestampStream) Next() bool {
	if !s.reader.CompareAndSwap(readerNone, readerNext) && s.reader.Load() == readerCollect {
		s.misused.Store(true)
		return false
	}
	return s.next()
}

func (s *TTSTimestampStream) next() bool {
	for {
		s.mu.Lock()
		if s.stoppedLocked() {
			s.mu.Unlock()
			_ = s.closeBody()
			return false
		}
		s.mu.Unlock()
		if len(s.pending) > 0 {
			sse := s.pending[0]
			s.pending = s.pending[1:]
			if delivered, again := s.deliver(sse); !again {
				return delivered
			}
			continue
		}
		if s.readErr != nil {
			switch {
			case !errors.Is(s.readErr, io.EOF):
				return s.finish(s.streamError(TTSStreamIncomplete, "text-to-speech stream broke: "+s.readErr.Error()+"; the audio is incomplete", s.readErr), false)
			case s.decoder.endedInsideEvent():
				return s.finish(s.streamError(TTSStreamIncomplete, "text-to-speech stream ended in the middle of an event; the audio is incomplete", nil), false)
			default:
				return s.finish(nil, true)
			}
		}
		buf := make([]byte, 32*1024)
		n, err := s.body.Read(buf)
		// Events completed by a read that also failed are still delivered, then its error.
		s.pending = s.decoder.feed(buf[:n])
		s.readErr = err
	}
}

// deliver handles one dispatched event: it returns (true, false) when Next
// should return true, (false, false) when the stream has ended, and
// (false, true) for an event that is skipped.
func (s *TTSTimestampStream) deliver(sse sseEvent) (delivered, again bool) {
	switch sse.event {
	case "error":
		return s.finish(s.streamError(TTSStreamServerError, "text-to-speech stream failed: "+sse.data, nil), false), false
	case "message":
	default:
		return false, true
	}
	// Decoded without the lock, so that Close never waits for a large event.
	event, err := parseTimestampEvent(sse.data)
	if s.afterParse != nil {
		s.afterParse()
	}
	if err != nil {
		data := sse.data
		if len(data) > 200 {
			data = dropCutRune(data[:200])
		}
		return s.finish(s.streamError(TTSStreamMalformedEvent, "unexpected event in text-to-speech stream: "+data, err), false), false
	}
	s.mu.Lock()
	// Close or ctx may have come while the event was decoded: then it is not delivered.
	if s.stoppedLocked() {
		s.mu.Unlock()
		_ = s.closeBody()
		return false, false
	}
	s.event = event
	s.timeline.add(event)
	s.mu.Unlock()
	return true, false
}

// stoppedLocked reports whether the stream has ended, ending it first when
// Close was called or ctx is done. s.mu must be held.
func (s *TTSTimestampStream) stoppedLocked() bool {
	if s.done {
		return true
	}
	if s.ctx != nil && s.ctx.Err() != nil {
		s.endLocked(s.streamError(TTSStreamClosed, "text-to-speech stream stopped: "+s.ctx.Err().Error(), s.ctx.Err()), false)
		return true
	}
	return false
}

// endLocked records the outcome once. s.mu must be held.
func (s *TTSTimestampStream) endLocked(err error, ended bool) {
	if s.done {
		return
	}
	s.done = true
	s.err = err
	s.ended = ended
	s.event = TTSTimestampEvent{}
}

// finish ends the stream with err (nil for its natural end), unless Close or
// ctx ended it first, closes the body and returns false.
func (s *TTSTimestampStream) finish(err error, ended bool) bool {
	s.mu.Lock()
	if !s.stoppedLocked() {
		s.endLocked(err, ended)
	}
	s.mu.Unlock()
	_ = s.closeBody()
	return false
}

// closeBody ends the request and closes the body, once. Only the first caller
// waits for it, so a Close that stalls never holds a Next; no lock is held
// meanwhile. The request is cancelled first, so that a body whose Close waits
// for that returns: events still unread are not wanted, and at the end of the
// stream net/http has already kept the connection.
func (s *TTSTimestampStream) closeBody() error {
	if s.bodyClosed.Swap(true) {
		return nil
	}
	s.cancel()
	return s.body.Close()
}

func (s *TTSTimestampStream) streamError(kind TTSStreamErrorKind, message string, err error) *TTSStreamError {
	e := &TTSStreamError{Kind: kind, Message: message, Header: s.Header, Err: err}
	if !s.noTraceID {
		e.TraceID = traceIDOf(s.Header, nil)
	}
	return e
}

// Event returns the event that the last successful Next advanced to. It is
// yours: changing it does not change the stream's timings.
func (s *TTSTimestampStream) Event() TTSTimestampEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.event
}

// Segments returns the timings received so far, in speaking order, with
// times from the start of the complete audio. Later events can still correct
// the last entries: call it again after each event instead of keeping an
// earlier copy.
func (s *TTSTimestampStream) Segments() []TTSTimestampSegment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.timeline.segments()
}

// Err returns the error that ended the stream, or nil. It is safe to call
// from any goroutine.
func (s *TTSTimestampStream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Collect reads the whole stream and returns the complete audio with the
// final timings, and closes the stream. Call it once, instead of Next: once
// Next has been called it returns an error, because events already read are
// no longer available, and leaves the stream open, so close it. While it
// runs, Next returns false and Collect then returns an error. A stream closed
// before its end returns a *TTSStreamError of kind TTSStreamClosed, never part
// of the audio as a result. On any error it returns no result.
func (s *TTSTimestampStream) Collect() (*TTSTimestampResult, error) {
	if !s.reader.CompareAndSwap(readerNone, readerCollect) {
		if s.reader.Load() == readerCollect {
			return nil, errors.New("fishaudio: Collect was already called: it reads the whole stream, so call it once")
		}
		return nil, errors.New("fishaudio: Collect must be called before Next: events already read are no longer available; join Event().Audio yourself and read Segments")
	}
	var audio bytes.Buffer
	for s.next() {
		s.mu.Lock()
		audio.Write(s.event.Audio)
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	if s.misused.Load() {
		return nil, errors.New("fishaudio: Next was called while Collect read the stream; Collect is then the only reader")
	}
	if !s.ended {
		return nil, s.streamError(TTSStreamClosed, "text-to-speech stream was closed before its end; the audio is incomplete", nil)
	}
	return &TTSTimestampResult{
		Audio:    audio.Bytes(),
		Segments: s.timeline.segments(),
		Duration: s.timeline.duration(),
		Header:   s.Header,
	}, nil
}

// Close cancels the request and closes the connection. It is safe to call
// more than once and from another goroutine than the one reading: a Next
// waiting meanwhile returns false at once, also with timeouts disabled. Once
// Close has returned, Next returns false and Err does not change.
func (s *TTSTimestampStream) Close() error {
	s.mu.Lock()
	s.endLocked(nil, false)
	s.mu.Unlock()
	return s.closeBody()
}

// timeline keeps the newest timing snapshot of every text chunk.
type timeline struct {
	chunks  map[int]timedChunk
	lastSeq int
	seen    bool
}

type timedChunk struct {
	offset    float64
	alignment TTSAlignment
}

func (t *timeline) add(event TTSTimestampEvent) {
	if !t.seen || event.ChunkSeq > t.lastSeq {
		t.lastSeq = event.ChunkSeq
		t.seen = true
	}
	if event.Alignment != nil {
		if t.chunks == nil {
			t.chunks = map[int]timedChunk{}
		}
		// A copy of its own, so that a caller changing the event changes nothing here.
		alignment := TTSAlignment{Segments: append([]TTSTimestampSegment(nil), event.Alignment.Segments...), AudioDuration: event.Alignment.AudioDuration}
		t.chunks[event.ChunkSeq] = timedChunk{offset: event.ChunkAudioOffsetSec, alignment: alignment}
	}
}

func (t *timeline) segments() []TTSTimestampSegment {
	seqs := make([]int, 0, len(t.chunks))
	for seq := range t.chunks {
		seqs = append(seqs, seq)
	}
	sort.Ints(seqs)
	out := []TTSTimestampSegment{}
	for _, seq := range seqs {
		chunk := t.chunks[seq]
		for _, segment := range chunk.alignment.Segments {
			out = append(out, TTSTimestampSegment{Text: segment.Text, Start: segment.Start + chunk.offset, End: segment.End + chunk.offset})
		}
	}
	return out
}

// duration is the end of the last text chunk. The API reports audio length
// only inside timing snapshots, so without one for the last chunk the end of
// the audio is unknown.
func (t *timeline) duration() Opt[float64] {
	last, ok := t.chunks[t.lastSeq]
	if !t.seen || !ok {
		return Opt[float64]{}
	}
	return Value(last.offset + last.alignment.AudioDuration)
}

// wireSegment and wireAlignment are the event's timing as sent, with pointers
// so that a missing field is an error rather than a zero.
type wireSegment struct {
	Text  *string  `json:"text"`
	Start *float64 `json:"start"`
	End   *float64 `json:"end"`
}

type wireAlignment struct {
	Segments      *[]wireSegment `json:"segments"`
	AudioDuration *float64       `json:"audio_duration"`
}

// parseTimestampEvent checks one event as the API sent it, for its shape. A
// missing content, alignment, chunk_seq or chunk_audio_offset_sec reads as
// the Python SDK reads it ("", nil, 0, 0); a null content, chunk_seq or
// chunk_audio_offset_sec, or a value of the wrong type, is an error. Values
// are not checked against ranges.
func parseTimestampEvent(data string) (TTSTimestampEvent, error) {
	var wire struct {
		AudioBase64         *string         `json:"audio_base64"`
		Content             json.RawMessage `json:"content"`
		Alignment           *wireAlignment  `json:"alignment"`
		ChunkSeq            json.RawMessage `json:"chunk_seq"`
		ChunkAudioOffsetSec json.RawMessage `json:"chunk_audio_offset_sec"`
	}
	if err := json.Unmarshal([]byte(data), &wire); err != nil {
		return TTSTimestampEvent{}, err
	}
	if wire.AudioBase64 == nil {
		return TTSTimestampEvent{}, errors.New("audio_base64 is missing or null")
	}
	// The decoder skips CR and LF; the API sends neither, so both are refused.
	if strings.ContainsAny(*wire.AudioBase64, "\r\n") {
		return TTSTimestampEvent{}, errors.New("audio_base64 is not base64")
	}
	audio, err := base64.StdEncoding.DecodeString(*wire.AudioBase64)
	if err != nil {
		return TTSTimestampEvent{}, fmt.Errorf("audio_base64: %w", err)
	}
	event := TTSTimestampEvent{Audio: audio}
	if err := optionalField(wire.Content, "content", &event.Content); err != nil {
		return TTSTimestampEvent{}, err
	}
	if err := optionalField(wire.ChunkSeq, "chunk_seq", &event.ChunkSeq); err != nil {
		return TTSTimestampEvent{}, err
	}
	if err := optionalField(wire.ChunkAudioOffsetSec, "chunk_audio_offset_sec", &event.ChunkAudioOffsetSec); err != nil {
		return TTSTimestampEvent{}, err
	}
	if wire.Alignment != nil {
		a := wire.Alignment
		if a.Segments == nil || a.AudioDuration == nil {
			return TTSTimestampEvent{}, errors.New("alignment is not a timing snapshot")
		}
		alignment := &TTSAlignment{Segments: make([]TTSTimestampSegment, 0, len(*a.Segments)), AudioDuration: *a.AudioDuration}
		for _, segment := range *a.Segments {
			if segment.Text == nil || segment.Start == nil || segment.End == nil {
				return TTSTimestampEvent{}, errors.New("a segment lacks text, start or end")
			}
			alignment.Segments = append(alignment.Segments, TTSTimestampSegment{Text: *segment.Text, Start: *segment.Start, End: *segment.End})
		}
		event.Alignment = alignment
	}
	return event, nil
}

// optionalField decodes raw into v; a missing field leaves v at its zero
// value, an explicit null is an error.
func optionalField(raw json.RawMessage, name string, v any) error {
	if raw == nil {
		return nil
	}
	if string(raw) == "null" {
		return fmt.Errorf("%s is null", name)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// sseEvent is one dispatched Server-Sent Event.
type sseEvent struct {
	event string
	data  string
}

// sseDecoder decodes a Server-Sent Events byte stream as it arrives, in time
// linear in its length. Lines end with CRLF, LF or CR, the three endings the
// SSE specification allows; one leading UTF-8 BOM is dropped. Invalid UTF-8
// is replaced, as by a browser.
type sseDecoder struct {
	buf       []byte // the line not yet ended
	skipLF    bool
	started   bool
	eventName string
	eventSet  bool
	data      []string
	hasData   bool
}

// feed adds bytes of the stream and returns the events they complete.
func (d *sseDecoder) feed(chunk []byte) []sseEvent {
	// A CR ends its line at once; an LF right after it, maybe in the next
	// chunk, is part of the same ending.
	if d.skipLF && len(chunk) > 0 {
		d.skipLF = false
		if chunk[0] == '\n' {
			chunk = chunk[1:]
		}
	}
	var events []sseEvent
	for len(chunk) > 0 {
		i := bytes.IndexAny(chunk, "\r\n")
		if i < 0 {
			d.buf = append(d.buf, chunk...)
			break
		}
		line := chunk[:i]
		if len(d.buf) > 0 {
			line = append(d.buf, line...)
		}
		next := i + 1
		if chunk[i] == '\r' {
			if next < len(chunk) {
				if chunk[next] == '\n' {
					next++
				}
			} else {
				d.skipLF = true
			}
		}
		if !d.started {
			d.started = true
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
		}
		if e, ok := d.line(string(bytes.ToValidUTF8(line, []byte("\uFFFD")))); ok {
			events = append(events, e)
		}
		d.buf = d.buf[:0]
		chunk = chunk[next:]
	}
	return events
}

// line handles one line and returns the event it dispatches, if any.
func (d *sseDecoder) line(line string) (sseEvent, bool) {
	if line == "" {
		e, ok := sseEvent{event: d.eventName, data: strings.Join(d.data, "\n")}, d.hasData
		if e.event == "" {
			e.event = "message"
		}
		d.eventName, d.eventSet, d.data, d.hasData = "", false, nil, false
		return e, ok
	}
	if strings.HasPrefix(line, ":") {
		return sseEvent{}, false // a comment, sent by servers as a keep-alive
	}
	name, value, _ := strings.Cut(line, ":")
	value = strings.TrimPrefix(value, " ")
	switch name {
	case "data":
		d.data = append(d.data, value)
		d.hasData = true
	case "event":
		d.eventName = value
		d.eventSet = true
	}
	return sseEvent{}, false
}

// endedInsideEvent reports, at the end of the stream, whether it stopped
// inside an event: with bytes of a line, or event or data lines without the
// blank line that ends them.
func (d *sseDecoder) endedInsideEvent() bool {
	return len(d.buf) > 0 || d.hasData || d.eventSet
}
