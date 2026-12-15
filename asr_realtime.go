package fishaudio

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

const (
	asrRealtimePath = "/v1/asr/realtime"

	// asrModelStream1LegacyName is an earlier name of transcribe-stream-1
	// that the API still takes.
	asrModelStream1LegacyName ASRModel = "transcribe-1-pro-realtime"

	// asrEventBuffer is how many events a session holds for a consumer that
	// reads slowly. When it is full the session stops reading from the
	// socket, so the server sees backpressure instead of the SDK buffering
	// without limit.
	asrEventBuffer = 256
)

// These are variables so that tests can shorten them.
var (
	// asrCloseGrace is how long a session waits, after a failed send, for
	// the reader to report why the connection broke.
	asrCloseGrace = 2 * time.Second
	// asrFatalGrace is how long a session waits for the server to close the
	// connection after an error that ends the session. The server may still
	// be committing the open turn, so this is generous: it only bounds a
	// server that never closes.
	asrFatalGrace = 10 * time.Second
	// asrCloseFrameTimeout bounds the write of the close frame.
	asrCloseFrameTimeout = 250 * time.Millisecond
	// asrPongTimeout bounds the write of a pong, as gorilla's default ping
	// handler does.
	asrPongTimeout = time.Second
	// ctxSettle is how long a failed dial waits for a ctx whose deadline
	// has passed to be done. A context's timer fires within moments of its
	// deadline; this only bounds a ctx that never does.
	ctxSettle = time.Second
)

