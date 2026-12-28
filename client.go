package fishaudio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/vmihailenco/msgpack/v5"
)

const (
	// DefaultBaseURL is the default Fish Audio API base URL.
	DefaultBaseURL = "https://api.fish.audio"

	// DefaultTimeout is the time limit of each HTTP request when WithTimeout
	// is not given. It covers the whole request, the response body included,
	// except for text to speech over HTTP (TTS.Stream, TTS.Convert,
	// TTS.StreamWithTimestamps, TTS.ConvertWithTimestamps): there
	// the response headers must arrive within DefaultTimeout, and then the
	// SDK cancels the request only when one Read or Close of the audio has
	// not returned within DefaultTimeout. Each read that returns starts a fresh
	// limit and there is no limit on the total, which the call's context
	// bounds; a stream whose reads keep returning is not cut, however long.
	// With a context type of your own that passes its deadline on late, this
	// limit's timeout may be reported before the context's error.
	DefaultTimeout = 240 * time.Second

	// Version is the SDK version.
	Version = "1.18.1" // x-release-please-version
)

// product is the SDK's product, fish-audio-go/<Version>: the format every Fish
// Audio SDK sends (one RFC 9110 product, token "/" token), so the API can tell
// which SDK and version made a request.
const product = "fish-audio-go/" + Version

// userAgent is what the SDK sends: the product and a comment with the Go
// version and the OS, e.g. "fish-audio-go/1.2.0 (go 1.24.1; linux)". It is
// computed once.
var userAgent = buildUserAgent(runtime.Version(), runtime.GOOS)

// buildUserAgent returns "<product> (go <go version>; <os>)". It includes
// only the runtime, its version and the OS family: nothing that identifies a
// person or machine.
func buildUserAgent(goVersion, goos string) string {
	version := strings.TrimPrefix(commentValue(goVersion), "go")
	if version == "" {
		version = "unknown"
	}
	return product + " (go " + version + "; " + commentValue(strings.ToLower(goos)) + ")"
}

// commentValue makes a value safe inside an RFC 9110 comment. It keeps the
// leading run of letters, digits and "._+-" (at most 32 bytes) and drops the
// rest, so "(", ")", "\", whitespace and control characters never reach the
// header. It returns "unknown" when nothing usable is left.
func commentValue(value string) string {
	value = strings.TrimSpace(value)
	end := 0
	for end < len(value) && end < 32 && isCommentSafe(value[end]) {
		end++
	}
	if end == 0 {
		return "unknown"
	}
	return value[:end]
}

func isCommentSafe(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '.' || c == '_' || c == '+' || c == '-'
}

// userAgentWith returns the User-Agent to send: the SDK's product and runtime
// comment, followed by the caller's value if there is one. A caller's value is
// appended rather than allowed to replace the SDK's, as in the other Fish
// Audio SDKs, so an app can name itself without hiding which SDK made the
// request.
func userAgentWith(caller string) string {
	caller = strings.TrimSpace(caller)
	if caller == userAgent || strings.HasPrefix(caller, userAgent+" ") {
		caller = strings.TrimSpace(caller[len(userAgent):])
	}
	if caller == "" {
		return userAgent
	}
	return userAgent + " " + caller
}

// Client is the Fish Audio API client.
type Client struct {
	apiKey     string
	baseURL    string
	timeout    time.Duration
	timeoutSet bool
	httpClient *http.Client
	// agentHTTP is the client of client.Agents; see agentHTTPClient.
	agentHTTP  *http.Client
	maxRetries int

	// audioClient and audioLimit serve HTTP text to speech in the default
	// configuration (no WithTimeout, and no caller client with its own
	// Timeout): a copy of httpClient without Timeout, and the limit on the
	// wait for the response and on each read of the audio. Otherwise
	// audioLimit is 0 and TTS uses httpClient like every other call.
	audioClient *http.Client
	audioLimit  time.Duration

	// Services
	TTS     *TTSService
	ASR     *ASRService
	Duplex  *DuplexService
	Voices  *VoicesService
	Account *AccountService
	// Auth mints one-time tokens for browser, mobile and desktop clients.
	Auth *AuthService
	// Agents is the Agent API: agents, sessions, calls, tools and the rest.
	Agents *AgentsService
}

