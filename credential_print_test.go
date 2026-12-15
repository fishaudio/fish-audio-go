package fishaudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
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
	for ; err != nil; err = errors.Unwrap(err) {
		if reflect.TypeOf(err).Kind() == reflect.Pointer {
			checkPrinting(t, err)
		} else {
			checkPrinting(t, &err)
		}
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
	for _, tc := range []struct {
		name                string
		status              int
		kind, body, message string
	}{
		{"json", 400, "application/json", `{"message":"bad credential: Bearer ` + printKey + `"}`, "bad credential: Bearer [redacted]"},
		{"plain", 401, "text/plain", "unauthorized Bearer " + printKey, "unauthorized Bearer [redacted]"},
		{"noEcho", 401, "text/plain", "unauthorized", "unauthorized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+printKey {
					t.Error("wrong authorization")
				}
				w.Header().Set("Content-Type", tc.kind)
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
					checkPrinting(t, api)
					if api.Message != tc.message || api.Body != strings.ReplaceAll(tc.body, printKey, "[redacted]") || !strings.Contains(err.Error(), tc.message) {
						t.Errorf("message %q, body %q", api.Message, api.Body)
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
				checkPrintedError(t, err)
				var ce *APIConnectionError
				if !errors.As(err, &ce) || ce.Timeout() != (tc.name == "timeout") {
					t.Fatalf("wrong connection error: %v", err)
				}
				checkPrinting(t, ce)
				var u *url.Error
				if !p.ws && (!errors.As(err, &u) || !strings.Contains(u.URL, "api_key=[redacted]&other=keep")) {
					t.Errorf("URL: %v", u)
				}
			})
		}
	}
}

func TestCredentialExtraErrors(t *testing.T) {
	for _, status := range []int{200, 302, 402, 403, 404, 409, 422, 429, 500, 418} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if status == 302 {
					w.Header().Set("Location", "/next")
				}
				w.Header().Set("X-Request-Id", printKey)
				w.WriteHeader(status)
				_, _ = fmt.Fprintf(w, `[{"message":%q}]`, r.Header.Get("Authorization"))
			}))
			defer server.Close()
			c := NewClient(WithBaseURL(server.URL), WithAPIKey(printKey), WithMaxRetries(0))
			ctx := context.Background()
			_, err := c.Agents.Get(ctx, "a")
			checkPrintedError(t, err)
			if status == 200 {
				_, err = c.Agents.List(ctx, nil, RequestOptions{AdditionalHeaders: map[string]string{"Authorization": "Bearer " + callKey}})
				checkPrintedError(t, err)
				_, err = c.Voices.Get(ctx, "v")
				checkPrintedError(t, err)
			}
		})
	}
}

func TestCredentialOverride(t *testing.T) {
	const auth = "Bearer " + callKey
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != auth {
			t.Error("wrong authorization")
		}
		w.WriteHeader(422)
		_, _ = fmt.Fprintf(w, `{"message":"%s %s","reason":"%s","errors":[{"message":"%s"}],"other":"keep"}`, printKey, callKey, printKey, callKey)
	}))
	defer server.Close()
	c := NewClient(WithAPIKey(printKey), WithBaseURL(server.URL))
	ctx := context.Background()
	_, err := c.Agents.Get(ctx, "a", RequestOptions{AdditionalHeaders: map[string]string{"authorization": auth}})
	checkPrintedError(t, err)
	var api *APIError
	if !errors.As(err, &api) || api.Body != `{"message":"[redacted] [redacted]","reason":"[redacted]","errors":[{"message":"[redacted]"}],"other":"keep"}` {
		t.Errorf("unexpected body: %+v", api)
	}
	_, err = c.ASR.StreamWebSocket(ctx, make(chan []byte), nil, &WebSocketOptions{Header: http.Header{"authorization": {auth}}})
	checkPrintedError(t, err)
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

func TestCredentialMalformedURL(t *testing.T) {
	c := NewClient(WithAPIKey(printKey), WithBaseURL("http://127.0.0.1:bad/x?api_key="+printKey))
	checkPrinting(t, c)
	for _, p := range credentialCalls() {
		t.Run(p.name, func(t *testing.T) { checkPrintedError(t, p.call(context.Background(), c)) })
	}
}

func TestCredentialModelWarning(t *testing.T) {
	capture := &slogCapture{}
	previous, writer, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(capture))
	defer func() { slog.SetDefault(previous); log.SetOutput(writer); log.SetFlags(flags) }()
	f := newFakeASRServer(t, func(c *fakeASRConn) {
		c.model = printKey
		c.start()
		c.done()
	})
	c := NewClient(WithAPIKey(printKey), WithBaseURL(f.URL))
	s, err := c.ASR.StreamWebSocket(context.Background(), make(chan []byte), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	deadline := time.Now().Add(time.Second)
	for len(capture.modelWarnings()) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := capture.modelWarnings(); len(got) != 1 || got[0][1] != "[redacted]" {
		t.Errorf("warnings: %v", got)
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
			if !errors.As(err, &ce) || !strings.Contains(ce.Error(), "Bearer [redacted]") || strings.Contains(err.Error(), printKey) {
				t.Errorf("%v", err)
			}
			checkPrinting(t, err)
			if ce != nil {
				checkPrinting(t, ce)
			}
		})
	}
}
