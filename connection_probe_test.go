package fishaudio

// The probe of what every call returns when no response arrives. It uses
// only what v1.8.3 already had, so that the same file, copied into a v1.8.3
// checkout, records the answers that testdata/connection_v1.8.3.json holds:
//
//	FISHAUDIO_PROBE_OUT=/tmp/v183.json go test -run TestConnectionProbeRecord .
//
// api_connection_error_test.go compares the answers of this version with them.

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// probeLimit is the time limit of the SDK, and the caller's, in the probe.
// The limit on opening a WebSocket is longer, so that a caller's limit
// always ends first.
const (
	probeLimit   = 150 * time.Millisecond
	probeWSLimit = 4 * probeLimit
)

// probeFamily is one call of each kind of call path.
type probeFamily struct {
	name string
	call func(ctx context.Context, c *Client) error
	// ws: the call opens a WebSocket.
	ws bool
	// audioLimit: the SDK's own timeout is the default limit of HTTP text
	// to speech, not WithTimeout.
	audioLimit bool
}

var probeFamilies = []probeFamily{
	{name: "Agents.List", call: func(ctx context.Context, c *Client) error {
		_, err := c.Agents.List(ctx, nil)
		return err
	}},
	{name: "Agents.Create", call: func(ctx context.Context, c *Client) error {
		_, err := c.Agents.Create(ctx, &AgentCreatePayload{})
		return err
	}},
	{name: "Request.GET", call: func(ctx context.Context, c *Client) error {
		_, err := c.Request(ctx, "GET", "/v1/agent/llm-models", nil)
		return err
	}},
	{name: "Request.POST", call: func(ctx context.Context, c *Client) error {
		_, err := c.Request(ctx, "POST", "/v1/agent/sessions", &RequestParams{Body: map[string]any{"a": 1}})
		return err
	}},
	{name: "TTS.Convert", audioLimit: true, call: func(ctx context.Context, c *Client) error {
		_, err := c.TTS.Convert(ctx, &ConvertParams{Text: "hello"})
		return err
	}},
	{name: "TTS.Stream", call: func(ctx context.Context, c *Client) error {
		s, err := c.TTS.Stream(ctx, &StreamParams{Text: "hello"})
		if s != nil {
			_ = s.Close()
		}
		return err
	}},
	{name: "ASR.Transcribe", call: func(ctx context.Context, c *Client) error {
		_, err := c.ASR.Transcribe(ctx, []byte("audio"), nil)
		return err
	}},
	{name: "Voices.List", call: func(ctx context.Context, c *Client) error {
		_, err := c.Voices.List(ctx, nil)
		return err
	}},
	{name: "Voices.Get", call: func(ctx context.Context, c *Client) error {
		_, err := c.Voices.Get(ctx, "v1")
		return err
	}},
	{name: "Voices.Create", call: func(ctx context.Context, c *Client) error {
		_, err := c.Voices.Create(ctx, &CreateVoiceParams{Title: "v", Voices: [][]byte{[]byte("a")}})
		return err
	}},
	{name: "Voices.Update", call: func(ctx context.Context, c *Client) error {
		return c.Voices.Update(ctx, "v1", &UpdateVoiceParams{Title: "v"})
	}},
	{name: "Voices.Delete", call: func(ctx context.Context, c *Client) error {
		return c.Voices.Delete(ctx, "v1")
	}},
	{name: "Account.GetCredits", call: func(ctx context.Context, c *Client) error {
		_, err := c.Account.GetCredits(ctx, nil)
		return err
	}},
	{name: "TTS.StreamWebSocket", ws: true, call: func(ctx context.Context, c *Client) error {
		s, err := c.TTS.StreamWebSocket(ctx, closedTextChan(), nil, nil)
		if s != nil {
			_ = s.Close()
		}
		return err
	}},
	{name: "ASR.StreamWebSocket", ws: true, call: func(ctx context.Context, c *Client) error {
		s, err := c.ASR.StreamWebSocket(ctx, make(chan []byte), nil, nil)
		if s != nil {
			_ = s.Close()
		}
		return err
	}},
}

// The failures, each before any response.
var probeKinds = []string{"refused", "reset", "tls", "sdk-timeout", "caller-cancel", "caller-deadline"}