// NewClient creates a new Fish Audio API client.
//
// If no API key is provided via WithAPIKey, it will fall back to the FISH_API_KEY environment variable.
func NewClient(opts ...ClientOption) *Client {
	c := &Client{
		baseURL:    DefaultBaseURL,
		timeout:    DefaultTimeout,
		maxRetries: defaultMaxRetries,
	}

	for _, opt := range opts {
		opt(c)
	}

	// Fall back to env var if no API key was set via options. Whitespace
	// around the key, such as the newline at the end of a secret file, is
	// not part of it; a key of only spaces is still a key given, and does
	// not fall back.
	if c.apiKey == "" {
		c.apiKey = os.Getenv("FISH_API_KEY")
	}
	c.apiKey = strings.TrimSpace(c.apiKey)

	defaultPolicy := !c.timeoutSet && (c.httpClient == nil || c.httpClient.Timeout <= 0)
	switch {
	case c.httpClient == nil:
		c.httpClient = &http.Client{Timeout: c.timeout}
	case c.timeoutSet || c.httpClient.Timeout <= 0:
		// The caller's client is never modified: a timeout from WithTimeout, or
		// DefaultTimeout for a client without one, goes on a shallow copy that
		// shares its Transport, Jar and CheckRedirect.
		hc := *c.httpClient
		hc.Timeout = c.timeout
		c.httpClient = &hc
	default:
		// A client with its own Timeout is used as given.
		c.timeout = c.httpClient.Timeout
	}
	if defaultPolicy {
		// Same Transport, Jar and CheckRedirect, so one connection pool.
		ac := *c.httpClient
		ac.Timeout = 0
		c.audioClient = &ac
		c.audioLimit = DefaultTimeout
	}

	// Initialize services
	c.TTS = &TTSService{client: c}
	c.ASR = &ASRService{client: c}
	c.Duplex = &DuplexService{client: c}
	c.Voices = &VoicesService{client: c}
	c.Account = &AccountService{client: c}
	c.Auth = &AuthService{Tokens: &AuthTokensService{client: c}}
	c.agentHTTP = agentHTTPClient(c.httpClient)
	c.Agents = newAgentsService(c)

	return c
}

// Close closes the HTTP client's idle connections.
func (c *Client) Close() error {
	c.httpClient.CloseIdleConnections()
	return nil
}

// msgpackBody is a request body that doRequest sends as MessagePack instead
// of JSON.
type msgpackBody struct{ value any }

// doRequest performs an HTTP request with authentication through httpClient.
func (c *Client) doRequest(ctx context.Context, method, path string, body interface{}, opts *RequestOptions) (*http.Response, error) {
	req, err := c.newRequest(ctx, method, path, body, opts)
	if err != nil {
		return nil, err
	}
	resp, stalled, err := c.sendRequest(c.httpClient, req, nil)
	if stalled {
		err = &stalledBodyError{err}
	}
	return resp, err
}

// newRequest builds an authenticated request. The body is sent as JSON, or
// as MessagePack when it is a msgpackBody.
func (c *Client) newRequest(ctx context.Context, method, path string, body interface{}, opts *RequestOptions) (*http.Request, error) {
	url := c.baseURL + path

	var bodyReader io.Reader
	contentType := "application/json"
	if body != nil {
		var data []byte
		var err error
		if mp, ok := body.(msgpackBody); ok {
			data, err = msgpack.Marshal(mp.value)
			contentType = "application/msgpack"
		} else {
			data, err = json.Marshal(body)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Set headers
	setAuthorization(req.Header, c.apiKey)
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}

	// Apply request options
	if opts != nil {
		for k, v := range opts.AdditionalHeaders {
			if http.CanonicalHeaderKey(k) == "User-Agent" {
				req.Header.Set("User-Agent", userAgentWith(v))
				continue
			}
			req.Header.Set(k, v)
		}
		if len(opts.AdditionalQueryParams) > 0 {
			q := req.URL.Query()
			for k, v := range opts.AdditionalQueryParams {
				q.Add(k, v)
			}
			req.URL.RawQuery = q.Encode()
		}
	}

	return req, nil
}

func checkHeaderValues(header http.Header) error {
	if problem := headerProblem(header); problem != "" {
		return inputErrorf("fishaudio: %s", problem)
	}
	return nil
}

// headerProblem names the offending header but never prints its value.
func headerProblem(header http.Header) string {
	for name, values := range header {
		if problem := headerFieldProblem(name, values, false); problem != "" {
			return problem
		}
	}
	return ""
}

// Check the RFC 7230 token rule before comparing names. A malformed name
// may include a credential after the first invalid character.
func headerFieldProblem(name string, values []string, caller bool) string {
	if name == "" {
		return "header name is empty"
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		if 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' {
			continue
		}
		if strings.IndexByte("!#$%&'*+-.^_`|~", b) < 0 {
			return fmt.Sprintf("header name contains an invalid character after %q", name[:i])
		}
	}
	// userAgentWith trims the caller's value. Check final headers as sent.
	trim := caller && strings.EqualFold(name, "User-Agent")
	for _, value := range values {
		if trim {
			value = strings.TrimSpace(value)
		}
		for i := 0; i < len(value); i++ {
			b := value[i]
			if b == '\r' || b == '\n' {
				return fmt.Sprintf("header %q value contains a line break (CR or LF)", name)
			}
			if b == 0x7f || b < ' ' && b != '\t' {
				return fmt.Sprintf("header %q value contains a control character", name)
			}
		}
	}
	return ""
}

