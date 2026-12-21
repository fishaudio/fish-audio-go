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

// TTSStreamError is returned by a TTSTimestampStream when the API reports an
// error inside the stream, sends an event the SDK cannot read, or ends the
// stream in the middle of an event.
type TTSStreamError struct {
	// Message is a short English description, for humans.
	Message string
	// Header holds the headers of the HTTP response that opened the stream,
	// for example x-fish-trace-id, to give Fish Audio support.
	Header http.Header `json:"-"`
	// Err is the underlying error of an event the SDK cannot read, if any.
	Err error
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
// returned here, as an *APIError (such as *BadRequestError for an unknown
// ReferenceID). Iterate the stream with Next and Event, and read the timings
// so far with Segments; or call Collect for the whole result.
//
// Close the stream when you stop reading it; cancelling ctx stops it too.
// Either frees the connection.
//
// Example:
//
//	stream, err := client.TTS.StreamWithTimestamps(ctx, &fishaudio.StreamParams{Text: "Hello, world!"})
//	if err != nil {
//	    return err
//	}
//	defer stream.Close()
//	for stream.Next() {
//	    player.Write(stream.Event().Audio)
//	    showCaptions(stream.Segments()) // the timings received so far
//	}
//	if err := stream.Err(); err != nil {
//	    return err
//	}
func (s *TTSService) StreamWithTimestamps(ctx context.Context, params *StreamParams) (*TTSTimestampStream, error) {
	resp, err := s.send(ctx, timestampPath, params)
	if err != nil {
		return nil, err
	}
	return &TTSTimestampStream{Header: resp.Header, body: resp.Body}, nil
}

// ConvertWithTimestamps generates speech from text and returns the complete
// audio with the time each word is spoken, in seconds from the start of the
// audio, also for long text that is generated in several chunks. It reads the
// whole stream of StreamWithTimestamps and returns what that call and the
// stream return. params must not be nil.
func (s *TTSService) ConvertWithTimestamps(ctx context.Context, params *ConvertParams) (*TTSTimestampResult, error) {
	stream, err := s.StreamWithTimestamps(ctx, (*StreamParams)(params))
	if err != nil {
		return nil, err
	}
	return stream.Collect()
}

// TTSTimestampStream is text-to-speech audio with word timings, as the API
// produces them, from TTSService.StreamWithTimestamps.
//
// Next advances to the next event and Event returns it. When Next returns
// false, Err tells why: nil after the end of the stream or Close; a
// *TTSStreamError when the API reported an error inside the stream, sent an
// event the SDK cannot read, or ended the stream in the middle of an event;
// otherwise the error of reading the response, as for AudioStream, such as
// ctx's error after cancellation or the error of a lost connection.
//
// A stream is read by one goroutine at a time. Close may be called from
// another goroutine: a waiting Next then returns false, and Err stays nil.
type TTSTimestampStream struct {
	// Header holds the headers of the HTTP response that opened the stream,
	// for example x-fish-trace-id. It stays readable after the stream is
	// closed or has failed.
	Header http.Header `json:"-"`

	body     io.ReadCloser
	decoder  sseDecoder
	pending  []sseEvent
	event    TTSTimestampEvent
	timeline timeline
	err      error
	readErr  error
	done     bool
	started  bool
	closed   atomic.Bool
}

// Next advances to the next event. It returns false at the end of the
// stream, after Close, or on an error; check Err then.
func (s *TTSTimestampStream) Next() bool {
	s.started = true
	if s.done {
		return false
	}
	for {
		for len(s.pending) > 0 {
			sse := s.pending[0]
			s.pending = s.pending[1:]
			switch sse.event {
			case "error":
				return s.fail(&TTSStreamError{Message: "text-to-speech stream failed: " + sse.data, Header: s.Header})
			case "message":
				event, err := parseTimestampEvent(sse.data)
				if err != nil {
					data := sse.data
					if len(data) > 200 {
						data = dropCutRune(data[:200])
					}
					return s.fail(&TTSStreamError{Message: "unexpected event in text-to-speech stream: " + data, Header: s.Header, Err: err})
				}
				s.event = event
				s.timeline.add(event)
				return true
			}
		}
		if s.readErr != nil {
			if !errors.Is(s.readErr, io.EOF) {
				return s.fail(s.readErr)
			}
			if s.decoder.endedInsideEvent() {
				return s.fail(&TTSStreamError{Message: "text-to-speech stream ended in the middle of an event; the audio is incomplete", Header: s.Header})
			}
			return s.fail(nil)
		}
		if s.closed.Load() {
			return s.fail(nil)
		}
		buf := make([]byte, 32*1024)
		n, err := s.body.Read(buf)
		if s.closed.Load() {
			return s.fail(nil)
		}
		// Events completed by a read that also failed are still delivered, then its error.
		s.pending = s.decoder.feed(buf[:n])
		s.readErr = err
	}
}

// fail ends the stream with err (nil for a normal end), closes the body and returns false.
func (s *TTSTimestampStream) fail(err error) bool {
	s.done = true
	s.err = err
	s.event = TTSTimestampEvent{}
	_ = s.Close()
	return false
}

// Event returns the event that the last successful Next advanced to.
func (s *TTSTimestampStream) Event() TTSTimestampEvent {
	return s.event
}

// Segments returns the timings received so far, in speaking order, with
// times from the start of the complete audio. Later events can still correct
// the last entries: call it again after each event instead of keeping an
// earlier copy.
func (s *TTSTimestampStream) Segments() []TTSTimestampSegment {
	return s.timeline.segments()
}

// Err returns the error that ended the stream, or nil.
func (s *TTSTimestampStream) Err() error {
	return s.err
}

// Collect reads the whole stream and returns the complete audio with the
// final timings, and closes the stream. Call it instead of Next, not after:
// once Next has been called it returns an error, because events already read
// are no longer available. On any error it returns no result.
func (s *TTSTimestampStream) Collect() (*TTSTimestampResult, error) {
	if s.started {
		return nil, errors.New("fishaudio: Collect must be called before Next: events already read are no longer available; join Event().Audio yourself and read Segments")
	}
	var audio bytes.Buffer
	for s.Next() {
		audio.Write(s.event.Audio)
	}
	if s.err != nil {
		return nil, s.err
	}
	return &TTSTimestampResult{
		Audio:    audio.Bytes(),
		Segments: s.timeline.segments(),
		Duration: s.timeline.duration(),
		Header:   s.Header,
	}, nil
}

// Close closes the connection. It is safe to call more than once and from
// another goroutine than the one reading.
func (s *TTSTimestampStream) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	return s.body.Close()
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
		t.chunks[event.ChunkSeq] = timedChunk{offset: event.ChunkAudioOffsetSec, alignment: *event.Alignment}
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

// parseTimestampEvent checks one event as the API sent it. A missing content,
// alignment, chunk_seq or chunk_audio_offset_sec reads as the Python SDK
// reads it ("", nil, 0, 0); a value of the wrong type is an error.
func parseTimestampEvent(data string) (TTSTimestampEvent, error) {
	var wire struct {
		AudioBase64         *string        `json:"audio_base64"`
		Content             *string        `json:"content"`
		Alignment           *wireAlignment `json:"alignment"`
		ChunkSeq            *int           `json:"chunk_seq"`
		ChunkAudioOffsetSec *float64       `json:"chunk_audio_offset_sec"`
	}
	if err := json.Unmarshal([]byte(data), &wire); err != nil {
		return TTSTimestampEvent{}, err
	}
	if wire.AudioBase64 == nil {
		return TTSTimestampEvent{}, errors.New("audio_base64 is missing")
	}
	audio, err := base64.StdEncoding.DecodeString(*wire.AudioBase64)
	if err != nil {
		return TTSTimestampEvent{}, fmt.Errorf("audio_base64: %w", err)
	}
	event := TTSTimestampEvent{Audio: audio}
	if wire.Content != nil {
		event.Content = *wire.Content
	}
	if wire.ChunkSeq != nil {
		if *wire.ChunkSeq < 0 {
			return TTSTimestampEvent{}, errors.New("chunk_seq is negative")
		}
		event.ChunkSeq = *wire.ChunkSeq
	}
	if wire.ChunkAudioOffsetSec != nil {
		event.ChunkAudioOffsetSec = *wire.ChunkAudioOffsetSec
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

// sseEvent is one dispatched Server-Sent Event.
type sseEvent struct {
	event string
	data  string
}

// sseDecoder decodes a Server-Sent Events byte stream as it arrives. Lines end
// with CRLF, LF or CR, the three endings the SSE specification allows; one
// leading UTF-8 BOM is dropped. Invalid UTF-8 is replaced, as by a browser.
type sseDecoder struct {
	buf       []byte
	skipLF    bool
	started   bool
	eventName string
	data      []string
	hasData   bool
}

// feed adds bytes of the stream and returns the events they complete.
func (d *sseDecoder) feed(chunk []byte) []sseEvent {
	if len(chunk) == 0 {
		return nil
	}
	// A CR ends its line at once; an LF right after it, maybe in the next
	// chunk, is part of the same ending.
	if d.skipLF && chunk[0] == '\n' {
		chunk = chunk[1:]
	}
	if len(chunk) > 0 {
		d.skipLF = chunk[len(chunk)-1] == '\r'
	}
	d.buf = append(d.buf, chunk...)
	var events []sseEvent
	for {
		i := bytes.IndexAny(d.buf, "\r\n")
		if i < 0 {
			break
		}
		line := d.buf[:i]
		next := i + 1
		if d.buf[i] == '\r' && next < len(d.buf) && d.buf[next] == '\n' {
			next++
		}
		if !d.started {
			d.started = true
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
		}
		if e, ok := d.line(string(bytes.ToValidUTF8(line, []byte("\uFFFD")))); ok {
			events = append(events, e)
		}
		d.buf = d.buf[next:]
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
		d.eventName, d.data, d.hasData = "", nil, false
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
	}
	return sseEvent{}, false
}

// endedInsideEvent reports, at the end of the stream, whether it stopped
// inside an event: with bytes of a line, or data lines without the blank line
// that ends them.
func (d *sseDecoder) endedInsideEvent() bool {
	return len(d.buf) > 0 || d.hasData
}
