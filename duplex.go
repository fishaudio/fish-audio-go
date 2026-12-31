package fishaudio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

const (
	duplexConversePath = "/v1/duplex/converse"

	// duplexEventBuffer is how many events a session holds for a consumer
	// that reads slowly. When it is full the session stops reading the
	// socket, so the server sees the backpressure.
	duplexEventBuffer = 256

	// The limits used when session.started leaves them out.
	duplexDefaultMaxTextBytes    = 4096
	duplexDefaultMaxMessageBytes = 131072

	// The silence fill looks every duplexFillTick at how far the audio sent
	// is behind real time, and sends silence once it is more than
	// duplexFillLag behind.
	duplexFillTick = 20 * time.Millisecond
	duplexFillLag  = 200 * time.Millisecond
)

// These are variables so that tests can shorten them.
var (
	// duplexStartTimeout bounds the wait for session.started.
	duplexStartTimeout = 30 * time.Second
	// duplexEndWait bounds the wait for the server's close once the audio
	// has ended, the close frame's write included.
	duplexEndWait = 5 * time.Second
	// duplexCloseWait bounds the same wait for Close.
	duplexCloseWait = 1 * time.Second
	// duplexFatalWait bounds the wait for the server's close after an error
	// event that ends the session.
	duplexFatalWait = 5 * time.Second
)

// DuplexService is the Duplex API: a voice conversation over one WebSocket,
// with your own LLM.
type DuplexService struct {
	client *Client
}

// Converse opens a Duplex session (wss://api.fish.audio/v1/duplex/converse):
// one WebSocket for one call. Send the caller's audio on audio, in the
// encoding and sample rate of params.Audio, and read the server's events
// from the returned stream: turns of the caller, and the agent's speech
// (DuplexAudioEvent). Send your LLM's reply with ReplyText.
//
// Converse sends session.start with the fields of params and returns once
// session.started has arrived, so a refused connection (*AuthenticationError,
// *PaymentRequiredError, *PermissionDeniedError, *RateLimitError) or a refused
// session.start (*DuplexError) is returned here. If session.started does not
// arrive within 30 seconds, or the server closes the connection before it
// (with any code, 1000 included), it returns a *DuplexError. No audio is read before
// session.started has arrived. params.Audio.Encoding and
// params.Audio.SampleRate are required; without them Converse returns an
// error before dialing.
//
// A chunk sent on audio belongs to the SDK from then on, and is sent as one
// frame, as it is: send a new slice each time, 20 to 100 ms of audio. Close
// the channel when the call ends: the SDK closes the session, delivers the
// events that arrive before the server's close, and the stream ends without
// an error, unless the server's close code says otherwise. The session can end before the audio does (an error, ctx,
// Close); the SDK then stops reading audio, so a producer must also select
// on Done, or it blocks on its next send.
//
// The caller's audio is the session's clock. Unless params.DisableSilenceFill
// is set, the SDK sends silence while your audio falls behind real time, so a
// source that pauses does not end the session. The fill stops while listening
// is paused (PauseListening).
//
// Canceling ctx, or reaching its deadline, ends the session at once, at any
// point from the dial on. The error, returned here or by Err, then matches
// ctx.Err() and context.Cause(ctx) with errors.Is. A session that had
// already ended keeps its own result.
//
// opts.Header adds handshake headers; a model header there is dropped: the
// path selects the model. opts.PingInterval and opts.PingTimeout are not
// used: the audio keeps the session alive.
func (s *DuplexService) Converse(ctx context.Context, audio <-chan []byte, params *DuplexParams, opts *WebSocketOptions) (*DuplexStream, error) {
	if params == nil || params.Audio.Encoding == "" || params.Audio.SampleRate == 0 {
		return nil, inputErrorf("fishaudio: DuplexParams.Audio.Encoding and DuplexParams.Audio.SampleRate are required")
	}
	if audio == nil {
		return nil, inputErrorf("fishaudio: audio channel is nil")
	}
	if opts == nil {
		opts = DefaultWebSocketOptions()
	}
	// gorilla splits a message larger than its write buffer into several
	// frames; the protocol wants one frame per message.
	if opts.WriteBufferSize < duplexDefaultMaxMessageBytes {
		o := *opts
		o.WriteBufferSize = duplexDefaultMaxMessageBytes
		opts = &o
	}
	// An encoder the application registered with msgpack can fail.
	start, err := msgpack.Marshal(newDuplexStartMessage(params))
	if err != nil {
		return nil, fmt.Errorf("failed to marshal session.start: %w", err)
	}

	header, err := handshakeHeader(opts.Header, s.client.apiKey, "")
	if err != nil {
		return nil, err
	}

	conn, resp, err := dialRealtime(ctx, s.client.baseURL, duplexConversePath, header, opts)
	if err != nil {
		return nil, err
	}

	stream := &DuplexStream{
		Header:    resp.Header,
		ctx:       ctx,
		conn:      conn,
		asked:     params.Audio,
		events:    make(chan DuplexEvent, duplexEventBuffer),
		control:   make(chan duplexControl),
		started:   make(chan struct{}),
		fatal:     make(chan struct{}),
		ending:    make(chan struct{}),
		done:      make(chan struct{}),
		aborted:   make(chan struct{}),
		letGo:     make(chan struct{}),
		waits:     duplexWaits{end: duplexEndWait, close: duplexCloseWait, sendFailed: asrCloseGrace, fatal: duplexFatalWait},
		readEnded: make(chan struct{}),
	}

	// From here on ctx is watched on its own: a write (session.start, audio
	// later) can be stuck on a peer that stopped reading, and aborting closes
	// the connection, which releases it.
	stopWatchingCtx := context.AfterFunc(ctx, func() { stream.abort(contextError(ctx)) })
	stream.mu.Lock()
	stream.stopWatchingCtx = stopWatchingCtx
	stream.mu.Unlock()

	// The bound covers the write of session.start too.
	stream.startTimeout = duplexStartTimeout
	stream.startBy = time.Now().Add(stream.startTimeout)
	startTimer := time.AfterFunc(stream.startTimeout, func() {
		if err := stream.refuseStart(); err != nil {
			stream.abort(err)
		}
	})
	defer startTimer.Stop()

	if err := conn.WriteMessage(websocket.BinaryMessage, start); err != nil {
		if ctxErr := contextError(ctx); ctxErr != nil {
			stream.abort(ctxErr)
		} else {
			stream.abort(&WebSocketError{Message: "failed to send session.start: " + err.Error(), Err: err})
		}
		return nil, stream.Err()
	}

	conn.SetPingHandler(stream.pong)
	stream.wg.Add(1)
	go stream.readLoop()

	select {
	case <-stream.started:
	case <-stream.done:
	}
	// A session that started and then ended at once has both closed: it
	// started, so return it, and Next delivers what came.
	select {
	case <-stream.started:
	default:
		stream.wg.Wait()
		return nil, stream.Err()
	}
	startTimer.Stop()

	stream.wg.Add(1)
	go stream.sendLoop(audio, !params.DisableSilenceFill)
	return stream, nil
}

