package fishaudio

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const missingKeyReason = "this route requires an api-key or Authorization: Bearer <api key> header"

// keyCall is one path that turns a refused response into an error. extra is
// sent as headers of the caller's own where the path takes them, else nil.
type keyCall struct {
	name   string
	takes  bool // the caller can send headers of their own on this path
	call   func(c *Client, extra http.Header) error
	prefix string // the text before the APIError's own
}

func requestOptions(extra http.Header) []RequestOptions {
	if extra == nil {
		return nil
	}
	headers := map[string]string{}
	for k := range extra {
		headers[k] = extra.Get(k)
	}
	return []RequestOptions{{AdditionalHeaders: headers}}
}

func webSocketOptions(extra http.Header) *WebSocketOptions {
	if extra == nil {
		return nil
	}
	return &WebSocketOptions{Header: extra}
}

func keyCalls() []keyCall {
	ctx := context.Background()
	return []keyCall{
		{"TTS.Convert", false, func(c *Client, _ http.Header) error {
			_, err := c.TTS.Convert(ctx, &ConvertParams{Text: "hi"})
			return err
		}, ""},
		{"TTS.Stream", false, func(c *Client, _ http.Header) error {
			_, err := c.TTS.Stream(ctx, &StreamParams{Text: "hi"})
			return err
		}, ""},
		{"TTS.ConvertWithTimestamps", false, func(c *Client, _ http.Header) error {
			_, err := c.TTS.ConvertWithTimestamps(ctx, &ConvertParams{Text: "hi"})
			return err
		}, ""},
		{"ASR.Transcribe", false, func(c *Client, _ http.Header) error {
			_, err := c.ASR.Transcribe(ctx, []byte("audio"), nil)
			return err
		}, ""},
		{"Voices.Get", false, func(c *Client, _ http.Header) error {
			_, err := c.Voices.Get(ctx, "voice-1")
			return err
		}, ""},
		{"Voices.Create", false, func(c *Client, _ http.Header) error {
			_, err := c.Voices.Create(ctx, &CreateVoiceParams{Title: "v", Voices: [][]byte{[]byte("a")}})
			return err
		}, ""},
		{"Account.GetCredits", false, func(c *Client, _ http.Header) error {
			_, err := c.Account.GetCredits(ctx, nil)
			return err
		}, ""},
		{"Agents.Config.Get", true, func(c *Client, extra http.Header) error {
			_, err := c.Agents.Config.Get(ctx, "a1", requestOptions(extra)...)
			return err
		}, ""},
		{"Auth.Tokens.Create", true, func(c *Client, extra http.Header) error {
			_, err := c.Auth.Tokens.Create(ctx, nil, requestOptions(extra)...)
			return err
		}, ""},
		{"Client.Request GET", true, func(c *Client, extra http.Header) error {
			_, err := c.Request(ctx, http.MethodGet, "/v1/agent/agents", nil, requestOptions(extra)...)
			return err
		}, ""},
		{"Client.Request POST", true, func(c *Client, extra http.Header) error {
			_, err := c.Request(ctx, http.MethodPost, "/v1/tts", &RequestParams{Body: map[string]any{"text": "hi"}}, requestOptions(extra)...)
			return err
		}, ""},
		{"TTS.StreamWebSocket", true, func(c *Client, extra http.Header) error {
			text := make(chan string)
			close(text)
			_, err := c.TTS.StreamWebSocket(ctx, text, &StreamParams{}, webSocketOptions(extra))
			return err
		}, "websocket dial failed: websocket: bad handshake: "},
		{"ASR.StreamWebSocket", true, func(c *Client, extra http.Header) error {
			audio := make(chan []byte)
			close(audio)
			stream, err := c.ASR.StreamWebSocket(ctx, audio, nil, webSocketOptions(extra))
			if stream != nil {
				_ = stream.Close()
			}
			return err
		}, ""},
		{"Duplex.Converse", true, func(c *Client, extra http.Header) error {
			audio := make(chan []byte)
			close(audio)
			stream, err := c.Duplex.Converse(ctx, audio, pcm16Params(), webSocketOptions(extra))
			if stream != nil {
				_ = stream.Close()
			}
			return err
		}, ""},
	}
}

// keylessServer answers every request with status and body, as the API
// answers a request without a key.
func keylessServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-fish-trace-id", "trace-7")
		w.Header().Set("x-fish-error-code", "missing_api_key")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

func checkAuthenticationError(t *testing.T, err error, body, wantText string) {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil")
	}
	if got := err.Error(); got != wantText {
		t.Errorf("Error() = %q\nwant      %q", got, wantText)
	}
	var auth *AuthenticationError
	var apiErr *APIError
	if !errors.As(err, &auth) || !errors.As(err, &apiErr) || auth.APIError != apiErr {
		t.Fatalf("errors.As: *AuthenticationError %v, *APIError %v", auth, apiErr)
	}
	if apiErr.StatusCode != 401 || apiErr.Body != body || apiErr.TraceID != "trace-7" ||
		apiErr.ErrorCode != "missing_api_key" || apiErr.Header.Get("x-fish-trace-id") != "trace-7" {
		t.Errorf("fields: status %d, body %q, trace %q, code %q", apiErr.StatusCode, apiErr.Body, apiErr.TraceID, apiErr.ErrorCode)
	}
}

