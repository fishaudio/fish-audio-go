package fishaudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vmihailenco/msgpack/v5"
)

const printKey = "sk-fish-LEAKTEST0123456789"
const callKey = "sk-fish-CALLTEST0123456789"

// Check both forms: fmt can skip a pointer receiver when it prints a value.
func checkPrinting(t *testing.T, ptr any) {
	t.Helper()
	for _, v := range []any{ptr, reflect.ValueOf(ptr).Elem().Interface()} {
		var leaks []string
		check := func(name, got string) {
			for _, key := range []string{printKey, callKey} {
				if strings.Contains(got, key) || strings.Contains(got, fmt.Sprintf("%x", key)) || strings.Contains(got, fmt.Sprintf("%X", key)) {
					leaks = append(leaks, name)
					break
				}
			}
		}
		// Not %p and %w: for a value they are wrong verbs (go vet reports them),
		// and fmt prints the fields of a wrong verb's argument without Format.
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%b", "%o", "%f", "%t", "%c", "%e", "%E", "%g", "%G", "%O", "%U", "%T", "%F"} {
			check(verb, fmt.Sprintf(verb, v))
		}
		check("Sprint", fmt.Sprint(v))
		check("Sprintln", fmt.Sprintln(v))
		if e, ok := v.(error); ok {
			check("Error", e.Error())
		}
		var buf bytes.Buffer
		writer := log.Writer()
		log.SetOutput(&buf)
		log.Print(v)
		log.SetOutput(writer)
		check("log.Print", buf.String())
		for name, h := range map[string]slog.Handler{"text": slog.NewTextHandler(&buf, nil), "json": slog.NewJSONHandler(&buf, nil)} {
			buf.Reset()
			slog.New(h).Info("print", "value", v, slog.Any("any", v))
			check("slog."+name, buf.String())
		}
		if data, err := json.Marshal(v); err == nil {
			check("Marshal", string(data))
		}
		if len(leaks) > 0 {
			t.Errorf("%T shows key with %v", v, leaks)
		}
	}
}

func checkPrintedError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("missing error")
	}
	var buf bytes.Buffer
	buf.WriteString(err.Error())
	fmt.Fprintf(&buf, " %v %s", err, err)
	for _, h := range []slog.Handler{slog.NewTextHandler(&buf, nil), slog.NewJSONHandler(&buf, nil)} {
		slog.New(h).Info("request failed", "error", err)
	}
	var api *APIError
	if errors.As(err, &api) {
		buf.WriteString(api.Message)
	}
	switch e := err.(type) {
	case *WebSocketError:
		buf.WriteString(e.Message)
	case *ASRRealtimeError:
		buf.WriteString(e.Message)
	case *DuplexError:
		buf.WriteString(e.Message)
	case *websocket.CloseError:
		buf.WriteString(e.Text)
	}
	if strings.Contains(buf.String(), printKey) || strings.Contains(buf.String(), callKey) {
		t.Errorf("%T shows a key: %s", err, buf.String())
	}
}

func TestCredentialServices(t *testing.T) {
	t.Setenv("FISH_API_KEY", printKey)
	for name, c := range map[string]*Client{"option": NewClient(WithAPIKey(printKey)), "env": NewClient()} {
		t.Run(name, func(t *testing.T) {
			var walk func(reflect.Value)
			walk = func(v reflect.Value) {
				checkPrinting(t, v.Interface())
				e := v.Elem()
				for i := 0; i < e.NumField(); i++ {
					if f := e.Field(i); e.Type().Field(i).IsExported() && f.Kind() == reflect.Pointer && f.Type().Elem().Kind() == reflect.Struct {
						walk(f)
					}
				}
			}
			walk(reflect.ValueOf(c))
			checkPrinting(t, &struct{ *DuplexService }{c.Duplex})
			checkPrinting(t, &struct{ DuplexService }{*c.Duplex})
		})
	}
}

