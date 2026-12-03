package fishaudio

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// FishAudioError is the base interface for all Fish Audio SDK errors.
type FishAudioError interface {
	error
	IsFishAudioError()
}

// APIError is raised when the API returns an error response.
type APIError struct {
	StatusCode int
	Message    string
	Body       string
	// Header holds the headers of the error response.
	Header http.Header `json:"-"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
}

func (e *APIError) IsFishAudioError() {}

// AuthenticationError is raised when authentication fails (401).
type AuthenticationError struct {
	*APIError
}

// Unwrap lets errors.As match the embedded *APIError.
func (e *AuthenticationError) Unwrap() error {
	if e.APIError == nil {
		return nil
	}
	return e.APIError
}

// PermissionError is raised when permission is denied (403).
type PermissionError struct {
	*APIError
}

// Unwrap lets errors.As match the embedded *APIError.
func (e *PermissionError) Unwrap() error {
	if e.APIError == nil {
		return nil
	}
	return e.APIError
}

// NotFoundError is raised when a resource is not found (404).
type NotFoundError struct {
	*APIError
}

// Unwrap lets errors.As match the embedded *APIError.
func (e *NotFoundError) Unwrap() error {
	if e.APIError == nil {
		return nil
	}
	return e.APIError
}

// RateLimitError is raised when rate limit is exceeded (429).
type RateLimitError struct {
	*APIError
}

// Unwrap lets errors.As match the embedded *APIError.
func (e *RateLimitError) Unwrap() error {
	if e.APIError == nil {
		return nil
	}
	return e.APIError
}

// ValidationError is raised when request validation fails (422).
type ValidationError struct {
	*APIError
}

// Unwrap lets errors.As match the embedded *APIError.
func (e *ValidationError) Unwrap() error {
	if e.APIError == nil {
		return nil
	}
	return e.APIError
}

// ServerError is raised when the server encounters an error (5xx).
type ServerError struct {
	*APIError
}

// Unwrap lets errors.As match the embedded *APIError.
func (e *ServerError) Unwrap() error {
	if e.APIError == nil {
		return nil
	}
	return e.APIError
}

// WebSocketError is a WebSocket failure.
//
// On a TTS WebSocket stream it is the error of a stream that the server ended
// with an error. For a server "error" message, Message is the message's text,
// or a text of the SDK's own when it has none; for a "finish" message with the
// reason "error" it is always the SDK's own text. A TTS stream can also fail
// with the error of the connection or of a send, which are not
// WebSocketErrors, so check for any non-nil error.
//
// On a realtime speech-to-text session it is a failure on the SDK's side of
// the connection: the dial, a send, a ping or pong, a lost connection, a
// message that cannot be decoded, or a send after the session ended. Err is
// the underlying error, if any. An error the server reports, or a close by
// the server before session_done, is an ASRRealtimeError.
type WebSocketError struct {
	Message string
	// Err is the underlying error, if any.
	Err error
}

func (e *WebSocketError) Error() string {
	return e.Message
}

// Unwrap returns the underlying error, if any.
func (e *WebSocketError) Unwrap() error { return e.Err }

func (e *WebSocketError) IsFishAudioError() {}

// ASRRealtimeError is returned when the server ends a realtime speech-to-text
// session abnormally: with an error it could not recover from, after
// server_restarting, or by closing the WebSocket before session_done, with any
// close code, 1000 included.
type ASRRealtimeError struct {
	// Message is a short English description, for humans.
	Message string
	// ErrorType is the server's error type, such as "invalid_config",
	// "idle_timeout" or "server_restarting". Empty when the connection closed
	// without an error message.
	ErrorType string
	// Code is the HTTP-style status of the server's error message, or 0.
	Code int
	// RequestID identifies the session to Fish Audio support.
	RequestID string
	// CloseCode is the WebSocket close code, such as 4400 or 1012, or 0 when
	// the connection did not close with one.
	CloseCode int
}

func (e *ASRRealtimeError) Error() string {
	msg := "realtime ASR session failed"
	if e.ErrorType != "" {
		msg += " (" + e.ErrorType + ")"
	}
	if e.Message != "" {
		msg += ": " + e.Message
	}
	if e.CloseCode != 0 {
		msg += fmt.Sprintf(" [close code %d]", e.CloseCode)
	}
	return msg
}

func (e *ASRRealtimeError) IsFishAudioError() {}

// apiErrorMessage is an API error's message, by the same rule as the Python
// SDK: if body is a JSON object with a non-empty "message" field, that field;
// otherwise its non-empty "detail" field. A field that is not a string is
// given as its JSON text. In every other case it is the body text, or status
// (such as "400 Bad Request") when the body is empty.
func apiErrorMessage(status, body string) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &fields) == nil {
		for _, name := range []string{"message", "detail"} {
			raw, ok := fields[name]
			if !ok {
				continue
			}
			var value any
			if json.Unmarshal(raw, &value) != nil || isEmptyJSON(value) {
				continue
			}
			if text, ok := value.(string); ok {
				return text
			}
			var compact bytes.Buffer
			if json.Compact(&compact, raw) == nil {
				return compact.String()
			}
		}
	}
	if body != "" {
		return body
	}
	return status
}

// isEmptyJSON reports whether a decoded JSON value is null, false, 0, "",
// [] or {}: the values the Python SDK skips.
func isEmptyJSON(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case bool:
		return !v
	case float64:
		return v == 0
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// newAPIError creates the appropriate error type based on status code. Its
// Message is the API's own message when the body has one (apiErrorMessage).
func newAPIError(statusCode int, status, body string, header http.Header) error {
	base := &APIError{
		StatusCode: statusCode,
		Message:    apiErrorMessage(status, body),
		Body:       body,
		Header:     header,
	}

	switch statusCode {
	case 401:
		return &AuthenticationError{APIError: base}
	case 403:
		return &PermissionError{APIError: base}
	case 404:
		return &NotFoundError{APIError: base}
	case 422:
		return &ValidationError{APIError: base}
	case 429:
		return &RateLimitError{APIError: base}
	default:
		if statusCode >= 500 {
			return &ServerError{APIError: base}
		}
		return base
	}
}

// refusedHandshakeError is returned when the server answers a WebSocket
// handshake with an HTTP error. It unwraps like the dial error returned
// before, and its text starts as that error's did, followed by the API
// error's; errors.As and errors.Is also find the API error built from the
// response.
type refusedHandshakeError struct {
	dial error
	api  error
}

func (e *refusedHandshakeError) Error() string {
	return "websocket dial failed: " + e.dial.Error() + ": " + e.api.Error()
}

func (e *refusedHandshakeError) Unwrap() error {
	return e.dial
}

func (e *refusedHandshakeError) As(target any) bool {
	return errors.As(e.api, target)
}

func (e *refusedHandshakeError) Is(target error) bool {
	return errors.Is(e.api, target)
}