// DuplexStream is a Duplex session.
//
// Read it with Next, Event and Err from one goroutine. ReplyText,
// CancelReply, SetKeyterms, PauseListening, ResumeListening and Close
// are safe to call from any goroutine. Each hands its message to the
// connection in call order with the audio, ahead of audio still waiting
// in the channel.
//
// Close it when you are done with it (defer stream.Close()): leaving the
// loop with break does not end the session.
type DuplexStream struct {
	// Header holds the headers of the handshake response, for example
	// x-fish-trace-id. It stays readable after the session has ended.
	Header http.Header `json:"-"`

	ctx  context.Context
	conn *websocket.Conn
	// asked is the audio format session.start asked for.
	asked DuplexAudioConfig
	waits duplexWaits
	// control hands messages to sendLoop, the only writer of data frames.
	control chan duplexControl

	// events is written and closed by readLoop only.
	events chan DuplexEvent
	// started is closed when session.started arrives. The fields below it
	// are set before and not changed after.
	started chan struct{}
	// startBy is when the wait for session.started runs out.
	startBy         time.Time
	startTimeout    time.Duration
	startedAt       time.Time
	sessionID       string
	maxTextBytes    int
	maxMessageBytes int
	bytesPerSecond  int
	sampleBytes     int
	silenceByte     byte

	// fatal is closed when the server has sent an error that ends the
	// session: nothing more is sent, and readLoop waits for the close.
	fatal chan struct{}
	// sourceEnded is set when the audio channel was closed and the SDK sent
	// its close frame.
	sourceEnded atomic.Bool
	// endBy is when the wait for the server's close after the audio runs
	// out, as Unix nanoseconds; 0 before the audio has ended.
	endBy atomic.Int64
	// ending is closed when the session waits for the server's close: after
	// the end of the audio or a fatal error. From then on readLoop no longer
	// waits for the consumer, so the wait is the server's time only.
	ending     chan struct{}
	endingOnce sync.Once

	// done is closed when the session has ended, for any reason. The
	// connection is closed and err is final by then.
	done     chan struct{}
	doneOnce sync.Once
	// aborted is closed when the events not yet delivered are dropped: by
	// Close, or by ctx when it ended the session.
	aborted   chan struct{}
	abortOnce sync.Once
	// letGo is the channel Done returns, closed when sendLoop has let go of
	// the caller's audio channel.
	letGo chan struct{}

	wg sync.WaitGroup
	// readEnded is closed when readLoop has stopped reading the connection.
	readEnded     chan struct{}
	readEndedOnce sync.Once

	mu sync.Mutex
	// over is set when the session starts to end, or when the wait for
	// session.started runs out: a session.started after it is not taken.
	over bool
	// cause is the fatal error event, once one has arrived.
	cause           *DuplexErrorEvent
	stopWatchingCtx func() bool
	err             error
	current         DuplexEvent
	// tail holds the events readLoop kept out of the buffer: once the session
	// is ending, or when it ended otherwise than by Close or ctx. Next
	// delivers them after the buffered ones.
	tail []DuplexEvent
}