func TestCredentialOptions(t *testing.T) {
	for _, opt := range []ClientOption{WithAPIKey(printKey), WithBaseURL("https://host/?key=" + printKey), WithTimeout(time.Second), WithHTTPClient(http.DefaultClient), WithMaxRetries(0)} {
		checkPrinting(t, &opt)
	}
	opt := Value(NewClient(WithAPIKey(printKey)))
	checkPrinting(t, &opt)
	for _, v := range []any{DefaultWebSocketOptions(), &RequestOptions{}, &RequestParams{}, &ASRProOptions{}, &DuplexReplyTextOptions{}, &BatchTimeoutError{}} {
		checkPrinting(t, v)
	}
}

func TestCredentialBaseURL(t *testing.T) {
	for _, base := range []string{"https://host/x?api_key=" + printKey, "https://" + printKey + ":pass@host/x?other=value#frag", "https://host/x#" + printKey} {
		c := NewClient(WithAPIKey(printKey), WithBaseURL(base))
		checkPrinting(t, c)
		checkPrinting(t, c.Account)
		if got := fmt.Sprint(c); !strings.Contains(got, `baseURL: "https://host/x"`) {
			t.Errorf("description: %s", got)
		}
	}
}

func credentialCalls() []probeFamily {
	return append(probeFamilies,
		probeFamily{name: "Agents.Get", call: func(ctx context.Context, c *Client) error { _, err := c.Agents.Get(ctx, "a"); return err }},
		probeFamily{name: "Auth.Tokens.Create", call: func(ctx context.Context, c *Client) error {
			_, err := c.Auth.Tokens.Create(ctx, &CreateEphemeralTokenParams{Scopes: []string{"tts:write"}})
			return err
		}},
		probeFamily{name: "Duplex.Converse", ws: true, call: func(ctx context.Context, c *Client) error {
			_, err := c.Duplex.Converse(ctx, make(chan []byte), pcm16Params(), nil)
			return err
		}},
	)
}

func TestCredentialStatus(t *testing.T) {
	long := strings.Repeat("x", 280)
	for _, tc := range []struct {
		name                string
		status              int
		kind, body, message string
	}{
		{"json", 400, "application/json", `{"message":"bad credential: Bearer ` + printKey + `"}`, "bad credential: Bearer [redacted]"},
		{"truncated", 400, "application/json", `{"message":"` + long + printKey + `"}`, long + "[redacted]"},
		{"plain", 401, "text/plain", "unauthorized Bearer " + printKey, "unauthorized Bearer [redacted]"},
		{"noEcho", 401, "text/plain", "unauthorized", "unauthorized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+printKey {
					t.Error("wrong authorization")
				}
				w.Header().Set("Content-Type", tc.kind)
				w.Header().Set("X-Request-Id", printKey)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			c := NewClient(WithAPIKey(printKey), WithBaseURL(server.URL))
			for _, p := range credentialCalls() {
				t.Run(p.name, func(t *testing.T) {
					err := p.call(context.Background(), c)
					checkPrintedError(t, err)
					var api *APIError
					if !errors.As(err, &api) || api.StatusCode != tc.status {
						t.Fatalf("wrong status: %v", err)
					}
					checkPrintedError(t, api)
					if api.Message != tc.message || api.Body != tc.body || api.Header.Get("X-Request-Id") != printKey || !strings.Contains(err.Error(), tc.message) {
						t.Errorf("message %q, body %q, header %v", api.Message, api.Body, api.Header)
					}
				})
			}
		})
	}
}

func TestCredentialConnection(t *testing.T) {
	old := wsHandshakeTimeout
	wsHandshakeTimeout = 100 * time.Millisecond
	defer func() { wsHandshakeTimeout = old }()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	for _, tc := range []struct{ name, base string }{{"refused", "http://127.0.0.1:1"}, {"timeout", server.URL}} {
		for _, p := range credentialCalls() {
			t.Run(tc.name+"/"+p.name, func(t *testing.T) {
				opts := []ClientOption{WithAPIKey(printKey), WithBaseURL(tc.base + "/x?api_key=" + printKey + "&other=keep"), WithMaxRetries(0)}
				if tc.name == "timeout" {
					opts = append(opts, WithTimeout(75*time.Millisecond))
				}
				err := p.call(context.Background(), NewClient(opts...))
				// Voices.Create and Update return a *url.Error whose URL is the caller's.
				if _, ok := err.(*url.Error); !ok {
					checkPrintedError(t, err)
				}
				var ce *APIConnectionError
				if !errors.As(err, &ce) || ce.Timeout() != (tc.name == "timeout") {
					t.Fatalf("wrong connection error: %v", err)
				}
				checkPrintedError(t, ce)
			})
		}
	}
}

