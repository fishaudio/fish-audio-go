package fishaudio

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// FishAudioError marks the error types of the SDK: *APIError and the typed
// errors that wrap it, *APIConnectionError, *WebSocketError, *ASRRealtimeError,
// *BatchTimeoutError, the errors of client.Agents's own checks of a call,
// and input errors for invalid header names or values on any service.
// Match it with errors.As. Not every error a call returns is one: an ended
// context of the caller's, some checks of a call's arguments, and some
// failures while a response that has arrived is read come without it, so
// check err != nil to catch every failure.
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
	// Reason is the machine-readable cause the API gives, such as
	// "agent_not_published" or "idempotency_key_conflict": the body's
	// "reason", else its "code". Empty when the body has neither.
	Reason string `json:"-"`
	// Errors lists the fields that failed validation, from a 422 body: the
	// entries that are objects with a field or a message.
	Errors []FieldError `json:"-"`
	// RetryAfter is how long the API asks the caller to wait before sending
	// again, from the Retry-After header or the body's "retry_after";
	// absent when it asks for nothing.
	RetryAfter Opt[time.Duration] `json:"-"`
	// RequestID identifies the request to Fish Audio support: the
	// x-request-id header, else the body's "request_id".
	RequestID string `json:"-"`
	// TraceID is the x-fish-trace-id header, which speech and transcription
	// requests have. Include it when you contact support. Empty when the
	// response has none of at most 128 printable ASCII characters without a
	// space; Header has what was sent. For an error status or a redirect of
	// client.Agents, Auth.Tokens.Create and Client.Request it is also empty
	// when it contains the API key.
	TraceID string `json:"-"`
	// ErrorCode is the API's machine-readable code, such as
	// "invalid_api_key" or "invalid_audio": the x-fish-error-code header,
	// else the body's "reason", else its "code". Empty when the response has
	// none of them. Only a short plain token (at most 64 letters, digits and
	// "_.:-") counts; Reason and Header have what was sent. The body is
	// searched up to 64 KiB, and in a refused WebSocket handshake only when it
	// is under 1,024 bytes and its Content-Length shows that it was received
	// whole. An error without a Body has the header's code only. For an error
	// status or a redirect of client.Agents, Auth.Tokens.Create and
	// Client.Request it is also empty when it contains the API key.
	ErrorCode string `json:"-"`
}