// DuplexError is how a Duplex session ends abnormally: an error event the
// server could not recover from, a close with a code other than 1000, a
// session.start the server refused, no session.started within 30 seconds, an
// audio chunk over the session's message limit, or an event that does not
// decode. A sender (ReplyText, ...) also returns one when the session is not
// open, and ReplyText when the text is over the session's limit.
type DuplexError struct {
	// Code is the server's error code, such as "invalid_session_start", or
	// "" when the error does not come from the server's error event.
	Code string
	// Message is a short English description, for humans.
	Message string
	// Recoverable is the server's recoverable flag, or nil when the error
	// does not come from the server's error event.
	Recoverable *bool
	// CloseCode is the WebSocket close code, such as 4400 or 4408, or 0 when
	// the connection did not close with one.
	CloseCode int
	// SessionID is the session_id of session.started, or "" before it.
	SessionID string
}

func (e *DuplexError) Error() string {
	msg := "duplex session error"
	if e.Code != "" {
		msg += " (" + e.Code + ")"
	}
	if e.Message != "" {
		msg += ": " + e.Message
	}
	if e.CloseCode != 0 {
		msg += fmt.Sprintf(" [close code %d]", e.CloseCode)
	}
	return msg
}

// IsFishAudioError marks it as an error of the SDK.
func (e *DuplexError) IsFishAudioError() {}

// Next advances to the next event. It returns false when the session has
// ended; check Err to see whether it ended with an error. The first event is
// always a *DuplexSessionStartedEvent.
//
// Events the server sent before the session ended are all delivered first.
// After Close, or once a canceled ctx has ended the session, Next returns
// false at once.
func (s *DuplexStream) Next() bool {
	if s.events == nil {
		return false // a zero value: Converse did not start it
	}
	select {
	case <-s.aborted:
		return false
	default:
	}
	if s.nextKept() {
		return true
	}
	select {
	case event, ok := <-s.events:
		if !ok {
			return s.nextKept()
		}
		s.mu.Lock()
		s.current = event
		s.mu.Unlock()
		return true
	case <-s.aborted:
		return false
	}
}

// nextKept advances to the next event readLoop kept out of the buffer, once
// the buffer is empty.
func (s *DuplexStream) nextKept() bool {
	select {
	case <-s.aborted:
		return false
	default:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) > 0 || len(s.tail) == 0 {
		return false
	}
	s.current, s.tail = s.tail[0], s.tail[1:]
	return true
}

