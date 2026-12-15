package fishaudio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
)

// WebSocketOptions.Header goes on the handshake of both WebSocket streams,
// with the same rules. The server refuses the upgrade after recording the
// headers, so each case needs only the handshake.
func TestWebSocketOptionsHeader_OnBothHandshakes(t *testing.T) {
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	streams := map[string]func(*Client, *WebSocketOptions) error{
		"TTS": func(c *Client, opts *WebSocketOptions) error {
			_, err := c.TTS.StreamWebSocket(context.Background(), make(chan string), &StreamParams{Model: ModelS3Pro}, opts)
			return err
		},
		"ASR": func(c *Client, opts *WebSocketOptions) error {
			_, err := c.ASR.StreamWebSocket(context.Background(), make(chan []byte), &ASRRealtimeParams{Model: ASRModelTranscribeStream1}, opts)
			return err
		},
	}
	wantModel := map[string]string{"TTS": string(ModelS3Pro), "ASR": string(ASRModelTranscribeStream1)}

	for _, tc := range []struct {
		name   string
		header http.Header
		check  func(t *testing.T, stream string, h http.Header)
	}{
		{
			name:   "extra headers with every value",
			header: http.Header{"traceparent": {tp}, "X-Multi": {"a", "b\tc"}},
			check: func(t *testing.T, _ string, h http.Header) {
				if v := h.Values("Traceparent"); !reflect.DeepEqual(v, []string{tp}) {
					t.Errorf("traceparent = %q, want [%q]", v, tp)
				}
				if v, want := h.Values("X-Multi"), []string{"a", "b\tc"}; !reflect.DeepEqual(v, want) {
					t.Errorf("X-Multi = %q, want %q", v, want)
				}
				if got := h.Get("Authorization"); got != "Bearer test-key" {
					t.Errorf("Authorization = %q, want the API key", got)
				}
			},
		},
		{
			name:   "Authorization replaces the API key",
			header: http.Header{"authorization": {"Bearer other-key"}},
			check: func(t *testing.T, _ string, h http.Header) {
				if v := h.Values("Authorization"); !reflect.DeepEqual(v, []string{"Bearer other-key"}) {
					t.Errorf("Authorization = %q, want [Bearer other-key]", v)
				}
			},
		},
		{
			name:   "model cannot be replaced",
			header: http.Header{"Model": {"other-model"}},
			check: func(t *testing.T, stream string, h http.Header) {
				if v := h.Values("Model"); !reflect.DeepEqual(v, []string{wantModel[stream]}) {
					t.Errorf("model = %q, want [%s]", v, wantModel[stream])
				}
			},
		},
		{
			name:   "User-Agent is appended",
			header: http.Header{"User-Agent": {"my-app/2.0\n"}},
			check: func(t *testing.T, _ string, h http.Header) {
				if got, want := h.Get("User-Agent"), userAgent+" my-app/2.0"; got != want {
					t.Errorf("User-Agent = %q, want %q", got, want)
				}
			},
		},
		{
			name:   "no extra headers",
			header: nil,
			check: func(t *testing.T, stream string, h http.Header) {
				if got := h.Get("Authorization"); got != "Bearer test-key" {
					t.Errorf("Authorization = %q, want the API key", got)
				}
				if got := h.Get("User-Agent"); got != userAgent {
					t.Errorf("User-Agent = %q, want %q", got, userAgent)
				}
				if got := h.Get("Model"); got != wantModel[stream] {
					t.Errorf("model = %q, want %q", got, wantModel[stream])
				}
			},
		},
	} {
		for _, stream := range []string{"TTS", "ASR"} {
			t.Run(stream+"/"+tc.name, func(t *testing.T) {
				headers := make(chan http.Header, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					headers <- r.Header.Clone()
					w.WriteHeader(http.StatusUnauthorized)
				}))
				defer server.Close()
				client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
				opts := DefaultWebSocketOptions()
				opts.Header = tc.header
				before := opts.Header.Clone()

				err := streams[stream](client, opts)
				if err == nil {
					t.Fatal("StreamWebSocket() succeeded, want the refused handshake")
				}
				var h http.Header
				select {
				case h = <-headers:
				default:
					t.Fatalf("the server got no handshake; StreamWebSocket() error = %v", err)
				}
				if !reflect.DeepEqual(opts.Header, before) {
					t.Errorf("caller's Header changed: %v, want %v", opts.Header, before)
				}
				tc.check(t, stream, h)
			})
		}
	}
}

func TestWebSocketInvalidHeaders(t *testing.T) {
	oldProxy := wsProxy
	t.Cleanup(func() { wsProxy = oldProxy })
	ctx := context.Background()
	for _, tc := range []struct {
		name, key string
		header    http.Header
		want      string
	}{
		{"extra", "test-key", http.Header{"X-Test": {"ok", "a\r\nb"}}, `fishaudio: header "X-Test" value contains a line break (CR or LF)`},
		{"authorization", "test-key", http.Header{"Authorization": {"Bearer bad\rtoken"}}, `fishaudio: header "Authorization" value contains a line break (CR or LF)`},
		{"discarded-model", "test-key", http.Header{"Model": {"a\r\nb"}}, `fishaudio: header "Model" value contains a line break (CR or LF)`},
		{"earlier-authorization", "test-key", http.Header{"Authorization": {"Bearer bad\r\ntoken", "Bearer good"}}, `fishaudio: header "Authorization" value contains a line break (CR or LF)`},
		{"folded-name", "test-key", http.Header{"Uſer-Agent": {"app"}}, `fishaudio: header name contains an invalid character after "U"`},
		{"secret-in-name", "test-key", http.Header{"Authorization: Bearer sk-secret": nil}, `fishaudio: header name contains an invalid character after "Authorization"`},
		{"api-key", "a\nb", nil, `fishaudio: header "Authorization" value contains a line break (CR or LF)`},
		{"user-agent", "test-key", http.Header{"User-Agent": {"app\rx"}}, `fishaudio: header "User-Agent" value contains a line break (CR or LF)`},
		{"name", "test-key", http.Header{"Bad Key": {"secret"}}, `fishaudio: header name contains an invalid character after "Bad"`},
		{"control", "test-key", http.Header{"X-Test": {"a\x01b"}}, `fishaudio: header "X-Test" value contains a control character`},
		{"empty-name", "test-key", http.Header{"": {"x"}}, `fishaudio: header name is empty`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, server := newRecorder(t, reply(400, "{}"))
			client := NewClient(WithAPIKey(tc.key), WithBaseURL(server.baseURL))
			opts := &WebSocketOptions{Header: tc.header}
			lookups := 0
			wsProxy = func(*http.Request) (*url.URL, error) {
				lookups++
				return nil, nil
			}
			_, err := client.TTS.StreamWebSocket(ctx, closedTextChan(), nil, opts)
			checkHeaderError(t, err, tc.want)
			_, err = client.ASR.StreamWebSocket(ctx, make(chan []byte), nil, opts)
			checkHeaderError(t, err, tc.want)
			_, err = client.Duplex.Converse(ctx, make(chan []byte), pcm16Params(), opts)
			checkHeaderError(t, err, tc.want)
			if lookups != 0 || rec.n() != 0 {
				t.Errorf("got %d proxy lookups and %d requests, want none", lookups, rec.n())
			}
		})
	}
}