// FieldError is one field that failed validation, in the API's 422 body.
type FieldError struct {
	Field string `json:"field"`
	// In is where the field was sent, such as "query" or "body".
	In      string `json:"in"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
}

func (e *APIError) IsFishAudioError() {}

// BadRequestError is raised when the API refuses the request as invalid
// (400), such as a parameter value it does not accept.
type BadRequestError struct {
	*APIError
}

// Unwrap lets errors.As match the embedded *APIError.
func (e *BadRequestError) Unwrap() error {
	if e.APIError == nil {
		return nil
	}
	return e.APIError
}

// PaymentRequiredError is raised when the account has not enough API credit
// for the request, or the API key reached its spend limit (402).
type PaymentRequiredError struct {
	*APIError
}

// Unwrap lets errors.As match the embedded *APIError.
func (e *PaymentRequiredError) Unwrap() error {
	if e.APIError == nil {
		return nil
	}
	return e.APIError
}

// ConflictError is raised when the request conflicts with the state of a
// resource (409), such as a session for an agent that is not published, or a
// call whose idempotency key belongs to a request still in progress. Reason
// says which, when the API sends one: agent_not_published for a call. For a
// session it sends none: Reason is empty, and Message is "Agent has no
// published version".
type ConflictError struct {
	*APIError
}

// Unwrap lets errors.As match the embedded *APIError.
func (e *ConflictError) Unwrap() error {
	if e.APIError == nil {
		return nil
	}
	return e.APIError
}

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

// WebSocketError is a WebSocket failure. A header name or value that is
// invalid, such as a value with a line break inside it, is not one: every
// stream returns it before the handshake as an input error, which matches
// FishAudioError but not *WebSocketError.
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
// the underlying error, if any; for a dial that failed on its own, not by the
// end of the context, Err is an *APIConnectionError around the dial's error. An
// error the server reports, or a close by the server before session_done, is
// an ASRRealtimeError.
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

const (
	// maxMessage bounds, in characters (Unicode code points), the message
	// shown for an API error, the ellipsis of a cut message included. Body
	// keeps the whole response body.
	maxMessage = 300
	// maxLocation bounds, in characters, the location shown in a
	// validation entry, so a long field name never hides the reason.
	maxLocation = 100
	// maxMediaType bounds the length of a Content-Type value that may
	// declare readable text; real values are far shorter.
	maxMediaType = 256
	// maxParsed bounds the body read as JSON for the message. The API's
	// error bodies are a few hundred bytes, and a validation error that
	// echoes a long text in its "input" is some tens of KB; a larger body
	// gives the status text, so the work for a message stays small.
	maxParsed = 64 << 10
)

// apiErrorMessage is the message shown for an API error, exactly one of:
//
//  1. from a body of at most maxParsed bytes that parses as JSON (UTF-8,
//     after one optional byte order mark), the first of these that is a
//     string with something besides whitespace, trimmed: "message";
//     "detail"; validation entries (the body itself when it is a list, else
//     the list in "message", "detail" or "errors", the first that shows
//     something); "detail"."message"; "detail"."code"; "error"; "code".
//     Keys match exactly, case included. Of a validation entry only "loc"
//     and "msg" are read, as "loc: msg", the parts of loc joined with "."
//     and numbers as sent (a location over maxLocation characters keeps its
//     end): its "input", which holds what the caller sent, is never shown.
//     Entries are shown while they fit, then counted: "(and N more)";
//  2. for any other body, its trimmed text, if the response has exactly one
//     Content-Type value, which mime.ParseMediaType accepts, of at most
//     maxMediaType bytes, with the type text/plain or text/html (such as a
//     proxy's HTML page). The charset must be UTF-8, or ASCII-compatible
//     with an ASCII body; the body must be valid UTF-8, without NUL
//     characters or a byte order mark past its start; and once trimmed it
//     must not start with "{", "[" or a quote, nor be a JSON value (a
//     number, true, false, null), as it may be JSON, whole or cut;
//  3. else the status phrase: the reason the server sent, else the
//     standard text for statusCode, else "Error".
//
// mayBeCut says the body may be only the start of the response's body, as
// for a refused WebSocket handshake: an incomplete last UTF-8 character of
// its text is dropped. A cut body does not parse as JSON unless it is
// complete.
//
// The message is one line of at most maxMessage characters: control
// characters, U+2028 and U+2029 are escaped, and a cut message ends with an
// ellipsis.
func apiErrorMessage(statusCode int, status, body string, header http.Header, mayBeCut bool) string {
	if len(body) <= maxParsed {
		data := []byte(strings.TrimPrefix(body, "\xef\xbb\xbf"))
		if utf8.Valid(data) && json.Valid(data) {
			if message := knownField(data); message != "" {
				return message
			}
			return fit(statusReason(statusCode, status))
		}
	}
	if text, ok := readableText(body, header, mayBeCut); ok {
		return fit(text)
	}
	return fit(statusReason(statusCode, status))
}

// statusReason is the reason phrase in status ("400 Bad Request" gives "Bad
// Request"); else the standard text for code; else "Error".
func statusReason(code int, status string) string {
	if reason := strip(strings.TrimPrefix(status, strconv.Itoa(code))); reason != "" {
		return reason
	}
	if reason := http.StatusText(code); reason != "" {
		return reason
	}
	return "Error"
}

// asciiCharsets read ASCII as ASCII: a body in one of them is shown only if
// it is ASCII, as Go does not decode other bytes.
var asciiCharsets = map[string]bool{"us-ascii": true, "ascii": true, "iso-8859-1": true, "iso8859-1": true,
	"latin-1": true, "latin1": true, "windows-1252": true, "cp1252": true}

// readableText is the text of a body that is not read as JSON, to show, if
// it may be shown (rule 2). cut drops an incomplete last character.
func readableText(body string, header http.Header, cut bool) (string, bool) {
	values := header.Values("Content-Type")
	if len(values) != 1 || len(strings.Trim(values[0], " \t")) > maxMediaType {
		return "", false
	}
	mediaType, params, err := mime.ParseMediaType(values[0])
	if err != nil || (mediaType != "text/plain" && mediaType != "text/html") {
		return "", false
	}
	if cut {
		body = dropCutRune(body)
	}
	switch charset := strings.ToLower(params["charset"]); {
	case charset == "", charset == "utf-8", charset == "utf8":
	case !asciiCharsets[charset] || strings.IndexFunc(body, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0:
		return "", false
	}
	text := strings.TrimPrefix(body, "\xef\xbb\xbf")
	if !utf8.ValidString(text) || strings.Contains(text, "\x00") || strings.Contains(text, "\xef\xbb\xbf") {
		return "", false
	}
	// Checked on the text as shown, so whitespace that strip removes (a form
	// feed, a no-break space) never hides a JSON body.
	text = strip(text)
	if text == "" || strings.ContainsRune(`{["`, rune(text[0])) || isJSONScalar(text) {
		return "", false
	}
	return text, true
}

// isJSONScalar reports whether text is a JSON number, true, false or null.
// Only text made of a number's characters is copied for json.Valid.
func isJSONScalar(text string) bool {
	if text == "true" || text == "false" || text == "null" {
		return true
	}
	return strings.Trim(text, "0123456789+-.eE") == "" && json.Valid([]byte(text))
}

// dropCutRune is s without an incomplete UTF-8 character at its end, as a
// cut can leave. Invalid bytes elsewhere are kept, for the caller to reject.
func dropCutRune(s string) string {
	for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax; i-- {
		if utf8.RuneStart(s[i]) {
			if !utf8.FullRuneInString(s[i:]) {
				return s[:i]
			}
			return s
		}
	}
	return s
}

// knownField is the message from the known fields of data, valid JSON
// (rule 1), or "".
func knownField(data []byte) string {
	if trimmed := bytes.TrimLeft(data, " \t\r\n"); trimmed[0] == '[' {
		return entriesLine(json.RawMessage(trimmed))
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(data, &object) != nil {
		return ""
	}
	var detail map[string]json.RawMessage
	_ = json.Unmarshal(object["detail"], &detail) // nil unless an object
	for _, source := range []func() string{
		func() string { return stringOf(object["message"]) },
		func() string { return stringOf(object["detail"]) },
		func() string { return entriesLine(object["message"]) },
		func() string { return entriesLine(object["detail"]) },
		func() string { return entriesLine(object["errors"]) },
		func() string { return stringOf(detail["message"]) },
		func() string { return stringOf(detail["code"]) },
		func() string { return stringOf(object["error"]) },
		func() string { return stringOf(object["code"]) },
	} {
		if s := source(); s != "" {
			return fit(s)
		}
	}
	return ""
}

// stringOf is the JSON value raw, trimmed, if it is a string; else "".
func stringOf(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return strip(s)
}

// entriesLine is the entries of the JSON list raw that show something, as
// "loc: msg" joined with "; ", within maxMessage characters; "" when none
// shows anything or raw is not a list.
//
// The line is built once: entries are added while the next one fits, and
// the rest are counted, " (and N more)", taking back whole entries if
// needed to make room for that. If not even the first fits, it is cut with
// an ellipsis.
func entriesLine(raw json.RawMessage) string {
	var list []json.RawMessage
	if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &list) != nil {
		return ""
	}
	var shown []string // escaped, each whole
	var first string
	used, total, full := 0, 0, false
	for _, item := range list {
		text := entryText(item)
		if text == "" {
			continue
		}
		if total++; total == 1 {
			first = text
		}
		if full {
			continue
		}
		sep := 0
		if len(shown) > 0 {
			sep = 2
		}
		line, whole := fitLine(text, maxMessage-used-sep)
		if full = !whole; !full {
			shown = append(shown, line)
			used += sep + utf8.RuneCountInString(line)
		}
	}
	more := func(n int) string {
		if n == total {
			return ""
		}
		return fmt.Sprintf(" (and %d more)", total-n)
	}
	for ; len(shown) > 0; shown = shown[:len(shown)-1] {
		if used+len(more(len(shown))) <= maxMessage {
			return strings.Join(shown, "; ") + more(len(shown))
		}
		used -= utf8.RuneCountInString(shown[len(shown)-1]) + 2
	}
	if total == 0 {
		return ""
	}
	line, _ := fitLine(first, maxMessage-len(more(1)))
	return line + more(1)
}

// entryText is the JSON value raw as a validation entry, "loc: msg", "loc"
// or "msg", if it is an object with a "loc" or "msg" key that shows
// something; else "". Keys are read from a map, so they match exactly.
func entryText(raw json.RawMessage) string {
	var entry map[string]json.RawMessage
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &entry) != nil {
		return ""
	}
	loc, msg := location(entry["loc"]), stringOf(entry["msg"])
	if loc != "" && msg != "" {
		return loc + ": " + msg
	}
	return loc + msg
}

