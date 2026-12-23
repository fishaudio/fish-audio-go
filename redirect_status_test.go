package fishaudio

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A 3xx that net/http does not follow holds no result: every call returns it
// as an *APIError with its status, code and trace id, as Python and
// TypeScript do, and as client.Agents and Client.Request already did.
func TestUnfollowedRedirectIsAnAPIError(t *testing.T) {
	ctx := context.Background()
	noRedirects := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for name, tc := range map[string]struct {
		status  int
		headers []string
		hc      *http.Client
	}{
		"302 without Location":           {http.StatusFound, nil, nil},
		"304":                            {http.StatusNotModified, nil, nil},
		"307 that CheckRedirect refuses": {http.StatusTemporaryRedirect, []string{"Location", "/again"}, noRedirects},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			for i := 0; i+1 < len(tc.headers); i += 2 {
				w.Header().Set(tc.headers[i], tc.headers[i+1])
			}
			w.Header().Set("X-Fish-Error-Code", "moved_code")
			w.Header().Set("X-Fish-Trace-Id", "tr-1")
			w.WriteHeader(tc.status)
			if tc.status != http.StatusNotModified {
				_, _ = io.WriteString(w, "{}")
			}
		}))
		options := []ClientOption{WithAPIKey("k"), WithBaseURL(srv.URL)}
		if tc.hc != nil {
			options = append(options, WithHTTPClient(tc.hc))
		}
		client := NewClient(options...)
		calls := map[string]func() error{
			"TTS.Convert": func() error { _, err := client.TTS.Convert(ctx, &ConvertParams{Text: "hi"}); return err },
			"TTS.Stream": func() error {
				stream, err := client.TTS.Stream(ctx, &StreamParams{Text: "hi"})
				if stream != nil {
					_ = stream.Close()
				}
				return err
			},
			"TTS.ConvertWithTimestamps": func() error { _, err := client.TTS.ConvertWithTimestamps(ctx, &ConvertParams{Text: "hi"}); return err },
			"ASR.Transcribe":            func() error { _, err := client.ASR.Transcribe(ctx, []byte("audio"), nil); return err },
			"Account.GetCredits":        func() error { _, err := client.Account.GetCredits(ctx, nil); return err },
			"Voices.Get":                func() error { _, err := client.Voices.Get(ctx, "v"); return err },
			"Voices.Create": func() error {
				_, err := client.Voices.Create(ctx, &CreateVoiceParams{Title: "t", Voices: [][]byte{[]byte("a")}})
				return err
			},
			"Voices.Update": func() error { return client.Voices.Update(ctx, "v", &UpdateVoiceParams{Title: "t"}) },
			"Voices.Delete": func() error { return client.Voices.Delete(ctx, "v") },
		}
		if client.audioLimit > 0 {
			// TTS without its own audio limit goes through send, the path of
			// every other call.
			plain := NewClient(append(options, WithTimeout(time.Minute))...)
			calls["TTS.Convert, no audio limit"] = func() error { _, err := plain.TTS.Convert(ctx, &ConvertParams{Text: "hi"}); return err }
		}
		for call, do := range calls {
			err := do()
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Errorf("%s, %s: %v (%T), want an *APIError", name, call, err, err)
				continue
			}
			if apiErr.StatusCode != tc.status || apiErr.ErrorCode != "moved_code" || apiErr.TraceID != "tr-1" {
				t.Errorf("%s, %s: StatusCode %d, ErrorCode %q, TraceID %q", name, call, apiErr.StatusCode, apiErr.ErrorCode, apiErr.TraceID)
			}
		}
		srv.Close()
	}
}

// A 101 to a plain request is no success either, and the connection it leaves
// open is not read: a silent peer does not hold the call.
func TestSwitchingProtocolsToAPlainRequestIsAnAPIError(t *testing.T) {
	waited := make(chan bool, 5) // per connection: the client left it open
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = buf.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nX-Fish-Trace-Id: tr-1\r\n\r\n")
		_ = buf.Flush()
		// Silent until the client closes; the deadline ends a client that waits.
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, silent := buf.ReadByte()
		var timeout net.Error
		waited <- errors.As(silent, &timeout) && timeout.Timeout()
	}))
	defer srv.Close()
	ctx := context.Background()
	client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL))
	_, tts := client.TTS.Convert(ctx, &ConvertParams{Text: "hi"})
	_, credits := client.Account.GetCredits(ctx, nil)
	deleted := client.Voices.Delete(ctx, "v")
	updated := client.Voices.Update(ctx, "v", &UpdateVoiceParams{Title: "t"})
	_, request := client.Request(ctx, "GET", "/v1/new", nil)
	for name, err := range map[string]error{"Client.Request": request, "TTS.Convert": tts, "Account.GetCredits": credits, "Voices.Delete": deleted, "Voices.Update": updated} {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusSwitchingProtocols || apiErr.TraceID != "tr-1" {
			t.Errorf("%s: %v (%T), want an *APIError with status 101", name, err, err)
		}
	}
	for i := 0; i < cap(waited); i++ {
		select {
		case open := <-waited:
			if open {
				t.Error("the client did not close the connection of a 101")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a call left no result")
		}
	}
}

// closeCounter is an empty body that counts its closes.
type closeCounter struct{ closes int }

func (*closeCounter) Read([]byte) (int, error) { return 0, io.EOF }
func (c *closeCounter) Close() error           { c.closes++; return nil }

// The body of an error status is closed once: io.Closer leaves a second
// Close undefined, and the transport may be the caller's own.
func TestTheBodyOfAnErrorStatusIsClosedOnce(t *testing.T) {
	ctx := context.Background()
	for _, status := range []int{101, 307, 400, 503} {
		var body *closeCounter
		client := NewClient(WithAPIKey("k"), WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body = &closeCounter{}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: body, Request: req}, nil
		})}))
		for name, do := range map[string]func() error{
			"TTS.Convert":        func() error { _, err := client.TTS.Convert(ctx, &ConvertParams{Text: "hi"}); return err },
			"Account.GetCredits": func() error { _, err := client.Account.GetCredits(ctx, nil); return err },
			"Voices.Create": func() error {
				_, err := client.Voices.Create(ctx, &CreateVoiceParams{Title: "t", Voices: [][]byte{[]byte("a")}})
				return err
			},
			"Voices.Update": func() error { return client.Voices.Update(ctx, "v", &UpdateVoiceParams{Title: "t"}) },
			"Voices.Delete": func() error { return client.Voices.Delete(ctx, "v") },
		} {
			var apiErr *APIError
			if err := do(); !errors.As(err, &apiErr) || apiErr.StatusCode != status || body.closes != 1 {
				t.Errorf("%s, %d: error %v, %d closes, want an *APIError and 1 close", name, status, err, body.closes)
			}
		}
	}
}