// StreamWebSocket opens a realtime speech-to-text session and streams audio to
// it.
//
// Send 16-bit little-endian mono PCM on audio, 20-40 ms per chunk for live
// audio, at params.SampleRate. Close the channel when there is no more audio:
// the server commits the open turn, sends ASRSessionDoneEvent, and the stream
// ends. StreamWebSocket returns once the server has started the session, so a
// refused connection (*AuthenticationError, *RateLimitError, ...) or an
// invalid configuration (*ASRRealtimeError) is returned here. No audio is
// read before it returns, so the producer can be started after it.
//
// A chunk sent on audio belongs to the SDK from then on: it is encoded after
// the send has returned. Send a new slice each time; do not read into one
// buffer and send it again.
//
// The session can end before the audio does: on a server error, a lost
// connection, ctx or Close. The SDK then stops reading audio, so a producer
// must also select on Done, or it blocks on its next send.
//
// Read the returned stream with Next, Event and Err:
//
//	audio := make(chan []byte)
//	stream, err := client.ASR.StreamWebSocket(ctx, audio, &fishaudio.ASRRealtimeParams{
//	    Results: &fishaudio.ASRResults{Drafts: fishaudio.Bool(true), Diarize: fishaudio.Bool(false)},
//	}, nil)
//	if err != nil {
//	    return err
//	}
//	defer stream.Close()
//	go func() {
//	    defer close(audio)
//	    for chunk := range microphone { // a new slice for each chunk
//	        select {
//	        case audio <- chunk:
//	        case <-stream.Done(): // the session ended early
//	            return
//	        }
//	    }
//	}()
//	for stream.Next() {
//	    switch e := stream.Event().(type) {
//	    case *fishaudio.ASRDraftEvent:
//	        fmt.Println("...", e.Text)
//	    case *fishaudio.ASRCommittedEvent:
//	        fmt.Println(e.Text)
//	    }
//	}
//	return stream.Err()
//
// Transcripts start with a speaker tag such as "<|speaker:0|>" unless
// params.Results.Diarize is Bool(false).
//
// The connection goes through the proxy that HTTPS_PROXY, HTTP_PROXY and
// NO_PROXY name, as with net/http, and must be open within 45 seconds, or
// before ctx's deadline if that is sooner.
//
// Canceling ctx, or reaching its deadline, ends the session at once, at any
// point from the dial on. The error, returned here or by Err, then matches
// context.Canceled or context.DeadlineExceeded with errors.Is, and
// context.Cause(ctx) too: to end a session because the audio source failed,
// cancel ctx with that error (context.WithCancelCause). This holds whichever
// way the end of ctx surfaced, including a connection timeout at ctx's
// deadline during the dial; that error stays reachable with errors.As. A
// session that had already ended keeps its own result.
//
// With the default options the SDK sends a WebSocket ping every 20 seconds,
// which the server counts as activity: a session stays open, and billed, while
// the audio channel is idle. Close the channel or cancel ctx when your audio
// source stops, or set opts.PingInterval to 0 to let the server close a
// session after 30 idle seconds. opts.PingTimeout is not used: a ping that
// cannot be written ends the session, a missing pong does not.
func (s *ASRService) StreamWebSocket(ctx context.Context, audio <-chan []byte, params *ASRRealtimeParams, opts *WebSocketOptions) (*ASRRealtimeStream, error) {
	if audio == nil {
		return nil, errors.New("fishaudio: audio channel is nil")
	}
	if opts == nil {
		opts = DefaultWebSocketOptions()
	}
	if params == nil {
		params = &ASRRealtimeParams{}
	}

	config, err := msgpack.Marshal(newASRConfigMessage(params))
	if err != nil {
		return nil, fmt.Errorf("failed to marshal config: %w", err)
	}

	model := params.Model
	if model == "" {
		model = ASRModelTranscribeStream2
	}
	header, err := handshakeHeader(opts.Header, s.client.apiKey, string(model))
	if err != nil {
		return nil, err
	}

	keys := s.client.apiKeys(header.Get("Authorization"))
	conn, resp, err := dialRealtime(ctx, s.client.baseURL, asrRealtimePath, header, opts, keys...)
	if err != nil {
		return nil, err
	}

	stream := &ASRRealtimeStream{
		Header:  resp.Header,
		conn:    conn,
		model:   model,
		events:  make(chan ASREvent, asrEventBuffer),
		control: make(chan asrControl),
		started: make(chan struct{}),
		done:    make(chan struct{}),
		aborted: make(chan struct{}),
		letGo:   make(chan struct{}),
	}

	// From here on ctx is watched on its own, not by whichever goroutine is
	// writing: the dial deadline is gone once the upgrade has succeeded, and a
	// write (the config below, audio later) can be stuck on a peer that
	// stopped reading. Aborting closes the connection, which releases it.
	stopWatchingCtx := context.AfterFunc(ctx, func() { stream.ctxDone(ctx) })
	stream.mu.Lock()
	stream.stopWatchingCtx = stopWatchingCtx
	stream.mu.Unlock()

	if err := conn.WriteMessage(websocket.BinaryMessage, config); err != nil {
		// If ctx is done, that is the error: this one is only the write
		// failing on the connection that was closed for it.
		if ctxErr := contextError(ctx); ctxErr != nil {
			stream.abort(ctxErr)
		} else {
			stream.abort(&WebSocketError{Message: "failed to send config: " + err.Error(), Err: err})
		}
		return nil, stream.Err()
	}

	// Answer pings as gorilla does by default, but do not let a failed pong
	// end the read: that would drop what the server still sends after a
	// fatal error. A failed pong is a failed write like any other.
	conn.SetPingHandler(stream.pong)

	stream.wg.Add(1)
	go stream.readLoop(keys)

	if asrBeforeStartWait != nil {
		asrBeforeStartWait(stream)
	}
	// Audio may only be sent after session_started.
	select {
	case <-stream.started:
	case <-stream.done:
		// A session that started and then ended at once has both closed,
		// and select picks either: it started, so return it, and Next
		// delivers session_started before the end.
		select {
		case <-stream.started:
		default:
			stream.wg.Wait()
			if err := stream.Err(); err != nil {
				return nil, err
			}
			return nil, &WebSocketError{Message: "websocket closed before the session started"}
		}
	}

	stream.wg.Add(1)
	go stream.sendLoop(audio, opts.PingInterval)

	return stream, nil
}

