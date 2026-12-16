package fishaudio

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	mathrand "math/rand"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// The request core of client.Agents: how an operation is sent, sent again,
// and read. The generated services describe each operation; this file is the
// same for all of them. It follows the rules of the Python and TypeScript
// SDKs, listed in docs/dev/.

const (
	// defaultMaxRetries is how many times a read or a dial is sent again
	// when WithMaxRetries is not given.
	defaultMaxRetries = 2
	// maxRetryAfter is the longest wait the SDK takes itself. A longer
	// Retry-After is left to the caller, who gets it as APIError.RetryAfter.
	maxRetryAfter = 60 * time.Second
)

// retryClass says when an operation is sent again: never; on a lost
// connection, 408, 429 and 5xx (read); or as read, also on the 409 of a dial
// whose first attempt is still in progress, with one Idempotency-Key on
// every attempt (idempotency).
type retryClass uint8

const (
	retryNever retryClass = iota
	retryRead
	retryIdempotency
)

// operation is one call of an Agent API operation, as a generated method
// describes it.
type operation struct {
	method string
	// path has its ids as {name}, filled from pathParams in order.
	path       string
	pathParams []string
	// params is a pointer to the request struct, or nil. Its fields tagged
	// query are the query, json the body, form the multipart form.
	params any
	// body is "json", "multipart", "raw" (Client.Request's JSON), or "" for
	// an operation without a body.
	body  string
	retry retryClass
	// timeout is the operation's own minimum time limit, for a slow one.
	timeout time.Duration
	// noContent marks an operation that answers without data.
	noContent bool
	// credential names the top-level field of the answer that is the
	// credential the operation exists to return, such as a minted token. A
	// success without it as a non-empty string is an error, and an error for
	// an unexpected body leaves the body out: it may hold the credential.
	credential string

	// query replaces values of the query built from params; the pager uses
	// it for the cursor of the next page.
	query url.Values

	// custom marks a call of Client.Request.
	custom bool

	// Client.Request's own query, form and JSON body, given whole.
	rawQuery url.Values
	form     map[string]any
	raw      []byte
}

// endpoint is the method and path for messages, such as
// "GET /v1/agent/sessions/{session_id}".
func (op *operation) endpoint() string { return op.method + " " + op.path }

// callOptions is the result of the RequestOptions of one call.
type callOptions struct {
	headers        map[string]string
	query          map[string]string
	body           map[string]any
	timeout        time.Duration
	maxRetries     Opt[int]
	idempotencyKey Opt[string]
}

func mergeOptions(list []RequestOptions) callOptions {
	var o callOptions
	for _, r := range list {
		if r.Timeout != 0 {
			o.timeout = r.Timeout
		}
		if r.MaxRetries.IsSet() {
			o.maxRetries = r.MaxRetries
		}
		if r.IdempotencyKey.IsSet() || r.IdempotencyKey.IsNull() {
			o.idempotencyKey = r.IdempotencyKey
		}
		o.headers = mergeMap(o.headers, r.AdditionalHeaders)
		o.query = mergeMap(o.query, r.AdditionalQueryParams)
		o.body = mergeMap(o.body, r.AdditionalBodyParams)
	}
	return o
}

func mergeMap[V any](into, from map[string]V) map[string]V {
	if len(from) == 0 {
		return into
	}
	if into == nil {
		into = make(map[string]V, len(from))
	}
	for k, v := range from {
		into[k] = v
	}
	return into
}

// agentHTTPClient returns the client the Agent API uses: a shallow copy of
// the client's own, which shares its Transport and Jar, without its Timeout
// (each attempt gets its own deadline, which may be longer, as for
// tools.test) and without following redirects (that would turn a POST into
// a GET, or send it twice).
func agentHTTPClient(hc *http.Client) *http.Client {
	c := *hc
	c.Timeout = 0
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.Transport = locationKeeper{c.Transport}
	return &c
}

// locationHeader is where locationKeeper puts a redirect's Location.
const locationHeader = "X-Fishaudio-Redirect-Location"

