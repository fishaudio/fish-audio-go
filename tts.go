package fishaudio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

// ReferenceAudio contains reference audio for voice cloning.
type ReferenceAudio struct {
	// Audio is the audio file bytes for the reference sample.
	Audio []byte `json:"audio" msgpack:"audio"`
	// Text is the transcription of what is spoken in the reference audio.
	Text string `json:"text" msgpack:"text"`
}

// Prosody contains speech prosody settings (speed and volume).
type Prosody struct {
	// Speed is the speech speed multiplier. Range: 0.5-2.0. Default: 1.0.
	Speed float64 `json:"speed,omitempty" msgpack:"speed,omitempty"`
	// Volume is the volume adjustment in decibels. Range: -20.0 to 20.0. Default: 0.0.
	Volume float64 `json:"volume,omitempty" msgpack:"volume,omitempty"`
}

// TTSConfig is reusable configuration for text-to-speech requests.
type TTSConfig struct {
	// Model is the TTS model to use. Options: "s3-pro", "s3-pro-free", "s2.1-pro", "drama-3", "s2-pro", "s1" (retired; may be served and billed as another model); "s2.1-pro-free" is replaced by "s3-pro-free". Default: "s3-pro".
	Model Model `json:"model,omitempty"`
	// Format is the audio output format. Options: "mp3", "wav", "pcm", "opus". Default: "mp3".
	Format AudioFormat `json:"format,omitempty"`
	// SampleRate is the audio sample rate in Hz.
	SampleRate int `json:"sample_rate,omitempty"`
	// MP3Bitrate is the MP3 bitrate in kbps. Options: 64, 128, 192. Default: 128.
	MP3Bitrate int `json:"mp3_bitrate,omitempty"`
	// OpusBitrate is the Opus bitrate in bits per second, used when Format is "opus".
	// Options: -1000 (automatic), 24000, 32000, 48000, 64000. When zero, the field is
	// not sent and the API uses -1000 (automatic).
	OpusBitrate int `json:"opus_bitrate,omitempty"`
	// Normalize indicates whether to normalize/clean the input text. Default: true.
	Normalize *bool `json:"normalize,omitempty"`
	// Language is the BCP-47 tag of the text's language, such as "en", "es-MX"
	// or "zh-CN". See ConvertParams.Language.
	Language string `json:"language,omitempty"`
	// ChunkLength is the text segment size for processing. Range: 100-300. When
	// zero, the field is not sent and the API uses 300.
	ChunkLength int `json:"chunk_length,omitempty"`
	// Latency is the generation mode. Options: "normal", "balanced", "low"
	// (LatencyLow, earlier first audio on s3-pro). Default: "balanced".
	Latency LatencyMode `json:"latency,omitempty"`
	// ReferenceID is the voice model ID from fish.audio.
	ReferenceID string `json:"reference_id,omitempty"`
	// References is a list of reference audio samples for instant voice cloning.
	References []ReferenceAudio `json:"references,omitempty"`
	// Prosody contains speech speed and volume settings.
	Prosody *Prosody `json:"prosody,omitempty"`
	// TopP is the nucleus sampling parameter. Range: 0.0-1.0. Default: 0.7.
	TopP float64 `json:"top_p,omitempty"`
	// Temperature is the randomness in generation. Range: 0.0-1.0. Default: 0.7.
	Temperature float64 `json:"temperature,omitempty"`
}

// ConvertParams contains parameters for TTS conversion.
type ConvertParams struct {
	// Text is the text to synthesize into speech (required).
	Text string `json:"text"`
	// Model is the TTS model to use. Options: "s3-pro", "s3-pro-free", "s2.1-pro", "drama-3", "s2-pro", "s1" (retired; may be served and billed as another model); "s2.1-pro-free" is replaced by "s3-pro-free". Default: "s3-pro".
	Model Model `json:"model,omitempty"`
	// ReferenceID is the voice model ID to use.
	ReferenceID string `json:"reference_id,omitempty"`
	// References is a list of reference audio for voice cloning.
	References []ReferenceAudio `json:"references,omitempty"`
	// Format is the audio output format.
	Format AudioFormat `json:"format,omitempty"`
	// Latency is the generation mode.
	Latency LatencyMode `json:"latency,omitempty"`
	// Language is the BCP-47 tag of the text's language, such as "en", "es-MX"
	// or "zh-CN". It changes how text normalization spells out numbers,
	// dates, units and symbols; it does not change the voice. It is sent as
	// given and the API checks it. When set, it overrides Config.Language;
	// when empty, Config.Language is used. When both are empty, the field is
	// not sent and the API detects the language of each chunk; "auto" asks
	// for detection even when Config.Language is set.
	Language string `json:"language,omitempty"`
	// Speed is a shorthand for setting prosody speed (0.5-2.0). When set, it
	// overrides the speed of Config.Prosody and keeps its volume.
	Speed float64 `json:"-"`
	// Config provides additional TTS configuration.
	Config *TTSConfig `json:"-"`
}