// dialRealtime opens the WebSocket of a realtime session at path, with the
// read limit of opts. A refused upgrade is the error of its HTTP status
// (*AuthenticationError, *RateLimitError, ...), as on the HTTP API; any other
// failure is a *WebSocketError, whose Err is an *APIConnectionError when the
// connection could not be opened on its own, and matches ctx's error when ctx
// ended the dial.
func dialRealtime(ctx context.Context, baseURL, path string, header http.Header, opts *WebSocketOptions, keys ...string) (*websocket.Conn, *http.Response, error) {
	wsURL := strings.Replace(strings.Replace(baseURL, "https://", "wss://", 1), "http://", "ws://", 1) + path
	conn, resp, err := dialWebSocket(ctx, wsURL, header, opts)
	if err != nil {
		err = maskURLError(err, keys...)
		if errors.Is(err, websocket.ErrBadHandshake) && resp != nil {
			// The upgrade was refused (401, 402, 429, ...): same errors as the HTTP API.
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			apiErr := newHandshakeAPIError(resp.StatusCode, resp.Status, string(body), resp.Header, keys...)
			if ctxErr := dueContextError(ctx); ctxErr != nil {
				// ctx ended while the refusal was being read: report both.
				return nil, nil, fmt.Errorf("%w: %w", ctxErr, apiErr)
			}
			return nil, nil, apiErr
		}
		ended, err := startupError(ctx, err)
		if _, invalid := err.(*inputError); !ended && !invalid && resp == nil {
			// Err holds an *APIConnectionError around the dial's error.
			err = failedWith(err, maskKey(err.Error(), keys...))
		}
		return nil, nil, &WebSocketError{Message: "websocket dial failed: " + err.Error(), Err: err}
	}
	conn.SetReadLimit(opts.readLimit())
	return conn, resp, nil
}

// ASRRealtimeStream is a realtime speech-to-text session.
//
// Iterate it with Next, Event and Err from one goroutine. The control methods
// (Finalize, AgentSpeaking, AddContext, ReplaceContext, Configure, Keepalive)
// and Close are safe to call from any goroutine.
//
// A control message applies at its position in the audio stream: it is sent
// after every chunk the session has already taken from the audio channel, and
// before the chunks still waiting in it, because a waiting control message is
// always picked before more audio. With an unbuffered channel, a chunk is
// taken when your send on the channel returns, so Finalize called after that
// send follows the chunk. A chunk offered at the very moment of the call may
// land on either side.
//
// The stream ends when the server sends ASRSessionDoneEvent (after the audio
// channel is closed), when the session fails, when ctx is canceled, or when
// Close is called. The connection is closed by then, whichever it was. When
// the session ends on this side, the SDK first offers the server a close
// frame, for at most 250 ms if the server has stopped reading; when the
// server sent the close frame, the reply to it takes at most 1 s.
type ASRRealtimeStream struct {
	// Header holds the headers of the handshake response that opened the
	// connection, for example x-fish-trace-id. It stays readable after the
	// session has ended and was closed.
	Header http.Header `json:"-"`

	conn *websocket.Conn
	// model is the model the handshake asked for.
	model ASRModel
	// control hands control messages to sendLoop, the only writer of data
	// frames, so that they keep their place among the audio chunks.
	control chan asrControl

	// events is written and closed by readLoop only. It holds every event
	// but session_done, which is kept in last.
	events chan ASREvent
	// started is closed when session_started arrives.
	started chan struct{}
	// done is closed when the session has ended, for any reason. The
	// connection is closed and err is final by then.
	done     chan struct{}
	doneOnce sync.Once
	// aborted is closed when the events not yet delivered are dropped: by
	// ctx if it ended the session (or the startup), and by Close at any
	// time. It is not closed by ctx arriving after the session had ended
	// otherwise.
	aborted   chan struct{}
	abortOnce sync.Once
	// letGo is the channel Done returns. sendLoop closes it when it
	// returns, which is after done: from then on nothing reads the
	// caller's audio channel.
	letGo chan struct{}

	wg sync.WaitGroup

	// fatal is set by readLoop once the server has sent an error that ends
	// the session: the session's result is known and readLoop will report
	// it.
	fatal atomic.Bool
	// restarting is set by readLoop when the server has sent
	// server_restarting: it commits the open turn and then closes with
	// 1012, so a failed write must not cut that short.
	restarting atomic.Bool
	// pongFailedOnce makes sure a failed automatic pong is handled once.
	pongFailedOnce sync.Once

	mu sync.Mutex
	// stopWatchingCtx releases the watch on ctx once the session has ended.
	// It is nil if ctx was canceled before the watch was recorded.
	stopWatchingCtx func() bool
	err             error
	current         ASREvent
	// last is the final event, delivered by Next once events is drained:
	// session_done, or the event readLoop was holding when a failed send
	// ended the session. It is not queued in events: the session has ended
	// by then and the watch on ctx with it, so readLoop must not wait for
	// room there.
	last ASREvent
}