// A 401 to a request sent without a key ends with a hint that names both ways
// to give one, on every path that turns a refused response into an error. The
// type, the fields and errors.As stay as they are.
func TestNoKeyHint_EveryPath(t *testing.T) {
	t.Setenv("FISH_API_KEY", "")
	body := `{"message":"` + missingKeyReason + `"}`
	for _, p := range keyCalls() {
		t.Run(p.name, func(t *testing.T) {
			server := keylessServer(t, 401, body)
			err := p.call(NewClient(WithBaseURL(server.URL)), nil)
			checkAuthenticationError(t, err, body,
				p.prefix+"HTTP 401: "+missingKeyReason+". No API key was sent: export FISH_API_KEY or pass fishaudio.WithAPIKey.")
		})
	}
	t.Run("TTS.Stream with WithTimeout", func(t *testing.T) {
		server := keylessServer(t, 401, body)
		_, err := NewClient(WithBaseURL(server.URL), WithTimeout(5e9)).TTS.Stream(context.Background(), &StreamParams{Text: "hi"})
		checkAuthenticationError(t, err, body,
			"HTTP 401: "+missingKeyReason+". No API key was sent: export FISH_API_KEY or pass fishaudio.WithAPIKey.")
	})
	t.Run("a reason that ends with a period", func(t *testing.T) {
		server := keylessServer(t, 401, `{"message":"Unauthorized."}`)
		_, err := NewClient(WithBaseURL(server.URL)).Account.GetCredits(context.Background(), nil)
		checkAuthenticationError(t, err, `{"message":"Unauthorized."}`,
			"HTTP 401: Unauthorized. No API key was sent: export FISH_API_KEY or pass fishaudio.WithAPIKey.")
	})
}

// A client with a key, and a caller who sent an Authorization or api-key
// header of their own, get the 401 as before; so does any other status.
func TestNoKeyHint_NotGiven(t *testing.T) {
	t.Setenv("FISH_API_KEY", "")
	body := `{"message":"` + missingKeyReason + `"}`
	for _, p := range keyCalls() {
		t.Run("with a key/"+p.name, func(t *testing.T) {
			server := keylessServer(t, 401, body)
			err := p.call(NewClient(WithAPIKey("bad-key"), WithBaseURL(server.URL)), nil)
			checkAuthenticationError(t, err, body, p.prefix+"HTTP 401: "+missingKeyReason)
		})
		t.Run("with the key from FISH_API_KEY/"+p.name, func(t *testing.T) {
			t.Setenv("FISH_API_KEY", "bad-key")
			server := keylessServer(t, 401, body)
			err := p.call(NewClient(WithBaseURL(server.URL)), nil)
			checkAuthenticationError(t, err, body, p.prefix+"HTTP 401: "+missingKeyReason)
		})
		if p.takes {
			for _, h := range []http.Header{
				{"Authorization": {"Bearer callers-token"}},
				{"api-key": {"callers-key"}},
			} {
				t.Run("caller's own header/"+p.name, func(t *testing.T) {
					server := keylessServer(t, 401, body)
					err := p.call(NewClient(WithBaseURL(server.URL)), h)
					checkAuthenticationError(t, err, body, p.prefix+"HTTP 401: "+missingKeyReason)
				})
			}
		}
		if strings.HasSuffix(p.name, "WebSocket") || p.name == "Duplex.Converse" {
			for _, protocols := range [][]string{
				{"bearer, ek-fish-token"},
				{"model, transcribe-stream-2, bearer, ek-fish-token"},
				{"model, transcribe-stream-2", "Bearer,ek-fish-token"},
			} {
				t.Run("one-time token as a subprotocol/"+p.name, func(t *testing.T) {
					server := keylessServer(t, 401, body)
					h := http.Header{"Sec-WebSocket-Protocol": protocols}
					err := p.call(NewClient(WithBaseURL(server.URL)), h)
					checkAuthenticationError(t, err, body, p.prefix+"HTTP 401: "+missingKeyReason)
				})
			}
			t.Run("subprotocols without a token/"+p.name, func(t *testing.T) {
				server := keylessServer(t, 401, body)
				h := http.Header{"Sec-WebSocket-Protocol": {"model, transcribe-stream-2"}}
				err := p.call(NewClient(WithBaseURL(server.URL)), h)
				if err == nil || !strings.HasSuffix(err.Error(), noKeyHint) {
					t.Errorf("err = %v, want the hint", err)
				}
			})
		}
		for _, status := range []int{400, 402, 403, 404, 500} {
			t.Run(http.StatusText(status)+"/"+p.name, func(t *testing.T) {
				server := keylessServer(t, status, `{"message":"nope"}`)
				err := p.call(NewClient(WithBaseURL(server.URL)), nil)
				var apiErr *APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != status {
					t.Fatalf("err = %v", err)
				}
				if strings.Contains(err.Error(), "FISH_API_KEY") || apiErr.Message != "nope" {
					t.Errorf("Error() = %q", err.Error())
				}
			})
		}
	}
}