// probeAnswer is what a caller could test on v1.8.3.
type probeAnswer struct {
	Outer          string `json:"outer"`
	Text           string `json:"text"`
	URLError       bool   `json:"url_error"`
	NetError       bool   `json:"net_error"`
	NetTimeout     bool   `json:"net_timeout"`
	OpError        bool   `json:"op_error"`
	WebSocketError bool   `json:"websocket_error"`
	APIError       bool   `json:"api_error"`
	FishAudioError bool   `json:"fish_audio_error"`
	Deadline       bool   `json:"deadline_exceeded"`
	Canceled       bool   `json:"canceled"`
	Refused        bool   `json:"econnrefused"`
	Reset          bool   `json:"econnreset"`
	// URLTimeout and URLTemporary are the *url.Error's own answers, which
	// ask its Err directly.
	URLTimeout   bool `json:"url_timeout"`
	URLTemporary bool `json:"url_temporary"`
	// Unwrap is the type errors.Unwrap gives; URLErr and WebSocketErr are
	// the types of the Err fields of the *url.Error and *WebSocketError
	// that errors.As finds.
	Unwrap       string `json:"unwrap"`
	URLErr       string `json:"url_err"`
	WebSocketErr string `json:"websocket_err"`
}

func probeObserve(err error, servers []string) probeAnswer {
	a := probeAnswer{Outer: fmt.Sprintf("%T", err), Text: probeNormalize(err, servers),
		Unwrap: fmt.Sprintf("%T", errors.Unwrap(err))}
	var ue *url.Error
	if errors.As(err, &ue) {
		a.URLError = true
		a.URLErr = fmt.Sprintf("%T", ue.Err)
		a.URLTimeout = ue.Timeout()
		a.URLTemporary = ue.Temporary() //nolint:staticcheck // a caller may still ask it
	}
	var ne net.Error
	if errors.As(err, &ne) {
		a.NetError, a.NetTimeout = true, ne.Timeout()
	}
	var oe *net.OpError
	a.OpError = errors.As(err, &oe)
	var we *WebSocketError
	if errors.As(err, &we) {
		a.WebSocketError = true
		a.WebSocketErr = fmt.Sprintf("%T", we.Err)
	}
	var api *APIError
	a.APIError = errors.As(err, &api)
	var fe FishAudioError
	a.FishAudioError = errors.As(err, &fe)
	a.Deadline = errors.Is(err, context.DeadlineExceeded)
	a.Canceled = errors.Is(err, context.Canceled)
	a.Refused = errors.Is(err, syscall.ECONNREFUSED)
	a.Reset = errors.Is(err, syscall.ECONNRESET)
	return a
}

var (
	probeClientPort = regexp.MustCompile(`127\.0\.0\.1:\d+`)
	// A WebSocket dial that ctx ends fails with the read on the connection
	// that ctx's deadline or its close ended, whichever came first.
	probeEndedRead = regexp.MustCompile(`(read tcp <client>-><server>): (i/o timeout|use of closed network connection)$`)
)

// probeNormalize is the error's text with what changes from run to run, or
// between systems, replaced: the servers' addresses, the client's port and
// the text of a TLS verification failure, which the OS's verifier writes.
func probeNormalize(err error, servers []string) string {
	text := err.Error()
	var cv *tls.CertificateVerificationError
	if errors.As(err, &cv) {
		text = strings.ReplaceAll(text, cv.Error(), "<tls verification error>")
	}
	for _, s := range servers {
		text = strings.ReplaceAll(text, s, "<server>")
	}
	text = probeClientPort.ReplaceAllString(text, "<client>")
	return probeEndedRead.ReplaceAllString(text, "$1: <ended read>")
}

// probeServers are the servers of the probe, shared by its cases.
type probeServers struct {
	reset, hang, tls string
	release          chan struct{}
}

func newProbeServers(t *testing.T) *probeServers {
	t.Helper()
	s := &probeServers{release: make(chan struct{})}
	// reset reads the whole request, then resets the connection: the
	// request reached the server, no response came back.
	reset := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetLinger(0)
		}
		_ = conn.Close()
	}))
	// hang reads the whole request and never answers.
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-s.release:
		}
	}))
	// tls has a certificate the client does not trust.
	untrusted := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	untrusted.Config.ErrorLog = log.New(io.Discard, "", 0)
	t.Cleanup(func() {
		close(s.release)
		reset.Close()
		hang.Close()
		untrusted.Close()
	})
	s.reset, s.hang, s.tls = reset.URL, hang.URL, untrusted.URL
	return s
}

