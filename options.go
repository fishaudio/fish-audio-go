package fishaudio

import (
	"net/http"
	"time"
)

// ClientOption is a function that configures the Client.
type ClientOption func(*Client)

// WithAPIKey sets the API key for authentication.
func WithAPIKey(apiKey string) ClientOption {
	return func(c *Client) {
		c.apiKey = apiKey
	}
}

// WithBaseURL sets a custom base URL for the API.
func WithBaseURL(url string) ClientOption {
	return func(c *Client) {
		c.baseURL = url
	}
}

// WithHTTPClient sets the HTTP client the SDK uses for HTTP requests; the SDK
// never modifies it, and nil means the SDK's default client. If the client has
// no Timeout and WithTimeout is not given, the SDK uses a copy of it with
// DefaultTimeout (applied per wait to text to speech, see DefaultTimeout); a
// client with its own Timeout is used as given, and that Timeout also covers
// audio bodies. Whenever the SDK uses a copy (also with WithTimeout), it takes
// it in NewClient, so later changes to the client's fields do not reach the SDK,
// while the Transport and Jar values the copy holds stay shared.
//
// In the default case the SDK stops a text-to-speech request by canceling its
// context, so a custom Transport must honor the request's context; one that
// watches only the deprecated Request.Cancel is not stopped by the SDK.
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *Client) {
		c.httpClient = httpClient
	}
}

// WithTimeout sets the time limit for each HTTP request, including reading the
// response body, and wins over the Timeout of a client from WithHTTPClient in
// either order. WithTimeout(0) means no limit. Because the limit covers the
// body, an audio stream from TTS.Stream, TTS.Convert, TTS.StreamWithTimestamps
// or TTS.ConvertWithTimestamps that lasts longer is cut. Without WithTimeout (and without a client that has its own Timeout),
// text to speech has no total limit: each read of the audio must return
// within DefaultTimeout (see DefaultTimeout).
func WithTimeout(timeout time.Duration) ClientOption {
	return func(c *Client) {
		c.timeout = timeout
		c.timeoutSet = true
	}
}

// WithMaxRetries sets how many times a call that may be sent again is sent
// again, at most. A read may: Voices.List, Voices.Get, Account.GetCredits,
// Account.GetPackage, Account.GetBillingUsage, a read of client.Agents, or a
// GET sent with Client.Request, on an *APIConnectionError that is not a
// timeout, 408, 429 or 5xx. The two writes that carry an Idempotency-Key
// (Agents.Calls.Create, Agents.Campaigns.Create) may on the same, and also
// on a 409 whose reason is idempotency_key_conflict. Before a retry the
// SDK waits as the API asks (Retry-After, up to 60 seconds; a longer wait is
// returned as APIError.RetryAfter) or a short backoff, and a context that
// ends during the wait ends the call with ctx.Err(); a voice or account read
// whose deadline comes before the end of the wait returns the API's error at
// once instead. Otherwise the error is that of the last attempt. The default
// is 2; 0 turns it off. Other writes
// (such as Voices.Create, Voices.Update and Voices.Delete), Client.Request
// with another method, text to speech and speech to text are always sent
// once.
func WithMaxRetries(n int) ClientOption {
	return func(c *Client) {
		c.maxRetries = n
	}
}

// RequestOptions holds per-call overrides of client defaults. The methods of
// client.Agents take any number of them as their last arguments; a later one
// wins for each field it sets, and the maps are merged. The methods of TTS,
// ASR, Voices and Account do not take them.
type RequestOptions struct {
	// Timeout is the longest time one attempt of the call may take, until
	// the last byte of the response. Zero means the client's, or longer
	// for an operation that is known to be slow.
	Timeout time.Duration

	// AdditionalHeaders are extra headers to include in the request. A
	// User-Agent is appended to the SDK's own.
	AdditionalHeaders map[string]string

	// AdditionalQueryParams are extra query parameters to include, such as
	// one this version of the SDK does not have yet.
	AdditionalQueryParams map[string]string

	// AdditionalBodyParams are extra top-level fields of a JSON body, such
	// as one this version of the SDK does not have yet. A field of the same
	// name in the parameters is replaced; an absent Opt or a nil *Opt is
	// left out. Inside a map or struct value, encoding/json writes an
	// absent Opt as null (see Opt).
	AdditionalBodyParams map[string]any

	// MaxRetries is how many times this call is sent again, at most, if it
	// may be sent again at all; see WithMaxRetries.
	MaxRetries Opt[int]

	// IdempotencyKey identifies a request to Agents.Calls.Create or
	// Agents.Campaigns.Create, so that sending it again has no second
	// effect. By default the SDK makes one
	// per call and uses it on every attempt; pass a key you have stored if
	// your own code may run the call again. A blank key is refused, and so
	// is a key on any other operation of client.Agents. Client.Request
	// sends it as the Idempotency-Key header.
	IdempotencyKey Opt[string]
}