// location is the JSON list raw as a location: its parts, strings and
// numbers as sent, joined with "."; if that is over maxLocation characters,
// "…" and its last characters, to that limit, as the end names the field.
// It is "" unless raw is a list of strings and numbers, not all blank.
func location(raw json.RawMessage) string {
	var parts []json.RawMessage
	if len(raw) == 0 || raw[0] != '[' || json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	texts := make([]string, len(parts))
	shows := false
	for i, part := range parts {
		switch {
		case part[0] == '"':
			_ = json.Unmarshal(part, &texts[i])
		case part[0] == '-' || ('0' <= part[0] && part[0] <= '9'):
			texts[i] = string(part)
		default:
			return ""
		}
		shows = shows || strip(texts[i]) != ""
	}
	if !shows {
		return ""
	}
	joined := strings.Join(texts, ".")
	if _, whole := fitLine(joined, maxLocation); whole {
		return joined
	}
	room, start := maxLocation-1, len(joined)
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(joined[:start])
		if escapedLen(r) > room {
			break
		}
		room -= escapedLen(r)
		start -= size
	}
	return "…" + joined[start:]
}

// fit is s as a message: one line of at most maxMessage characters.
func fit(s string) string {
	line, _ := fitLine(s, maxMessage)
	return line
}

// fitLine is s, escaped, if that is at most room characters (whole is
// true); else the whole characters of it that leave room for an ellipsis,
// then "…".
func fitLine(s string, room int) (line string, whole bool) {
	var b strings.Builder
	used, keep := 0, 0
	for _, r := range s {
		size := escapedLen(r)
		if used+size > room {
			return b.String()[:keep] + "…", false
		}
		if piece := escapeChar(r); piece != "" {
			b.WriteString(piece)
		} else {
			b.WriteRune(r)
		}
		if used += size; used <= room-1 {
			keep = b.Len()
		}
	}
	return b.String(), true
}