// Next advances to the next event. It returns false when the session has
// ended; check Err to see whether it ended with an error.
//
// Events the server sent before a normal end or a server-side failure are all
// delivered first, including a turn it commits after the error that ends the
// session (at the session's duration limit, for one), and so are the events
// received before a send failed. After Close, or once a canceled ctx has
// ended the session, Next returns false at once. What ended the session
// decides: a ctx canceled after the session had already ended drops nothing.
func (s *ASRRealtimeStream) Next() bool {
	if s.events == nil {
		return false // a zero value: StreamWebSocket did not start it
	}
	select {
	case <-s.aborted:
		return false
	default:
	}
	select {
	case event, ok := <-s.events:
		if !ok {
			return s.nextLast()
		}
		s.mu.Lock()
		s.current = event
		s.mu.Unlock()
		return true
	case <-s.aborted:
		return false
	}
}

// nextLast advances to the final event, once: it follows every queued event.
func (s *ASRRealtimeStream) nextLast() bool {
	select {
	case <-s.aborted:
		return false
	default:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		return false
	}
	s.current, s.last = s.last, nil
	return true
}

// Event returns the event Next advanced to.
func (s *ASRRealtimeStream) Event() ASREvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// Err returns the error that ended the session, or nil if it ended normally,
// has not ended, or was ended by Close.
//
// It is an *ASRRealtimeError when the server ended the session with an error
// or closed the connection before session_done (its CloseCode is the code of
// the close frame), a *WebSocketError when the connection was lost or a write
// failed, and an error matching ctx.Err() and context.Cause(ctx) (with
// errors.Is) when ctx ended the session.
func (s *ASRRealtimeStream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Done returns a channel that is closed when the session has ended, for any
// reason: session_done, a server error, a lost connection, ctx or Close.
// From then on the SDK reads no more audio, so a goroutine that sends audio
// should select on Done next to each send:
//
//	select {
//	case audio <- chunk:
//	case <-stream.Done():
//	    return
//	}
//
// Events received before the end may still be waiting for Next.
func (s *ASRRealtimeStream) Done() <-chan struct{} {
	if s.letGo == nil {
		return closedChan // a zero value: StreamWebSocket did not start it
	}
	return s.letGo
}

// closedChan is the Done channel of a zero-value ASRRealtimeStream.
var closedChan = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

// Close ends the session now and closes the connection, without waiting for
// the open turn to be committed. Events not yet read are dropped, and a
// goroutine blocked in Next returns false. It is safe to call more than once
// and after the session has ended.
//
// To end a session normally instead, close the audio channel and keep reading
// until Next returns false.
func (s *ASRRealtimeStream) Close() error {
	if s.done == nil {
		return nil // a zero value: StreamWebSocket did not start it
	}
	s.end(nil, true)
	// Close is the caller's own call: it discards what is left even when
	// the session had already ended.
	s.discard()
	s.wg.Wait()
	return nil
}

// Finalize commits the current turn now. Use it for push-to-talk
// (ASRTurnDetectionManual) when the button is released.
func (s *ASRRealtimeStream) Finalize() error {
	return s.send(&asrSimpleMessage{Type: "finalize"})
}

// AgentSpeaking tells the server that your voice agent started or stopped
// speaking, so that it can tell an acknowledgement ("mm-hm",
// ASRUserBackchannelEvent) from an interruption (ASRUserTurnTakenEvent). Send
// it only when the value changes.
func (s *ASRRealtimeStream) AgentSpeaking(speaking bool) error {
	return s.send(&asrAgentSpeakingMessage{Type: "agent_speaking", Speaking: speaking})
}

// AddContext adds conversation context, oldest first, up to 32 items:
// typically each line your agent speaks, as an ASRContextRoleAssistant item,
// right after the ASRCommittedEvent it answers. Committed user turns are added
// by the server.
func (s *ASRRealtimeStream) AddContext(items ...ASRContextItem) error {
	return s.send(&asrContextAddMessage{Type: "context_add", Items: append([]ASRContextItem{}, items...)})
}

// ReplaceContext drops the items added before with AddContext or
// ReplaceContext, then adds items.
func (s *ASRRealtimeStream) ReplaceContext(items ...ASRContextItem) error {
	return s.send(&asrContextAddMessage{Type: "context_add", Items: append([]ASRContextItem{}, items...), ResetHistory: true})
}

// Configure changes settings during the session. The server answers with an
// ASRConfiguredEvent; if any value is invalid, nothing is applied and its OK
// is false.
func (s *ASRRealtimeStream) Configure(params *ASRConfigureParams) error {
	if params == nil {
		params = &ASRConfigureParams{}
	}
	return s.send(newASRConfigureMessage(params))
}

// Keepalive keeps an idle session open. It is rarely needed: the WebSocket
// pings the SDK sends (WebSocketOptions.PingInterval) count as activity too.
func (s *ASRRealtimeStream) Keepalive() error {
	return s.send(&asrSimpleMessage{Type: "keepalive"})
}

// asrControl is a control message on its way to sendLoop.
type asrControl struct {
	data   []byte
	result chan error // buffered: sendLoop never waits for the caller
}

var errASRSessionClosed = &WebSocketError{Message: "realtime session is closed"}

// send queues one control message behind the audio already taken from the
// channel, and waits until it is written.
func (s *ASRRealtimeStream) send(message interface{}) error {
	data, err := msgpack.Marshal(message)
	if err != nil {
		return fmt.Errorf("failed to marshal message: %w", err)
	}
	select {
	case <-s.done:
		return errASRSessionClosed
	default:
	}
	request := asrControl{data: data, result: make(chan error, 1)}
	select {
	case s.control <- request:
	case <-s.done:
		return errASRSessionClosed
	}
	select {
	case err := <-request.result:
		return err
	case <-s.done:
		// sendLoop may have written it just before the session ended.
		select {
		case err := <-request.result:
			return err
		default:
			return errASRSessionClosed
		}
	}
}

// write sends one data frame. Only sendLoop calls it.
func (s *ASRRealtimeStream) write(message interface{}) error {
	data, err := msgpack.Marshal(message)
	if err != nil {
		return fmt.Errorf("failed to marshal message: %w", err)
	}
	return s.writeFrame(data)
}

func (s *ASRRealtimeStream) writeFrame(data []byte) error {
	if err := s.conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
		return &WebSocketError{Message: "failed to send: " + err.Error(), Err: err}
	}
	return nil
}