// locationKeeper moves the Location of a redirect out of the way before
// http.Client sees it: the client parses it even when it will not follow it,
// and its error for one that does not parse quotes the whole value, which
// can hold a user and password or a signed query.
type locationKeeper struct{ next http.RoundTripper }

func (k locationKeeper) RoundTrip(req *http.Request) (*http.Response, error) {
	next := k.next
	if next == nil {
		next = http.DefaultTransport
	}
	resp, err := next.RoundTrip(req)
	if resp != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if location := resp.Header.Get("Location"); location != "" {
			resp.Header.Set(locationHeader, location)
			resp.Header.Del("Location")
		}
	}
	return resp, err
}

// send sends op and decodes the JSON object it answers into result (a
// pointer), or checks that it answered no data when result is nil.
func (c *Client) sendOp(ctx context.Context, op *operation, opts []RequestOptions, result any) error {
	_, err := c.sendOpHeader(ctx, op, opts, result)
	return err
}

// sendOpHeader is sendOp that also returns the headers of the response.
func (c *Client) sendOpHeader(ctx context.Context, op *operation, opts []RequestOptions, result any) (http.Header, error) {
	status, header, body, err := c.exchange(ctx, op, mergeOptions(opts))
	if err != nil {
		return nil, err
	}
	if op.noContent {
		if len(bytes.TrimSpace(body)) == 0 || json.Valid(body) {
			return header, nil
		}
		return nil, unexpected(op, status, header, body, "a body that is not JSON")
	}
	if op.credential != "" {
		if !isObject(body) {
			return nil, unexpected(op, status, header, nil, "a body that is not a JSON object")
		}
		if value, _ := unionTag(body, op.credential); value == "" {
			return nil, unexpected(op, status, header, nil, fmt.Sprintf("no %q", op.credential))
		}
	}
	// isObject has checked the syntax, and the types' UnmarshalJSON
	// tolerate a value of another type, so Unmarshal fails only for a
	// result that is not a generated type.
	if !isObject(body) || json.Unmarshal(body, result) != nil {
		return nil, unexpected(op, status, header, body, "a body that is not a JSON object")
	}
	return header, nil
}

// maskKey replaces the client's key and any bearer key used for this call.
// Overlapping matches become one [redacted], and text already replaced by
// [redacted] is not replaced again.
func maskKey(msg string, keys ...string) string {
	return maskSpans(msg, false, keys)
}

// maskCutKey is maskKey for text that was cut before it was read: the start
// of a key at its end, where a whole key can no longer be found, is masked
// too.
func maskCutKey(text string, keys ...string) string {
	return maskSpans(text, true, keys)
}

// minCutKey is the shortest start of a key that maskCutKey masks: a shorter
// one (such as "sk-f") is common in ordinary text and tells little.
const minCutKey = 8

func maskSpans(msg string, cut bool, keys []string) string {
	type span struct{ start, end int }
	var found []span
	if cut {
		n := 0
		for _, key := range keys {
			for m := len(key) - 1; m >= minCutKey && m > n; m-- {
				if strings.HasSuffix(msg, key[:m]) {
					n = m
					break
				}
			}
		}
		if n > 0 {
			found = append(found, span{len(msg) - n, len(msg)})
		}
	}
	for _, key := range keys {
		// The next match can start one period of the key later, so that
		// overlapping echoes are all found.
		step := period(key)
		for i := 0; key != ""; {
			j := strings.Index(msg[i:], key)
			if j < 0 {
				break
			}
			found = append(found, span{i + j, i + j + len(key)})
			i += j + step
		}
	}
	if len(found) == 0 {
		return msg
	}
	slices.SortFunc(found, func(a, b span) int { return a.start - b.start })
	var merged []span
	for _, s := range found {
		if n := len(merged); n > 0 && s.start < merged[n-1].end {
			merged[n-1].end = max(merged[n-1].end, s.end)
			continue
		}
		merged = append(merged, s)
	}
	// Text that already reads [redacted] is left alone, unless a
	// replacement cuts into it: then it is no longer a marker.
	var done []span
	for i := 0; ; {
		j := strings.Index(msg[i:], redacted)
		if j < 0 {
			break
		}
		done = append(done, span{i + j, i + j + len(redacted)})
		i += j + len(redacted)
	}
	intact := make([]bool, len(done))
	for d := range done {
		intact[d] = true
	}
	for d, k := 0, 0; d < len(done); d++ {
		for k < len(merged) && merged[k].end <= done[d].start {
			k++
		}
		for m := k; m < len(merged) && merged[m].start < done[d].end; m++ {
			if merged[m].start < done[d].start || merged[m].end > done[d].end {
				intact[d] = false
			}
		}
	}
	var b strings.Builder
	last := 0
	for k, d := 0, 0; k < len(merged); k++ {
		cur := merged[k]
		for d < len(done) && done[d].end <= cur.start {
			d++
		}
		if d < len(done) && intact[d] && done[d].start <= cur.start && cur.end <= done[d].end {
			continue
		}
		b.WriteString(msg[last:cur.start])
		b.WriteString(redacted)
		last = cur.end
	}
	b.WriteString(msg[last:])
	return b.String()
}

