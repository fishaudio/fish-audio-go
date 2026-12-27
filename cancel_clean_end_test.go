package fishaudio

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// endsAfterCancel answers with body and cancels the call once it was read. The
// next read ends as end says: a server that sees the client leave may still end
// its response in good order before the connection is gone.
type endsAfterCancel struct {
	status int
	body   string
	length int64
	end    error
	cancel func()
}

func (e endsAfterCancel) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: e.status, Header: http.Header{}, Request: req, ContentLength: e.length,
		Body: &endsAfterCancelBody{e, strings.NewReader(e.body)}}, nil
}

type endsAfterCancelBody struct {
	endsAfterCancel
	rest *strings.Reader
}

func (b *endsAfterCancelBody) Read(p []byte) (int, error) {
	if n, _ := b.rest.Read(p); n > 0 {
		b.cancel()
		return n, nil
	}
	return 0, b.end
}

func (b *endsAfterCancelBody) Close() error { return nil }

// A body that is not JSON, such as a proxy's page, is no API error either when
// the call was canceled while it was read.
func TestCancel_WhileABodyThatIsNotJSONIsRead(t *testing.T) {
	for _, body := range []string{"<html>", "<html>" + strings.Repeat("x", 2*maxNotObjectBody), `{"credit": <html>`} {
		ctx, cancel := context.WithCancel(context.Background())
		hc := &http.Client{Transport: endsAfterCancel{200, body, -1, io.EOF, cancel}}
		_, err := NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1"), WithHTTPClient(hc)).Account.GetCredits(ctx, nil)
		var apiErr *APIError
		if !errors.Is(err, context.Canceled) || errors.As(err, &apiErr) {
			t.Errorf("%.20q: error = %v, want the cancellation", body, err)
		}
		cancel()
	}
}

// An error status is known before the body, so it is reported as before.
func TestCancel_ErrorStatusIsKept(t *testing.T) {
	for name, call := range map[string]func(context.Context, *Client) error{
		"Campaigns.Export": func(ctx context.Context, c *Client) error {
			_, err := c.Agents.Campaigns.Export(ctx, "c1")
			return err
		},
		"TTS.Convert": func(ctx context.Context, c *Client) error {
			_, err := c.TTS.Convert(ctx, &ConvertParams{Text: "hi"})
			return err
		},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		hc := &http.Client{Transport: endsAfterCancel{401, `{"message":"no"}`, -1, io.EOF, cancel}}
		err := call(ctx, NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1"), WithHTTPClient(hc)))
		var refused *AuthenticationError
		if !errors.As(err, &refused) {
			t.Errorf("%s: error = %v, want an *AuthenticationError", name, err)
		}
		cancel()
	}
}

// A transport may cancel a context of its own when the body ends, to free it.
// That is no cancellation of the call.
func TestCancel_TransportFreesItsContextAtTheEnd(t *testing.T) {
	hc := &http.Client{Transport: freesAtTheEnd{}}
	audio, err := NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1"), WithHTTPClient(hc)).TTS.Convert(context.Background(), &ConvertParams{Text: "hi"})
	if err != nil || string(audio) != "whole" {
		t.Errorf("audio = %q, error = %v", audio, err)
	}
}

type freesAtTheEnd struct{}

func (freesAtTheEnd) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(req.Context(), time.Minute)
	return endsAfterCancel{200, "whole", -1, io.EOF, cancel}.RoundTrip(req.WithContext(ctx))
}

// A cause other than io.EOF that net/http returns from the read is kept.
func TestCancel_CauseIsKept(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	hc := &http.Client{Transport: endsAfterCancel{200, "part", -1, io.ErrUnexpectedEOF, func() { cancel(io.ErrUnexpectedEOF) }}}
	_, err := NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1"), WithHTTPClient(hc)).TTS.Convert(ctx, &ConvertParams{Text: "hi"})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("error = %v, want the cause", err)
	}
}