// Event returns the event Next advanced to.
func (s *DuplexStream) Event() DuplexEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// Err returns the error that ended the session, or nil if it ended normally
// (the server closed with 1000, also after your audio channel was closed),
// has not ended, or was ended by Close.
//
// It is a *DuplexError when the server ended the session with an error or
// another close code, a *WebSocketError when the connection was lost or a
// write failed, and an error matching ctx.Err() and context.Cause(ctx) (with
// errors.Is) when ctx ended the session.
func (s *DuplexStream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Done returns a channel that is closed once the session has ended, for any
// reason, and the SDK has stopped reading the audio channel. From then on
// nothing reads it, so a goroutine that sends
// audio should select on Done next to each send:
//
//	select {
//	case audio <- chunk:
//	case <-stream.Done():
//	    return
//	}
//
// Events received before the end may still be waiting for Next.
func (s *DuplexStream) Done() <-chan struct{} {
	if s.letGo == nil {
		return closedChan // a zero value: Converse did not start it
	}
	return s.letGo
}

// Close ends the session now: events not yet read are dropped, and a
// goroutine blocked in Next returns false. It sends a close frame (code
// 1000) and waits at most 1 s for the server's close, then drops the
// connection. It is safe to call more than once, from any goroutine, and
// after the session has ended. Leaving the loop with break does not close
// the session: defer stream.Close().
//
// To end a call so that the agent's last words are heard, read until the
// DuplexReplyDoneEvent with that reply's ReplyID, check that its Status is
// "completed" (any other status means part of the reply was not spoken), and
// let your playback drain (with the silence fill on, an audio channel that
// just waits keeps the session open), then close the audio channel and read
// until Next returns false.
func (s *DuplexStream) Close() error {
	if s.done == nil {
		return nil // a zero value: Converse did not start it
	}
	s.discard()
	s.endWithin(nil, true, s.waits.close)
	s.wg.Wait()
	return nil
}

// ReplyText sends text of your LLM's reply for the agent to speak (reply.text),
// at most the session's DuplexLimits.MaxTextBytes (4,096 by default) per call.
// Send a reply in pieces under one replyID (1 to 64 characters), the last
// with opts.Last. A new replyID replaces the reply being spoken.
//
// Text over the limit is refused with a *DuplexError, and nothing is sent;
// the session goes on. When the session is not open, ReplyText returns a
// *DuplexError and sends nothing.
func (s *DuplexStream) ReplyText(replyID, text string, opts *DuplexReplyTextOptions) error {
	if !s.open() {
		return s.notOpen()
	}
	if len(text) > s.maxTextBytes {
		return &DuplexError{
			Message:   fmt.Sprintf("reply text of %d bytes is over the session's limit of %d bytes; nothing was sent", len(text), s.maxTextBytes),
			SessionID: s.sessionID,
		}
	}
	m := &duplexReplyTextMessage{Type: "reply.text", ReplyID: replyID, Text: text}
	if opts != nil {
		m.For, m.Flush, m.Last = opts.For, opts.Flush, opts.Last
	}
	return s.send(context.Background(), duplexControl{reply: m})
}

// CancelReply cancels a reply that is being spoken or held (reply.cancel).
func (s *DuplexStream) CancelReply(replyID string) error {
	return s.sendMessage(context.Background(), &duplexReplyCancelMessage{Type: "reply.cancel", ReplyID: replyID}, 0)
}

// SetKeyterms sends a new list of the caller's transcription hints
// (session.keyterms), which replaces the whole list. A nil or empty slice
// clears them. The context can cancel the wait for the writer. Once the
// writer accepts the frame, the call waits for the result of the write. The
// server sends no acknowledgement: an update it refuses (invalid or too
// frequent) comes back later among the events, as a recoverable
// *DuplexErrorEvent with the Code "invalid_message", not as the error of this
// call, and the previous list stays. With turns.transcription off the server ignores
// the terms.
func (s *DuplexStream) SetKeyterms(ctx context.Context, keyterms []string) error {
	if keyterms == nil {
		keyterms = []string{}
	}
	return s.sendMessage(ctx, &duplexKeytermsMessage{Type: "session.keyterms", Keyterms: keyterms}, 0)
}

// PauseListening stops the server from listening to the caller
// (listen.pause), during a transfer or keypad entry, for example. The idle
// limit becomes 300 s, and the silence fill stops at once. Audio you send
// is still sent while paused, and the server does not listen to it: stop
// sending it yourself if the caller must not be heard.
func (s *DuplexStream) PauseListening() error {
	return s.sendMessage(context.Background(), &duplexTypeMessage{Type: "listen.pause"}, duplexPause)
}

// ResumeListening starts listening again (listen.resume). After a pause,
// the silence fill counts from here, so the pause is not filled; a resume
// while listening changes nothing.
func (s *DuplexStream) ResumeListening() error {
	return s.sendMessage(context.Background(), &duplexTypeMessage{Type: "listen.resume"}, duplexResume)
}

// duplexWaits are the bounds of a session's waits, taken when it opens.
type duplexWaits struct {
	// end: for the server's close after the audio, the close frame included.
	end time.Duration
	// close: the same, for Close.
	close time.Duration
	// sendFailed: for readLoop to say why a write failed.
	sendFailed time.Duration
	// fatal: for the server's close after a fatal error.
	fatal time.Duration
}

// duplexControl is a message on its way to sendLoop.
type duplexControl struct {
	data   []byte
	reply  *duplexReplyTextMessage // marshaled by sendLoop, which knows the first frames
	listen int                     // duplexPause or duplexResume
	result chan error              // buffered: sendLoop never waits for the caller
}

const (
	duplexPause = iota + 1
	duplexResume
)

// open reports whether the session is open for senders.
func (s *DuplexStream) open() bool {
	if s.done == nil {
		return false // a zero value: Converse did not start it
	}
	select {
	case <-s.done:
		return false
	case <-s.fatal:
		return false
	default:
		return !s.sourceEnded.Load()
	}
}

// notOpen is the error of a sender when the session is not open.
func (s *DuplexStream) notOpen() error {
	return &DuplexError{Message: "the duplex session is not open", SessionID: s.sessionID}
}

func (s *DuplexStream) sendMessage(ctx context.Context, message interface{}, listen int) error {
	if !s.open() {
		return s.notOpen()
	}
	data, err := msgpack.Marshal(message)
	if err != nil {
		return fmt.Errorf("failed to marshal message: %w", err)
	}
	return s.send(ctx, duplexControl{data: data, listen: listen})
}

// send hands a message to sendLoop and waits until it is written.
func (s *DuplexStream) send(ctx context.Context, c duplexControl) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	c.result = make(chan error, 1)
	select {
	case s.control <- c:
	case <-ctx.Done():
		return contextError(ctx)
	case <-s.done:
		return s.notOpen()
	case <-s.fatal:
		return s.notOpen()
	}
	// sendLoop answers every message it takes, and a write stuck on the
	// connection fails once the session ends and closes it.
	if err := <-c.result; err != nil {
		var refused *DuplexError
		if errors.As(err, &refused) {
			return err // refused by the SDK, the session goes on
		}
		return s.notOpen()
	}
	return nil
}