// period is the shortest shift at which key can overlap itself: its length
// less its longest proper prefix that is also a suffix.
func period(key string) int {
	border := make([]int, len(key))
	for i, k := 1, 0; i < len(key); i++ {
		for k > 0 && key[i] != key[k] {
			k = border[k-1]
		}
		if key[i] == key[k] {
			k++
		}
		border[i] = k
	}
	if len(key) == 0 {
		return 1
	}
	return len(key) - border[len(key)-1]
}

// maskURL masks the keys in u, also where its path holds a key in any
// escaped form: the path is then printed from its masked decoded form.
func maskURL(u *url.URL, keys ...string) string {
	if !maskPath(u, keys...) {
		return maskKey(u.String(), keys...)
	}
	return maskKey(strings.ReplaceAll(u.String(), escapedRedacted, redacted), keys...)
}

// maskPath masks a key in u's path, in any escaped form, and reports whether
// it did; the path then prints from its masked decoded form.
func maskPath(u *url.URL, keys ...string) bool {
	masked := maskKey(u.Path, keys...)
	if masked == u.Path {
		return false
	}
	u.Path, u.RawPath = masked, ""
	return true
}

// escapedRedacted is [redacted] as a URL path prints it.
var escapedRedacted = url.PathEscape(redacted)

func (c *Client) apiKeys(authorization string) []string {
	// Any space or tab may follow the scheme, as on the wire.
	fields := strings.Fields(authorization)
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") && fields[1] != c.apiKey {
		return []string{c.apiKey, fields[1]}
	}
	return []string{c.apiKey}
}

// Wrap errors such as a file reader's without changing the caller's error.
func (c *Client) redact(err error) error {
	text := err.Error()
	if msg := maskKey(text, c.apiKey); msg != text {
		return &redactedError{msg: msg, err: err}
	}
	return err
}

// redactedError is an error whose text had the API key in it.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

// IsFishAudioError marks it as an error of the SDK.
func (e *redactedError) IsFishAudioError() {}

// inputError is a call the SDK refuses before it sends anything, such as an
// id that is not one or a file without content.
type inputError struct {
	msg string
	err error
}

func (e *inputError) Error() string { return e.msg }
func (e *inputError) Unwrap() error { return e.err }

// IsFishAudioError marks it as an error of the SDK.
func (e *inputError) IsFishAudioError() {}

// inputErrorf is fmt.Errorf for an inputError.
func inputErrorf(format string, args ...any) error {
	err := fmt.Errorf(format, args...)
	return &inputError{msg: err.Error(), err: errors.Unwrap(err)}
}

// unexpected is the error for a success status whose body is not what the
// operation returns, such as a proxy's HTML page.
func unexpected(op *operation, status int, header http.Header, body []byte, problem string) error {
	return &APIError{
		StatusCode: status,
		Message:    fmt.Sprintf("%s answered %d with %s", op.endpoint(), status, problem),
		Body:       string(body),
		Header:     header,
	}
}

func isObject(body []byte) bool {
	body = bytes.TrimSpace(body)
	return len(body) > 0 && body[0] == '{' && json.Valid(body)
}