// A one-time token in the token query parameter is a credential too.
func TestNoKeyHint_TokenInTheQuery(t *testing.T) {
	t.Setenv("FISH_API_KEY", "")
	server := keylessServer(t, 401, `{"message":"invalid or expired ephemeral token"}`)
	for query, want := range map[string]string{
		"token": "HTTP 401: invalid or expired ephemeral token",
		"other": "HTTP 401: invalid or expired ephemeral token. " + noKeyHint,
	} {
		_, err := NewClient(WithBaseURL(server.URL)).Request(context.Background(), http.MethodPost, "/v1/tts",
			&RequestParams{Query: map[string]any{query: "ek-fish-token"}})
		if err == nil || err.Error() != want {
			t.Errorf("%s: err = %v, want %q", query, err, want)
		}
	}
}

// The hint starts a new sentence whatever the API's reason ends with.
func TestNoKeyHint_Punctuation(t *testing.T) {
	t.Setenv("FISH_API_KEY", "")
	for reason, want := range map[string]string{
		"Unauthorized": "Unauthorized. ", "Unauthorized.": "Unauthorized. ", "Who are you?": "Who are you? ",
		"No!": "No! ", "鉴权失败。": "鉴权失败。 ", "Send a <key>": "Send a <key>. ",
	} {
		server := keylessServer(t, 401, `{"message":"`+reason+`"}`)
		_, err := NewClient(WithBaseURL(server.URL)).Account.GetCredits(context.Background(), nil)
		if err == nil || err.Error() != "HTTP 401: "+want+noKeyHint {
			t.Errorf("%q: err = %v", reason, err)
		}
	}
}

// A redirect to another host drops the Authorization header; the 401 that
// follows is not one of a request sent without a key. Without a key at all,
// the hint is given after a redirect too.
func TestNoKeyHint_AfterARedirect(t *testing.T) {
	t.Setenv("FISH_API_KEY", "")
	body := `{"message":"` + missingKeyReason + `"}`
	var sawAuthorization bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuthorization = r.Header.Get("Authorization") != ""
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-fish-trace-id", "trace-7")
		w.Header().Set("x-fish-error-code", "missing_api_key")
		w.WriteHeader(401)
		_, _ = w.Write([]byte(body))
	}))
	defer target.Close()
	// localhost is another host than 127.0.0.1 for net/http.
	other := strings.Replace(target.URL, "127.0.0.1", "localhost", 1)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()

	for _, tc := range []struct {
		name string
		opts []ClientOption
		want string
	}{
		{"with a key", []ClientOption{WithAPIKey("bad-key")}, "HTTP 401: " + missingKeyReason},
		{"without a key", nil, "HTTP 401: " + missingKeyReason + ". No API key was sent: export FISH_API_KEY or pass fishaudio.WithAPIKey."},
	} {
		for _, p := range []string{"TTS.Convert", "Account.GetCredits"} {
			t.Run(tc.name+"/"+p, func(t *testing.T) {
				c := NewClient(append(tc.opts, WithBaseURL(redirect.URL))...)
				var err error
				if p == "TTS.Convert" {
					_, err = c.TTS.Convert(context.Background(), &ConvertParams{Text: "hi"})
				} else {
					_, err = c.Account.GetCredits(context.Background(), nil)
				}
				if sawAuthorization {
					t.Fatal("the redirect kept the Authorization header; the test needs one that drops it")
				}
				checkAuthenticationError(t, err, body, tc.want)
			})
		}
	}
}

// addAuthorization is a caller's transport that adds the credential on a copy
// of the request, as http.RoundTripper asks.
type addAuthorization struct{}

func (addAuthorization) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer from-transport")
	return http.DefaultTransport.RoundTrip(req)
}

// A WithHTTPClient transport that adds the credential and passes its copy on
// is seen through resp.Request: no hint on HTTP calls. The WebSocket
// handshakes do not use that transport, so they go out without a key and
// get the hint.
func TestNoKeyHint_CallersTransport(t *testing.T) {
	t.Setenv("FISH_API_KEY", "")
	body := `{"message":"` + missingKeyReason + `"}`
	for _, p := range keyCalls() {
		t.Run(p.name, func(t *testing.T) {
			server := keylessServer(t, 401, body)
			c := NewClient(WithBaseURL(server.URL), WithHTTPClient(&http.Client{Transport: addAuthorization{}}))
			want := p.prefix + "HTTP 401: " + missingKeyReason
			if strings.Contains(p.name, "WebSocket") || p.name == "Duplex.Converse" {
				want += ". No API key was sent: export FISH_API_KEY or pass fishaudio.WithAPIKey."
			}
			checkAuthenticationError(t, p.call(c, nil), body, want)
		})
	}
}