func requestURLError(req *http.Request, err error) error {
	op := req.Method[:1] + strings.ToLower(req.Method[1:])
	return &url.Error{Op: op, URL: req.URL.Redacted(), Err: err}
}

// send sends req with hc and turns a status other than 2xx into an error, as
// a 3xx that net/http did not follow holds no result. note is the writeNote of
// a write, nil for a read.
func (c *Client) send(hc *http.Client, req *http.Request, note *writeNote) (*http.Response, error) {
	resp, _, err := c.sendRequest(hc, req, note)
	return resp, err
}

// sendRequest is send. stalled says that the time ran out while the body of
// an error response was read.
func (c *Client) sendRequest(hc *http.Client, req *http.Request, note *writeNote) (_ *http.Response, stalled bool, _ error) {
	if err := checkHeaderValues(req.Header); err != nil {
		return nil, false, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, false, requestFailed(req.Context(), resp, err, note.text())
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		stalled, err := readResponseError(resp)
		return nil, stalled, err
	}
	return resp, false, nil
}

// stalledBodyError marks the error of a read whose error response stopped
// before its end, so that it is not sent again. doJSONRequest takes the mark
// off: callers get the *APIError itself.
type stalledBodyError struct{ error }

func (e *stalledBodyError) Unwrap() error { return e.error }

// responseError reads an error response's body and closes it. A 101 has no
// body: resp.Body is then the open connection, and a read from it would wait
// past the context and every timeout.
func (c *Client) responseError(resp *http.Response) error {
	_, err := readResponseError(resp)
	return err
}

// readResponseError is responseError. stalled says that the time ran out
// while the body was read.
func readResponseError(resp *http.Response) (stalled bool, err error) {
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 {
		return false, responseAPIError(resp, nil, nil)
	}
	bodyBytes, readErr := io.ReadAll(resp.Body)
	var netErr net.Error
	stalled = errors.As(readErr, &netErr) && netErr.Timeout()
	return stalled, responseAPIError(resp, bodyBytes, readErr)
}

// doJSONRequest performs an HTTP request and decodes the JSON response. A
// GET, as the voice and account reads are, is sent again as the reads of
// client.Agents are (see sendAgain and WithMaxRetries); any other method once.
func (c *Client) doJSONRequest(ctx context.Context, method, path string, body interface{}, result interface{}, opts *RequestOptions) error {
	op := &operation{method: method, path: path, retry: retryNever}
	if method == http.MethodGet {
		op.retry = retryRead
		op.errorAtDeadline = true
	}
	err := sendAgain(ctx, op, c.maxRetries, func() error {
		return c.doJSONRequestOnce(ctx, method, path, body, result, opts)
	})
	var stalled *stalledBodyError
	if errors.As(err, &stalled) {
		return stalled.error
	}
	return err
}

// doJSONRequestOnce is one attempt of doJSONRequest. An error status closes
// its response in responseError.
func (c *Client) doJSONRequestOnce(ctx context.Context, method, path string, body interface{}, result interface{}, opts *RequestOptions) error {
	resp, err := c.doRequest(ctx, method, path, body, opts)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if result != nil {
		return decodeObject(ctx, resp, result)
	}

	return nil
}

// maxNotObjectBody bounds the bytes of a body that is not a JSON object kept
// in the APIError's Body, and the bytes read to find that out.
const maxNotObjectBody = 64 << 10