// exchange sends op, again when its retry class and the answer allow it,
// and returns the status, headers and body of a success.
func (c *Client) exchange(ctx context.Context, op *operation, o callOptions) (int, http.Header, []byte, error) {
	status, header, body, err := c.exchangeOnce(ctx, op, o)
	if err != nil {
		return 0, nil, nil, c.redact(err)
	}
	return status, header, body, nil
}

func (c *Client) exchangeOnce(ctx context.Context, op *operation, o callOptions) (int, http.Header, []byte, error) {
	path, err := fillPath(op)
	if err != nil {
		return 0, nil, nil, err
	}
	// Check the merged options before Set folds names or replaces a key.
	for name, value := range o.headers {
		if problem := headerFieldProblem(name, []string{value}, true); problem != "" {
			return 0, nil, nil, inputErrorf("fishaudio: %s: %s", op.endpoint(), problem)
		}
	}
	if key, ok := o.idempotencyKey.Get(); ok {
		if problem := headerFieldProblem("Idempotency-Key", []string{key}, true); problem != "" {
			return 0, nil, nil, inputErrorf("fishaudio: %s: %s", op.endpoint(), problem)
		}
	}
	query := buildQuery(op, o)
	body, contentType, err := buildBody(op, o)
	if err != nil {
		return 0, nil, nil, err
	}
	key, err := idempotencyKey(op, o)
	if err != nil {
		return 0, nil, nil, err
	}
	target := strings.TrimRight(c.baseURL, "/") + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	maxRetries := c.maxRetries
	if o.maxRetries.IsSet() {
		maxRetries = o.maxRetries.Or(0)
	}
	if op.retry == retryNever || maxRetries < 0 {
		maxRetries = 0
	}
	a := attempt{client: c, op: op, url: target, body: body, contentType: contentType, key: key, options: o}
	for retries := 0; ; retries++ {
		status, header, data, err := a.do(ctx)
		if err == nil {
			return status, header, data, nil
		}
		delay, again := retryDelay(err, op, retries)
		if !again || retries >= maxRetries || ctx.Err() != nil {
			return 0, nil, nil, err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, nil, nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// attempt is the part of a call that every attempt shares.
type attempt struct {
	keys        []string
	client      *Client
	op          *operation
	url         string
	body        []byte
	contentType string
	key         string
	options     callOptions
	// mayHaveReached is whether an attempt so far may have reached the
	// API: it got an answer, or failed after its request was written.
	mayHaveReached bool
}

// do sends one attempt and reads its whole response within one deadline.
func (a *attempt) do(ctx context.Context) (int, http.Header, []byte, error) {
	c, op := a.client, a.op
	limit := a.options.timeout
	if limit == 0 && c.timeout > 0 {
		limit = max(c.timeout, op.timeout)
	}
	attemptCtx, cancel := ctx, context.CancelFunc(func() {})
	if limit > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, limit)
	}
	defer cancel()

	var reader io.Reader
	if a.body != nil {
		reader = bytes.NewReader(a.body)
	}
	var written atomic.Bool
	attemptCtx = httptrace.WithClientTrace(attemptCtx, &httptrace.ClientTrace{
		WroteHeaders: func() { written.Store(true) },
	})
	req, err := http.NewRequestWithContext(attemptCtx, op.method, a.url, reader)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("fishaudio: cannot build %s: %w", op.endpoint(), err)
	}
	a.setHeaders(req)
	a.keys = c.apiKeys(req.Header.Get("Authorization"))
	if op.retry == retryNever {
		hideIdempotencyKey(req.Header)
	}

	if problem := headerProblem(req.Header); problem != "" {
		return 0, nil, nil, inputErrorf("fishaudio: %s: %s", op.endpoint(), problem)
	}
	resp, err := c.agentHTTP.Do(req)
	if err != nil {
		// The connection was opened and the request written: it may have
		// reached the API.
		if written.Load() {
			a.mayHaveReached = true
		}
		return 0, nil, nil, a.failure(ctx, attemptCtx, limit, err)
	}
	a.mayHaveReached = true
	data, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if location := resp.Header.Get(locationHeader); resp.StatusCode >= 300 && resp.StatusCode < 400 && location != "" {
		// The error keeps only the shown form, in its message and its
		// Header, so that printing it with %#v shows no secret either.
		shown := shownLocation(location, req.URL, a.keys...)
		header := resp.Header.Clone()
		header.Del(locationHeader)
		header.Set("Location", shown)
		return 0, nil, nil, &APIError{
			StatusCode: resp.StatusCode,
			Message: maskKey(op.endpoint()+" is redirected to ", a.keys...) + shown +
				maskKey(", which the SDK does not follow. Check the base URL", a.keys...),
			Body:   string(data),
			Header: header,
		}
	}
	if readErr != nil && attemptCtx.Err() != nil {
		// The time ran out while the body was read: a timeout, also when
		// the status said to try again.
		return 0, nil, nil, a.failure(ctx, attemptCtx, limit, readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The status is known, so it is reported, also when its body
		// could not be read to the end.
		return 0, nil, nil, buildAPIError(resp.StatusCode, resp.Status, string(data), resp.Header, false, a.keys...)
	}
	if readErr != nil {
		return 0, nil, nil, a.failure(ctx, attemptCtx, limit, readErr)
	}
	return resp.StatusCode, resp.Header, data, nil
}

// failure is the error of an attempt that got no complete answer.
func (a *attempt) failure(ctx, attemptCtx context.Context, limit time.Duration, err error) error {
	keys := a.keys
	op := a.op
	if ctx.Err() != nil {
		// The caller canceled or its deadline passed.
		return fmt.Errorf("%s: %w", op.endpoint(), ctx.Err())
	}
	check := ""
	if a.mayHaveReached && op.retry != retryRead {
		check = a.lostNote()
	}
	var netErr net.Error
	if attemptCtx.Err() != nil || (errors.As(err, &netErr) && netErr.Timeout()) {
		// The attempt's own deadline, or one of the transport's own, such
		// as ResponseHeaderTimeout.
		msg := fmt.Sprintf("%s did not answer within %s. Set RequestOptions.Timeout to wait longer%s",
			op.endpoint(), limit, check)
		msg = maskKey(msg, keys...)
		return &timeoutError{msg: msg, err: err, conn: &APIConnectionError{err: err, msg: msg, timeout: true}}
	}
	// A failed attempt that got no response, or whose response was lost
	// before its end. It is sent again for a read.
	err = fmt.Errorf("%s: connection failed: %w%s", op.endpoint(), err, check)
	return &APIConnectionError{err: err, msg: maskKey(err.Error(), keys...)}
}

// timeoutError is an attempt that did not get its answer within its time
// limit. It is never sent again. errors.Is(err, context.DeadlineExceeded)
// is true, and so is Timeout(). errors.As finds an *APIConnectionError in it,
// whose Timeout is true; Unwrap gives the transport's error, as before
// APIConnectionError existed.
type timeoutError struct {
	msg  string
	err  error
	conn *APIConnectionError
}

func (e *timeoutError) Error() string { return e.msg }
func (e *timeoutError) Unwrap() error { return e.err }
func (e *timeoutError) Timeout() bool { return true }
func (e *timeoutError) Is(target error) bool {
	return target == context.DeadlineExceeded
}

// As gives errors.As the *APIConnectionError.
func (e *timeoutError) As(target any) bool {
	if p, ok := target.(**APIConnectionError); ok && e.conn != nil {
		*p = e.conn
		return true
	}
	return false
}

// IsFishAudioError marks it as an error of the SDK.
func (e *timeoutError) IsFishAudioError() {}

func (a *attempt) setHeaders(req *http.Request) {
	setAuthorization(req.Header, a.client.apiKey)
	req.Header.Set("User-Agent", userAgent)
	if a.contentType != "" {
		req.Header.Set("Content-Type", a.contentType)
	}
	for k, v := range a.options.headers {
		if http.CanonicalHeaderKey(k) == "User-Agent" {
			req.Header.Set("User-Agent", userAgentWith(v))
			continue
		}
		req.Header.Set(k, v)
	}
	if a.key != "" {
		req.Header.Set("Idempotency-Key", a.key)
	}
}

// hideIdempotencyKey keeps net/http from sending a write again by itself.
// net/http resends a request that carries an Idempotency-Key or
// X-Idempotency-Key header when a reused connection is lost after the
// request was written; a write of retry class never is sent once. The
// header still goes out (header names are not case-sensitive on the wire),
// but under a key net/http does not look up.
func hideIdempotencyKey(h http.Header) {
	for _, name := range []string{"Idempotency-Key", "X-Idempotency-Key"} {
		if v, ok := h[name]; ok {
			delete(h, name)
			h[strings.ToLower(name)] = v
		}
	}
}

// retryDelay says whether a failed attempt may be sent again, and after how
// long.
func retryDelay(err error, op *operation, retries int) (time.Duration, bool) {
	var conn *APIConnectionError
	if errors.As(err, &conn) && !conn.Timeout() {
		return backoff(retries), true
	}
	var api *APIError
	if !errors.As(err, &api) {
		return 0, false
	}
	status := api.StatusCode
	retryable := status == 408 || status == 429 || status >= 500 ||
		(op.retry == retryIdempotency && status == 409 && api.Reason == "idempotency_key_conflict")
	if !retryable {
		return 0, false
	}
	if wait, ok := api.RetryAfter.Get(); ok {
		if wait > maxRetryAfter {
			return 0, false
		}
		return wait, true
	}
	return backoff(retries), true
}

// backoff is 0.5 s doubled for each earlier resend, up to 8 s, less up to
// a quarter at random.
func backoff(retries int) time.Duration {
	base := float64(500*time.Millisecond) * math.Pow(2, float64(min(retries, 4)))
	return time.Duration(base * (1 - mathrand.Float64()/4))
}

// idempotencyKey returns the key of a dial: the caller's, else one in the
// extra headers, else a new one. It is the same on every attempt. Of the
// other calls, only Client.Request takes the caller's key, and sends it as
// is.
func idempotencyKey(op *operation, o callOptions) (string, error) {
	if op.retry != retryIdempotency {
		if !o.idempotencyKey.IsSet() {
			return "", nil
		}
		if !op.custom {
			return "", inputErrorf("fishaudio: IdempotencyKey applies only to Agents.Calls.Create; "+
				"%s does not take one. Leave it out, or send the header with AdditionalHeaders", op.endpoint())
		}
	}
	key, given := o.idempotencyKey.Get()
	if !given && o.idempotencyKey.IsNull() {
		return "", inputErrorf("fishaudio: the idempotency key is null. Pass a unique one, or leave it out and the SDK makes one")
	}
	if !given {
		for k, v := range o.headers {
			if http.CanonicalHeaderKey(k) == "Idempotency-Key" {
				key, given = v, true
			}
		}
	}
	if !given {
		return newUUID()
	}
	if strings.TrimSpace(key) == "" {
		return "", inputErrorf("fishaudio: the idempotency key is blank. Pass a unique one, or leave it out and the SDK makes one")
	}
	return key, nil
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("fishaudio: cannot make an idempotency key: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// fillPath puts the escaped ids into the path. An id that would address
// another resource, such as the whole collection, is refused.
func fillPath(op *operation) (string, error) {
	path := op.path
	for _, id := range op.pathParams {
		start := strings.IndexByte(path, '{')
		end := strings.IndexByte(path, '}')
		if start < 0 || end < start {
			return "", inputErrorf("fishaudio: %s has fewer ids than given", op.path)
		}
		name := path[start+1 : end]
		switch strings.TrimSpace(id) {
		case "", ".", "..":
			return "", inputErrorf("fishaudio: %s is %q, which is not an id (%s)", name, id, op.path)
		}
		path = path[:start] + escapeID(id) + path[end+1:]
	}
	return path, nil
}

// buildQuery returns the query: the fields of params tagged query, then the
// extra query parameters, then the pager's values.
func buildQuery(op *operation, o callOptions) url.Values {
	query := url.Values{}
	// The function never fails, so neither does eachField.
	_ = eachField(op.params, "query", func(name string, v reflect.Value) error {
		for _, s := range queryValues(v) {
			query.Add(name, s)
		}
		return nil
	})
	for k, v := range op.rawQuery {
		query[k] = v
	}
	for k, v := range o.query {
		query.Set(k, v)
	}
	for k, v := range op.query {
		query.Del(k)
		for _, s := range v {
			if s != "" {
				query.Add(k, s)
			}
		}
	}
	return query
}

// queryValues is a query field as text: one value, one per item of a list,
// or none for an absent field.
func queryValues(v reflect.Value) []string {
	for v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return nil
	}
	if _, ok := v.Interface().(optional); ok {
		// Absent and null are both left out: a query has no null.
		value, ok := optGet(v)
		if !ok {
			return nil
		}
		v = value
	}
	if v.Kind() == reflect.Slice {
		var out []string
		for i := 0; i < v.Len(); i++ {
			out = append(out, queryValues(v.Index(i))...)
		}
		return out
	}
	switch v.Kind() {
	case reflect.String:
		return []string{v.String()}
	case reflect.Bool:
		return []string{strconv.FormatBool(v.Bool())}
	case reflect.Int, reflect.Int64, reflect.Int32:
		return []string{strconv.FormatInt(v.Int(), 10)}
	case reflect.Float64, reflect.Float32:
		return []string{strconv.FormatFloat(v.Float(), 'g', -1, 64)}
	}
	return []string{fmt.Sprint(v.Interface())}
}

// buildBody returns the body and its Content-Type.
func buildBody(op *operation, o callOptions) ([]byte, string, error) {
	switch op.body {
	case "json":
		fields, err := bodyFields(op.params)
		if err != nil {
			return nil, "", err
		}
		data, err := writeObject(fields, o.body)
		return data, "application/json", err
	case "multipart":
		return buildForm(op, o.body)
	case "raw":
		data, err := rawBody(op.raw, o.body)
		return data, "application/json", err
	case "":
		if len(o.body) > 0 {
			return nil, "", inputErrorf("fishaudio: %s has no body. Use AdditionalQueryParams instead", op.endpoint())
		}
		return nil, "", nil
	}
	return nil, "", inputErrorf("fishaudio: %s: a %s body is not supported in this version", op.endpoint(), op.body)
}

// bodyFields returns the fields of a JSON body. A type of the API is written
// by its own MarshalJSON, which fills in the tag of a union member, such as
// the provider of a PhoneNumberPurchasePayload; a request struct made for
// one operation has none, and its fields tagged json are written.
func bodyFields(params any) ([]jsonField, error) {
	m, ok := params.(json.Marshaler)
	if v := reflect.ValueOf(params); !ok || v.Kind() == reflect.Pointer && v.IsNil() {
		return objectFields(params, "json")
	}
	data, err := m.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return splitObject(data)
}

// splitObject returns the fields of a JSON object, in their order.
func splitObject(data []byte) ([]jsonField, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); !json.Valid(data) || err != nil || tok != json.Delim('{') {
		return nil, inputErrorf("fishaudio: the body is not a JSON object: %s", data)
	}
	var fields []jsonField
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		fields = append(fields, jsonField{tok.(string), value})
	}
	return fields, nil
}