func (s *DuplexStream) writeFrame(data []byte) error {
	if err := s.conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
		return &WebSocketError{Message: "failed to send: " + err.Error(), Err: err}
	}
	return nil
}

// errDuplexClosing refuses a message handed over after the audio ended.
var errDuplexClosing = errors.New("the audio has ended")

// sendLoop writes every data frame after session.start: the caller's audio,
// the senders' messages and the silence fill. When the audio channel is
// closed it sends the close frame and waits for the server's close.
func (s *DuplexStream) sendLoop(audio <-chan []byte, fill bool) {
	defer s.wg.Done()
	// Done reports the end only once this loop has let go of audio.
	defer func() {
		<-s.done
		close(s.letGo)
	}()

	var tick <-chan time.Time
	if fill {
		ticker := time.NewTicker(duplexFillTick)
		defer ticker.Stop()
		tick = ticker.C
	}
	// The fill counts the audio sent since baseline.
	baseline, sent := s.startedAt, time.Duration(0)
	paused := false
	// firstFor holds, for each reply ID whose first frame was written, the
	// For of that frame.
	firstFor := map[string]string{}
	var closeWait <-chan time.Time
	var closeTimer *time.Timer
	defer func() {
		if closeTimer != nil {
			closeTimer.Stop()
		}
	}()

	// control writes a sender's message. After a failed write the session
	// is over (sendFailed returns once it is), and the loop sees that.
	control := func(c duplexControl) {
		if closeWait != nil {
			c.result <- errDuplexClosing
			return
		}
		data := c.data
		if c.reply != nil {
			m := *c.reply
			if first, sent := firstFor[m.ReplyID]; sent {
				if m.For != "" && m.For != first {
					c.result <- &DuplexError{
						Message:   fmt.Sprintf("reply %q began with for %q, so a later frame cannot carry for %q; nothing was sent", m.ReplyID, first, m.For),
						SessionID: s.sessionID,
					}
					return
				}
				m.For = ""
			}
			data, _ = msgpack.Marshal(&m) // strings and bools: cannot fail
		}
		err := s.writeFrame(data)
		c.result <- err
		if err != nil {
			s.sendFailed(err)
			return
		}
		if c.reply != nil {
			if _, sent := firstFor[c.reply.ReplyID]; !sent {
				firstFor[c.reply.ReplyID] = c.reply.For
			}
		}
		switch c.listen {
		case duplexPause:
			paused = true
		case duplexResume:
			// A new baseline only after a pause: a resume while
			// listening changes nothing.
			if paused {
				paused = false
				baseline, sent = time.Now(), 0
			}
		}
	}

	for {
		// Once the session is over, or the server has sent a fatal error,
		// take nothing more from the caller.
		select {
		case <-s.done:
			return
		case <-s.fatal:
			return
		default:
		}
		// A waiting message goes ahead of waiting audio.
		select {
		case c := <-s.control:
			control(c)
			continue
		default:
		}

		select {
		case <-s.done:
			return
		case <-s.fatal:
			return
		case c := <-s.control:
			control(c)
		case <-closeWait:
			// The server did not answer the close frame: the end is
			// still normal.
			s.finish(nil)
			return
		case chunk, ok := <-audio:
			switch {
			case !ok:
				audio, tick = nil, nil
				s.sourceEnded.Store(true)
				s.beginEnding()
				endBy := time.Now().Add(s.waits.end)
				s.endBy.Store(endBy.UnixNano())
				_ = s.conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), endBy)
				closeTimer = time.NewTimer(time.Until(endBy))
				closeWait = closeTimer.C
			case len(chunk) > 0:
				data, _ := msgpack.Marshal(&duplexAudioMessage{Type: "audio", Data: chunk})
				if len(data) > s.maxMessageBytes {
					s.finish(&DuplexError{
						Message:   fmt.Sprintf("an audio chunk of %d bytes makes a frame of %d bytes, over the session's limit of %d bytes", len(chunk), len(data), s.maxMessageBytes),
						SessionID: s.sessionID,
					})
					return
				}
				if err := s.writeFrame(data); err != nil {
					s.sendFailed(err)
					return
				}
				sent += s.duration(len(chunk))
			}
		case now := <-tick:
			if paused {
				continue
			}
			d := duplexFill(now.Sub(baseline) - sent)
			if d == 0 {
				continue
			}
			silence := s.silence(d)
			data, _ := msgpack.Marshal(&duplexAudioMessage{Type: "audio", Data: silence})
			if err := s.writeFrame(data); err != nil {
				s.sendFailed(err)
				return
			}
			sent += s.duration(len(silence))
		}
	}
}

