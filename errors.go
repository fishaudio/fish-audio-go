package fishaudio

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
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

// maxMessage bounds, in characters (Unicode code points), the message shown
// for an API error, the ellipsis of a cut message included. Body keeps the
// whole response body.
const maxMessage = 300

// apiErrorMessage is the message shown for an API error, exactly one of:
//
//  1. from a body that parses as JSON (UTF-8, after one optional byte order
//     mark), the first of these that is a string with something besides
//     whitespace, trimmed: "message"; "detail"; validation entries (the
//     body itself when it is a list, else the list in "message", "detail"
//     or "errors", the first that shows something); "detail"."message";
//     "detail"."code"; "error"; "code". Keys match exactly, case included.
//     Of a validation entry only "loc" and "msg" are read, as "loc: msg"
//     (a location over maxLocation characters keeps its end): its "input",
//     which holds what the caller sent, is never shown. Entries are shown
//     while they fit, then counted: "(and N more)";
//  2. for a body that does not parse as JSON, its trimmed text, if the
//     response has exactly one Content-Type value, which mime.ParseMediaType
//     accepts, of at most maxMediaType bytes, with the type text/plain or
//     text/html (such as a proxy's HTML page). The charset must be UTF-8, or
//     ASCII-compatible with an ASCII body; the body must be valid UTF-8,
//     without NUL characters or a byte order mark past its start (Go does
//     not decode other encodings), and must not start with "{" or "[" once
//     trimmed;
//  3. else the status phrase: the reason the server sent, else the
//     standard text for statusCode, else "Error".
//
// mayBeCut says the body may be only the start of the response's body, as
// for a refused WebSocket handshake. Rule 1 holds as is, since a cut body
// does not parse as JSON unless it is complete. For rule 2, a text that
// starts with a quote is not shown either (it may be a JSON string whose
// end was cut), and an incomplete last UTF-8 character is dropped.
//
// The message is one line of at most maxMessage characters: control
// characters, U+2028, U+2029 and lone surrogates are escaped, and a cut
// message ends with an ellipsis.
//
// The body is classified as JSON once, with json.Valid, and the JSON is
// then walked in place: nothing is decoded that is not shown, and the work
// that follows is bounded by the message, not by the body.
func apiErrorMessage(statusCode int, status, body string, header http.Header, mayBeCut bool) string {
	if text, ok := jsonText(body); ok {
		if message := knownField(text); message != "" {
			return message
		}
	} else if text, ok := readableText(body, header, mayBeCut); ok {
		return fit(func(l *line) { l.writeText(text) })
	}
	return fit(func(l *line) { l.writeText(statusReason(statusCode, status)) })
}