// escapeChar is the escape for a character that would break a logged line
// (C0 and C1 controls, DEL, U+2028, U+2029), or "" for any other character.
func escapeChar(r rune) string {
	switch {
	case r == '\n':
		return `\n`
	case r == '\r':
		return `\r`
	case r == '\t':
		return `\t`
	case r < 0x20, 0x7f <= r && r <= 0x9f, r == 0x2028, r == 0x2029:
		return fmt.Sprintf(`\u%04x`, r)
	}
	return ""
}

// escapedLen is the number of characters r takes in a message.
func escapedLen(r rune) int {
	if piece := escapeChar(r); piece != "" {
		return len(piece)
	}
	return 1
}

// isSpace reports whether Python's str.isspace holds for r: Go's
// unicode.IsSpace, and the separators U+001C to U+001F.
func isSpace(r rune) bool { return unicode.IsSpace(r) || (0x1c <= r && r <= 0x1f) }

// strip is s without leading and trailing whitespace (isSpace).
func strip(s string) string { return strings.TrimFunc(s, isSpace) }

// newAPIError creates the appropriate error type based on status code. Its
// Message is the API's reason (apiErrorMessage); Body is the body as received.
func newAPIError(statusCode int, status, body string, header http.Header) error {
	return buildAPIError(statusCode, status, body, header, false, "")
}

// handshakeBodyLimit is how much of the body of a refused WebSocket
// handshake gorilla/websocket keeps: a body of this length may be cut.
const handshakeBodyLimit = 1024