// eachField calls fn with every field of the struct params points to whose
// tag key gives it a name. A nil params has no fields.
func eachField(params any, key string, fn func(name string, v reflect.Value) error) error {
	v := reflect.ValueOf(params)
	if !v.IsValid() || (v.Kind() == reflect.Pointer && v.IsNil()) {
		return nil
	}
	v = reflect.Indirect(v)
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get(key), ",")
		if name == "" || name == "-" || !t.Field(i).IsExported() {
			continue
		}
		if err := fn(name, v.Field(i)); err != nil {
			return err
		}
	}
	return nil
}

type jsonField struct {
	name  string
	value json.RawMessage
}

// objectFields returns the fields of a struct tagged key, as JSON, leaving
// out an absent Opt.
func objectFields(params any, key string) ([]jsonField, error) {
	var fields []jsonField
	err := eachField(params, key, func(name string, v reflect.Value) error {
		if isAbsent(v.Interface()) {
			return nil
		}
		data, err := json.Marshal(v.Interface())
		if err != nil {
			return inputErrorf("fishaudio: %s: %w", name, err)
		}
		fields = append(fields, jsonField{name, data})
		return nil
	})
	return fields, err
}

// writeObject writes fields as a JSON object. An extra field replaces the
// field of the same name, and the others are added at the end. An absent
// Opt among them takes the field of that name out, as in a form.
func writeObject(fields []jsonField, extra map[string]any) ([]byte, error) {
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if isAbsent(extra[k]) {
			fields = slices.DeleteFunc(fields, func(f jsonField) bool { return f.name == k })
			continue
		}
		data, err := json.Marshal(extra[k])
		if err != nil {
			return nil, inputErrorf("fishaudio: AdditionalBodyParams[%q]: %w", k, err)
		}
		replaced := false
		for i := range fields {
			if fields[i].name == k {
				fields[i].value, replaced = data, true
			}
		}
		if !replaced {
			fields = append(fields, jsonField{k, data})
		}
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			buf.WriteByte(',')
		}
		name, _ := json.Marshal(f.name)
		buf.Write(name)
		buf.WriteByte(':')
		buf.Write(f.value)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// marshalObject is the MarshalJSON of a generated type: its fields, with an