// closeAtOnce closes c without waiting for the peer. On a TLS connection,
// tls.Conn.Close first writes a close_notify alert, with its own 5-second
// deadline, and would hold up the end of the session that long when the peer
// has stopped reading. The close frame has already been offered, so the TCP
// connection under the TLS one is closed directly; the TLS Close that follows
// then fails at once. Through an https:// proxy there are two TLS layers.
func closeAtOnce(c net.Conn) {
	for {
		t, ok := c.(*tls.Conn)
		if !ok {
			break
		}
		c = t.NetConn()
	}
	_ = c.Close()
}

// asrBeforeStartWait, if set, runs in StreamWebSocket just before it waits
// for session_started. Tests use it to let the session end first.
var asrBeforeStartWait func(*ASRRealtimeStream)

// asrAfterDone, if set, runs in end right after done is closed. Tests use it
// to look at a session at the moment it is marked as ended.
var asrAfterDone func(*ASRRealtimeStream)

// end ends the session with err (nil for a normal end) and closes the
// connection. Only the first call has an effect, and it alone decides what
// becomes of the events not yet delivered: with discard they are dropped, so
// that a consumer in Next, and a readLoop waiting for room in the buffer, are
// released at once. It reports whether this call ended the session.
//
// A call that comes second must not discard anything. The watch on ctx is
// released only after done is closed, so its callback can still arrive here
// after a normal end; the events of that session are still to be delivered.
func (s *ASRRealtimeStream) end(err error, discard bool) bool {
	won := false
	s.doneOnce.Do(func() {
		won = true
		// Close the connection before anything reports the end, so that a
		// caller who sees it (Done, Next returning false, Err) finds the
		// connection closed. A second call to end waits in doneOnce until
		// this one has returned.
		//
		// Best effort, and bounded: the peer may have stopped reading.
		_ = s.conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
			time.Now().Add(asrCloseFrameTimeout))
		// Unblocks a ReadMessage or WriteMessage in progress.
		closeAtOnce(s.conn.NetConn())
		_ = s.conn.Close()

		// The error and the discard become visible together, and before
		// done: once Err reports that ctx or a send ended the session, Next
		// hands out nothing more.
		s.mu.Lock()
		s.err = err
		if discard {
			s.discard()
		}
		stopWatchingCtx := s.stopWatchingCtx
		s.mu.Unlock()
		close(s.done)
		if asrAfterDone != nil {
			asrAfterDone(s)
		}
		if stopWatchingCtx != nil {
			stopWatchingCtx()
		}
	})
	return won
}

// discard drops the events not yet delivered.
func (s *ASRRealtimeStream) discard() {
	s.abortOnce.Do(func() { close(s.aborted) })
}

