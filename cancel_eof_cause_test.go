package fishaudio

import (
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

// partBody answers with "part" and keeps the response open until the client
// has gone.
func partBody(t *testing.T, http2 bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, "part")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	srv.EnableHTTP2 = http2
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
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
		srv := partBody(t, proto == "HTTP/2.0")
		for name, read := range readers {
			for _, limit := range []string{"default timeout", "own client"} {
				t.Run(proto+" "+name+" "+limit, func(t *testing.T) {
					client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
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

// A text answer, such as the CSV of a campaign, has no closing brace to miss.
func TestCancelWithEOFCause_IsNotTheEndOfAnAgentsAnswer(t *testing.T) {
	srv := partBody(t, false)
	client := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	ctx, cancel := context.WithCancelCause(guardCtx(t))
	defer cancel(nil)
	time.AfterFunc(100*time.Millisecond, func() { cancel(io.EOF) })
	csv, err := client.Agents.Campaigns.Export(ctx, "c1")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Export = %v, %v, want context.Canceled", csv, err)
	}
}