// absent Opt left out.
func marshalObject(v any) ([]byte, error) {
	fields, err := objectFields(v, "json")
	if err != nil {
		return nil, err
	}
	return writeObject(fields, nil)
}

// unmarshalObject is the UnmarshalJSON of a generated type: it decodes data
// into v (a pointer to the type's plain form) as far as the types allow, and
// keeps data in raw. A field of an unexpected type is left at its zero
// value, as a new value of the API must not make the whole answer fail.
func unmarshalObject(data []byte, v any, raw *json.RawMessage) error {
	err := json.Unmarshal(data, v)
	var typeErr *json.UnmarshalTypeError
	if err != nil && !errors.As(err, &typeErr) {
		return err
	}
	*raw = append(json.RawMessage(nil), data...)
	return nil
}

// escapeID escapes an id for a path as JavaScript's encodeURIComponent does,
// so the three SDKs send the same bytes: everything but letters, digits and
// -_.!~*'() is percent-encoded, "/" included.
func escapeID(id string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// unionTag returns the string at key data's exact key (encoding/json would
// also match another case), which names the member of a union.
func unionTag(data []byte, key string) (string, bool) {
	var head map[string]json.RawMessage
	if json.Unmarshal(data, &head) != nil {
		return "", false
	}
	var tag string
	if raw := bytes.TrimSpace(head[key]); len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &tag) != nil {
		return "", false
	}
	return tag, true
}

