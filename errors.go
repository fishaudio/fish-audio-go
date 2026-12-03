package fishaudio

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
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

// maxDiagnosticBody is the largest body the SDK reads a message from. The
// API's error bodies are a few hundred bytes, and its largest diagnostics
// (such as a decoder's log) a few tens of kilobytes; a body past 1 MiB is not
// one of them, and reading it would add a second large workload to a failed
// request. Body still holds all of it.
const maxDiagnosticBody = 1 << 20

// apiErrorMessage is the message shown for an API error, by the same rule as
// the Python SDK:
//
//  1. A body larger than maxDiagnosticBody, in a declared charset other than
//     UTF-8 or US-ASCII, or not valid UTF-8, gives the status.
//  2. A JSON body (declared application/json or +json, or starting like a
//     JSON value after whitespace and an optional BOM) gives the first
//     non-blank string among its "message", "detail" and "code" fields; else the
//     validation entries of a top-level array, or of "message", "detail" or
//     "errors", the first that has some; else the status. A validation entry
//     is shown as its msg after its location ("page_size: Must be at least
//     1"), the first few, then "(and N more)"; its other fields, which may
//     echo the request, are never shown. JSON never gives a text excerpt.
//  3. Any other body gives its text, or the status if it is blank.
//
// The status is the response's reason phrase, else the standard text for
// statusCode, else "Error". Whatever is chosen is cut to maxMessage bytes and
// has control characters escaped. Building the message never panics: on any
// internal failure it is the status.
func apiErrorMessage(statusCode int, status, body string, header http.Header) string {
	reason := statusReason(statusCode, status)
	return displayText(orFallback(reason, func() string {
		return selectMessage(reason, body, header)
	}))
}

// orFallback is f's result, or fallback if f panics.
func orFallback(fallback string, f func() string) (s string) {
	defer func() {
		if recover() != nil {
			s = fallback
		}
	}()
	return f()
}

func selectMessage(reason, body string, header http.Header) string {
	mediaType, params, _ := mime.ParseMediaType(header.Get("Content-Type"))
	switch strings.ToLower(params["charset"]) {
	case "", "utf-8", "utf8", "us-ascii":
	default:
		return reason
	}
	if len(body) > maxDiagnosticBody || !utf8.ValidString(body) {
		return reason
	}
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(body), "\uFEFF"))
	if !isJSONBody(mediaType, text) {
		if text == "" {
			return reason
		}
		return text
	}
	if found := jsonReason(text); found != "" {
		return found
	}
	return reason
}

// statusReason is the reason phrase of status ("400 Bad Request" gives "Bad
// Request"), else the standard text for code, else "Error".
func statusReason(code int, status string) string {
	reason := strings.TrimSpace(strings.TrimPrefix(status, strconv.Itoa(code)))
	if reason == "" {
		reason = http.StatusText(code)
	}
	if reason == "" {
		reason = "Error"
	}
	return reason
}

// isJSONBody reports whether a body is JSON: declared so, or text (trimmed,
// without BOM) that starts like a JSON value.
func isJSONBody(mediaType, text string) bool {
	if mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") {
		return true
	}
	switch text {
	case "true", "false", "null":
		return true
	}
	if text == "" {
		return false
	}
	c := text[0]
	return c == '{' || c == '[' || c == '"' || c == '-' || ('0' <= c && c <= '9')
}

// jsonReason is the reason in a JSON body, or "" when it has none to show.
// Only the fields it reads are decoded.
func jsonReason(text string) string {
	switch {
	case strings.HasPrefix(text, "["):
		if b := []byte(text); json.Valid(b) {
			return validationReason(b)
		}
		return ""
	case !strings.HasPrefix(text, "{"):
		return ""
	}
	var fields struct {
		Message json.RawMessage `json:"message"`
		Detail  json.RawMessage `json:"detail"`
		Code    json.RawMessage `json:"code"`
		Errors  json.RawMessage `json:"errors"`
	}
	if json.Unmarshal([]byte(text), &fields) != nil {
		return ""
	}
	for _, raw := range []json.RawMessage{fields.Message, fields.Detail, fields.Code} {
		var value string
		if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &value) == nil && strings.TrimSpace(value) != "" {
			return value
		}
	}
	for _, raw := range []json.RawMessage{fields.Message, fields.Detail, fields.Errors} {
		if len(raw) > 0 && raw[0] == '[' {
			if found := validationReason(raw); found != "" {
				return found
			}
		}
	}
	return ""
}

// validationReason names the first entries of a list of validation entries
// that have a string msg, each after its location, then how many entries
// follow them. Entries after the ones shown are counted, not decoded. It is
// "" when no entry has a string msg, or raw is not a list.
//
// raw must be a valid JSON array, so the only errors Decode can return are
// type errors: an element that is not an entry with a string msg.
func validationReason(raw []byte) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	_, _ = dec.Token() // the opening '['
	reasons := make([]string, 0, maxValidationEntries)
	more := 0
	for dec.More() {
		if len(reasons) == maxValidationEntries {
			var skip struct{}
			_ = dec.Decode(&skip) // reads the element whatever its type
			more++
			continue
		}
		var entry struct {
			Loc json.RawMessage `json:"loc"`
			Msg *string         `json:"msg"`
		}
		if dec.Decode(&entry) != nil {
			continue // not an entry with a string msg
		}
		if entry.Msg != nil && strings.TrimSpace(*entry.Msg) != "" {
			reasons = append(reasons, locationPrefix(entry.Loc)+*entry.Msg)
		}
	}
	if len(reasons) == 0 {
		return ""
	}
	reason := strings.Join(reasons, "; ")
	if more > 0 {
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

// displayText is s on one line, in one pass that stops once the result is
// full: control characters and the line and paragraph separators U+2028 and
// U+2029 are escaped (a newline as \n), and the text is cut on a rune
// boundary to at most maxMessage bytes, followed by an ellipsis. Bytes that
// are not valid UTF-8 are escaped too.
func displayText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		piece := s[i : i+size]
		switch {
		case r == '\n':
			piece = `\n`
		case r == '\r':
			piece = `\r`
		case r == '\t':
			piece = `\t`
		case r == utf8.RuneError && size == 1:
			piece = fmt.Sprintf(`\x%02x`, s[i])
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029:
			piece = fmt.Sprintf(`\u%04x`, r)
		}
		i += size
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
		Message:    apiErrorMessage(statusCode, status, body, header),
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
