package fishaudio

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"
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

// maxReasonExcerpt bounds, in bytes, the part of an error body shown when
// the body has no reason the SDK can read.
const maxReasonExcerpt = 300

// apiErrorMessage is the reason shown for an API error. If body is a JSON
// object, it is its "message" field, else its "detail" field (the first that
// is not null, false, 0, "", [] or {}), when that field is a string. When it
// is a list of validation entries, each with a string "msg", it is each
// entry's msg, after the entry's location when that is a list of strings and
// numbers ("page_size: Must be at least 1"), joined by "; "; no other field
// of an entry is shown. The "errors" field is read the same way when neither
// "message" nor "detail" is set. Other JSON gives status (such as "400 Bad
// Request"), since its other fields may echo the request. A body that is not
// JSON gives its start, at most maxReasonExcerpt bytes, or status when it is
// empty. The result is valid UTF-8.
func apiErrorMessage(status, body string, header http.Header) string {
	text := displayText(body, header)
	if json.Valid([]byte(text)) {
		// JSON fields other than the reason may echo the request: show none.
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(text), &fields) == nil {
			if reason := jsonReason(fields); reason != "" {
				return reason
			}
		}
		return status
	}
	if excerpt := excerpt(text); excerpt != "" {
		return excerpt
	}
	return status
}

// jsonReason is the reason in the fields of a JSON error body, or "" when
// they hold none the SDK can show.
func jsonReason(fields map[string]json.RawMessage) string {
	for _, name := range []string{"message", "detail"} {
		raw := fields[name]
		if isEmptyJSON(raw) {
			continue
		}
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return text
		}
		return validationReason(raw)
	}
	return validationReason(fields["errors"])
}

// validationReason joins the msg of each entry of a list of validation
// entries, each after its location. It is "" unless raw is a non-empty list
// whose entries all have a string msg.
func validationReason(raw json.RawMessage) string {
	var entries []struct {
		Loc json.RawMessage `json:"loc"`
		Msg *string         `json:"msg"`
	}
	if json.Unmarshal(raw, &entries) != nil || len(entries) == 0 {
		return ""
	}
	reasons := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Msg == nil {
			return ""
		}
		reasons = append(reasons, locationPrefix(entry.Loc)+*entry.Msg)
	}
	return strings.Join(reasons, "; ")
}

// locationPrefix is "a.b: " for the location ["a", "b"], and "" unless the
// location is a non-empty list of strings and numbers.
func locationPrefix(raw json.RawMessage) string {
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
		return ""
	}
	names := make([]string, len(parts))
	for i, part := range parts {
		var name string
		var number json.Number
		switch {
		case json.Unmarshal(part, &name) == nil:
		case json.Unmarshal(part, &number) == nil:
			name = number.String()
		default:
			return ""
		}
		names[i] = name
	}
	return strings.Join(names, ".") + ": "
}

// isEmptyJSON reports whether raw is absent or is null, false, 0, "", [] or
// {}: the values the Python SDK skips. It reads raw without decoding it, so a
// number too large for a float64 still counts as set.
func isEmptyJSON(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return true
	}
	switch string(raw) {
	case "null", "false", `""`:
		return true
	}
	switch c := raw[0]; {
	case c == '[' || c == '{':
		return len(bytes.TrimSpace(raw[1:len(raw)-1])) == 0
	case c == '-' || ('0' <= c && c <= '9'):
		mantissa, _, _ := strings.Cut(strings.ToLower(string(raw)), "e")
		return strings.Trim(mantissa, "-0.") == ""
	}
	return false
}

// displayText is body as valid UTF-8: decoded from Latin-1 when the
// Content-Type says so, with any other invalid bytes replaced by U+FFFD.
func displayText(body string, header http.Header) string {
	if utf8.ValidString(body) {
		return body
	}
	if _, params, err := mime.ParseMediaType(header.Get("Content-Type")); err == nil {
		switch strings.ToLower(params["charset"]) {
		case "iso-8859-1", "latin1", "latin-1", "us-ascii":
			runes := make([]rune, len(body))
			for i := 0; i < len(body); i++ {
				runes[i] = rune(body[i])
			}
			return string(runes)
		}
	}
	return strings.ToValidUTF8(body, "\uFFFD")
}

// excerpt is text on one line, cut on a rune boundary to at most
// maxReasonExcerpt bytes and an ellipsis.
func excerpt(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= maxReasonExcerpt {
		return text
	}
	cut := maxReasonExcerpt
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// handshakeBodyLimit is how many bytes of a refused WebSocket handshake's
// body the gorilla/websocket dialer keeps.
const handshakeBodyLimit = 1024

// newHandshakeAPIError is newAPIError for a refused WebSocket handshake,
// whose body the dialer may have cut at handshakeBodyLimit bytes. A body
// that may be incomplete is not shown: the message is a string "message"
// field read from the start of a JSON body, or else the HTTP status. Body
// holds the bytes received.
func newHandshakeAPIError(resp *http.Response, body []byte) error {
	if len(body) < handshakeBodyLimit || resp.ContentLength == int64(len(body)) || json.Valid(body) {
		return newAPIError(resp.StatusCode, resp.Status, string(body), resp.Header)
	}
	message := prefixMessage(body)
	if message == "" {
		message = resp.Status
	}
	return apiErrorFor(resp.StatusCode, message, string(body), resp.Header)
}

// prefixMessage is the "message" field of the JSON object that body starts
// with, when the field is a non-empty string and is read whole before body
// ends; otherwise "". Only "message" is read, since a "detail" field counts
// only if no "message" follows, which a cut body cannot tell.
func prefixMessage(body []byte) string {
	dec := json.NewDecoder(bytes.NewReader(body))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return ""
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return ""
		}
		if key != "message" {
			continue
		}
		var text string
		if json.Unmarshal(value, &text) != nil {
			return ""
		}
		return text
	}
	return ""
}

// newAPIError creates the appropriate error type based on status code. Its
// Message is the API's reason (apiErrorMessage).
func newAPIError(statusCode int, status, body string, header http.Header) error {
	return apiErrorFor(statusCode, apiErrorMessage(status, body, header), body, header)
}

// apiErrorFor creates the error type for statusCode with the given Message.
func apiErrorFor(statusCode int, message, body string, header http.Header) error {
	base := &APIError{
		StatusCode: statusCode,
		Message:    message,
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