func TestCredentialExtraErrors(t *testing.T) {
	for _, status := range []int{200, 302, 402, 403, 404, 409, 422, 429, 500, 418} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if status == 302 {
					w.Header().Set("Location", "/next/"+printKey+"/"+callKey)
				}
				w.Header().Set("X-Request-Id", printKey)
				w.WriteHeader(status)
				_, _ = fmt.Fprintf(w, `[{"message":%q}]`, r.Header.Get("Authorization"))
			}))
			defer server.Close()
			c := NewClient(WithBaseURL(server.URL), WithAPIKey(printKey), WithMaxRetries(0))
			ctx := context.Background()
			opts := RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer " + callKey}}
			_, err := c.Agents.Get(ctx, "a", opts)
			checkPrintedError(t, err)
			var api *APIError
			if !errors.As(err, &api) || api.Body != `[{"message":"Bearer `+callKey+`"}]` || api.Header.Get("X-Request-Id") != printKey {
				t.Errorf("unexpected response: %#v", api)
			}
			if status == 200 {
				_, err = c.Agents.List(ctx, nil, opts)
				checkPrintedError(t, err)
				_, err = c.Voices.Get(ctx, "v")
				checkPrintedError(t, err)
			}
		})
	}
}

func TestCredentialOverride(t *testing.T) {
	const auth = "Bearer " + callKey
	body := fmt.Sprintf(`{"message":"%s %s","reason":"%s","errors":[{"message":"%s"}],"other":"keep"}`, printKey, callKey, printKey, callKey)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != auth {
			t.Error("wrong authorization")
		}
		w.Header().Set("X-Request-Id", callKey)
		w.WriteHeader(422)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	c := NewClient(WithAPIKey(printKey), WithBaseURL(server.URL))
	ctx := context.Background()
	_, err := c.Agents.Get(ctx, "a", RequestOptions{AdditionalHeaders: map[string]string{"authorization": auth}})
	check := func(err error) {
		t.Helper()
		checkPrintedError(t, err)
		var api *APIError
		if !errors.As(err, &api) || api.Message != "[redacted] [redacted]" || api.Body != body ||
			api.Header.Get("X-Request-Id") != callKey || api.RequestID != callKey || api.Reason != printKey ||
			len(api.Errors) != 1 || api.Errors[0].Message != callKey {
			t.Errorf("unexpected response: %#v", api)
		}
	}
	check(err)
	_, err = c.ASR.StreamWebSocket(ctx, make(chan []byte), nil, &WebSocketOptions{Header: http.Header{"authorization": {auth}}})
	check(err)
}

func TestCredentialStreams(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("audio")) }))
	defer server.Close()
	audio, err := NewClient(WithBaseURL(server.URL), WithAPIKey(printKey)).TTS.Stream(ctx, &StreamParams{Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	checkPrinting(t, audio)
	_ = audio.Close()

	for _, event := range []bool{false, true} {
		t.Run(fmt.Sprintf("event=%t", event), func(t *testing.T) {
			const reason = "bad " + printKey
			asr := newFakeASRServer(t, func(c *fakeASRConn) {
				c.start()
				if event {
					c.fail("invalid_config", 400, reason, 4400)
					return
				}
				c.close(4400, reason)
			})
			duplex := newFakeDuplexServer(t, func(c *fakeDuplexConn) {
				c.start(nil)
				if event {
					c.send(msg{"type": "error", "message": reason, "code": "invalid_message", "recoverable": false})
				}
				c.close(4400, reason)
			})
			tts, _ := wsEndServer(t, func(conn *websocket.Conn) {
				if event {
					data, _ := msgpack.Marshal(msg{"event": "error", "error": reason})
					_ = conn.WriteMessage(websocket.BinaryMessage, data)
					return
				}
				_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4400, reason))
			})
			client := func(base string) *Client { return NewClient(WithAPIKey(printKey), WithBaseURL(base)) }
			type stream interface {
				Next() bool
				Err() error
				Close() error
			}
			check := func(s stream, err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				for s.Next() {
				}
				_ = s.Close()
				checkPrinting(t, s)
				checkPrintedError(t, s.Err())
				if !strings.Contains(s.Err().Error(), "bad [redacted]") {
					t.Errorf("%T: %v", s, s.Err())
				}
			}
			check(client(asr.URL).ASR.StreamWebSocket(ctx, make(chan []byte), nil, nil))
			check(client(duplex.URL).Duplex.Converse(ctx, make(chan []byte), pcm16Params(), nil))
			check(client(tts.baseURL).TTS.StreamWebSocket(ctx, make(chan string), nil, nil))
		})
	}
}