// WebSocketOptions configures WebSocket connections.
type WebSocketOptions struct {
	// PingTimeout is not used. DefaultWebSocketOptions sets it to 20
	// seconds.
	PingTimeout time.Duration

	// PingInterval is how often ASR.StreamWebSocket sends a WebSocket ping,
	// which the server counts as activity: the session stays open, and
	// billed, while the audio channel is idle. The first ping goes out after
	// one interval, so keep it well below 30 seconds. Zero or less sends no
	// pings, and the server closes a session after 30 idle seconds; that is
	// also what WebSocketOptions you build yourself get when you leave it
	// unset. DefaultWebSocketOptions sets it to 20 seconds. Text to speech
	// and Duplex do not use it.
	PingInterval time.Duration

	// MaxMessageSize is the largest message in bytes the SDK reads from the
	// server; it bounds each incoming message, not what the SDK sends. The
	// size is counted on the wire: a compressed message is measured before
	// it is decompressed.
	// Zero means the default (10 MiB). A negative value means no limit.
	MaxMessageSize int64

	// ReadBufferSize is the size of the read buffer.
	ReadBufferSize int

	// WriteBufferSize is the size of the write buffer.
	WriteBufferSize int

	// Header holds extra headers sent on the WebSocket handshake, for
	// example a W3C traceparent. It is copied when the connection is made.
	// Other headers are sent as given, with every value.
	//
	// Three names are handled differently, in any casing:
	//   - Authorization replaces the "Bearer <API key>" the client sends
	//     otherwise. Only the last value of the entry is sent, even when it
	//     is an empty string. An entry with no values is ignored. If the
	//     name appears in more than one casing, the entry whose key sorts
	//     last in byte order and has a value is used.
	//   - model is ignored: the model is the one the stream parameters
	//     choose.
	//   - User-Agent values are appended to the SDK's own User-Agent,
	//     separated by spaces, with keys in byte order.
	Header http.Header

	// AutoFlush is used by text to speech. When it is on, the SDK asks the
	// server to synthesize the text it holds (a flush, see Flush) once the
	// text channel has been quiet for 300 ms after text that ends a
	// sentence: after "! ? … 。 ！ ？", or a "." or "．" not after a digit, with
	// any closing quotes or brackets. It flushes once per pause, and not
	// after a number such as "3."; an abbreviation such as "Dr." just
	// before a pause counts as the end of a sentence.
	// Without it, the server keeps the last sentence until more text, a
	// Flush or the end of the text. nil means the default, which is on; set
	// it to a pointer to false to turn it off.
	AutoFlush *bool
}

// autoFlush returns the value of AutoFlush, with nil as the default.
func (o *WebSocketOptions) autoFlush() bool {
	if o.AutoFlush == nil {
		return autoFlushDefault
	}
	return *o.AutoFlush
}

// defaultMaxMessageSize is the default MaxMessageSize: 10 MiB, as audio
// chunks can be large.
const defaultMaxMessageSize = 10 * 1024 * 1024

// readLimit returns the limit to pass to websocket.Conn.SetReadLimit for
// MaxMessageSize: zero gives the default, a negative value gives 0 (no
// limit), and a positive value is used as it is.
func (o *WebSocketOptions) readLimit() int64 {
	switch {
	case o.MaxMessageSize == 0:
		return defaultMaxMessageSize
	case o.MaxMessageSize < 0:
		return 0
	default:
		return o.MaxMessageSize
	}
}

// DefaultWebSocketOptions returns WebSocketOptions with default values.
func DefaultWebSocketOptions() *WebSocketOptions {
	return &WebSocketOptions{
		PingTimeout:     20 * time.Second,
		PingInterval:    20 * time.Second,
		MaxMessageSize:  defaultMaxMessageSize,
		ReadBufferSize:  32 * 1024, // 32 KiB
		WriteBufferSize: 32 * 1024, // 32 KiB
	}
}