// finish ends the session as the server or the connection did: err is nil
// for a normal end. Events already received are still delivered.
func (s *ASRRealtimeStream) finish(err error) {
	s.end(err, false)
}

// ctxDone runs when ctx is done while it is watched.
func (s *ASRRealtimeStream) ctxDone(ctx context.Context) {
	s.abort(contextError(ctx))
}

// abort ends the session from this side (ctx, a failed startup) and drops
// the events not yet delivered. It does nothing, and drops nothing, if the
// session has already ended.
func (s *ASRRealtimeStream) abort(err error) {
	s.end(err, true)
}

// readLoop turns server messages into events until the session ends.
func (s *ASRRealtimeStream) readLoop(keys []string) {
	defer s.wg.Done()
	defer close(s.events)

	// lastError is the error that explains how the session ends: one the
	// server could not recover from, or server_restarting, which is followed
	// by close 1012. Other recoverable errors are delivered as events only:
	// the session survived them, so they do not explain a later close.
	var (
		lastError ASRErrorEvent // the caller can edit a delivered event
		fatal     bool          // lastError ends the session
	)
	for {
		messageType, data, err := s.conn.ReadMessage()
		if err != nil {
			s.finish(asrCloseError(err, lastError, fatal, keys))
			return
		}
		if messageType != websocket.BinaryMessage {
			continue
		}
		event, err := decodeASREvent(data)
		if err != nil {
			s.finish(&WebSocketError{Message: err.Error(), Err: err})
			return
		}
		if event == nil {
			continue // a message type this SDK does not know
		}
		if fatal {
			// The session is ending with lastError and nothing changes that:
			// not another error, not a session_done. What the server still
			// sends about the audio is delivered, though: at the duration
			// limit it commits the open turn on its way out.
			switch event.(type) {
			case *ASRErrorEvent, *ASRSessionDoneEvent, *ASRSessionStartedEvent:
				continue
			}
			if !s.deliver(event) {
				return
			}
			continue
		}

		switch e := event.(type) {
		case *ASRErrorEvent:
			if !e.Recoverable {
				// The session is over. Wait for the close frame, to report
				// its code along with the error, and for whatever the
				// server still commits before it.
				lastError = *e
				fatal = true
				s.fatal.Store(true)
				_ = s.conn.SetReadDeadline(time.Now().Add(asrFatalGrace))
				continue
			}
			if e.ErrorType == "server_restarting" {
				lastError = *e
				s.restarting.Store(true)
			}
		case *ASRSessionDoneEvent:
			// Close before handing out the last event, so that a caller who
			// stops at session_done does not leave the connection open.
			s.finish(nil)
			// The session is over and nothing watches ctx any more: leave
			// the event for Next rather than wait for room in the buffer,
			// which a consumer that stopped reading would never make.
			s.mu.Lock()
			s.last = event
			s.mu.Unlock()
			return
		case *ASRSessionStartedEvent:
			select {
			case <-s.started:
			default:
				// On its own goroutine: a log handler that blocks must not
				// hold the session, or its end, back.
				served, _ := e.Config["model"].(string)
				go warnIfOtherModel(s.model, served, e.SessionID, keys)
				close(s.started)
			}
		}

		if !s.deliver(event) {
			return
		}
	}
}

// deliver queues an event for Next and reports whether readLoop goes on. It
// blocks while the buffer is full: backpressure on the socket. Two things
// release it. If the unread events are dropped (Close, ctx), so is this one.
// If the session has ended otherwise (a failed send), the event is kept for
// Next like every event before it, in the place of session_done, which such
// a session will not get; readLoop has nothing more to read then.
func (s *ASRRealtimeStream) deliver(event ASREvent) bool {
	select {
	case s.events <- event:
		return true
	case <-s.aborted:
		return false
	case <-s.done:
		s.mu.Lock()
		s.last = event
		s.mu.Unlock()
		return false
	}
}

// contextError returns the error of a ctx that is done, or nil. It matches
// both ctx.Err() and context.Cause(ctx) with errors.Is, so that a caller can
// test for context.Canceled whether or not a cause was given.
func contextError(ctx context.Context) error {
	err := ctx.Err()
	if err == nil {
		return nil
	}
	// A context type of the caller's own can report Err with no cause: on
	// Go 1.22, Cause then returns its open parent's cause, nil.
	cause := context.Cause(ctx)
	if cause == nil {
		return err
	}
	if errors.Is(cause, err) {
		return cause
	}
	return fmt.Errorf("%w: %w", err, cause)
}