// StreamParams contains parameters for TTS streaming.
type StreamParams struct {
	// Text is the text to synthesize into speech (required).
	Text string `json:"text"`
	// Model is the TTS model to use. Options: "s3-pro", "s3-pro-free", "s2.1-pro", "drama-3", "s2-pro", "s1" (retired; may be served and billed as another model); "s2.1-pro-free" is replaced by "s3-pro-free". Default: "s3-pro".
	Model Model `json:"-"`
	// ReferenceID is the voice model ID to use.
	ReferenceID string `json:"reference_id,omitempty"`
	// References is a list of reference audio for voice cloning.
	References []ReferenceAudio `json:"references,omitempty"`
	// Format is the audio output format.
	Format AudioFormat `json:"format,omitempty"`
	// Latency is the generation mode.
	Latency LatencyMode `json:"latency,omitempty"`
	// Language is the BCP-47 tag of the text's language, such as "en", "es-MX"
	// or "zh-CN". It changes how text normalization spells out numbers,
	// dates, units and symbols; it does not change the voice. It is sent as
	// given and the API checks it. When set, it overrides Config.Language;
	// when empty, Config.Language is used. When both are empty, the field is
	// not sent and the API detects the language of each chunk; "auto" asks
	// for detection even when Config.Language is set.
	Language string `json:"language,omitempty"`
	// Speed is a shorthand for setting prosody speed (0.5-2.0). When set, it
	// overrides the speed of Config.Prosody and keeps its volume.
	Speed float64 `json:"-"`
	// Config provides additional TTS configuration.
	Config *TTSConfig `json:"-"`
}

// ttsRequest is the internal API request structure.
type ttsRequest struct {
	Text        string           `json:"text" msgpack:"text"`
	ChunkLength int              `json:"chunk_length,omitempty" msgpack:"chunk_length,omitempty"`
	Format      AudioFormat      `json:"format,omitempty" msgpack:"format,omitempty"`
	SampleRate  int              `json:"sample_rate,omitempty" msgpack:"sample_rate,omitempty"`
	MP3Bitrate  int              `json:"mp3_bitrate,omitempty" msgpack:"mp3_bitrate,omitempty"`
	OpusBitrate int              `json:"opus_bitrate,omitempty" msgpack:"opus_bitrate,omitempty"`
	References  []ReferenceAudio `json:"references,omitempty" msgpack:"references,omitempty"`
	ReferenceID string           `json:"reference_id,omitempty" msgpack:"reference_id,omitempty"`
	Normalize   *bool            `json:"normalize,omitempty" msgpack:"normalize,omitempty"`
	Language    string           `json:"language,omitempty" msgpack:"language,omitempty"`
	Latency     LatencyMode      `json:"latency,omitempty" msgpack:"latency,omitempty"`
	Prosody     *Prosody         `json:"prosody,omitempty" msgpack:"prosody,omitempty"`
	TopP        float64          `json:"top_p,omitempty" msgpack:"top_p,omitempty"`
	Temperature float64          `json:"temperature,omitempty" msgpack:"temperature,omitempty"`
}

// errNilParams is returned by the methods whose params carry the request
// itself, so that a nil params pointer cannot be sent as an empty request.
var errNilParams = errors.New("fishaudio: params is nil")

// TTSService provides text-to-speech operations.
type TTSService struct {
	client *Client
}

// Convert generates speech from text and returns the complete audio.
// params must not be nil.
func (s *TTSService) Convert(ctx context.Context, params *ConvertParams) ([]byte, error) {
	// ConvertParams and StreamParams have the same fields, so the conversion
	// passes every one; Stream rejects a nil params.
	stream, err := s.Stream(ctx, (*StreamParams)(params))
	if err != nil {
		return nil, err
	}
	return stream.Collect()
}

// Stream generates speech from text and returns an audio stream.
// params must not be nil.
func (s *TTSService) Stream(ctx context.Context, params *StreamParams) (*AudioStream, error) {
	resp, err := s.send(ctx, "/v1/tts", params)
	if err != nil {
		return nil, err
	}
	resp.Body = newCancelBody(ctx, resp)
	return newAudioStream(resp), nil
}

// send posts a text-to-speech request to path, as Stream does, and returns
// the response once its headers have arrived.
func (s *TTSService) send(ctx context.Context, path string, params *StreamParams) (*http.Response, error) {
	if params == nil {
		return nil, errNilParams
	}
	req := s.buildRequest(params)

	headers := map[string]string{}
	if model := s.getModel(params); model != "" {
		headers["model"] = string(model)
	}
	if path == timestampPath {
		headers["Accept"] = "text/event-stream"
	}
	var opts *RequestOptions
	if len(headers) > 0 {
		opts = &RequestOptions{AdditionalHeaders: headers}
	}

	// Inline reference audio goes only in a MessagePack body: in JSON its
	// bytes become base64, which the API rejects with 400 "Reference Audio is
	// not valid". Other requests stay JSON.
	var body any = req
	if len(req.References) > 0 {
		body = msgpackBody{req}
	}

	httpReq, err := s.client.newRequest(ctx, http.MethodPost, path, body, opts)
	if err != nil {
		return nil, err
	}
	httpReq, note := traceWrite(httpReq, path, billedAudio)
	return s.client.doAudio(httpReq, note)
}

// getModel returns the model to use, checking params then config, defaulting to s3-pro.
func (s *TTSService) getModel(params *StreamParams) Model {
	if params.Model != "" {
		return params.Model
	}
	if params.Config != nil && params.Config.Model != "" {
		return params.Config.Model
	}
	return ModelS3Pro
}

