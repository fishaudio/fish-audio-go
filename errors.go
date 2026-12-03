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

// maxMessage bounds, in bytes, the message shown for an API error.
const maxMessage = 300

// maxValidationEntries is how many validation entries the message names.
const maxValidationEntries = 3

// apiErrorMessage is the message shown for an API error. It is exactly one of:
//
//  1. the body's string "message" field, else its string "detail" field
//     (the first of the two that is not null, false, 0, "", [] or {});
//  2. for a list of validation entries in that field, or in "errors" when
//     neither is set, each entry's msg after its location ("page_size: Must
//     be at least 1"), the first few, then "(and N more)"; no other field of
//     an entry, which may echo the request, is shown;
//  3. for a body that is not JSON, valid UTF-8 and not declared in another
//     charset, the start of the body;
//  4. otherwise status, such as "400 Bad Request".
//
// A body that is declared JSON, or starts like JSON, and does not parse whole
// into one of the shapes above gets status: it may be cut short, and its
// other fields may echo the request. The result is cut to maxMessage bytes
// and has control characters escaped.
func apiErrorMessage(status, body string, header http.Header) string {
	mediaType, params, _ := mime.ParseMediaType(header.Get("Content-Type"))
	text := strings.TrimLeft(strings.TrimPrefix(body, "\uFEFF"), " \t\r\n")
	if mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") ||
		strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(text), &fields) == nil {
			if reason := jsonReason(fields); reason != "" {
				return displayText(reason)
			}
		}
		return status
	}
	switch strings.ToLower(params["charset"]) {
	case "", "utf-8", "utf8", "us-ascii":
		if text = strings.TrimSpace(text); text != "" && utf8.ValidString(text) {
			return displayText(text)
		}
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

// validationReason names the first entries of a list of validation entries,
// each as its msg after its location, and how many more there are. It is ""
// unless raw is a non-empty list whose entries all have a string msg.
func validationReason(raw json.RawMessage) string {
	var entries []struct {
		Loc json.RawMessage `json:"loc"`
		Msg *string         `json:"msg"`
	}
	if json.Unmarshal(raw, &entries) != nil || len(entries) == 0 {
		return ""
	}
	reasons := make([]string, 0, maxValidationEntries)
	for i, entry := range entries {
		if entry.Msg == nil {
			return ""
		}
		if i < maxValidationEntries {
			reasons = append(reasons, locationPrefix(entry.Loc)+*entry.Msg)
		}
	}
	reason := strings.Join(reasons, "; ")
	if more := len(entries) - len(reasons); more > 0 {
		reason += fmt.Sprintf(" (and %d more)", more)
	}
	return reason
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

// displayText is s on one line, in one pass that stops once the result is
// full: control characters are escaped (a newline as \n), and the text is cut
// on a rune boundary to at most maxMessage bytes, followed by an ellipsis.
// s must be valid UTF-8.
func displayText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		piece := s[i : i+size]
		i += size
		switch {
		case r == '\n':
			piece = `\n`
		case r == '\r':
			piece = `\r`
		case r == '\t':
			piece = `\t`
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			piece = fmt.Sprintf(`\u%04x`, r)
		}
		if b.Len()+len(piece) > maxMessage {
			b.WriteString("…")
			break
		}
		b.WriteString(piece)
	}
	return b.String()
}

// newAPIError creates the appropriate error type based on status code. Its
// Message is the API's reason (apiErrorMessage); Body is the body as received.
func newAPIError(statusCode int, status, body string, header http.Header) error {
	base := &APIError{
		StatusCode: statusCode,
		Message:    apiErrorMessage(status, body, header),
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
