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

// WithHTTPClient sets the HTTP client the SDK uses for HTTP requests.
//
// The client is used as given, including its Timeout. A client with Timeout 0
// has no time limit, as in net/http; the SDK does not apply DefaultTimeout to it.
// If WithTimeout is also given, in either order, the SDK uses a copy of the
// client with that timeout: httpClient itself is not modified, and the copy
// shares its Transport and Jar. A nil httpClient means the SDK's default client.
// WebSocket connections do not use this client.
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *Client) {
		c.httpClient = httpClient
	}
}

// WithTimeout sets the time limit for each HTTP request, including reading the
// response body. Zero means no limit. Without WithTimeout, the SDK's default
// client uses DefaultTimeout and a client from WithHTTPClient keeps its own
// Timeout.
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