// buildRequest constructs the API request from params.
func (s *TTSService) buildRequest(params *StreamParams) *ttsRequest {
	req := &ttsRequest{
		Text:        params.Text,
		ReferenceID: params.ReferenceID,
		References:  params.References,
		Format:      params.Format,
		Latency:     params.Latency,
		Language:    params.Language,
	}

	// Apply config overrides
	if params.Config != nil {
		cfg := params.Config
		if cfg.Format != "" && req.Format == "" {
			req.Format = cfg.Format
		}
		if cfg.SampleRate != 0 {
			req.SampleRate = cfg.SampleRate
		}
		if cfg.MP3Bitrate != 0 {
			req.MP3Bitrate = cfg.MP3Bitrate
		}
		if cfg.OpusBitrate != 0 {
			req.OpusBitrate = cfg.OpusBitrate
		}
		if cfg.Normalize != nil {
			req.Normalize = cfg.Normalize
		}
		if cfg.Language != "" && req.Language == "" {
			req.Language = cfg.Language
		}
		if cfg.ChunkLength != 0 {
			req.ChunkLength = cfg.ChunkLength
		}
		if cfg.Latency != "" && req.Latency == "" {
			req.Latency = cfg.Latency
		}
		if cfg.ReferenceID != "" && req.ReferenceID == "" {
			req.ReferenceID = cfg.ReferenceID
		}
		if len(cfg.References) > 0 && len(req.References) == 0 {
			req.References = cfg.References
		}
		req.Prosody = cfg.Prosody
		if cfg.TopP != 0 {
			req.TopP = cfg.TopP
		}
		if cfg.Temperature != 0 {
			req.Temperature = cfg.Temperature
		}
	}

	// Speed replaces only the speed of Config.Prosody, on a copy.
	if params.Speed != 0 {
		var prosody Prosody
		if req.Prosody != nil {
			prosody = *req.Prosody
		}
		prosody.Speed = params.Speed
		req.Prosody = &prosody
	}

	return req
}

// WebSocket event types for streaming TTS.

// startEvent initiates a TTS WebSocket streaming session.
type startEvent struct {
	Event   string      `msgpack:"event"`
	Request *ttsRequest `msgpack:"request"`
}

// textEvent sends a text chunk for synthesis.
type textEvent struct {
	Event string `msgpack:"event"`
	Text  string `msgpack:"text"`
}

// closeEvent ends the streaming session. With Event "flush" it is the flush
// event.
type closeEvent struct {
	Event string `msgpack:"event"`
}

// Flush, sent on the text channel of StreamWebSocket, makes the server
// synthesize the text it has buffered now instead of waiting for more. It
// keeps its place among the text chunks: text sent before it is in what the
// server synthesizes, text sent after it is not. It is never sent as text.
const Flush = "\x00fishaudio:flush\x00"

// autoFlushDefault is what WebSocketOptions.AutoFlush means when it is nil.
const autoFlushDefault = true

// autoFlushDelay is how long the text channel must stay quiet after text
// that ends a sentence before the SDK sends a flush.
var autoFlushDelay = 300 * time.Millisecond // a var only so that tests can shorten it

// autoFlushTailSize is how many bytes of the text sent since the last flush
// are kept to decide whether it ends a sentence.
const autoFlushTailSize = 32

// sentenceEnd matches text that ends a sentence: one of ! ? … 。 ！ ？, or
// a "." or "．" not directly after a digit (so "3." does not count), then
// optionally closing quotes or brackets.
var sentenceEnd = regexp.MustCompile(`(?:[!?…。！？]|(?:^|[^\p{Nd}])[.．])["'”’)\]}」』》]*$`)

// appendTail returns the tail after text is sent, and whether it ends a
// sentence. The check leaves out trailing spaces and line breaks ("3.   "
// still ends in "3."); the tail keeps one space for them, so that text
// arriving later sees the same separator however the source split it. The
// tail is the last autoFlushTailSize bytes, cut at the start of a rune.
func appendTail(tail, text string) (string, bool) {
	all := tail + text
	kept := strings.TrimRight(all, " \t\r\n")
	trimmed := len(kept) < len(all)
	if len(kept) > autoFlushTailSize {
		kept = kept[len(kept)-autoFlushTailSize:]
		for len(kept) > 0 && !utf8.RuneStart(kept[0]) {
			kept = kept[1:]
		}
	}
	kept = strings.Clone(kept) // not the whole chunk kept alive by a 32-byte slice of it
	ended := sentenceEnd.MatchString(kept)
	if trimmed {
		kept += " "
	}
	return kept, ended
}

// wsResponse represents a WebSocket response message.
type wsResponse struct {
	Event  string `msgpack:"event"`
	Audio  []byte `msgpack:"audio,omitempty"`
	Reason string `msgpack:"reason,omitempty"`
}

// wsErrorText returns the text of a server "error" message, or "" if the
// message has none or its error field is neither a string nor binary.
func wsErrorText(data []byte) string {
	var msg struct {
		Error string `msgpack:"error"`
	}
	if err := msgpack.Unmarshal(data, &msg); err != nil {
		return ""
	}
	return msg.Error
}