// newHandshakeAPIError is newAPIError for the body of a refused WebSocket
// handshake, which may be only its first handshakeBodyLimit bytes.
func newHandshakeAPIError(statusCode int, status, body string, header http.Header) error {
	return buildAPIError(statusCode, status, body, header, len(body) >= handshakeBodyLimit, "")
}

// refusedUpgradeError is newHandshakeAPIError for resp and what was received of
// its body. The body gives a code only when its Content-Length shows that it was
// received whole: gorilla/websocket drops the error of reading a chunked body
// that was cut.
// apiKey is the client's, for withHint.
func refusedUpgradeError(resp *http.Response, body, apiKey string) error {
	err := newHandshakeAPIError(resp.StatusCode, resp.Status, body, resp.Header)
	whole := resp.ContentLength == int64(len(body)) && len(body) < handshakeBodyLimit
	return withHint(diagnosed(err, whole, ""), resp, apiKey)
}

// responseAPIError is newAPIError for resp and what was read of its body;
// readErr is the error that ended the reading, if any. apiKey is the client's,
// for withHint.
func responseAPIError(resp *http.Response, body []byte, readErr error, apiKey string) error {
	err := newAPIError(resp.StatusCode, resp.Status, string(body), resp.Header)
	return withHint(diagnosed(err, readErr == nil, ""), resp, apiKey)
}

// noKeyHint ends the message of a 401 whose request went out without a key.
const noKeyHint = "No API key was sent: export FISH_API_KEY or pass fishaudio.WithAPIKey."

// wrongKeyHint ends the message of a 401 that refused the client's API key.
const wrongKeyHint = "Check your API key, set with FISH_API_KEY or fishaudio.WithAPIKey."

// withHint is err, the error of resp, with one sentence at the end of its
// message that says what to do, if hintFor has one.
func withHint(err error, resp *http.Response, apiKey string) error {
	var e *APIError
	if errors.As(err, &e) {
		if hint := hintFor(e, resp, apiKey); hint != "" {
			if last, _ := utf8.DecodeLastRuneInString(e.Message); !strings.ContainsRune(".!?…。！？", last) {
				e.Message += "."
			}
			e.Message += " " + hint
		}
	}
	return err
}

// hintFor is the remedy for a 401 to a request without a key, for a 401 that
// refused apiKey, the client's key, and for a 403 that names the scope the
// credential lacks, unless the message of e names it already; else "".
func hintFor(e *APIError, resp *http.Response, apiKey string) string {
	switch {
	case resp.StatusCode == http.StatusUnauthorized && sentNoCredential(resp):
		return noKeyHint
	case resp.StatusCode == http.StatusUnauthorized && refusedKey(resp, e, apiKey):
		return wrongKeyHint
	case resp.StatusCode == http.StatusForbidden:
		if scope := requiredScopeOf(resp.Header, apiKey); scope != "" && !strings.Contains(e.Message, scope) {
			return "Missing scope: " + scope + "."
		}
	}
	return ""
}

// sentNoCredential reports whether no request that led to resp carried a
// credential: the client has no key and the caller sent none of their own. A
// redirect that dropped the header is not such a case, as the first request had
// it. Without resp.Request, what was sent is unknown.
func sentNoCredential(resp *http.Response) bool {
	if resp.Request == nil {
		return false
	}
	for req := resp.Request; req != nil; {
		if carriesCredential(req) {
			return false
		}
		if req.Response == nil {
			break
		}
		req = req.Response.Request
	}
	return true
}

// keyRefusal matches the texts with which the API refuses a key where it sends
// no code of its own for that: "Invalid token", "Invalid CLI access token",
// "Token expired", "API key is disabled", "CLI device key revoked" and "This
// endpoint requires a Fish Audio API key.".
var keyRefusal = regexp.MustCompile(`(?i)^(invalid ([a-z]+ )*(token|key)|token expired|api key is disabled|` +
	`cli device key revoked|this endpoint requires an? (fish audio )?api key)\b`)

