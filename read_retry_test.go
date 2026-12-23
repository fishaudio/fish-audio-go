package fishaudio

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The voice and account reads are sent again as the reads of client.Agents
// are: on 408, 429, 5xx and a lost connection, at most WithMaxRetries times.

// readsSentAgain are the voice and account reads. The answer {"_id":"v1"}
// is a success for each of them.
var readsSentAgain = map[string]func(context.Context, *Client) error{
	"Voices.List": func(ctx context.Context, c *Client) error {
		_, err := c.Voices.List(ctx, nil)
		return err
	},
	"Voices.Get": func(ctx context.Context, c *Client) error {
		_, err := c.Voices.Get(ctx, "v1")
		return err
	},
	"Account.GetCredits": func(ctx context.Context, c *Client) error {
		_, err := c.Account.GetCredits(ctx, nil)
		return err
	},
	"Account.GetPackage": func(ctx context.Context, c *Client) error {
		_, err := c.Account.GetPackage(ctx)
		return err
	},
	"Account.GetBillingUsage": func(ctx context.Context, c *Client) error {
		_, err := c.Account.GetBillingUsage(ctx, nil)
		return err
	},
}

const readSuccess = `{"_id":"v1"}`

func TestReads_AreSentAgainOn429And503AndReturnTheLastError(t *testing.T) {
	for name, call := range readsSentAgain {
		t.Run(name, func(t *testing.T) {
			rec, client := newRecorder(t,
				reply(503, `{"message":"first"}`, "Retry-After", "0"),
				reply(429, `{"message":"second"}`, "Retry-After", "0"),
				reply(503, `{"message":"last"}`, "Retry-After", "0"),
				reply(200, readSuccess))
			err := call(context.Background(), client)
			var server *ServerError
			if !errors.As(err, &server) || !strings.Contains(err.Error(), "last") {
				t.Errorf("err %v, want the ServerError of the last attempt", err)
			}
			if rec.n() != 3 {
				t.Errorf("%d requests, want 3", rec.n())
			}
		})
	}
}

func TestReads_SucceedAfterA429AndA503(t *testing.T) {
	for name, call := range readsSentAgain {
		t.Run(name, func(t *testing.T) {
			rec, client := newRecorder(t,
				reply(429, `{"message":"slow down"}`, "Retry-After", "0"),
				reply(503, `{"message":"busy"}`, "Retry-After", "0"),
				reply(200, readSuccess))
			if err := call(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			if rec.n() != 3 {
				t.Errorf("%d requests, want 3", rec.n())
			}
		})
	}
}

// A connection closed without an answer is sent again after the backoff.
func TestReads_AreSentAgainAfterALostConnection(t *testing.T) {
	for name, call := range readsSentAgain {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec, client := newRecorder(t, hangUp, hangUp, reply(200, readSuccess))
			if err := call(context.Background(), client); err != nil {
				t.Fatal(err)
			}
			if rec.n() != 3 {
				t.Errorf("%d requests, want 3", rec.n())
			}
		})
	}
}

func TestReads_LastLostConnectionIsAnAPIConnectionError(t *testing.T) {
	rec, client := newRecorder(t, hangUp)
	_, err := client.Voices.Get(context.Background(), "v1")
	var conn *APIConnectionError
	if !errors.As(err, &conn) || conn.Timeout() {
		t.Errorf("err %v, want an *APIConnectionError that is not a timeout", err)
	}
	if rec.n() != 3 {
		t.Errorf("%d requests, want 3", rec.n())
	}
}