// wsResult is how a stream ended. It is committed once: the first commit is
// the stream's result and later ones change nothing.
type wsResult struct {
	mu        sync.Mutex
	committed bool
	err       error
	// discard is decided with the result: the committer drops the audio not
	// read yet (Close, or a CloseWithError that decided the result).
	discard bool
	// done is closed by the commit.
	done chan struct{}
}

func newWSResult() *wsResult {
	return &wsResult{done: make(chan struct{})}
}

// commit records err as the result, and whether the audio not read yet is
// dropped, and reports whether this call was the first. Both are published
// together, so a caller that lost sees the winner's decision at once.
func (r *wsResult) commit(err error, discard bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.committed {
		return false
	}
	r.committed = true
	r.err = err
	r.discard = discard
	close(r.done)
	return true
}

// discarded reports whether the committed result drops the unread audio.
func (r *wsResult) discarded() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.discard
}

// get returns the committed result; nil while there is none.
func (r *wsResult) get() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// wsSession runs one stream on one connection with two goroutines: one sends
// text, one reads audio.
//
// Whoever sees the stream end first calls finish: the reader with what the
// server sent or with the read error, the writer with a send error, Close
// with nil.
type wsSession struct {
	conn   *websocket.Conn
	result *wsResult

	// autoFlush makes the writer send a flush after a pause that follows
	// text ending a sentence (see WebSocketOptions.AutoFlush).
	autoFlush bool

	// released is closed when the connection has been closed. That is a
	// moment after the result is committed.
	released chan struct{}

	// closed is closed by Close. It releases a reader that is waiting for
	// the caller to take a chunk.
	closed    chan struct{}
	closeOnce sync.Once

	wg sync.WaitGroup

	// writerDone is closed when the text goroutine has returned and the
	// connection is closed: the session has ended and the SDK reads no more
	// text. It does not wait for the audio goroutine, which may still be
	// handing received audio to the caller.
	writerDone chan struct{}
}

// finish commits the stream's result. The first call also closes the
// connection, which unblocks the other goroutine if it is reading or writing.
func (w *wsSession) finish(result error) {
	w.end(result, false, false)
}

// end commits result with its discard decision and, if this call was the
// first, closes the connection, closes released and reports true. With
// atOnce it does not wait for the peer while closing (see closeAtOnce).
func (w *wsSession) end(result error, discard, atOnce bool) bool {
	if !w.result.commit(result, discard) {
		return false
	}
	if atOnce {
		closeAtOnce(w.conn.NetConn())
	}
	_ = w.conn.Close()
	close(w.released)
	return true
}

// close ends the stream for the caller. It returns when both goroutines have
// exited; the reader exits only after the connection is closed, whoever
// closed it.
func (w *wsSession) close() {
	w.closeOnce.Do(func() { close(w.closed) })
	w.finish(nil)
	w.wg.Wait()
}

// send writes one event.
func (w *wsSession) send(event any, what string) error {
	data, err := msgpack.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal %s: %w", what, err)
	}
	if err := w.conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
		return fmt.Errorf("failed to send %s: %w", what, err)
	}
	return nil
}

// sendText forwards text chunks until textChan is closed or the stream has
// ended. A send that fails ends the stream. A chunk equal to Flush is sent as
// the flush event. With autoFlush, a pause of autoFlushDelay after text that
// ends a sentence sends one flush. All writes happen here, in order.
func (w *wsSession) sendText(textChan <-chan string) {
	// tail is the end of the text sent since the last flush.
	var tail string
	// pause fires when the channel has been quiet for autoFlushDelay after
	// text that ends a sentence; pauseC is nil while it is not armed.
	var pause *time.Timer
	var pauseC <-chan time.Time
	disarm := func() {
		if pause != nil {
			pause.Stop()
		}
		pause, pauseC = nil, nil
	}
	defer disarm()

	// handle forwards one receive from textChan; true means stop.
	handle := func(text string, ok bool) bool {
		disarm()
		if !ok {
			if err := w.send(closeEvent{Event: "stop"}, "stop event"); err != nil {
				w.finish(err)
			}
			return true
		}
		if text == Flush {
			tail = ""
			if err := w.send(closeEvent{Event: "flush"}, "flush event"); err != nil {
				w.finish(err)
				return true
			}
			return false
		}
		if err := w.send(textEvent{Event: "text", Text: text}, "text"); err != nil {
			w.finish(err)
			return true
		}
		if w.autoFlush {
			var ended bool
			tail, ended = appendTail(tail, text)
			if ended {
				pause = time.NewTimer(autoFlushDelay)
				pauseC = pause.C
			}
		}
		return false
	}

	for {
		// Once the stream has ended, take nothing more from the caller: the
		// select below picks at random among ready cases, and could take a
		// waiting text although done is closed.
		select {
		case <-w.result.done:
			return
		default:
		}

		select {
		case text, ok := <-textChan:
			if handle(text, ok) {
				return
			}
		case <-pauseC:
			pause, pauseC = nil, nil
			// select picks at random among ready cases: do not write once
			// the stream has ended.
			select {
			case <-w.result.done:
				return
			default:
			}
			// Nor flush when text was waiting too: the source did not pause,
			// this goroutine was late.
			select {
			case text, ok := <-textChan:
				if handle(text, ok) {
					return
				}
				continue
			default:
			}
			tail = ""
			if err := w.send(closeEvent{Event: "flush"}, "flush event"); err != nil {
				w.finish(err)
				return
			}
		case <-w.result.done:
			return
		}
	}
}