// startupError relates a failed dial or upgrade of either WebSocket stream to
// ctx. If ctx ended it, the result matches ctx.Err() and context.Cause(ctx)
// with errors.Is, and err stays reachable.
//
// The dialer reports a canceled upgrade as the I/O error of the connection
// that was closed for it. It also puts ctx's deadline on the connection, whose
// timer can fire before ctx's own: the upgrade then fails with a net timeout
// while ctx.Err() is still nil. A timeout at or after ctx's deadline is
// therefore ctx's deadline, whichever of the two reported it (dueContextError).
//
// ended reports whether ctx ended it; when it did not, the connection failed
// on its own, and err is returned as it is.
func startupError(ctx context.Context, err error) (ended bool, _ error) {
	ctxErr := contextError(ctx)
	if ctxErr == nil {
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			return false, err
		}
		if ctxErr = dueContextError(ctx); ctxErr == nil {
			return false, err
		}
	}
	if errors.Is(err, ctxErr) {
		return true, err
	}
	return true, fmt.Errorf("%w: %w", ctxErr, err)
}

// dueContextError is contextError for a startup step that the connection's
// deadline may have cut short: the deadline is ctx's, and its timer can fire
// before ctx's own. Once ctx's deadline has passed, it gives ctx a moment to
// be done, since only then does it have its cause (context.WithTimeoutCause),
// and reports context.DeadlineExceeded if it is still not done. Before the
// deadline it is contextError.
//
// A refused upgrade needs it too: gorilla drops the error of the read of the
// refusal's body, so a body cut short by the deadline looks like a whole
// refusal.
func dueContextError(ctx context.Context) error {
	if err := contextError(ctx); err != nil {
		return err
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Now().Before(deadline) {
		return nil
	}
	settle := time.NewTimer(ctxSettle)
	select {
	case <-ctx.Done():
	case <-settle.C:
	}
	settle.Stop()
	if err := contextError(ctx); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

// asrCloseError turns the error that ended reading into the session's error.
// It is never nil: a session ends well only with session_done, and readLoop
// has returned by then.
//
//   - The connection dropped, or failed: *WebSocketError. The WebSocket
//     library reports a connection that ended without a close frame as a
//     close with code 1006, which no server sends: that is a dropped
//     connection too, not a session the server closed.
//   - The server closed it, with any code: *ASRRealtimeError with that code,
//     and with the error message that explains it if one came first. That
//     includes 1000 before session_done: whatever was transcribed so far is
//     not the whole session.
//   - The server sent an error that ends the session: *ASRRealtimeError with
//     that error, and the close code if a close frame followed.
func asrCloseError(err error, lastError ASRErrorEvent, fatal bool, keys []string) error {
	var closeErr *websocket.CloseError
	closed := errors.As(err, &closeErr) && closeErr.Code != websocket.CloseAbnormalClosure
	if !closed && !fatal {
		return &WebSocketError{Message: "websocket connection lost: " + err.Error(), Err: err}
	}

	result := &ASRRealtimeError{
		ErrorType: maskKey(lastError.ErrorType, keys...),
		Code:      lastError.Code,
		RequestID: maskKey(lastError.RequestID, keys...),
	}
	if closed {
		result.CloseCode = closeErr.Code
		result.Message = maskKey(closeErr.Text, keys...)
	}
	if lastError.Message != "" {
		result.Message = maskKey(lastError.Message, keys...)
	}
	if result.Message == "" {
		if closed && closeErr.Code == websocket.CloseNormalClosure {
			result.Message = "connection closed before session_done"
		} else {
			result.Message = "websocket closed unexpectedly"
		}
	}
	return result
}

// sendLoop writes every data frame of the session: audio until the channel is
// closed, and control messages. It also sends pings, until the session ends.
// It does not watch ctx: it can be stuck in a write when ctx is canceled.
func (s *ASRRealtimeStream) sendLoop(audio <-chan []byte, pingInterval time.Duration) {
	defer s.wg.Done()
	// Done reports the end only once this loop has let go of audio: a chunk
	// the caller hands over after that stays in the channel. Every way out
	// of the loop is after done is closed; the wait only makes that order
	// explicit.
	defer func() {
		<-s.done
		close(s.letGo)
	}()

	var ping <-chan time.Time
	if pingInterval > 0 {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		ping = ticker.C
	}

	// control writes one control message and reports whether the session
	// goes on.
	control := func(request asrControl) bool {
		// A failed write is the caller's to see, and the end of the
		// session: nothing more can be written on this connection.
		err := s.writeFrame(request.data)
		request.result <- err
		if err != nil {
			s.sendFailed(err)
			return false
		}
		return true
	}

	for {
		// Once the session is over, take nothing more from the caller: the
		// select below picks at random among ready cases, and could take a
		// waiting chunk although done is closed. This holds whichever way the
		// session ended, also before StreamWebSocket returned.
		select {
		case <-s.done:
			return
		default:
		}

		// A control message that is waiting goes first. Left to the select
		// below, it would be chosen at random against waiting audio, and a
		// finalize could trail behind chunks of the next turn.
		select {
		case request := <-s.control:
			if !control(request) {
				return
			}
			continue
		default:
		}

		select {
		case <-s.done:
			return
		case <-ping:
			if err := s.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(pingInterval)); err != nil {
				s.sendFailed(&WebSocketError{Message: "failed to send ping: " + err.Error(), Err: err})
				return
			}
		case request := <-s.control:
			if !control(request) {
				return
			}
		case chunk, ok := <-audio:
			var err error
			switch {
			case !ok:
				audio = nil // a nil channel is never ready: audio is over
				err = s.write(&asrSimpleMessage{Type: "audio_done"})
			case len(chunk) > 0:
				err = s.write(&asrAudioMessage{Type: "audio", Data: chunk})
			}
			if err != nil {
				s.sendFailed(err)
				return
			}
		}
	}
}

// pong answers a ping from the server. It runs inside readLoop's
// ReadMessage. A pong that cannot be written is handled like any failed
// write, by sendFailed, without ending the read at once.
func (s *ASRRealtimeStream) pong(appData string) error {
	err := s.conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(asrPongTimeout))
	if err == nil || errors.Is(err, websocket.ErrCloseSent) {
		return nil
	}
	s.pongFailedOnce.Do(func() {
		s.wg.Add(1) // readLoop still counts, so Wait cannot have returned
		go func() {
			defer s.wg.Done()
			s.sendFailed(&WebSocketError{Message: "failed to send pong: " + err.Error(), Err: err})
		}()
	})
	return nil
}