// refusedKey reports whether resp, the 401 of e, refused apiKey: the request it
// answers carried that key alone, not a credential of the caller's own, and the
// API said so, by code or, without one or with the general "unauthorized", by
// text. Any other 401, such as that of a banned account or of a proxy, has
// another remedy, and so has an ek-fish- token given as the key.
func refusedKey(resp *http.Response, e *APIError, apiKey string) bool {
	if apiKey == "" || strings.HasPrefix(apiKey, "ek-fish-") || resp.Request == nil || otherCredential(resp.Request) {
		return false
	}
	if sent := authorizations(resp.Request); len(sent) != 1 || sent[0] != "Bearer "+apiKey {
		return false
	}
	code := e.ErrorCode
	if code == "" {
		code = e.Reason // ErrorCode leaves out the body's of a chunked handshake refusal
	}
	return code == "invalid_api_key" || (code == "" || code == "unauthorized") && keyRefusal.MatchString(e.Message)
}

// requiredScopeOf is the scope that header says the credential lacks, or ""
// when it names none, its value does not look like one, or it contains apiKey.
func requiredScopeOf(header http.Header, apiKey string) string {
	scope := plainToken(strings.Join(header.Values("X-Fish-Required-Scope"), ", "), scopeToken)
	if apiKey != "" && strings.Contains(scope, apiKey) {
		return ""
	}
	return scope
}

// carriesCredential reports whether req has a credential in one of the places
// the API reads: the Authorization header, or one of otherCredential's.
func carriesCredential(req *http.Request) bool {
	return len(authorizations(req)) > 0 || otherCredential(req)
}

// authorizations is every Authorization value of req, whatever the spelling of
// the name.
func authorizations(req *http.Request) []string {
	var all []string
	for name, values := range req.Header {
		if strings.EqualFold(name, "Authorization") {
			all = append(all, values...)
		}
	}
	return all
}

// otherCredential reports whether req has a credential in a place that only
// the caller fills: the api-key or xi-api-key header, a "bearer, <token>" pair among the
// WebSocket subprotocols, or the token query parameter.
func otherCredential(req *http.Request) bool {
	for name, values := range req.Header {
		switch {
		case len(values) > 0 && (strings.EqualFold(name, "Api-Key") || strings.EqualFold(name, "Xi-Api-Key")):
			return true
		case strings.EqualFold(name, "Sec-WebSocket-Protocol"):
			for _, protocol := range strings.Split(strings.Join(values, ","), ",") {
				if strings.EqualFold(strings.TrimSpace(protocol), "bearer") {
					return true
				}
			}
		}
	}
	return req.URL != nil && req.URL.Query().Has("token")
}

