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
// DefaultTimeout. Whenever the SDK uses a copy (also with WithTimeout), it takes
// it in NewClient, so later changes to the client's fields do not reach the SDK,
// while the Transport and Jar values the copy holds stay shared.
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *Client) {
		c.httpClient = httpClient
	}
}

// WithTimeout sets the time limit for each HTTP request, including reading the
// response body, and wins over the Timeout of a client from WithHTTPClient in
// either order. WithTimeout(0) means no limit.
func WithTimeout(timeout time.Duration) ClientOption {
	return func(c *Client) {
		c.timeout = timeout
		c.timeoutSet = true
	}
}

// RequestOptions allows per-request overrides of client defaults.
type RequestOptions struct {
	// Timeout overrides the client's default timeout.
	Timeout time.Duration

	// AdditionalHeaders are extra headers to include in the request.
	AdditionalHeaders map[string]string

	// AdditionalQueryParams are extra query parameters to include.
	AdditionalQueryParams map[string]string
}

// WebSocketOptions configures WebSocket connections.
type WebSocketOptions struct {
	// PingTimeout is the maximum delay to wait for a pong response.
	// Default: 20 seconds.
	PingTimeout time.Duration

	// PingInterval is the interval for sending ping messages.
	// Default: 20 seconds.
	PingInterval time.Duration

	// MaxMessageSize is the maximum message size in bytes.
	// Default: 10 MiB.
	MaxMessageSize int64

	// ReadBufferSize is the size of the read buffer.
	ReadBufferSize int

	// WriteBufferSize is the size of the write buffer.
	WriteBufferSize int

	// Header holds extra headers sent on the WebSocket handshake, for
	// example a W3C traceparent. It is copied when the connection is made.
	// An Authorization, in any casing, replaces the API key, as
	// RequestOptions.AdditionalHeaders does on an HTTP call. A model entry is
	// ignored: the model is the one the stream parameters choose. A
	// User-Agent, in any casing, is appended to the SDK's own.
	Header http.Header
}

// DefaultWebSocketOptions returns WebSocketOptions with default values.
func DefaultWebSocketOptions() *WebSocketOptions {
	return &WebSocketOptions{
		PingTimeout:     20 * time.Second,
		PingInterval:    20 * time.Second,
		MaxMessageSize:  10 * 1024 * 1024, // 10 MiB - audio chunks can be large
		ReadBufferSize:  32 * 1024,        // 32 KiB
		WriteBufferSize: 32 * 1024,        // 32 KiB
	}
}