// readAudio hands audio to audioChan until the stream has ended, and returns
// how the reader saw it end; nil is a normal finish.
func (w *wsSession) readAudio(audioChan chan<- []byte) error {
	for {
		_, data, err := w.conn.ReadMessage()
		if err != nil {
			// The connection ended before the server's finish message.
			// That is an error whatever the close code.
			return err
		}

		var resp wsResponse
		if err := msgpack.Unmarshal(data, &resp); err != nil {
			return fmt.Errorf("failed to decode response: %w", err)
		}

		switch resp.Event {
		case "audio":
			if len(resp.Audio) > 0 {
				// A chunk that was received is kept for the caller also
				// when the stream ends meanwhile. Only Close drops it.
				select {
				case audioChan <- resp.Audio:
				case <-w.closed:
					return nil
				}
			}
		case "error":
			// The server rejected the request. Observed on 2026-11-26 for an
			// unknown reference_id: nothing followed this message and the
			// connection stayed open.
			msg := wsErrorText(data)
			if msg == "" {
				msg = "server reported an error"
			}
			return &WebSocketError{Message: msg}
		case "finish":
			// "stop" is normal - means we requested the stop
			// Only treat "error" as an actual error
			if resp.Reason == "error" {
				return &WebSocketError{Message: "stream finished with error"}
			}
			return nil
		}
	}
}

// StreamWebSocket streams text to speech over WebSocket for real-time generation.
//
// If the connection cannot be opened or the start message cannot be sent, it
// returns a nil stream and the error.
//
// The textChan receives text chunks to synthesize. Close the channel to end streaming.
// textChan must not be nil.
// Returns a WebSocketAudioStream that can be iterated for audio chunks.
//
// The connection goes through the proxy that HTTPS_PROXY, HTTP_PROXY and
// NO_PROXY name, as with net/http, and must be open within 45 seconds, or
// before ctx's deadline if that is sooner.
//
// ctx is passed to the dial, and cancelling it interrupts the start event. It
// does not end a stream that has started; call Close or CloseWithError to stop
// one. To stop the stream when ctx ends and have it report why, call
// CloseWithError from context.AfterFunc:
//
//	stop := context.AfterFunc(ctx, func() { stream.CloseWithError(context.Cause(ctx)) })
//	defer stop()
//
// A plain Close there would end the stream with Err() == nil, so audio cut
// short would look complete.
func (s *TTSService) StreamWebSocket(ctx context.Context, textChan <-chan string, params *StreamParams, opts *WebSocketOptions) (*WebSocketAudioStream, error) {
	if textChan == nil {
		// Reading a nil channel blocks for ever: the stop event would never
		// be sent, and the caller would wait with no audio and no error.
		return nil, errors.New("fishaudio: text channel is nil")
	}
	if opts == nil {
		opts = DefaultWebSocketOptions()
	}

	if params == nil {
		params = &StreamParams{}
	}

	// Build WebSocket URL from baseURL
	wsURL := strings.Replace(strings.Replace(s.client.baseURL, "https://", "wss://", 1), "http://", "ws://", 1) + "/v1/tts/live"

	header, err := handshakeHeader(opts.Header, s.client.apiKey, string(s.getModel(params)))
	if err != nil {
		return nil, err
	}

	conn, resp, err := dialWebSocket(ctx, wsURL, header, opts)
	if err != nil {
		if errors.Is(err, websocket.ErrBadHandshake) && resp != nil {
			refused := err
			if resp.StatusCode >= 400 {
				// The server refused the handshake with an HTTP error
				// response. gorilla keeps only the first 1024 bytes of its
				// body.
				body, _ := io.ReadAll(resp.Body)
				refused = &refusedHandshakeError{
					dial: err,
					api:  refusedUpgradeError(resp, string(body)),
				}
			}
			// Any response that did not upgrade, also a proxy's 200 or 302:
			// gorilla drops the error of reading its body, which the
			// deadline may have cut short.
			if ctxErr := dueContextError(ctx); ctxErr != nil {
				refused = fmt.Errorf("%w: %w", ctxErr, refused)
			}
			if resp.StatusCode >= 400 {
				return nil, refused
			}
			return nil, fmt.Errorf("websocket dial failed: %w", refused)
		}
		ended, err := startupError(ctx, err)
		if _, invalid := err.(*inputError); ended || invalid || resp != nil {
			return nil, fmt.Errorf("websocket dial failed: %w", err)
		}
		return nil, failedWith(err, "websocket dial failed: "+err.Error())
	}

	conn.SetReadLimit(opts.readLimit())

	// Send start event with msgpack
	req := s.buildRequest(params)
	start := startEvent{
		Event:   "start",
		Request: req,
	}
	startData, err := msgpack.Marshal(start)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("failed to marshal start event: %w", err)
	}
	// The write has no deadline of its own: closing the connection is what
	// interrupts it when ctx ends.
	stopWatchingCtx := context.AfterFunc(ctx, func() { _ = conn.Close() })
	err = conn.WriteMessage(websocket.BinaryMessage, startData)
	if !stopWatchingCtx() {
		_ = conn.Close()
		return nil, fmt.Errorf("failed to send start event: %w", contextError(ctx))
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("failed to send start event: %w", err)
	}

	stream := startWebSocketStream(conn, textChan, opts.autoFlush())
	stream.Header = resp.Header
	return stream, nil
}