func buildAPIError(statusCode int, status, body string, header http.Header, mayBeCut bool, apiKey string) error {
	base := &APIError{
		StatusCode: statusCode,
		Message:    maskKey(apiErrorMessage(statusCode, status, body, header, mayBeCut), apiKey),
		Body:       body,
		Header:     header,
	}
	addErrorDetails(base, body, header)
	_ = diagnosed(base, !mayBeCut, apiKey)
	switch statusCode {
	case 400:
		return &BadRequestError{APIError: base}
	case 401:
		return &AuthenticationError{APIError: base}
	case 402:
		return &PaymentRequiredError{APIError: base}
	case 403:
		return &PermissionError{APIError: base}
	case 404:
		return &NotFoundError{APIError: base}
	case 409:
		return &ConflictError{APIError: base}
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

// A response is untrusted text. Only a short plain token is a code, a trace id or a scope;
// anything else counts as not sent.
var (
	codeToken    = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	traceIDToken = regexp.MustCompile(`^[!-~]{1,128}$`)
	// A scope is "resource:action", such as "tts:write". An API key or token
	// has no colon, so one that a server echoes is not taken for a scope.
	scopeToken = regexp.MustCompile(`^[a-z0-9_.-]{1,32}:[a-z0-9_.-]{1,32}$`)
)

// plainToken is value when token matches it, else "".
func plainToken(value string, token *regexp.Regexp) string {
	if !token.MatchString(value) {
		return ""
	}
	return value
}

// traceIDOf is the trace id in header. A header sent more than once is joined
// with ", ", which no token has.
func traceIDOf(header http.Header) string {
	return plainToken(strings.Join(header.Values("X-Fish-Trace-Id"), ", "), traceIDToken)
}

// errorCodeOf is the code in header, else the reason or the code of body.
func errorCodeOf(header http.Header, body string) string {
	if code := plainToken(strings.Join(header.Values("X-Fish-Error-Code"), ", "), codeToken); code != "" {
		return code
	}
	var parsed struct {
		Reason json.RawMessage `json:"reason"`
		Code   json.RawMessage `json:"code"`
	}
	if len(body) > maxParsed || json.Unmarshal([]byte(strings.TrimPrefix(body, "\xef\xbb\xbf")), &parsed) != nil {
		return ""
	}
	for _, raw := range []json.RawMessage{parsed.Reason, parsed.Code} {
		var code string
		if json.Unmarshal(raw, &code) == nil {
			if code = plainToken(code, codeToken); code != "" {
				return code
			}
		}
	}
	return ""
}

// diagnosed is err with the TraceID and ErrorCode of the *APIError in it. The
// body is searched only when it was received whole. Where the message masks
// apiKey, a value with apiKey in it counts as missing; apiKey is empty where
// the message does not mask it.
func diagnosed(err error, whole bool, apiKey string) error {
	var e *APIError
	if errors.As(err, &e) {
		body := ""
		if whole {
			body = e.Body
		}
		keyless := func(v string) string {
			if apiKey != "" && strings.Contains(v, apiKey) {
				return ""
			}
			return v
		}
		e.TraceID, e.ErrorCode = keyless(traceIDOf(e.Header)), keyless(errorCodeOf(e.Header, body))
	}
	return err
}

// addErrorDetails fills the fields of e that come from the body and headers
// of a response: Reason, Errors, RetryAfter and RequestID.
// A body that is not a JSON object leaves the body's part empty.
func addErrorDetails(e *APIError, body string, header http.Header) {
	var parsed struct {
		Reason     json.RawMessage `json:"reason"`
		Code       json.RawMessage `json:"code"`
		Errors     json.RawMessage `json:"errors"`
		RetryAfter json.RawMessage `json:"retry_after"`
		RequestID  json.RawMessage `json:"request_id"`
	}
	if len(body) <= maxParsed && json.Unmarshal([]byte(strings.TrimPrefix(body, "\xef\xbb\xbf")), &parsed) != nil {
		parsed.Reason, parsed.Code, parsed.Errors, parsed.RetryAfter, parsed.RequestID = nil, nil, nil, nil, nil
	}
	text := func(raw json.RawMessage) string {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return ""
		}
		return strings.TrimSpace(s)
	}
	if e.Reason = text(parsed.Reason); e.Reason == "" {
		e.Reason = text(parsed.Code)
	}
	var entries []json.RawMessage
	if json.Unmarshal(parsed.Errors, &entries) == nil {
		for _, entry := range entries {
			var f FieldError
			// An object of another shape is kept with what it has; an entry
			// that is no object, or has none of the fields of a FieldError,
			// says nothing.
			if !isObject(entry) {
				continue
			}
			_ = json.Unmarshal(entry, &f)
			if f != (FieldError{}) {
				e.Errors = append(e.Errors, f)
			}
		}
	}
	if e.RequestID = strings.TrimSpace(header.Get("X-Request-Id")); e.RequestID == "" {
		e.RequestID = text(parsed.RequestID)
	}
	if wait, ok := retryAfterHeader(header.Get("Retry-After"), time.Now()); ok {
		e.RetryAfter = Value(wait)
	} else if wait, ok := retryAfterHeader(string(parsed.RetryAfter), time.Now()); ok {
		// A number of seconds (the parser wants a digit first); null or
		// any other value asks for nothing.
		e.RetryAfter = Value(wait)
	}
}

// retryAfterHeader reads a Retry-After value: whole seconds, or an HTTP date
// (a date in the past is no wait). It reports false for anything else.
func retryAfterHeader(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil && value[0] >= '0' && value[0] <= '9' {
		if seconds > float64(math.MaxInt64/int64(time.Second)) {
			// Longer than a Duration holds: far longer than anyone waits.
			return time.Duration(math.MaxInt64), true
		}
		return time.Duration(seconds * float64(time.Second)), true
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	if wait := when.Sub(now); wait > 0 {
		return wait, true
	}
	return 0, true
}