func TestCredentialRetry(t *testing.T) {
	rec, c := newRecorder(t, reply(409, `{"reason":"idempotency_key_conflict"}`, "Retry-After", "0"), reply(201, `{}`))
	WithAPIKey("key")(c)
	op := &operation{method: "POST", path: "/v1/agent/phone-calls", body: "json", retry: retryIdempotency}
	if err := c.sendOp(context.Background(), op, nil, &map[string]any{}); err != nil || rec.n() != 2 {
		t.Errorf("%v after %d requests", err, rec.n())
	}
}

func TestCredentialGeneratedPayload(t *testing.T) {
	t.Skip("generated: fixed in the generator")
	key := Value(printKey)
	headers := Value(map[string]string{"Authorization": callKey})
	for _, p := range []any{
		AgentLLMCustomPayload{APIKey: key, Headers: headers},
		AgentLLMCustomConfigRedacted{APIKey: Value[any](printKey)},
		AgentWebhookHeaderPayload{Value: printKey},
		ToolHeaderInput{Value: key},
		AgentWebhookToolSigningSecretRotatePayload{Secret: key},
		PhoneCallCreatePayload{SIPHeaders: headers},
		SIPNumberConfigPayload{InboundAuthPassword: key, TerminationAuthPassword: key, TerminationHeaders: headers},
		SIPNumberImportPayload{InboundAuthPassword: key, TerminationAuthPassword: key, TerminationHeaders: headers},
		WhatsAppAccountConnectPayload{AppSecret: printKey, AccessToken: callKey},
	} {
		if got := fmt.Sprintf("%+v", p); strings.Contains(got, printKey) || strings.Contains(got, callKey) {
			t.Errorf("%T: %s", p, got)
		}
	}
}

func TestCredentialTransportMessage(t *testing.T) {
	c := NewClient(WithBaseURL("http://127.0.0.1:1"), WithAPIKey(printKey), WithHTTPClient(&http.Client{Transport: keyEcho{}}), WithMaxRetries(0))
	for _, p := range credentialCalls() {
		if p.ws {
			continue
		}
		t.Run(p.name, func(t *testing.T) {
			err := p.call(context.Background(), c)
			var ce *APIConnectionError
			// The transport's own error keeps its text when unwrapped.
			if !errors.As(err, &ce) || !strings.Contains(ce.Error(), "Bearer [redacted]") {
				t.Fatalf("%v", err)
			}
			checkPrintedError(t, ce)
		})
	}
}

func TestCredentialShortKey(t *testing.T) {
	const body = "{\"message\":\"bad 1\", \"count\":10}\n"
	header := http.Header{"Retry-After": {"10"}, "X-Request-Id": {"request-1"}}
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 429, Header: header.Clone(), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c := NewClient(WithAPIKey("1"), WithBaseURL("http://127.0.0.1"), WithHTTPClient(&http.Client{Transport: rt}), WithMaxRetries(0))
	_, err := c.Agents.Get(context.Background(), "a")
	var api *APIError
	if !errors.As(err, &api) || api.Message != "bad [redacted]" || api.Body != body || !reflect.DeepEqual(api.Header, header) || api.RequestID != "request-1" {
		t.Fatalf("unexpected response: %#v", api)
	}
	if wait, ok := api.RetryAfter.Get(); !ok || wait != 10*time.Second {
		t.Errorf("RetryAfter: %v", api.RetryAfter)
	}
}

func runTwoCalls(call func()) {
	var wg sync.WaitGroup
	wg.Add(2)
	for range 2 {
		go func() {
			defer wg.Done()
			call()
		}()
	}
	wg.Wait()
}