// startWebSocketStream runs a stream on a connection whose start event has
// been sent. autoFlush is the resolved WebSocketOptions.AutoFlush.
func startWebSocketStream(conn *websocket.Conn, textChan <-chan string, autoFlush bool) *WebSocketAudioStream {
	audioChan := make(chan []byte, 100)
	sess := &wsSession{
		conn:       conn,
		result:     newWSResult(),
		autoFlush:  autoFlush,
		released:   make(chan struct{}),
		closed:     make(chan struct{}),
		writerDone: make(chan struct{}),
	}

	sess.wg.Add(2)

	// Goroutine to send text chunks. Once it has returned the SDK reads no
	// more text; once the result is committed too, the session has ended.
	go func() {
		defer sess.wg.Done()
		sess.sendText(textChan)
		<-sess.released
		close(sess.writerDone)
	}()

	// Goroutine to receive audio chunks. It is the only one that closes
	// audioChan. Before it does, the result is committed and the connection
	// is closed, whoever committed.
	go func() {
		defer sess.wg.Done()
		defer close(audioChan)
		sess.finish(sess.readAudio(audioChan))
		<-sess.released
	}()

	return &WebSocketAudioStream{
		audioChan: audioChan,
		result:    sess.result,
		sess:      sess,
	}
}

// WebSocketAudioStream wraps WebSocket audio chunks for iteration.
//
// A stream has one result, decided once; the first of these wins:
//   - the server's finish: nil;
//   - the server's error (a *WebSocketError), or the error of the connection
//     or of a text send that failed;
//   - CloseWithError(err): err;
//   - Close: nil.
//
// Audio received before the result was decided belongs to the caller: Next
// and Read return it, then the result. Collect returns the audio only when
// the result is nil, otherwise just the error. Two calls change that. Close
// drops audio not read yet. CloseWithError(err) that decides the result drops
// it too, and the stream then reports err, so the caller cannot mistake part
// of the audio for all of it; CloseWithError on a stream that has already
// ended changes nothing, so its audio stays readable.
//
// Keep reading audio until the end, or call Close: the stream holds up to
// 100 chunks the caller has not read. When the next chunk arrives while 100
// wait, the SDK holds it until the caller reads one and meanwhile reads
// nothing more from the server, so it does not see the server's finish or
// error either.
//
// A stream that fails reports its error to a caller that reads it to its
// end. Check for any non-nil error from Err, Collect or Read.
//
// Use Next, Bytes, Read and Collect from one goroutine. Err and Close may be
// called from any goroutine. They may be mixed: Read and Next take audio from
// the same queue, and the rest of a chunk that Read has started comes first,
// from Read, or from Next as one chunk, or at the start of what Collect
// returns. Bytes returns the chunk Next last returned, not what Read holds.
//
// Call Close when you stop reading before the stream has ended; it releases
// the connection. When Next has returned false, or Read has returned an error
// or io.EOF, the connection is already closed.
type WebSocketAudioStream struct {
	// Header holds the headers of the handshake response that opened the
	// connection, for example x-fish-trace-id. It stays readable after the
	// stream has ended and was closed.
	Header http.Header `json:"-"`

	audioChan <-chan []byte
	// result is how the stream ended. It is committed before audioChan is
	// closed.
	result *wsResult
	// sess is the stream's session; nil on a stream without one.
	sess *wsSession

	mu  sync.Mutex // guards buf and tail
	buf []byte     // the chunk Next last returned (Bytes)
	// tail is the part of a chunk that Read has started and not returned yet.
	tail []byte

	// ended is set when the caller has seen the end of the audio or has
	// called Close, and only once the result is committed. Until then Err
	// returns nil.
	ended atomic.Bool
	// closed is set by Close, after the result is committed.
	closed atomic.Bool
}

// recv waits for the next chunk of audio. ok is false when there is none
// left.
func (s *WebSocketAudioStream) recv() (chunk []byte, ok bool) {
	if s.audioChan == nil { // a zero-value stream has no audio
		s.ended.Store(true)
		return nil, false
	}
	if s.stopped() {
		s.waitReleased()
		return nil, false
	}
	chunk, ok = <-s.audioChan
	if !ok {
		s.ended.Store(true)
	}
	return chunk, ok
}

// stopped reports whether the caller gets no more audio: Close was called,
// or the result that was committed drops the unread audio.
func (s *WebSocketAudioStream) stopped() bool {
	return s.closed.Load() || (s.result != nil && s.result.discarded())
}

// waitReleased returns once the connection is closed. Close sets closed
// after the result is committed, and whoever commits closes the connection
// right after, so this wait is short. Without it, a Next or Read that sees
// a concurrent Close could return before the connection is closed.
func (s *WebSocketAudioStream) waitReleased() {
	if s.sess != nil {
		<-s.sess.released
	}
}

