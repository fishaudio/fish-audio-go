package fishaudio

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// From Go 1.23, net/http returns the cause of a canceled context from a body
// read. The cause io.EOF then looks like the end of the body.

// partBody answers with part and keeps the response open until the client has
// gone.
func partBody(t *testing.T, http2, gzipped bool, part string) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if gzipped {
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			_, _ = io.WriteString(zw, part)
			_ = zw.Flush()
		} else {
			_, _ = io.WriteString(w, part)
		}
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	srv.EnableHTTP2 = http2
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

// cancelAfterFirstBytes cancels a call once the client has read the first bytes
// of the answer.
type cancelAfterFirstBytes struct {
	http.RoundTripper
	cancel func()
}

func (c cancelAfterFirstBytes) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := c.RoundTripper.RoundTrip(req)
	if err == nil {
		resp.Body = cancelingBody{resp.Body, c.cancel}
	}
	return resp, err
}

type cancelingBody struct {
	io.ReadCloser
	cancel func()
}

func (b cancelingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.cancel()
	}
	return n, err
}

func TestCancelWithEOFCause_IsNotTheEndOfTheAudio(t *testing.T) {
	readers := map[string]func(*AudioStream) error{
		"Next": func(s *AudioStream) error {
			for s.Next() { //nolint:revive // draining
			}
			return s.Err()
		},
		"Collect": func(s *AudioStream) error {
			audio, err := s.Collect()
			if audio != nil {
				return errors.New("Collect returned part of the audio")
			}
			return err
		},
		"Read": func(s *AudioStream) error {
			_, err := io.ReadAll(s)
			return err
		},
	}
	for _, proto := range []string{"HTTP/1.1", "HTTP/2.0"} {
		srv := partBody(t, proto == "HTTP/2.0", false, "part")
		for name, read := range readers {
			for _, limit := range []string{"default timeout", "own client"} {
				t.Run(proto+" "+name+" "+limit, func(t *testing.T) {
					own := *srv.Client()
					own.Timeout = 20 * time.Second
					client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), WithHTTPClient(&own))
					if limit == "default timeout" {
						client = NewClient(WithAPIKey("k"), WithBaseURL(srv.URL))
						client.audioClient = srv.Client()
					}
					ctx, cancel := context.WithCancelCause(guardCtx(t))
					defer cancel(nil)
					stream, err := client.TTS.Stream(ctx, &StreamParams{Text: "hi"})
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = stream.Close() }()
					if got := stream.resp.Proto; got != proto {
						t.Fatalf("protocol = %s, want %s", got, proto)
					}
					if !stream.Next() || string(stream.Bytes()) != "part" {
						t.Fatalf("first chunk = %q, %v", stream.Bytes(), stream.Err())
					}
					time.AfterFunc(20*time.Millisecond, func() { cancel(io.EOF) })
					if err := read(stream); !errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
						t.Errorf("error = %v, want context.Canceled", err)
					}
				})
			}
		}
	}
}

func TestCancelWithEOFCause_AfterTheEndIsStillSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "whole")
	}))
	defer srv.Close()
	client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL))
	ctx, cancel := context.WithCancelCause(guardCtx(t))
	defer cancel(nil)
	stream, err := client.TTS.Stream(ctx, &StreamParams{Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if audio, err := io.ReadAll(stream); err != nil || string(audio) != "whole" {
		t.Fatalf("ReadAll = %q, %v", audio, err)
	}
	cancel(io.EOF)
	if n, err := stream.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Errorf("Read after the end = %d, %v, want io.EOF", n, err)
	}
	if stream.Next() || stream.Err() != nil {
		t.Errorf("Err after the end = %v, want nil", stream.Err())
	}
}

// The answers read whole: a text one, such as the CSV of a campaign, has no
// closing brace to miss, and a cut JSON object is not the API's mistake.
func TestCancelWithEOFCause_IsNotTheEndOfAnAnswer(t *testing.T) {
	calls := map[string]func(context.Context, *Client) error{
		"Campaigns.Export": func(ctx context.Context, c *Client) error {
			_, err := c.Agents.Campaigns.Export(ctx, "c1")
			return err
		},
		"Account.GetCredits": func(ctx context.Context, c *Client) error {
			_, err := c.Account.GetCredits(ctx, nil)
			return err
		},
		"TTS.Convert": func(ctx context.Context, c *Client) error {
			_, err := c.TTS.Convert(ctx, &ConvertParams{Text: "hi"})
			return err
		},
		"ASR.Transcribe": func(ctx context.Context, c *Client) error {
			_, err := c.ASR.Transcribe(ctx, []byte("audio"), nil)
			return err
		},
		"Voices.Create": func(ctx context.Context, c *Client) error {
			_, err := c.Voices.Create(ctx, &CreateVoiceParams{Title: "v", Voices: [][]byte{[]byte("audio")}})
			return err
		},
	}
	// net/http reads a gzip body itself, and ends a cut one with io.ErrUnexpectedEOF.
	for _, encoding := range []string{"plain", "gzip"} {
		srv := partBody(t, false, encoding == "gzip", `{"credit": "1`)
		for name, call := range calls {
			t.Run(name+" "+encoding, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(guardCtx(t))
				defer cancel(nil)
				client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), WithHTTPClient(&http.Client{
					Transport: cancelAfterFirstBytes{srv.Client().Transport, func() { cancel(io.EOF) }},
				}))
				if err := call(ctx, client); !errors.Is(err, context.Canceled) {
					t.Errorf("error = %v, want context.Canceled", err)
				}
			})
		}
	}
}

// Any other cause: the error is the caller's own, the context's or its cause,
// and not a failed connection.
func TestCancelWithACause_WhileTheAnswerIsRead(t *testing.T) {
	srv := partBody(t, false, false, `{"credit": "1`)
	cause := errors.New("the listener hung up")
	for name, call := range map[string]func(context.Context, *Client) error{
		"TTS.Convert": func(ctx context.Context, c *Client) error {
			_, err := c.TTS.Convert(ctx, &ConvertParams{Text: "hi"})
			return err
		},
		"Account.GetCredits": func(ctx context.Context, c *Client) error {
			_, err := c.Account.GetCredits(ctx, nil)
			return err
		},
		"Campaigns.Export": func(ctx context.Context, c *Client) error {
			_, err := c.Agents.Campaigns.Export(ctx, "c1")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(guardCtx(t))
			defer cancel(nil)
			client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), WithHTTPClient(&http.Client{
				Transport: cancelAfterFirstBytes{srv.Client().Transport, func() { cancel(cause) }},
			}))
			err := call(ctx, client)
			var connection *APIConnectionError
			if !errors.Is(err, context.Canceled) && !errors.Is(err, cause) || errors.As(err, &connection) {
				t.Errorf("error = %v, want the cancellation or its cause, and no *APIConnectionError", err)
			}
		})
	}
}