func TestCredentialSharedCloseError(t *testing.T) {
	// After the start message, drop TCP without a close frame. Gorilla
	// returns the same *CloseError to both readers.
	c, _ := wsEndServer(t, func(conn *websocket.Conn) { _ = conn.Close() })
	runTwoCalls(func() {
		s, err := c.TTS.StreamWebSocket(context.Background(), make(chan string), nil, nil)
		if err != nil {
			t.Error(err)
			return
		}
		_, err = s.Collect()
		_ = s.Close()
		if !websocket.IsCloseError(err, websocket.CloseAbnormalClosure) {
			t.Errorf("unexpected stream error: %v", err)
		}
	})
}

func TestCredentialSharedAPIError(t *testing.T) {
	shared := &APIError{StatusCode: 400, Message: "sample"}
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, shared })
	c := NewClient(WithAPIKey(printKey), WithBaseURL("http://127.0.0.1"), WithHTTPClient(&http.Client{Transport: rt}), WithMaxRetries(0))
	runTwoCalls(func() {
		_, err := c.Agents.Get(context.Background(), "a")
		if !errors.Is(err, shared) {
			t.Errorf("lost transport error: %v", err)
		}
	})
}

func TestCredentialSharedURLError(t *testing.T) {
	const target = "http://127.0.0.1/?key=" + printKey
	shared := &url.Error{Op: "read", URL: target, Err: io.ErrUnexpectedEOF}
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(&errAfter{err: shared})}, nil
	})
	c := NewClient(WithAPIKey(printKey), WithBaseURL("http://127.0.0.1"), WithHTTPClient(&http.Client{Transport: rt}), WithMaxRetries(0))
	runTwoCalls(func() {
		_, err := c.Agents.Get(context.Background(), "a")
		var u *url.Error
		if !errors.Is(err, shared) || !errors.As(err, &u) || u != shared || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("lost read error: %v", err)
		}
	})
	if shared.URL != target {
		t.Errorf("changed the reader's URL to %q", shared.URL)
	}
}