// Next advances to the next chunk of audio data.
// Returns false when there are no more chunks: the stream finished, failed or
// was closed. Chunks received before a failure are returned before it.
func (s *WebSocketAudioStream) Next() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.tail) > 0 && !s.stopped() {
		// The rest of a chunk that Read has started comes first.
		s.buf, s.tail = s.tail, nil
		return true
	}
	s.tail = nil
	chunk, ok := s.recv()
	if !ok {
		return false
	}
	s.buf = chunk
	return true
}

// Bytes returns the current chunk of audio data.
func (s *WebSocketAudioStream) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf
}

// Err returns the error that ended the stream. It is nil until the caller has
// reached the end of the audio (Next returned false, or Read returned an
// error or io.EOF) or has called Close, and nil after a stream that finished
// normally or that Close ended. It does not wait for audio.
func (s *WebSocketAudioStream) Err() error {
	if s.result == nil || (!s.ended.Load() && !s.result.discarded()) {
		return nil
	}
	return s.result.get()
}

// Collect reads all audio chunks and returns them as a single byte slice.
// If the stream ended with an error it returns that error and no audio.
func (s *WebSocketAudioStream) Collect() ([]byte, error) {
	var buf bytes.Buffer
	for s.Next() {
		buf.Write(s.Bytes())
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Read implements io.Reader interface. After the audio it returns the error
// that ended the stream, also after Close, or io.EOF if the stream finished
// normally or Close ended it. A result that is io.EOF itself (for example
// from CloseWithError(io.EOF)) is returned as io.ErrUnexpectedEOF, so that
// io.Copy and io.ReadAll do not take a stream cut short for a complete one;
// Err returns io.EOF. An error that only wraps io.EOF is returned as it is:
// io.Copy and io.ReadAll treat only io.EOF itself as the end.
func (s *WebSocketAudioStream) Read(p []byte) (n int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stopped() {
		s.waitReleased()
		// A failure the stream had already ended with is still the answer:
		// a caller such as io.Copy sees only what Read returns.
		return 0, s.endOfRead()
	}

	// If we have buffered data, return it
	if len(s.tail) > 0 {
		n = copy(p, s.tail)
		s.tail = s.tail[n:]
		return n, nil
	}

	// Try to get more data
	chunk, ok := s.recv()
	if !ok {
		return 0, s.endOfRead()
	}
	n = copy(p, chunk)
	if n < len(chunk) {
		s.tail = chunk[n:]
	}
	return n, nil
}

// endOfRead is what Read returns once there is no more audio.
func (s *WebSocketAudioStream) endOfRead() error {
	switch err := s.Err(); err { //nolint:errorlint // only io.EOF itself reads as a clean end
	case nil:
		return io.EOF
	case io.EOF:
		return io.ErrUnexpectedEOF
	default:
		return err
	}
}

// Close ends the stream and releases its connection. When it returns, the
// connection is closed and the stream's goroutines have exited. Calls made
// after that get no more audio: Next returns false, and Read returns the
// error the stream had already ended with, or io.EOF.
// A Next or Read that was already waiting in another goroutine returns too;
// it may still return one chunk, or the error the stream had ended with.
// If the stream had already ended, Err still returns how it ended; if Close
// decided the result, Err is nil.
// It is safe to call more than once and from any goroutine.
func (s *WebSocketAudioStream) Close() error {
	// Commit first, so that a result committed before stays the one Err
	// returns, also to a Next or Read that sees closed below.
	if s.sess != nil {
		s.sess.end(nil, true, false)
	}
	s.closeLocal()
	return nil
}

// closeLocal marks the stream closed for the caller, after its result is
// committed, and waits for the session's goroutines.
func (s *WebSocketAudioStream) closeLocal() {
	s.markClosed()
	if s.sess != nil {
		s.sess.close()
		s.dropQueued()
	}
}

// dropQueued releases the chunks still queued once the session's goroutines
// have exited (audioChan is closed then). Nothing reads them after Close or
// an abort that decided the result.
func (s *WebSocketAudioStream) dropQueued() {
	for range s.audioChan { //nolint:revive // draining
	}
	s.mu.Lock()
	s.tail = nil
	s.mu.Unlock()
}

// markClosed makes Next and Read stop and Err report the committed result.
func (s *WebSocketAudioStream) markClosed() {
	s.ended.Store(true) // before closed: a recv that sees closed lets Err report
	s.closed.Store(true)
}

// CloseWithError ends the stream at once with err: Err, Collect and Read then
// report err, as given, and audio not read yet is dropped. Use it when the
// source of your text failed, instead of closing the text channel (which
// finishes the stream normally), or to end the stream when ctx ends:
//
//	stop := context.AfterFunc(ctx, func() { stream.CloseWithError(context.Cause(ctx)) })
//	defer stop()
//
// If the stream had already ended, a CloseWithError with a non-nil err
// changes nothing: the stream keeps its result, and the audio it had
// received and not dropped stays readable (after the server's finish or
// error, all of it; after Close or an earlier CloseWithError, none). When
// another CloseWithError is ending the stream at the same moment, the one
// that loses returns at once, and the winner's error is already what Err and
// Read report. Call Close when you are done with the stream.
//
// CloseWithError(nil) is Close: it drops the audio not read yet, also after
// the server's finish. To end a stream normally, close the text channel.
//
// A CloseWithError with a non-nil err that ends the stream does not wait for
// the server: the connection is closed without the TLS close_notify alert,
// which could otherwise hold it for 5 seconds when the server has stopped
// reading. Close, and so CloseWithError(nil), closes the connection with
// Go's normal TLS shutdown. CloseWithError always returns nil, and is safe
// to call more than once and from any goroutine.
//
// An err that is io.EOF itself is returned by Read as io.ErrUnexpectedEOF
// (see Read); Err returns it as given.
func (s *WebSocketAudioStream) CloseWithError(err error) error {
	if err == nil {
		return s.Close()
	}
	if s.sess == nil {
		s.markClosed()
		return nil
	}
	// The result and the decision to drop the unread audio are committed
	// together, so a CloseWithError that loses returns at once: whatever won
	// is already what Err, Next and Read see.
	if !s.sess.end(err, true, true) {
		return nil // the stream had already ended: keep its result and audio
	}
	s.closeLocal()
	return nil
}

// Done is for the goroutine that sends text. It returns a channel that is
// closed once the stream has ended, for any reason, and the SDK no longer
// reads the text channel; the connection is closed by then. A producer
// selects on it at each send, so that it stops when the stream does:
//
//	select {
//	case textChan <- text:
//	case <-stream.Done():
//		return
//	}
//
// Done does not wait for the caller to read the audio received before the
// end. It is not a signal for the reader, though: the SDK sees the server's
// finish or error only after the audio before it, and when a chunk arrives
// while 100 unread chunks wait, it holds that chunk and reads nothing more
// until the caller reads one. A caller that waits for Done before it reads
// can then wait forever. Read concurrently, or call Close when you give up
// on the audio. Done does not end the stream; use Close or CloseWithError
// for that.
//
// Use a new text channel for each stream. Done means the SDK takes nothing
// more from the channel, not that the producer has stopped: select picks at
// random among ready cases, so a producer whose send stays ready (a
// buffered channel, or another reader of the channel) can send more than
// once after Done is closed, and that text goes to whoever reads the channel
// next.
func (s *WebSocketAudioStream) Done() <-chan struct{} {
	if s.sess == nil {
		return closedChan // a stream without a session has nothing running
	}
	return s.sess.writerDone
}

// handshakeHeader returns the headers of a WebSocket handshake: the caller's
// extra headers (WebSocketOptions.Header), then auth, User-Agent and model.
// A caller's Authorization replaces the API key; model is always the one
// given here. A caller's User-Agent is appended to the SDK's.
func handshakeHeader(extra http.Header, apiKey, model string) (http.Header, error) {
	for name, values := range extra {
		if problem := headerFieldProblem(name, values, true); problem != "" {
			return nil, inputErrorf("fishaudio: %s", problem)
		}
	}
	header := http.Header{}
	var userAgentKeys, authorizationKeys []string
	for k, v := range extra {
		switch {
		case strings.EqualFold(k, "model"):
		case strings.EqualFold(k, "Authorization"):
			authorizationKeys = append(authorizationKeys, k)
		case strings.EqualFold(k, "User-Agent"):
			userAgentKeys = append(userAgentKeys, k)
		default:
			header[k] = append([]string(nil), v...)
		}
	}
	// Without a key and without the caller's, no Authorization is sent.
	authorization, authorized := "Bearer "+apiKey, apiKey != ""
	// With two spellings, the last value in key order, so every run sends
	// the same one.
	sort.Strings(authorizationKeys)
	for _, k := range authorizationKeys {
		if v := extra[k]; len(v) > 0 {
			authorization, authorized = v[len(v)-1], true
		}
	}
	// Every value the caller gave, in key order, so that two spellings of
	// the name give the same result on every run.
	sort.Strings(userAgentKeys)
	var callerUserAgent []string
	for _, k := range userAgentKeys {
		callerUserAgent = append(callerUserAgent, extra[k]...)
	}
	if authorized {
		header.Set("Authorization", authorization)
	}
	// Without this, the handshake would carry Go's default Go-http-client/1.1.
	header.Set("User-Agent", userAgentWith(strings.Join(callerUserAgent, " ")))
	if model != "" {
		header.Set("model", model)
	}
	return header, checkHeaderValues(header)
}

// closeDialOnCancel makes the end of ctx interrupt dialer's dial, the HTTP
// upgrade included. The dialer applies ctx's deadline to the upgrade but does
// not watch for cancellation once the TCP connection is up, so that
// connection is closed when ctx is done. A connection that comes up after
// ctx is done is closed before the dialer gets it. Call the returned function
// as soon as the dial has returned.
func closeDialOnCancel(ctx context.Context, dialer *websocket.Dialer) (stop func() bool) {
	var (
		mu       sync.Mutex
		dialing  net.Conn
		canceled bool
	)
	dialer.NetDialContext = func(dialCtx context.Context, network, addr string) (net.Conn, error) {
		netConn, err := (&net.Dialer{}).DialContext(dialCtx, network, addr)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		if canceled {
			_ = netConn.Close()
			return nil, ctx.Err()
		}
		dialing = netConn
		return netConn, nil
	}
	return context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		canceled = true
		if dialing != nil {
			_ = dialing.Close()
		}
	})
}