func TestReads_WaitAsRetryAfterSays(t *testing.T) {
	rec, client := newRecorder(t, reply(429, `{"message":"slow down"}`, "Retry-After", "1"), reply(200, readSuccess))
	if _, err := client.Voices.List(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if rec.n() != 2 {
		t.Fatalf("%d requests, want 2", rec.n())
	}
	if wait := rec.get()[1].at.Sub(rec.get()[0].at); wait < 950*time.Millisecond {
		t.Errorf("sent again after %s, want the 1 s asked for", wait)
	}
}

func TestReads_ALongWaitIsLeftToTheCaller(t *testing.T) {
	rec, client := newRecorder(t, reply(429, `{"message":"slow down"}`, "Retry-After", "120"))
	_, err := client.Account.GetCredits(context.Background(), nil)
	var limited *RateLimitError
	if !errors.As(err, &limited) || limited.RetryAfter.Or(0) != 120*time.Second || rec.n() != 1 {
		t.Fatalf("err %v (%d requests), want a RateLimitError with RetryAfter 120s after 1", err, rec.n())
	}
}

func TestReads_FollowWithMaxRetries(t *testing.T) {
	for _, n := range []int{0, 1} {
		rec := &recorder{replies: []func(w http.ResponseWriter, r *http.Request){
			reply(503, `{"message":"busy"}`, "Retry-After", "0"),
		}}
		srv := httptest.NewServer(rec)
		client := NewClient(WithAPIKey("test-key"), WithBaseURL(srv.URL), WithMaxRetries(n))
		_, err := client.Voices.List(context.Background(), nil)
		srv.Close()
		var server *ServerError
		if !errors.As(err, &server) || rec.n() != n+1 {
			t.Errorf("WithMaxRetries(%d): err %v after %d requests, want a ServerError after %d", n, err, rec.n(), n+1)
		}
	}
}

// A 4xx other than 408 and 429 is final.
func TestReads_AClientErrorIsSentOnce(t *testing.T) {
	rec, client := newRecorder(t, reply(404, `{"message":"no such voice"}`))
	_, err := client.Voices.Get(context.Background(), "v1")
	var notFound *NotFoundError
	if !errors.As(err, &notFound) || rec.n() != 1 {
		t.Errorf("err %v after %d requests, want a NotFoundError after 1", err, rec.n())
	}
}

// A context canceled while the SDK waits to send again stops the wait.
func TestReads_CancelEndsTheWait(t *testing.T) {
	rec, client := newRecorder(t, reply(429, `{"message":"slow down"}`, "Retry-After", "5"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := client.Voices.List(ctx, nil)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("returned after %s, want soon after the cancel", took)
	}
	var limited *RateLimitError
	if !errors.Is(err, context.Canceled) || errors.As(err, &limited) || rec.n() != 1 {
		t.Errorf("err %v after %d requests, want context.Canceled after 1", err, rec.n())
	}
}

// A deadline that comes before the end of the wait gives the API's error at
// once, with its RetryAfter.
func TestReads_ADeadlineBeforeTheNextAttemptGivesTheAPIError(t *testing.T) {
	rec, client := newRecorder(t, reply(429, `{"message":"slow down"}`, "Retry-After", "30"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := client.Voices.List(ctx, nil)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("returned after %s, want at once", took)
	}
	var limited *RateLimitError
	if !errors.As(err, &limited) || limited.RetryAfter.Or(0) != 30*time.Second || rec.n() != 1 {
		t.Errorf("err %v after %d requests, want a RateLimitError with RetryAfter 30s after 1", err, rec.n())
	}
}

// The time runs out while the body of a 503 is read: a timeout, so the read
// is not sent again. The error is still that of the status, as before.
func TestReads_AStalledErrorBodyIsNotSentAgain(t *testing.T) {
	requests := make(chan struct{}, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		w.WriteHeader(503)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	client := NewClient(WithAPIKey("k"), WithBaseURL(server.URL), WithTimeout(200*time.Millisecond))
	_, err := client.Voices.List(context.Background(), nil)
	var failed *ServerError
	if !errors.As(err, &failed) || len(requests) != 1 {
		t.Errorf("err %v after %d requests, want a ServerError after 1", err, len(requests))
	}
	if _, bare := err.(*ServerError); !bare {
		t.Errorf("err is a %T, want the *ServerError itself", err)
	}
}

// Writes, text to speech and speech to text are still sent once.
func TestReads_WritesAndSpeechAreSentOnce(t *testing.T) {
	once := map[string]func(context.Context, *Client) error{
		"Voices.Create": func(ctx context.Context, c *Client) error {
			_, err := c.Voices.Create(ctx, &CreateVoiceParams{Title: "t", Voices: [][]byte{[]byte("audio")}})
			return err
		},
		"Voices.Update": func(ctx context.Context, c *Client) error {
			return c.Voices.Update(ctx, "v1", &UpdateVoiceParams{Title: "t"})
		},
		"Voices.Delete": func(ctx context.Context, c *Client) error {
			return c.Voices.Delete(ctx, "v1")
		},
		"TTS.Convert": func(ctx context.Context, c *Client) error {
			_, err := c.TTS.Convert(ctx, &ConvertParams{Text: "hello"})
			return err
		},
		"ASR.Transcribe": func(ctx context.Context, c *Client) error {
			_, err := c.ASR.Transcribe(ctx, []byte("audio"), nil)
			return err
		},
	}
	for name, call := range once {
		t.Run(name, func(t *testing.T) {
			for _, status := range []int{429, 503} {
				rec, client := newRecorder(t, reply(status, `{"message":"busy"}`, "Retry-After", "0"), reply(200, readSuccess))
				var api *APIError
				if err := call(context.Background(), client); !errors.As(err, &api) || api.StatusCode != status {
					t.Errorf("%d: err %v, want the APIError", status, err)
				}
				if rec.n() != 1 {
					t.Errorf("%d: %d requests, want 1", status, rec.n())
				}
			}
		})
	}
}

// Each response the SDK does not return is closed once, before the next
// attempt.
func TestReads_CloseEachDiscardedResponse(t *testing.T) {
	var bodies []*closeCounter
	client := NewClient(WithAPIKey("k"), WithHTTPClient(&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		for i, b := range bodies {
			if b.closes != 1 {
				t.Errorf("attempt %d: the response of attempt %d was closed %d times before it", len(bodies)+1, i+1, b.closes)
			}
		}
		body := &closeCounter{}
		bodies = append(bodies, body)
		header := http.Header{"Retry-After": {"0"}}
		return &http.Response{StatusCode: 503, Header: header, Body: body, Request: req}, nil
	})}))
	var server *ServerError
	if _, err := client.Account.GetCredits(context.Background(), nil); !errors.As(err, &server) {
		t.Fatalf("err %v, want a ServerError", err)
	}
	if len(bodies) != 3 {
		t.Fatalf("%d attempts, want 3", len(bodies))
	}
	for i, b := range bodies {
		if b.closes != 1 {
			t.Errorf("response %d closed %d times, want 1", i+1, b.closes)
		}
	}
}