func TestCredentialTabBearer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"message":"bad key `+callKey+`"}`)
	}))
	defer server.Close()
	c := NewClient(WithAPIKey(printKey), WithBaseURL(server.URL))
	_, err := c.Agents.Get(context.Background(), "a", RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer\t" + callKey}})
	var api *APIError
	if !errors.As(err, &api) || api.Message != "bad key [redacted]" {
		t.Fatalf("unexpected response: %#v", api)
	}
}

func TestCredentialLongRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/"+strings.Repeat("p", 265)+printKey)
		w.WriteHeader(302)
	}))
	defer server.Close()
	c := NewClient(WithAPIKey(printKey), WithBaseURL(server.URL))
	_, err := c.Agents.Get(context.Background(), "a")
	if err == nil {
		t.Fatal("no error")
	}
	for _, s := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
		if strings.Contains(s, printKey[:9]) {
			t.Errorf("part of the key printed: %s", s)
		}
	}
}

func TestCredentialDecodedMessage(t *testing.T) {
	const key = "sk-demo0123456789"
	const escaped = `sk-\u0064emo0123456789`
	long := strings.Repeat("x", 288)
	tail := strings.Repeat("y", 90)
	for _, tc := range []struct{ name, key, body, want string }{
		{"escaped", key, `{"message":"` + long + escaped + `"}`, long + "[redacted]"},
		{"field", "a", `{"message":"insufficient funds"}`, "insufficient funds"},
		{"limit", "1", `{"message":"` + strings.Repeat("1", 300) + `","count":1}`, strings.Repeat("[redacted]", 29) + "[redacted…"},
		{"plain", key, key + " missing scope", "[redacted] missing scope"},
		{"detail", key, `{"detail":{"message":"` + long + escaped + `"}}`, long + "[redacted]"},
		{"validation", key, `{"detail":[{"loc":["` + escaped + tail + `"],"msg":"` + escaped + `"}]}`, "[redacted]" + tail + ": [redacted]"},
		{"status", key, "{}", long + "[redacted]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := http.Header{"Content-Type": {"text/plain"}}
			status := "400 Bad Request"
			if tc.name == "status" {
				status = "400 " + long + key
			}
			err := buildAPIError(400, status, tc.body, header, false, tc.key)
			bad, ok := err.(*BadRequestError)
			if !ok {
				t.Fatalf("got %T, want *BadRequestError", err)
			}
			if bad.Message != tc.want || bad.Body != tc.body || err.Error() != "HTTP 400: "+tc.want {
				t.Errorf("got %q, want %q", bad.Message, tc.want)
			}
		})
	}
}

func TestCredentialMaskOnce(t *testing.T) {
	_, c := newRecorder(t, reply(400, `{"error":"abc a"}`))
	WithAPIKey("a")(c)
	_, err := c.Agents.Get(context.Background(), "a", RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer abc"}})
	var api *APIError
	if !errors.As(err, &api) || api.Message != "[redacted] [redacted]" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCredentialEscapedPath(t *testing.T) {
	const key = "sk-demo/0123456789"
	const other = "sk-call/0123456789"
	c := NewClient(WithAPIKey(key), WithBaseURL("http://127.0.0.1/"+url.PathEscape(key)))
	if got := fmt.Sprint(c); !strings.Contains(got, "http://127.0.0.1/[redacted]") {
		t.Errorf("client: %s", got)
	}
	_, c = newRecorder(t, reply(302, "", "Location", "/"+url.PathEscape(key)+"/"+url.PathEscape(other)))
	WithAPIKey(key)(c)
	_, err := c.Agents.Get(context.Background(), "a", RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer " + other}})
	var api *APIError
	if !errors.As(err, &api) || !strings.HasSuffix(api.Header.Get("Location"), "/[redacted]/[redacted]") || !strings.Contains(api.Message, "/[redacted]/[redacted]") {
		t.Errorf("redirect: %v", err)
	}
}

func TestCredentialModelWarning(t *testing.T) {
	capture := &slogCapture{}
	previous, writer, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(capture))
	defer func() {
		slog.SetDefault(previous)
		log.SetOutput(writer)
		log.SetFlags(flags)
	}()
	f := newFakeASRServer(t, func(c *fakeASRConn) {
		c.recv()
		c.send(msg{"type": "session_started", "session_id": "id-" + callKey, "config": msg{"model": printKey}})
		c.done()
	})
	c := NewClient(WithAPIKey(printKey), WithBaseURL(f.URL))
	opts := &WebSocketOptions{Header: http.Header{"Authorization": {"Bearer " + callKey}}}
	stream, err := c.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	collect(t, stream)
	for deadline := time.Now().Add(time.Second); len(capture.modelWarnings()) == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if len(capture.records) != 1 {
		t.Fatalf("got %d log records, want one warning", len(capture.records))
	}
	fields := map[string]string{}
	capture.records[0].Attrs(func(a slog.Attr) bool {
		fields[a.Key] = a.Value.String()
		return true
	})
	if fields["served"] != "[redacted]" || fields["session_id"] != "id-[redacted]" || fields["asked"] != "transcribe-stream-2" {
		t.Errorf("warning fields: %v", fields)
	}
}

func TestCredentialOtherEscapes(t *testing.T) {
	const key = "sk-demo/0123456789"
	for _, path := range []string{"sk-demo%2f0123456789", "%73k-demo%2F0123456789"} {
		c := NewClient(WithAPIKey(key), WithBaseURL("http://127.0.0.1/"+path))
		for _, got := range []string{fmt.Sprint(c), fmt.Sprint(c.Duplex)} {
			if strings.Contains(got, "0123456789") {
				t.Errorf("client %s: %s", path, got)
			}
		}
		_, c = newRecorder(t, reply(302, "", "Location", "/next/"+path))
		WithAPIKey(key)(c)
		_, err := c.Agents.Get(context.Background(), "a")
		if err == nil || strings.Contains(err.Error(), "0123456789") {
			t.Errorf("redirect %s: %v", path, err)
		}
	}
}

func TestCredentialCutHandshake(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(401)
		_, _ = io.WriteString(w, strings.Repeat(" ", 1013)+printKey)
	}))
	defer server.Close()
	c := NewClient(WithAPIKey(printKey), WithBaseURL(server.URL))
	_, err := c.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, nil)
	if err == nil || strings.Contains(err.Error(), printKey[:8]) {
		t.Errorf("cut key printed: %v", err)
	}
}

func TestCredentialRedactedNotMaskedAgain(t *testing.T) {
	_, c := newRecorder(t, reply(400, `{"message":"bad sk-call-ABC"}`))
	WithAPIKey("red")(c)
	_, err := c.Agents.Get(context.Background(), "a", RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer sk-call-ABC"}})
	if _, ok := err.(*BadRequestError); !ok || err.Error() != "HTTP 400: bad [redacted]" {
		t.Fatalf("unexpected error %T: %v", err, err)
	}
}

func TestCredentialOverlappingKeys(t *testing.T) {
	_, c := newRecorder(t, reply(401, `{"message":"xsk-demo0123456789"}`))
	WithAPIKey("xsk-")(c)
	_, err := c.Agents.Get(context.Background(), "a", RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer sk-demo0123456789"}})
	var api *APIError
	if !errors.As(err, &api) || api.Message != "[redacted]" {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestCredentialCutCallKey(t *testing.T) {
	// The cut body ends with "sk-call-01": also the start of the client key's
	// "ll-01…", but the longer match is the one to mask.
	const call = "sk-call-0123456789"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(401)
		_, _ = io.WriteString(w, strings.Repeat(" ", 1014)+call)
	}))
	defer server.Close()
	c := NewClient(WithAPIKey("ll-01zzzz"), WithBaseURL(server.URL))
	_, err := c.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, &WebSocketOptions{Header: http.Header{"Authorization": {"Bearer " + call}}})
	if err == nil || strings.Contains(err.Error(), "sk-ca") {
		t.Errorf("cut key printed: %v", err)
	}
}

func TestCredentialCutOverlap(t *testing.T) {
	const call = "sk-call-0123456789"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(401)
		_, _ = io.WriteString(w, strings.Repeat(" ", 1011)+call)
	}))
	defer server.Close()
	c := NewClient(WithAPIKey("01234"), WithBaseURL(server.URL))
	_, err := c.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, &WebSocketOptions{Header: http.Header{"Authorization": {"Bearer " + call}}})
	if err == nil || strings.Contains(err.Error(), "sk-call") {
		t.Errorf("cut key printed: %v", err)
	}
}

func TestCredentialCutAndWhole(t *testing.T) {
	const key = "sk-demo-0123456789ABCD"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(400)
		_, _ = io.WriteString(w, strings.Repeat(" ", 1002)+key+"another")
	}))
	defer server.Close()
	c := NewClient(WithAPIKey(key), WithBaseURL(server.URL))
	_, err := c.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, &WebSocketOptions{Header: http.Header{"Authorization": {"Bearer ABCDanother"}}})
	if err == nil || strings.Contains(err.Error(), "sk-demo") {
		t.Errorf("key printed: %v", err)
	}
}

func TestCredentialLongPlainBody(t *testing.T) {
	_, c := newRecorder(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(400)
		_, _ = io.WriteString(w, strings.Repeat("a", 1<<20))
	})
	WithAPIKey("sk-x-" + strings.Repeat("a", 40))(c)
	_, err := c.Agents.Get(context.Background(), "a")
	var api *APIError
	if !errors.As(err, &api) || len([]rune(api.Message)) > 300 || !strings.HasPrefix(api.Message, "aaaa") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func plainServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestCredentialManyLongKeys(t *testing.T) {
	const key = "sk-fish-SECRET0123456789abcdefghijklmnopqrstuvwx"
	c := NewClient(WithAPIKey(key), WithBaseURL(plainServer(t, 400, strings.Repeat(key+" ", 25)+key+" trailing").URL), WithMaxRetries(0))
	_, err := c.Agents.Get(context.Background(), "a")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("key printed: %v", err)
	}
	jwt := "eyJhbGciOiJSUzI1NiJ9.SECRET_CLAIMS_" + strings.Repeat("A", 1265)
	c = NewClient(WithAPIKey("sk-client-0123456789"), WithBaseURL(plainServer(t, 401, "bad token: "+jwt+"; retry token: "+jwt+" (expired)").URL), WithMaxRetries(0))
	_, err = c.Agents.Get(context.Background(), "a", RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer " + jwt}})
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("token printed: %.200s", err)
	}
	c = NewClient(WithAPIKey(key), WithBaseURL(plainServer(t, 502, strings.Repeat(key, 26)+": upstream gateway timeout").URL), WithMaxRetries(0))
	_, err = c.Agents.Get(context.Background(), "a")
	var api *APIError
	if !errors.As(err, &api) || api.Message != strings.Repeat("[redacted]", 26)+": upstream gateway timeout" {
		t.Errorf("message damaged: %v", err)
	}
}

func TestCredentialTornMarker(t *testing.T) {
	_, c := newRecorder(t, reply(400, `{"message":"sk-123[redacted]"}`))
	WithAPIKey("sk-123[red")(c)
	_, err := c.Agents.Get(context.Background(), "a", RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer acted"}})
	var api *APIError
	if !errors.As(err, &api) {
		t.Fatalf("unexpected error: %v", err)
	}
	if rest := strings.ReplaceAll(api.Message, "[redacted]", ""); strings.Contains(rest, "acted") || strings.Contains(rest, "sk-123") {
		t.Errorf("unexpected message: %v", err)
	}
}

func TestCredentialNoFalseCut(t *testing.T) {
	const key = "sk-fish-0123456789abcdef"
	for _, body := range []string{
		"worker failed on task-f\n" + strings.Repeat(" ", 1020),
		strings.Repeat(" ", 1000) + "worker failed on sk-fish",
	} {
		c := NewClient(WithAPIKey(key), WithBaseURL(plainServer(t, 502, body).URL))
		_, err := c.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, nil)
		var api *APIError
		if !errors.As(err, &api) || strings.Contains(api.Message, "[redacted]") {
			t.Errorf("text that is not a key masked: %v", err)
		}
	}
}

func TestCredentialURLsWithoutKey(t *testing.T) {
	_, c := newRecorder(t, reply(302, "", "Location", "/items/%5Bredacted%5D"))
	WithAPIKey("sk-fish-0123456789")(c)
	_, err := c.Agents.Get(context.Background(), "a")
	var api *APIError
	if !errors.As(err, &api) || !strings.HasSuffix(api.Header.Get("Location"), "/items/%5Bredacted%5D") {
		t.Errorf("location changed: %v", err)
	}
	const key = "sk-fish-SECRET0123"
	for _, base := range []string{
		"http:user:OTHERSECRET@127.0.0.1:8080/%73k-fish-SECRET0123",
		"https://user:OTHERSECRET@example.com/%73k-fish-SECRET0123/%zz?token=SIGNED",
	} {
		c := NewClient(WithAPIKey(key), WithBaseURL(base))
		if got := fmt.Sprint(c); strings.Contains(got, "SECRET") {
			t.Errorf("base URL printed a secret: %s", got)
		}
	}
}

func TestCredentialOddOverlaps(t *testing.T) {
	cases := []struct{ client, call, message string }{
		{"[redacte", "d]-sk-12345", "[redacted]-sk-12345"},
		{"sk-fish-SECRET0123-sk-", "", "bad sk-fish-SECRET0123-sk-fish-SECRET0123-sk-"},
	}
	for _, c := range cases {
		_, cl := newRecorder(t, reply(400, `{"message":"`+c.message+`"}`))
		WithAPIKey(c.client)(cl)
		var opts []RequestOptions
		if c.call != "" {
			opts = append(opts, RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer " + c.call}})
		}
		_, err := cl.Agents.Get(context.Background(), "a", opts...)
		var api *APIError
		if !errors.As(err, &api) {
			t.Fatalf("unexpected error: %v", err)
		}
		if rest := strings.ReplaceAll(api.Message, "[redacted]", ""); strings.Contains(rest, "SECRET") || strings.Contains(rest, "redacte") || strings.Contains(rest, "sk-12345") {
			t.Errorf("key left in %q", api.Message)
		}
	}
}

func TestCredentialCutInRune(t *testing.T) {
	const key = "sk-fish-SECRET-ключ"
	body := strings.Repeat(" ", 1024-len("bad key sk-fish-SECRET-")-1) + "bad key " + key
	c := NewClient(WithAPIKey(key), WithBaseURL(plainServer(t, 401, body).URL))
	_, err := c.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, nil)
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("cut key printed: %v", err)
	}
}