// statusReason is the reason phrase in status ("400 Bad Request" gives "Bad
// Request"), without the bytes that are not ASCII, as the Python SDK reads
// it; else the standard text for code; else "Error".
func statusReason(code int, status string) string {
	reason := strings.TrimPrefix(status, strconv.Itoa(code))
	if !isASCII(reason) {
		ascii := make([]byte, 0, len(reason))
		for i := 0; i < len(reason); i++ {
			if reason[i] < utf8.RuneSelf {
				ascii = append(ascii, reason[i])
			}
		}
		reason = string(ascii)
	}
	if reason = strip(reason); reason == "" {
		reason = http.StatusText(code)
	}
	if reason == "" {
		reason = "Error"
	}
	return reason
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// maxMediaType bounds the length of a Content-Type value that may declare
// readable text; real values are far shorter.
const maxMediaType = 256

// readableText is the text of a body that is not JSON, to show, if it may
// be shown (rule 2).
func readableText(body string, header http.Header, mayBeCut bool) (string, bool) {
	values := header.Values("Content-Type")
	if len(values) != 1 || len(strings.Trim(values[0], " \t")) > maxMediaType {
		return "", false
	}
	mediaType, params, err := mime.ParseMediaType(values[0])
	if err != nil || (mediaType != "text/plain" && mediaType != "text/html") {
		return "", false
	}
	if mayBeCut {
		body = dropCutRune(body)
	}
	if charset, ok := params["charset"]; ok {
		switch strings.ToLower(charset) {
		case "utf-8", "utf8":
		case "us-ascii", "ascii", "iso-8859-1", "iso8859-1", "latin-1", "latin1", "windows-1252", "cp1252":
			// ASCII reads the same in these; other bytes would need decoding.
			if !isASCII(body) {
				return "", false
			}
		default:
			return "", false
		}
	}
	text := strings.TrimPrefix(body, "\uFEFF")
	if !utf8.ValidString(text) || strings.ContainsAny(text, "\x00\uFEFF") {
		return "", false
	}
	// Checked on the text as shown, so whitespace that strip removes (a form
	// feed, a no-break space) never hides a JSON body.
	text = strip(text)
	if text == "" || text[0] == '{' || text[0] == '[' || (mayBeCut && text[0] == '"') {
		return "", false
	}
	return text, true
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

// jsonText is body as JSON text: without one leading UTF-8 byte order mark,
// and only if it is valid UTF-8 and valid JSON.
func jsonText(body string) (string, bool) {
	text := strings.TrimPrefix(body, "\uFEFF")
	if !mayBeJSON(text) || !utf8.ValidString(text) || !json.Valid([]byte(text)) {
		return "", false
	}
	return text, true
}

// mayBeJSON reports whether text starts, after whitespace, as a JSON value
// can, so that text which cannot be JSON is not copied for json.Valid.
func mayBeJSON(text string) bool {
	i := skipSpace(text, 0)
	return i < len(text) && strings.IndexByte(`{["-0123456789tfn`, text[i]) >= 0
}

// knownField is the message from the known fields of text, valid JSON
// (rule 1), or "".
func knownField(text string) string {
	start := skipSpace(text, 0)
	if text[start] == '[' {
		return entriesLine(text[start:skipValue(text, start)])
	}
	if text[start] != '{' {
		return ""
	}
	object := text[start:skipValue(text, start)]
	message, detail := member(object, "message"), member(object, "detail")
	if s := stringValue(message); s != "" {
		return s
	}
	if s := stringValue(detail); s != "" {
		return s
	}
	for _, place := range []string{message, detail, member(object, "errors")} {
		if s := entriesLine(place); s != "" {
			return s
		}
	}
	for _, value := range []string{
		member(detail, "message"),
		member(detail, "code"),
		member(object, "error"),
		member(object, "code"),
	} {
		if s := stringValue(value); s != "" {
			return s
		}
	}
	return ""
}

// stringValue is the JSON value v, fitted, if it is a string that is not
// blank; else "".
func stringValue(v string) string {
	from, to, ok := stringContent(v)
	if !ok {
		return ""
	}
	return fit(func(l *line) { l.writeJSON(v, from, to) })
}

// stringContent is where the text of the JSON value v lies once trimmed:
// positions in v, from the first character that is not whitespace to the
// end of the last one. ok is false unless v is a string that is not blank.
func stringContent(v string) (from, to int, ok bool) {
	if v == "" || v[0] != '"' {
		return 0, 0, false
	}
	from = -1
	for i := 1; i < len(v)-1; {
		r, size := jsonChar(v, i)
		if !isSpace(r) {
			if from < 0 {
				from = i
			}
			to = i + size
		}
		i += size
	}
	return from, to, from >= 0
}

// --- Validation entries ---

// entry is a validation entry found in a list: its "loc" and "msg" values.
type entry struct{ loc, msg string }

// asEntry is the JSON value v as a validation entry: an object with a "loc"
// or a "msg" key. ok is false for anything else.
func asEntry(v string) (e entry, ok bool) {
	if v == "" || v[0] != '{' {
		return entry{}, false
	}
	hasLoc, hasMsg := false, false
	eachMember(v, func(key, value string) {
		switch {
		case keyIs(key, "loc"):
			e.loc, hasLoc = value, true
		case keyIs(key, "msg"):
			e.msg, hasMsg = value, true
		}
	})
	return e, hasLoc || hasMsg
}

// usableLoc reports whether loc is a non-empty list of strings and numbers,
// not all of them blank strings. Any other part (null, true, an object)
// makes the whole location unusable, wherever it is.
func usableLoc(loc string) bool {
	if loc == "" || loc[0] != '[' {
		return false
	}
	parts, shown := 0, false
	good := true
	eachElement(loc, func(part string) {
		parts++
		switch {
		case part[0] == '"':
			if _, _, ok := stringContent(part); ok {
				shown = true
			}
		case part[0] == '-' || ('0' <= part[0] && part[0] <= '9'):
			shown = true
		default:
			good = false
		}
	})
	return good && parts > 0 && shown
}

// showsSomething reports whether e has a usable location or a msg that is
// a string, not blank. It only checks; it builds no text.
func (e entry) showsSomething() bool {
	_, _, ok := stringContent(e.msg)
	return ok || usableLoc(e.loc)
}

// write writes e as "loc: msg", "loc" or "msg".
func (e entry) write(l *line) {
	from, to, hasMsg := stringContent(e.msg)
	if usableLoc(e.loc) {
		writeLocation(l, e.loc)
		if hasMsg {
			l.writeText(": ")
		}
	}
	if hasMsg {
		l.writeJSON(e.msg, from, to)
	}
}

// maxLocation bounds, in characters, the location shown in an entry, so a
// long field name never hides the reason after it.
const maxLocation = 100

// eachPartChar calls f with each character of part, a string or a number
// in a location.
func eachPartChar(part string, f func(r rune)) {
	if part[0] == '"' {
		for i := 1; i < len(part)-1; {
			r, size := jsonChar(part, i)
			f(r)
			i += size
		}
		return
	}
	for _, r := range pythonNumber(part) {
		f(r)
	}
}

// writeLocation writes the location loc, its parts joined with ".", escaped,
// if that is at most maxLocation characters; else "…" and its last
// characters, to that limit: the end of a location names the field.
//
// Only the parts that can be shown are formatted: those of the first
// maxLocation characters, and of the tail, found walking back from the
// end. However many parts loc has, at most about 2*maxLocation are read as
// text.
func writeLocation(l *line, loc string) {
	whole := newLine(maxLocation)
	var tail [maxLocation]string // the last parts, as JSON, in a ring
	parts := 0
	eachElement(loc, func(part string) {
		tail[parts%len(tail)] = part
		if parts > 0 {
			whole.add('.', "")
		}
		if !whole.cut {
			eachPartChar(part, func(r rune) { whole.add(r, "") })
		}
		parts++
	})
	if !whole.cut {
		l.writeText(whole.b.String())
		return
	}
	// The tail is at most maxLocation-1 characters. Every part but the
	// first brings a ".", so they all lie in the last maxLocation parts.
	// Walk back from the end until they are reached, formatting each part
	// once.
	var numbers [maxLocation]string
	start, count := parts, 0
	for start > 0 && start > parts-len(tail) && count < maxLocation-1 {
		start--
		part := tail[start%len(tail)]
		if part[0] == '"' {
			eachPartChar(part, func(rune) { count++ })
		} else {
			numbers[start%len(numbers)] = pythonNumber(part)
			count += utf8.RuneCountInString(numbers[start%len(numbers)])
		}
		if start > 0 {
			count++ // its "."
		}
	}
	var last [maxLocation - 1]rune // the last characters, in a ring
	n := 0
	put := func(r rune) {
		last[n%len(last)] = r
		n++
	}
	for i := start; i < parts; i++ {
		if i > 0 {
			put('.')
		}
		if part := tail[i%len(tail)]; part[0] == '"' {
			eachPartChar(part, put)
		} else {
			for _, r := range numbers[i%len(numbers)] {
				put(r)
			}
		}
	}
	kept := 0 // characters kept, counted from the end
	room := maxLocation - 1
	for kept < n && kept < len(last) {
		size := len(escapeChar(last[(n-1-kept)%len(last)]))
		if size == 0 {
			size = 1
		}
		if size > room {
			break
		}
		room -= size
		kept++
	}
	l.writeText("…")
	for i := n - kept; i < n; i++ {
		l.add(last[i%len(last)], "")
	}
}

// entriesLine is the entries of the JSON list v that show something, as
// "loc: msg" joined with "; ", within maxMessage characters; "" when none
// shows anything or v is not a list.
//
// Entries are written while they fit. Once one does not, it and the rest
// are only counted, and " (and N more)" is added, taking back whole entries
// if needed to make room for it. If not even the first fits, it is cut with
// an ellipsis.
func entriesLine(v string) string {
	if v == "" || v[0] != '[' {
		return ""
	}
	var shown []string // the entries written so far, each escaped
	used := 0
	var first entry
	omitted := 0
	eachElement(v, func(element string) {
		e, ok := asEntry(element)
		if !ok || !e.showsSomething() {
			return
		}
		if omitted > 0 {
			omitted++
			return
		}
		if shown == nil {
			first = e
			shown = make([]string, 0, 4)
		}
		sep := 0
		if len(shown) > 0 {
			sep = 2
		}
		l := newLine(maxMessage - used - sep)
		e.write(l)
		if l.cut {
			omitted = 1
			return
		}
		shown = append(shown, l.b.String())
		used += sep + l.used
	})
	if shown == nil {
		return ""
	}
	for omitted > 0 && len(shown) > 0 {
		more := fmt.Sprintf(" (and %d more)", omitted)
		if used+len(more) <= maxMessage {
			return strings.Join(shown, "; ") + more
		}
		last := shown[len(shown)-1]
		shown = shown[:len(shown)-1]
		used -= utf8.RuneCountInString(last)
		if len(shown) > 0 {
			used -= 2
		}
		omitted++
	}
	if omitted == 0 {
		return strings.Join(shown, "; ")
	}
	omitted-- // the first entry is shown, cut
	more := ""
	if omitted > 0 {
		more = fmt.Sprintf(" (and %d more)", omitted)
	}
	l := newLine(maxMessage - len(more))
	first.write(l)
	return l.result() + more
}

// pythonNumber is the JSON number n as Python prints the value it parses
// to: an integer as its digits, any other number as Python's repr of a
// float ("1.0", "1e+16", "inf").
func pythonNumber(n string) string {
	if !strings.ContainsAny(n, ".eE") {
		if strings.TrimLeft(n, "-0") == "" {
			return "0"
		}
		return n
	}
	f, _ := strconv.ParseFloat(n, 64) // valid JSON; out of range gives ±Inf
	sign := ""
	if math.Signbit(f) {
		sign, f = "-", -f
	}
	if math.IsInf(f, 0) {
		return sign + "inf"
	}
	mantissa, exp, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	e, _ := strconv.Atoi(exp)
	point := e + 1 // digits before the decimal point
	switch {
	case point > 16 || point <= -4:
		out := digits[:1]
		if len(digits) > 1 {
			out += "." + digits[1:]
		}
		esign := "+"
		if e < 0 {
			esign, e = "-", -e
		}
		return fmt.Sprintf("%s%se%s%02d", sign, out, esign, e)
	case point <= 0:
		return sign + "0." + strings.Repeat("0", -point) + digits
	case point >= len(digits):
		return sign + digits + strings.Repeat("0", point-len(digits)) + ".0"
	default:
		return sign + digits[:point] + "." + digits[point:]
	}
}

// --- Writing one line ---

// line builds a message of at most room characters, escaped as it goes.
// Writing stops at the first character that does not fit, so a long value
// costs only what is shown.
type line struct {
	b    strings.Builder
	room int
	used int  // characters written
	keep int  // bytes of b that leave room for an ellipsis
	cut  bool // a character did not fit
}

func newLine(room int) *line { return &line{room: room} }

// fit is the line that write builds, within maxMessage characters, ending
// with an ellipsis if it was cut.
func fit(write func(*line)) string {
	l := newLine(maxMessage)
	write(l)
	return l.result()
}

// result is what was written, or, if it was cut, the whole pieces that
// leave room for an ellipsis, then the ellipsis.
func (l *line) result() string {
	if !l.cut {
		return l.b.String()
	}
	return l.b.String()[:l.keep] + "…"
}

// add writes the character r, whose UTF-8 is raw ("" to encode r), or its
// escape.
func (l *line) add(r rune, raw string) {
	if l.cut {
		return // a later, shorter piece must not fill the gap
	}
	piece := escapeChar(r)
	size := len(piece)
	if piece == "" {
		size = 1
	}
	if l.used+size > l.room {
		l.cut = true
		return
	}
	switch {
	case piece != "":
		l.b.WriteString(piece)
	case raw != "":
		l.b.WriteString(raw)
	default:
		l.b.WriteRune(r)
	}
	l.used += size
	if l.used <= l.room-1 {
		l.keep = l.b.Len()
	}
}

// writeText writes s, which is valid UTF-8.
func (l *line) writeText(s string) {
	for i := 0; i < len(s) && !l.cut; {
		r, size := utf8.DecodeRuneInString(s[i:])
		l.add(r, s[i:i+size])
		i += size
	}
}

// writeJSON writes the characters of the JSON string v from position from
// to position to, its escapes decoded.
func (l *line) writeJSON(v string, from, to int) {
	for i := from; i < to && !l.cut; {
		r, size := jsonChar(v, i)
		raw := ""
		if v[i] != '\\' {
			raw = v[i : i+size]
		}
		l.add(r, raw)
		i += size
	}
}

// escapeChar is the escape for a character that would break a logged line
// or is not a character of its own (C0 and C1 controls, DEL, U+2028,
// U+2029, a lone surrogate), or "" for any other character.
func escapeChar(r rune) string {
	switch {
	case r == '\n':
		return `\n`
	case r == '\r':
		return `\r`
	case r == '\t':
		return `\t`
	case r < 0x20, 0x7f <= r && r <= 0x9f, r == 0x2028, r == 0x2029, isSurrogate(r):
		return fmt.Sprintf(`\u%04x`, r)
	}
	return ""
}

func isSurrogate(r rune) bool { return 0xd800 <= r && r <= 0xdfff }

// isSpace reports whether Python's str.isspace holds for r: Go's
// unicode.IsSpace, and the separators U+001C to U+001F.
func isSpace(r rune) bool { return unicode.IsSpace(r) || (0x1c <= r && r <= 0x1f) }

// strip is s without leading and trailing whitespace, as Python's
// str.strip.
func strip(s string) string { return strings.TrimFunc(s, isSpace) }

// --- Walking valid JSON in place ---
//
// These read JSON that json.Valid accepted, as substrings of it, and never
// decode a value they do not show.

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	return i
}

// skipValue is the position just after the JSON value that starts at i.
func skipValue(s string, i int) int {
	switch s[i] {
	case '"':
		for i++; s[i] != '"'; i++ {
			if s[i] == '\\' {
				i++
			}
		}
		return i + 1
	case '{', '[':
		depth := 0
		for ; ; i++ {
			switch s[i] {
			case '"':
				i = skipValue(s, i) - 1
			case '{', '[':
				depth++
			case '}', ']':
				if depth--; depth == 0 {
					return i + 1
				}
			}
		}
	}
	for i < len(s) && !strings.ContainsRune(",]} \t\r\n", rune(s[i])) {
		i++
	}
	return i
}

// eachElement calls f with each element of the JSON list v.
func eachElement(v string, f func(element string)) {
	for i := skipSpace(v, 1); v[i] != ']'; {
		end := skipValue(v, i)
		f(v[i:end])
		if i = skipSpace(v, end); v[i] == ',' {
			i = skipSpace(v, i+1)
		}
	}
}

// eachMember calls f with each key (quoted, as in the JSON) and value of
// the JSON object v.
func eachMember(v string, f func(key, value string)) {
	for i := skipSpace(v, 1); v[i] != '}'; {
		keyEnd := skipValue(v, i)
		start := skipSpace(v, skipSpace(v, keyEnd)+1) // past the colon
		end := skipValue(v, start)
		f(v[i:keyEnd], v[start:end])
		if i = skipSpace(v, end); v[i] == ',' {
			i = skipSpace(v, i+1)
		}
	}
}

// member is the value of key in the JSON object v, the last if the key
// repeats, as Python's json keeps it; "" if v is not an object or has no
// such key.
func member(v, key string) string {
	found := ""
	if v != "" && v[0] == '{' {
		eachMember(v, func(k, value string) {
			if keyIs(k, key) {
				found = value
			}
		})
	}
	return found
}

// keyIs reports whether the quoted JSON key k, decoded, is name exactly.
func keyIs(k, name string) bool {
	if !strings.Contains(k, `\`) {
		return k[1:len(k)-1] == name
	}
	i := 1
	for _, want := range name {
		if i >= len(k)-1 {
			return false
		}
		r, size := jsonChar(k, i)
		if r != want {
			return false
		}
		i += size
	}
	return i == len(k)-1
}

// jsonChar is the character at position i inside a JSON string, and how
// many bytes of the JSON it takes: an escape decoded, a surrogate pair
// joined, a lone surrogate returned as itself.
func jsonChar(s string, i int) (rune, int) {
	if s[i] != '\\' {
		return utf8.DecodeRuneInString(s[i:])
	}
	switch s[i+1] {
	case 'b':
		return '\b', 2
	case 'f':
		return '\f', 2
	case 'n':
		return '\n', 2
	case 'r':
		return '\r', 2
	case 't':
		return '\t', 2
	case 'u':
		r := hex4(s[i+2 : i+6])
		if 0xd800 <= r && r < 0xdc00 && i+12 <= len(s) && s[i+6] == '\\' && s[i+7] == 'u' {
			if low := hex4(s[i+8 : i+12]); 0xdc00 <= low && low <= 0xdfff {
				return utf16.DecodeRune(r, low), 12
			}
		}
		return r, 6
	}
	return rune(s[i+1]), 2 // \" \\ \/
}

func hex4(s string) rune {
	n, _ := strconv.ParseUint(s, 16, 32)
	return rune(n)
}

// newAPIError creates the appropriate error type based on status code. Its
// Message is the API's reason (apiErrorMessage); Body is the body as received.
func newAPIError(statusCode int, status, body string, header http.Header) error {
	return buildAPIError(statusCode, status, body, header, false)
}

// handshakeBodyLimit is how much of the body of a refused WebSocket
// handshake gorilla/websocket keeps: a body of this length may be cut.
const handshakeBodyLimit = 1024

// newHandshakeAPIError is newAPIError for the body of a refused WebSocket
// handshake, which may be only its first handshakeBodyLimit bytes.
func newHandshakeAPIError(statusCode int, status, body string, header http.Header) error {
	return buildAPIError(statusCode, status, body, header, len(body) >= handshakeBodyLimit)
}

func buildAPIError(statusCode int, status, body string, header http.Header, mayBeCut bool) error {
	base := &APIError{
		StatusCode: statusCode,
		Message:    apiErrorMessage(statusCode, status, body, header, mayBeCut),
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