// probeCase runs one family and one kind, and returns the addresses to
// hide in the text of its error, and the error.
func probeCase(t *testing.T, s *probeServers, f probeFamily, kind string) ([]string, error) {
	t.Helper()
	base := ""
	ctx := context.Background()
	opts := []ClientOption{WithAPIKey("test-key"), WithMaxRetries(0)}
	var setup func(*Client)
	switch kind {
	case "refused":
		base = refusedURL(t)
	case "reset":
		base = s.reset
	case "tls":
		base = s.tls
	case "sdk-timeout":
		base = s.hang
		switch {
		case f.ws:
			// set by the caller of probeCase: wsHandshakeTimeout
		case f.audioLimit:
			setup = func(c *Client) { c.audioLimit = probeLimit }
		default:
			opts = append(opts, WithTimeout(probeLimit))
		}
	case "caller-cancel":
		base = s.hang
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		timer := time.AfterFunc(probeLimit, cancel)
		t.Cleanup(func() { timer.Stop(); cancel() })
	case "caller-deadline":
		base = s.hang
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, probeLimit)
		t.Cleanup(cancel)
	default:
		t.Fatalf("unknown kind %q", kind)
	}
	c := NewClient(append(opts, WithBaseURL(base))...)
	if setup != nil {
		setup(c)
	}
	err := f.call(ctx, c)
	if err == nil {
		t.Fatalf("%s %s: no error", f.name, kind)
	}
	host := strings.TrimPrefix(strings.TrimPrefix(base, "http://"), "https://")
	return []string{host}, err
}

// probeAll runs every family and kind, families in parallel, and returns
// the errors by "family/kind".
func probeAll(t *testing.T) map[string]error {
	t.Helper()
	s := newProbeServers(t)
	saved := wsHandshakeTimeout
	wsHandshakeTimeout = probeWSLimit
	t.Cleanup(func() { wsHandshakeTimeout = saved })

	var mu sync.Mutex
	errs := map[string]error{}
	hosts := map[string][]string{}
	t.Run("probe", func(t *testing.T) {
		for _, f := range probeFamilies {
			f := f
			t.Run(f.name, func(t *testing.T) {
				t.Parallel()
				for _, kind := range probeKinds {
					h, err := probeCase(t, s, f, kind)
					mu.Lock()
					errs[f.name+"/"+kind] = err
					hosts[f.name+"/"+kind] = h
					mu.Unlock()
				}
			})
		}
	})
	probeHosts = hosts
	return errs
}

// probeHosts are the addresses of the last probeAll, by case.
var probeHosts map[string][]string

func probeAnswers(t *testing.T) (map[string]probeAnswer, map[string]error) {
	t.Helper()
	errs := probeAll(t)
	answers := map[string]probeAnswer{}
	for k, err := range errs {
		answers[k] = probeObserve(err, probeHosts[k])
	}
	return answers, errs
}

// TestConnectionProbeRecord writes the answers to FISHAUDIO_PROBE_OUT. It
// does nothing without it.
func TestConnectionProbeRecord(t *testing.T) {
	out := os.Getenv("FISHAUDIO_PROBE_OUT")
	if out == "" {
		t.Skip("FISHAUDIO_PROBE_OUT not set")
	}
	answers, _ := probeAnswers(t)
	keys := make([]string, 0, len(answers))
	for k := range answers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// One case per line.
	var buf strings.Builder
	buf.WriteString("{\n")
	for i, k := range keys {
		var line strings.Builder
		enc := json.NewEncoder(&line)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(map[string]probeAnswer{k: answers[k]}); err != nil {
			t.Fatal(err)
		}
		entry := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line.String()), "{"), "}")
		buf.WriteString("  " + entry)
		if i < len(keys)-1 {
			buf.WriteString(",")
		}
		buf.WriteString("\n")
	}
	buf.WriteString("}\n")
	if err := os.WriteFile(out, []byte(buf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}