// shownLocation is where a redirect points, for an error message: the
// scheme, host and still-encoded path of an http(s) address, resolved
// against the request's URL as a browser would; only the scheme of any other
// address. The user and password, the query and the fragment can hold
// credentials (signed URLs, tokens), and error messages end up in logs. It
// is cut at 300 characters, as in the Python and TypeScript SDKs.
func shownLocation(location string, base *url.URL, keys ...string) string {
	location = strings.TrimSpace(location)
	if i := strings.IndexByte(location, ':'); i > 0 {
		// For http and https a browser reads "http:host/path" and
		// "https:////host/path" as "scheme://host/path", whatever the
		// number of slashes (or backslashes) after the colon.
		if scheme := strings.ToLower(location[:i]); scheme == "http" || scheme == "https" {
			location = scheme + "://" + strings.TrimLeft(location[i+1:], `/\`)
		}
	}
	u, err := url.Parse(location)
	if err != nil {
		return "an address that is not a URL"
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	scheme := strings.ToLower(u.Scheme)
	shown := "a " + scheme + ": address"
	if scheme == "http" || scheme == "https" {
		masked := maskPath(u, keys...)
		path := u.EscapedPath()
		if path == "" {
			path = "/"
		}
		shown = scheme + "://" + u.Host + path
		if masked {
			shown = strings.ReplaceAll(shown, escapedRedacted, redacted)
		}
	}
	// Mask before the cut, so that no part of a key is left.
	shown = maskKey(shown, keys...)
	if r := []rune(shown); len(r) > 300 {
		return string(r[:299]) + "…"
	}
	return shown
}