// decodeObject decodes a response body that must be a JSON object into
// result, with a streaming decoder. Any other body, such as an empty body or
// a proxy's HTML page sent with 200, gives an *APIError with the response's
// status and headers and at most maxNotObjectBody bytes of the body, as the
// body holds no result. The body is read only until that is known.
func decodeObject(ctx context.Context, resp *http.Response, result any) error {
	seen := &cappedBuffer{limit: maxNotObjectBody}
	body := newCancelBody(ctx, resp)
	r := bufio.NewReader(io.TeeReader(body, seen))
	notObject := func() error {
		// Once the call is over, the body may be cut: that is not the API's mistake.
		if err := body.over(); err != nil {
			return fmt.Errorf("failed to decode response: %w", err)
		}
		err := &APIError{
			StatusCode: resp.StatusCode,
			Message:    "the response body is not a JSON object",
			Body:       seen.String(),
			Header:     resp.Header,
		}
		return diagnosed(err, true, "")
	}
	for skipped := 0; ; skipped++ {
		b, err := r.ReadByte()
		if err == io.EOF {
			return notObject()
		}
		if err != nil {
			return fmt.Errorf("failed to decode response: %w", err)
		}
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			if skipped < maxNotObjectBody {
				continue
			}
		} else if b == '{' {
			_ = r.UnreadByte()
			break
		}
		// Read up to the cap, so Body shows the start of the body.
		_, _ = io.Copy(io.Discard, io.LimitReader(r, maxNotObjectBody))
		return notObject()
	}
	if err := json.NewDecoder(r).Decode(result); err != nil {
		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) || errors.Is(err, io.ErrUnexpectedEOF) {
			return notObject()
		}
		return fmt.Errorf("failed to decode response: %w", err)
	}
	return nil
}

// cancelBody is a response body whose end is never that of its context. A body
// that ends once the call was canceled or timed out may be cut, although the end
// looks regular:
//   - A server that sees the client leave may still end its response in good
//     order before the connection is gone. Only a Content-Length tells such a
//     body from a whole one.
//   - From Go 1.23, net/http returns the cause of a canceled context from a
//     body read, and the cause may be io.EOF.
//
// Such a read returns the context's error instead, which does not match io.EOF.
// An end that was read before the cancellation stays the end. The body of an
// error status keeps its regular end, as the status is reported in any case.
type cancelBody struct {
	io.ReadCloser
	ctx     context.Context
	request context.Context // ends also with the Timeout of the http.Client
	result  bool            // a success status, whose body must be whole
	sized   bool            // has a Content-Length: io.EOF comes only once it is reached
	end     error           // what the read that ended the body returned
}

func newCancelBody(ctx context.Context, resp *http.Response) *cancelBody {
	b := &cancelBody{ReadCloser: resp.Body, ctx: ctx, request: ctx,
		result: resp.StatusCode >= 200 && resp.StatusCode < 300, sized: resp.ContentLength >= 0}
	if resp.Request != nil {
		b.request = resp.Request.Context()
	}
	return b
}

// over is the error of the call's context, or of its time limit, once done. A
// transport may cancel a context of its own at the end of a body to free it, so
// of the request's context only a passed deadline counts.
func (b *cancelBody) over() error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	if err := b.request.Err(); errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

func (b *cancelBody) Read(p []byte) (int, error) {
	if b.end != nil {
		return 0, b.end
	}
	n, err := b.ReadCloser.Read(p)
	// A body cut short ends with io.ErrUnexpectedEOF, as does a gzip body whose
	// io.EOF came too early.
	if err == io.EOF || err == io.ErrUnexpectedEOF { //nolint:errorlint // both come unwrapped
		if over := b.over(); over != nil && b.hides(err) {
			err = over
		}
		b.end = err
	}
	return n, err
}

// hides reports whether end, read once the call was over, may hide that.
func (b *cancelBody) hides(end error) bool {
	if context.Cause(b.ctx) == end { //nolint:errorlint // the cause itself
		return end == io.EOF //nolint:errorlint // as above; any other cause is returned as it is
	}
	return b.result && (end != io.EOF || !b.sized) //nolint:errorlint // as above
}

// cappedBuffer keeps the first limit bytes written to it and drops the rest.
type cappedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// setAuthorization sends the API key. Without a key no Authorization header
// is sent: the API's public endpoints, such as an agent's widget, take none.
func setAuthorization(h http.Header, apiKey string) {
	if apiKey != "" {
		h.Set("Authorization", "Bearer "+apiKey)
	}
}
