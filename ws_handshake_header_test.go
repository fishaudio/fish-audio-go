package fishaudio

import (
	"context"
	"net/http"
	"net/http/httptest"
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
			header: http.Header{"traceparent": {tp}, "X-Multi": {"a", "b"}},
			check: func(t *testing.T, _ string, h http.Header) {
				if v := h.Values("Traceparent"); !reflect.DeepEqual(v, []string{tp}) {
					t.Errorf("traceparent = %q, want [%q]", v, tp)
				}
				if v := h.Values("X-Multi"); !reflect.DeepEqual(v, []string{"a", "b"}) {
					t.Errorf("X-Multi = %q, want [a b]", v)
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
			header: http.Header{"User-Agent": {"my-app/2.0"}},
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