// duplexFill is how much silence to send when the audio sent is lag behind
// real time: none up to 200 ms, else 20 ms × floor((lag − 200 ms) / 20 ms),
// at least 20 and at most 100 ms.
func duplexFill(lag time.Duration) time.Duration {
	if lag <= duplexFillLag {
		return 0
	}
	d := (lag - duplexFillLag) / duplexFillTick * duplexFillTick
	return max(20*time.Millisecond, min(100*time.Millisecond, d))
}

// duration is how long n bytes of the caller's audio last.
func (s *DuplexStream) duration(n int) time.Duration {
	return time.Duration(int64(n) * int64(time.Second) / int64(s.bytesPerSecond))
}

// silence returns d of silence in the caller's encoding: zero samples for
// PCM, 0xFF for µ-law.
func (s *DuplexStream) silence(d time.Duration) []byte {
	n := int(int64(s.bytesPerSecond) * int64(d) / int64(time.Second))
	n -= n % s.sampleBytes
	return bytes.Repeat([]byte{s.silenceByte}, n)
}

// onStarted records what session.started says, for the senders and the
// fill. The encoding and rates in effect are the server's, else the ones
// asked for.
func (s *DuplexStream) onStarted(e *DuplexSessionStartedEvent) {
	s.startedAt = time.Now()
	s.sessionID = e.SessionID
	s.maxTextBytes = e.Limits.MaxTextBytes
	if s.maxTextBytes == 0 {
		s.maxTextBytes = duplexDefaultMaxTextBytes
	}
	s.maxMessageBytes = e.Limits.MaxMessageBytes
	if s.maxMessageBytes == 0 {
		s.maxMessageBytes = duplexDefaultMaxMessageBytes
	}
	encoding, rate := e.Audio.Encoding, e.Audio.SampleRate
	if encoding == "" {
		encoding = s.asked.Encoding
	}
	if rate <= 0 {
		rate = s.asked.SampleRate
	}
	s.sampleBytes, s.silenceByte = 2, 0x00
	if encoding == DuplexEncodingMulaw {
		s.sampleBytes, s.silenceByte = 1, 0xFF
	}
	s.bytesPerSecond = rate * s.sampleBytes
	if s.bytesPerSecond <= 0 {
		s.bytesPerSecond = s.sampleBytes // a rate the server will refuse anyway
	}
}