// sendFailed ends the session after a failed write, of audio, a control
// message or a ping. A write usually fails because the server closed the
// connection, and readLoop then knows why: give it a moment to report that
// before reporting the write error itself. readLoop cannot be left to it
// alone: a connection can refuse writes while a read on it keeps waiting.
//
// If the server has already sent the error that ends the session, that is
// the result and readLoop reports it, within its own wait. And a failed
// write drops nothing: what the server sent before it is still delivered.
func (s *ASRRealtimeStream) sendFailed(err error) {
	timer := time.NewTimer(asrCloseGrace)
	defer timer.Stop()
	select {
	case <-s.done:
		return
	case <-timer.C:
	}
	if s.fatal.Load() {
		<-s.done
		return
	}
	if s.restarting.Load() {
		// The server is committing the open turn before it closes with
		// 1012. Give it as long as after a fatal error; readLoop then
		// reports server_restarting with the close code.
		_ = s.conn.SetReadDeadline(time.Now().Add(asrFatalGrace))
		<-s.done
		return
	}
	s.finish(err)
}

// warnIfOtherModel logs a warning when the session is served by another model
// than the one asked for. The API does not refuse a model name it does not
// know: it serves the session with transcribe-stream-1 and bills it as such,
// so a misspelled name would otherwise go unnoticed. The legacy name of
// transcribe-stream-1 is served by it on purpose.
func warnIfOtherModel(asked ASRModel, served, sessionID string, keys []string) {
	// As the server reads the header: without the spaces and tabs around it.
	asked = ASRModel(strings.Trim(string(asked), " \t"))
	if served == "" || served == string(asked) {
		return
	}
	if asked == asrModelStream1LegacyName && served == string(ASRModelTranscribeStream1) {
		return
	}
	slog.Warn("fishaudio: the realtime speech-to-text session is served by another model than the one asked for; check the spelling of ASRRealtimeParams.Model",
		slog.String("asked", string(asked)),
		slog.String("served", maskKey(served, keys...)),
		slog.String("session_id", maskKey(sessionID, keys...)),
	)
}
