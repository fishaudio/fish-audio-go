package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// endsAfterCancel answers with body and cancels the call once it was read. The
// next read ends as end says: a server that sees the client leave may still end
// its response in good order before the connection is gone.
type endsAfterCancel struct {
	body   string
	length int64
	end    error
	cancel func()
}

func (e endsAfterCancel) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Request: req, ContentLength: e.length,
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
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hc := &http.Client{Transport: endsAfterCancel{"<html>", -1, io.EOF, cancel}}
	_, err := NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1"), WithHTTPClient(hc)).Account.GetCredits(ctx, nil)
	var apiErr *APIError
	if !errors.Is(err, context.Canceled) || errors.As(err, &apiErr) {
		t.Errorf("error = %v, want the cancellation", err)
	}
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
		{"a cause that wraps io.ErrUnexpectedEOF", cut, -1, fmt.Errorf("the listener: %w", io.ErrUnexpectedEOF), true},
		{"length not reached", cut, int64(len(whole)), io.ErrUnexpectedEOF, true},
		{"length reached", whole, int64(len(whole)), io.EOF, false},
	} {
		for name, call := range calls {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(context.Background())
				defer cancel(nil)
				hc := &http.Client{Transport: endsAfterCancel{tc.body, tc.length, tc.end, func() { cancel(errors.New("the listener hung up")) }}}
				err := call(ctx, NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1"), WithHTTPClient(hc)))
				if tc.canceled && !errors.Is(err, context.Canceled) || !tc.canceled && err != nil {
					t.Errorf("error = %v, want a cancellation: %v", err, tc.canceled)
				}
			})
		}
	}
}