// The time limit of WithTimeout ends the request, not the caller's context. A
// server may end its response in good order then too.
func TestTimeout_CleanEndAfterwardsIsNotSuccess(t *testing.T) {
	event := "event: message\ndata: {\"audio_base64\":\"cGFydA==\",\"content\":\"hi\",\"alignment\":null,\"chunk_seq\":0,\"chunk_audio_offset_sec\":0}\n\n"
	for name, tc := range map[string]struct {
		body string
		call func(context.Context, *Client) error
	}{
		"TTS.Convert": {"part", func(ctx context.Context, c *Client) error {
			_, err := c.TTS.Convert(ctx, &ConvertParams{Text: "hi"})
			return err
		}},
		"TTS.ConvertWithTimestamps": {event, func(ctx context.Context, c *Client) error {
			_, err := c.TTS.ConvertWithTimestamps(ctx, &ConvertParams{Text: "hi"})
			return err
		}},
		"Account.GetCredits": {`{"credit": "1`, func(ctx context.Context, c *Client) error {
			_, err := c.Account.GetCredits(ctx, nil)
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			hc := &http.Client{Timeout: 50 * time.Millisecond}
			hc.Transport = endsAfterTimeout{tc.body}
			err := tc.call(context.Background(), NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1"), WithHTTPClient(hc)))
			var timeout interface{ Timeout() bool }
			var apiErr *APIError
			if !errors.As(err, &timeout) || !timeout.Timeout() || errors.As(err, &apiErr) {
				t.Errorf("error = %v, want a timeout", err)
			}
		})
	}
}

// endsAfterTimeout answers with body and ends it cleanly once the request's
// time is over.
type endsAfterTimeout struct{ body string }

func (e endsAfterTimeout) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Request: req, ContentLength: -1,
		Body: &endsAfterCancelBody{endsAfterCancel{end: io.EOF, cancel: func() { <-req.Context().Done() }}, strings.NewReader(e.body)}}, nil
}

// A response without a Content-Length that ends after the cancellation may be
// cut, so it is the cancellation, not a success or an API error. One whose
// Content-Length was reached is whole and stays a success.
func TestCancel_CleanEndAfterwardsIsNotSuccess(t *testing.T) {
	calls := map[string]func(context.Context, *Client) error{
		"TTS.Convert": func(ctx context.Context, c *Client) error {
			audio, err := c.TTS.Convert(ctx, &ConvertParams{Text: "hi"})
			if err != nil && audio != nil {
				return errors.New("Convert returned part of the audio")
			}
			return err
		},
		"Campaigns.Export": func(ctx context.Context, c *Client) error {
			_, err := c.Agents.Campaigns.Export(ctx, "c1")
			return err
		},
		"Account.GetCredits": func(ctx context.Context, c *Client) error {
			_, err := c.Account.GetCredits(ctx, nil)
			return err
		},
	}
	const cut, whole = `{"credit": "1`, `{"credit": "1"}`
	for _, tc := range []struct {
		name     string
		body     string
		length   int64
		end      error
		canceled bool
	}{
		{"no length", cut, -1, io.EOF, true},
		{"a gzip body cut short", cut, -1, io.ErrUnexpectedEOF, true},
		{"length not reached", cut, int64(len(whole)), io.ErrUnexpectedEOF, true},
		{"length reached", whole, int64(len(whole)), io.EOF, false},
	} {
		for name, call := range calls {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(context.Background())
				defer cancel(nil)
				hc := &http.Client{Transport: endsAfterCancel{200, tc.body, tc.length, tc.end, func() { cancel(errors.New("the listener hung up")) }}}
				err := call(ctx, NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1"), WithHTTPClient(hc)))
				if tc.canceled && !errors.Is(err, context.Canceled) || !tc.canceled && err != nil {
					t.Errorf("error = %v, want a cancellation: %v", err, tc.canceled)
				}
			})
		}
	}
}