// readLoop turns server frames into events until the session ends.
func (s *DuplexStream) readLoop() {
	defer s.wg.Done()
	defer close(s.events)
	defer s.markReadEnded()

	// cause is the error event that ended the session: only a fatal one.
	var cause *DuplexErrorEvent
	fatal := false
	for {
		messageType, data, err := s.conn.ReadMessage()
		if err != nil {
			// Close may be waiting for this, inside end: say so first.
			s.markReadEnded()
			s.finish(s.closeError(err, cause, fatal))
			return
		}
		var event DuplexEvent
		if messageType == websocket.BinaryMessage {
			event, err = decodeDuplexEvent(data)
			if err != nil {
				s.finish(&DuplexError{Message: err.Error(), SessionID: s.sessionID})
				return
			}
		}
		if e, ok := event.(*DuplexErrorEvent); ok && !e.Recoverable {
			if !fatal {
				// The session is over. Send nothing more, and wait for the
				// close frame to report its code with the error.
				fatal = true
				cause = e
				s.mu.Lock()
				s.cause = e
				s.mu.Unlock()
				close(s.fatal)
				s.beginEnding()
				// A wait already running after the audio is not extended.
				by := time.Now().Add(s.waits.fatal)
				if n := s.endBy.Load(); n != 0 && time.Unix(0, n).Before(by) {
					by = time.Unix(0, n)
				}
				_ = s.conn.SetReadDeadline(by)
			}
			continue
		}
		if event == nil {
			continue // a text frame, not a map, or no string type
		}
		if e, ok := event.(*DuplexSessionStartedEvent); ok {
			if taken, err := s.takeStart(e); !taken {
				if err != nil {
					s.abort(err)
				}
				return // the session ended before it started
			}
		}
		if !s.deliver(event) {
			return
		}
	}
}

// closeError turns the error that ended reading into the session's result.
func (s *DuplexStream) closeError(err error, cause *DuplexErrorEvent, fatal bool) error {
	var closeErr *websocket.CloseError
	// gorilla reports a connection that ended without a close frame as
	// 1006, which no server sends: that is a lost connection.
	closed := errors.As(err, &closeErr) && closeErr.Code != websocket.CloseAbnormalClosure
	isStarted := false
	select {
	case <-s.started:
		isStarted = true
	default:
	}
	result := &DuplexError{}
	if isStarted {
		result.SessionID = s.sessionID
	}
	switch {
	case !closed && !fatal:
		if s.sourceEnded.Load() {
			// The SDK closed first; the server dropped the connection
			// instead of answering.
			return nil
		}
		return &WebSocketError{Message: "websocket connection lost: " + err.Error(), Err: err}
	case closed && closeErr.Code == websocket.CloseNormalClosure && !fatal:
		if isStarted {
			return nil
		}
		result.CloseCode = closeErr.Code
		result.Message = "the connection closed before session.started"
		return result
	}
	if closed {
		result.CloseCode = closeErr.Code
		result.Message = closeErr.Text
	}
	if cause != nil {
		result.Code = cause.Code
		result.Message = cause.Message
		result.Recoverable = Bool(cause.Recoverable)
	}
	if result.Message == "" {
		if closed {
			result.Message = fmt.Sprintf("the connection closed unexpectedly (code %d)", closeErr.Code)
		} else {
			result.Message = "the connection closed unexpectedly"
		}
	}
	return result
}

// deliver queues an event for Next and reports whether readLoop goes on. It
// blocks while the buffer is full: backpressure on the socket, until the
// session is ending. If the unread events are dropped (Close, ctx), so is
// this one; if the session ended otherwise, the event is kept for Next.
func (s *DuplexStream) deliver(event DuplexEvent) bool {
	for {
		select {
		case <-s.ending:
			s.deliverEnding(event)
			return true
		default:
		}
		select {
		case s.events <- event:
			return true
		case <-s.ending:
			// The session began ending while the buffer was full: queue
			// the event as above, after any kept ones.
		case <-s.aborted:
			return true // dropped; reading goes on until the server's close
		case <-s.done:
			s.keep(event)
			return false
		}
	}
}

// deliverEnding queues an event without waiting for the consumer: in the
// buffer while it has room and nothing is kept back, else kept after the
// buffered ones, so the order stays.
func (s *DuplexStream) deliverEnding(event DuplexEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tail) == 0 {
		select {
		case s.events <- event:
			return
		default:
		}
	}
	s.tail = append(s.tail, event)
}

// keep holds an event for Next after the buffered ones.
func (s *DuplexStream) keep(event DuplexEvent) {
	s.mu.Lock()
	s.tail = append(s.tail, event)
	s.mu.Unlock()
}

// beginEnding starts the wait for the server's close.
func (s *DuplexStream) beginEnding() {
	s.endingOnce.Do(func() { close(s.ending) })
}

// takeStart takes session.started. It does not when the session is already
// ending, or when ctx or the start bound has ended it, even if their
// callbacks have not run yet; err is then the session's result.
func (s *DuplexStream) takeStart(e *DuplexSessionStartedEvent) (taken bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.started:
		return true, nil // a second session.started: delivered as it is
	default:
	}
	if s.over {
		return false, nil
	}
	if s.ctx != nil {
		err = contextError(s.ctx)
		if dl, ok := s.ctx.Deadline(); ok && err == nil && !time.Now().Before(dl) {
			err = context.DeadlineExceeded // its callback has not run yet
		}
	}
	if err == nil && !s.startBy.IsZero() && !time.Now().Before(s.startBy) {
		err = s.startTimeoutError()
	}
	if err != nil {
		s.over = true
		return false, err
	}
	s.onStarted(e)
	close(s.started)
	return true, nil
}

func (s *DuplexStream) startTimeoutError() error {
	// Called with s.mu held, or once nothing writes s.cause.
	if c := s.cause; c != nil {
		// The server had already refused the session; its close did not come.
		return &DuplexError{Code: c.Code, Message: c.Message, Recoverable: Bool(c.Recoverable)}
	}
	return &DuplexError{Message: fmt.Sprintf("session.started did not arrive within %v", s.startTimeout)}
}

// refuseStart makes a later session.started too late, unless it has
// already arrived. It returns the session's result, or nil if it had.
func (s *DuplexStream) refuseStart() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.started:
		return nil
	default:
	}
	s.over = true
	return s.startTimeoutError()
}

// pong answers a ping from the server. A pong that cannot be written does
// not end the read: the next write reports the broken connection.
func (s *DuplexStream) pong(appData string) error {
	_ = s.conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(asrPongTimeout))
	return nil
}

// end ends the session with err (nil for a normal end): it offers the server
// a close frame for at most asrCloseFrameTimeout, then closes the connection.
// Only the first call has an effect; with discard the events not yet
// delivered are dropped. It reports whether this call ended the session.
func (s *DuplexStream) end(err error, discard bool) bool {
	return s.endWithin(err, discard, 0)
}

// endWithin is end, but with wait above 0 it waits that long at most, the
// close frame's write included, for the server's close before it drops the
// connection.
func (s *DuplexStream) endWithin(err error, discard bool, wait time.Duration) bool {
	won := false
	s.doneOnce.Do(func() {
		won = true
		s.mu.Lock()
		s.over = true
		s.mu.Unlock()
		// ctx may have ended the session a moment ago, its callback not yet
		// run: its result comes first.
		if err == nil && s.ctx != nil {
			err = contextError(s.ctx)
		}
		by := time.Now().Add(asrCloseFrameTimeout)
		if wait > 0 {
			by = time.Now().Add(wait)
		}
		select {
		case <-s.fatal:
			// The server ended the session: its close or the wait for it
			// is over, so drop the connection.
		default:
			_ = s.conn.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), by)
		}
		if wait > 0 {
			timer := time.NewTimer(time.Until(by))
			select {
			case <-s.readEnded:
			case <-timer.C:
			}
			timer.Stop()
		}
		closeAtOnce(s.conn.NetConn())
		_ = s.conn.Close()

		s.mu.Lock()
		s.err = err
		if discard {
			s.discard()
		}
		stopWatchingCtx := s.stopWatchingCtx
		s.mu.Unlock()
		close(s.done)
		if stopWatchingCtx != nil {
			stopWatchingCtx()
		}
	})
	return won
}

func (s *DuplexStream) markReadEnded() {
	s.readEndedOnce.Do(func() { close(s.readEnded) })
}

// discard drops the events not yet delivered.
func (s *DuplexStream) discard() {
	s.abortOnce.Do(func() { close(s.aborted) })
}

// finish ends the session as the server or the connection did: events
// already received are still delivered.
func (s *DuplexStream) finish(err error) { s.end(err, false) }

// abort ends the session from this side (ctx, a failed startup) and drops
// the events not yet delivered, unless the session had already ended.
func (s *DuplexStream) abort(err error) { s.end(err, true) }

// sendFailed ends the session after a failed write. The server usually
// closed the connection, and readLoop then knows why: give it a moment to
// report that first.
func (s *DuplexStream) sendFailed(err error) {
	timer := time.NewTimer(s.waits.sendFailed)
	defer timer.Stop()
	select {
	case <-s.done:
	case <-s.fatal:
	case <-timer.C:
		select {
		case <-s.fatal: // it came while the timer ran out
		default:
			s.finish(err)
		}
	}
	// After a fatal error, readLoop reports it within its own wait.
	<-s.done
}
