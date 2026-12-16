package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder answers each request with the next of its replies and keeps what
// it received.
type recorder struct {
	mu       sync.Mutex
	replies  []func(w http.ResponseWriter, r *http.Request)
	requests []recorded
}

type recorded struct {
	method, path, query string
	header              http.Header
	body                string
	at                  time.Time
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	rec.mu.Lock()
	n := len(rec.requests)
	rec.requests = append(rec.requests, recorded{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Clone(), string(body), time.Now()})
	reply := rec.replies[min(n, len(rec.replies)-1)]
	rec.mu.Unlock()
	reply(w, r)
}

func (rec *recorder) n() int { return len(rec.get()) }

func (rec *recorder) get() []recorded {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]recorded(nil), rec.requests...)
}

func reply(status int, body string, header ...string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// hangUp closes the connection without an answer.
func hangUp(w http.ResponseWriter, _ *http.Request) {
	conn, _, _ := w.(http.Hijacker).Hijack()
	_ = conn.Close()
}

func newRecorder(t *testing.T, replies ...func(http.ResponseWriter, *http.Request)) (*recorder, *Client) {
	t.Helper()
	rec := &recorder{replies: replies}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	return rec, NewClient(WithAPIKey("test-key"), WithBaseURL(srv.URL))
}

const agentJSON = `{"agent_id":"a1","workspace_id":"w","name":"n","status":"active","publication_state":"draft","created_at":"t","updated_at":"t"}`

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A transport may call WroteHeaders on another goroutine as it fails.
// The note depends on which came first. Check the access with -race.
func TestAgents_ConcurrentWroteHeaders(t *testing.T) {
	done := make(chan struct{})
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		_ = r.Body.Close()
		trace := httptrace.ContextClientTrace(r.Context())
		go func() {
			trace.WroteHeaders()
			close(done)
		}()
		return nil, io.EOF
	})
	client := NewClient(WithAPIKey("test-key"), WithBaseURL("http://127.0.0.1:1"), WithHTTPClient(&http.Client{Transport: tr}))
	_, err := client.Agents.Create(context.Background(), &AgentCreatePayload{})
	<-done
	if !errors.Is(err, io.EOF) {
		t.Errorf("err = %v, want the transport's EOF", err)
	}
}

func TestAgents_AWriteIsSentOnce(t *testing.T) {
	for name, fail := range map[string]func(http.ResponseWriter, *http.Request){
		"503":             reply(503, `{"message":"down"}`),
		"429":             reply(429, `{}`, "Retry-After", "0"),
		"lost connection": hangUp,
	} {
		t.Run(name, func(t *testing.T) {
			rec, client := newRecorder(t, fail, reply(201, agentJSON))
			_, err := client.Agents.Create(context.Background(), &AgentCreatePayload{Name: "x"}, RequestOptions{MaxRetries: Value(5)})
			if err == nil || rec.n() != 1 {
				t.Fatalf("err %v after %d requests, want an error after 1", err, rec.n())
			}
			if name == "lost connection" && !strings.HasSuffix(err.Error(), ". "+createAgentNote) {
				t.Errorf("error %q does not warn that the write may have happened", err)
			}
		})
	}
}

// net/http by itself sends a request with an Idempotency-Key header again
// when a reused connection is lost after the request was written.
func TestAgents_AWriteWithACallersKeyIsSentOnce(t *testing.T) {
	key := RequestOptions{AdditionalHeaders: map[string]string{"Idempotency-Key": "k1"}}
	for name, write := range map[string]func(*Client) error{
		"with a body": func(c *Client) error {
			_, err := c.Agents.Create(context.Background(), &AgentCreatePayload{Name: "x"}, key)
			return err
		},
		"without a body": func(c *Client) error { return c.Agents.Sessions.End(context.Background(), "s1", key) },
	} {
		t.Run(name, func(t *testing.T) {
			rec, client := newRecorder(t, reply(200, agentJSON), hangUp, reply(201, agentJSON))
			if _, err := client.Agents.Get(context.Background(), "a1"); err != nil {
				t.Fatal(err)
			}
			if err := write(client); err == nil || rec.n() != 2 {
				t.Fatalf("err %v after %d requests, want an error after 2", err, rec.n())
			}
			if got := rec.get()[1].header.Get("Idempotency-Key"); got != "k1" {
				t.Errorf("Idempotency-Key %q, want the caller's", got)
			}
		})
	}
}

// The time runs out while the body of a 503 is read: a timeout, not sent again.
func TestAgents_AStalledBodyIsATimeout(t *testing.T) {
	rec, client := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}, reply(200, agentJSON))
	_, err := client.Agents.Get(context.Background(), "a1", RequestOptions{Timeout: 200 * time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) || rec.n() != 1 {
		t.Fatalf("err %v after %d requests, want a timeout after 1", err, rec.n())
	}
}

func TestAgents_RetryAfterValues(t *testing.T) {
	for _, tt := range []struct {
		header, body string
		set          bool
	}{
		{"1000000001", `{}`, true}, // longer than any wait: left to the caller
		{"0.5", `{}`, true},        // fractions
		{"", `{"retry_after":null}`, false},
		{"", `{"retry_after":"30"}`, false},
		{"", `{"retry_after":2}`, true},
	} {
		h := http.Header{}
		if tt.header != "" {
			h.Set("Retry-After", tt.header)
		}
		var api *APIError
		errors.As(newAPIError(429, "", tt.body, h), &api)
		if api.RetryAfter.IsSet() != tt.set {
			t.Errorf("%q %s: RetryAfter %v, want set %v", tt.header, tt.body, api.RetryAfter, tt.set)
		}
		if tt.header == "1000000001" {
			if _, again := retryDelay(api, &operation{retry: retryRead}, 0); again {
				t.Error("a wait of 31 years is taken")
			}
		}
	}
}

func TestAgents_AReadIsSentAgainAfterTheWaitAsked(t *testing.T) {
	rec, client := newRecorder(t, reply(429, `{"code":"rate_limited"}`, "Retry-After", "1"), hangUp, reply(200, agentJSON))
	agent, err := client.Agents.Get(context.Background(), "a1")
	if err != nil {
		t.Fatal(err)
	}
	if agent.AgentID != "a1" || rec.n() != 3 {
		t.Fatalf("agent %q after %d requests", agent.AgentID, rec.n())
	}
	if wait := rec.get()[1].at.Sub(rec.get()[0].at); wait < 950*time.Millisecond {
		t.Errorf("sent again after %s, want the 1 s asked for", wait)
	}
}

func TestAgents_ALongWaitIsLeftToTheCaller(t *testing.T) {
	rec, client := newRecorder(t, reply(429, `{"message":"slow down","retry_after":90}`))
	_, err := client.Agents.Get(context.Background(), "a1")
	var limited *RateLimitError
	if !errors.As(err, &limited) || limited.RetryAfter.Or(0) != 90*time.Second || rec.n() != 1 {
		t.Fatalf("err %v (%d requests), want a RateLimitError with RetryAfter 90s after 1", err, rec.n())
	}
}

func TestAgents_ErrorFields(t *testing.T) {
	_, client := newRecorder(t, reply(422,
		`{"status":422,"message":"Invalid","reason":"validation_failed","errors":[{"field":"name","in":"body","code":"missing","message":"required"}],"request_id":"from-body"}`,
		"X-Request-Id", "r-1"))
	_, err := client.Agents.Create(context.Background(), &AgentCreatePayload{})
	var invalid *ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("err %v", err)
	}
	if invalid.Reason != "validation_failed" || invalid.RequestID != "r-1" ||
		len(invalid.Errors) != 1 || invalid.Errors[0] != (FieldError{"name", "body", "missing", "required"}) {
		t.Errorf("fields %+v", invalid.APIError)
	}
	_, client = newRecorder(t, reply(409, `{"code":"agent_not_published"}`))
	_, err = client.Agents.Sessions.Create(context.Background(), &AgentSessionCreatePayload{AgentID: "a1"})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Reason != "agent_not_published" {
		t.Errorf("err %v, want a ConflictError with its reason", err)
	}
}

func TestAgents_AbsentIsLeftOutAndNullIsSent(t *testing.T) {
	rec, client := newRecorder(t, reply(200, agentJSON))
	_, err := client.Agents.Update(context.Background(), "a1", &AgentUpdatePayload{
		Description: Null[string](),
		Name:        Value("n"),
	}, RequestOptions{AdditionalBodyParams: map[string]any{"name": "replaced", "new_field": 1}})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.get()[0].body; got != `{"name":"replaced","description":null,"new_field":1}` {
		t.Errorf("body %s", got)
	}
}

func TestAgents_CustomLLMResponseTimeoutIsSentOnlyWhenGiven(t *testing.T) {
	rec, client := newRecorder(t, reply(200, `{}`), reply(200, `{}`))
	for _, timeout := range []Opt[int]{Value(5000), {}} {
		custom := AgentLLMCustomConfig{BaseURL: "https://llm.test/v1", Model: "m", ResponseTimeoutMs: timeout}
		_, err := client.Agents.Config.Update(context.Background(), "a1", &AgentConfigPatch{LLM: Value(AgentLLMPatch{Custom: Value(custom)})})
		if err != nil {
			t.Fatal(err)
		}
	}
	got := rec.get()
	if got[0].body != `{"llm":{"custom":{"base_url":"https://llm.test/v1","model":"m","response_timeout_ms":5000}}}` ||
		got[1].body != `{"llm":{"custom":{"base_url":"https://llm.test/v1","model":"m"}}}` {
		t.Errorf("bodies %s %s", got[0].body, got[1].body)
	}
}

func TestAgents_CustomLLMResponseTimeoutIsRead(t *testing.T) {
	for body, want := range map[string]Opt[int]{`5000`: Value(5000), `null`: Null[int]()} {
		_, client := newRecorder(t, reply(200, `{"llm":{"custom":{"base_url":"https://llm.test/v1","model":"m","response_timeout_ms":`+body+`}}}`))
		config, err := client.Agents.Config.Get(context.Background(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		custom, _ := config.LLM.Custom.Get()
		if custom.ResponseTimeoutMs != want {
			t.Errorf("%s: read %+v", body, custom.ResponseTimeoutMs)
		}
	}
}

func TestAgents_UnexpectedSuccessBodiesAreErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		call func(*Client) error
	}{
		"array for an object": {`[1,2]`, func(c *Client) error { _, err := c.Agents.Get(context.Background(), "a"); return err }},
		"null for an object":  {`null`, func(c *Client) error { _, err := c.Agents.Get(context.Background(), "a"); return err }},
		"no items in a list":  {`{"error":"misrouted"}`, func(c *Client) error { _, err := c.Agents.List(context.Background(), nil); return err }},
		"a page for a delete": {`<html>sign in</html>`, func(c *Client) error { return c.Agents.Delete(context.Background(), "a") }},
	} {
		t.Run(name, func(t *testing.T) {
			_, client := newRecorder(t, reply(200, tc.body))
			var api *APIError
			if err := tc.call(client); !errors.As(err, &api) || api.StatusCode != 200 || api.Body != tc.body {
				t.Errorf("err %v, want an APIError with status 200 and the body", err)
			}
		})
	}
}

func TestAgents_ARedirectIsNotFollowed(t *testing.T) {
	rec, client := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	_, err := client.Agents.Create(context.Background(), &AgentCreatePayload{Name: "x"})
	if err == nil || !strings.Contains(err.Error(), "/elsewhere") || rec.n() != 1 {
		t.Fatalf("err %v after %d requests", err, rec.n())
	}
}

func TestAgents_ARedirectNamesItsTargetWithoutCredentials(t *testing.T) {
	long := strings.Repeat("a", 301)
	cases := [][2]string{
		{"https://user:pw@cdn.test/a/b?X-Amz-Signature=sig123#access_token=tok123", "https://cdn.test/a/b"},
		{"/moved?token=tok456", "https://api.test/moved"},
		{"../login", "https://api.test/v1/login"},
		{"//cdn.test/x", "https://cdn.test/x"},
		{"http:alice:pw@cdn.test/p", "http://cdn.test/p"},
		{"data:text/plain,tok789", "a data: address"},
		{"https:////user:pw@cdn.test/file", "https://cdn.test/file"},
		{"https://user:pw@cdn.test/%zz?sig=sig123", "an address that is not a URL"},
		{long + ":tok789", "a " + strings.Repeat("a", 297) + "…"},
		{"/" + strings.Repeat("a", 400), "https://api.test/" + strings.Repeat("a", 299-len("https://api.test/")) + "…"},
	}
	base, _ := url.Parse("https://api.test/v1/x/y")
	for _, c := range cases {
		if got := shownLocation(c[0], base); got != c[1] {
			t.Errorf("%.40q: got %q, want %q", c[0], got, c[1])
		}
	}
	// Through a call: neither the message nor the error printed in full
	// shows a secret, also for a Location that net/http cannot parse.
	for _, location := range []string{"https://user:pw@cdn.test/a?sig=sig123#tok=tok123", "https://user:pw@cdn.test/%zz?sig=sig123"} {
		rec, client := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		})
		_, err := client.Agents.Get(context.Background(), "a1")
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != 302 || rec.n() != 1 || strings.ContainsAny(fmt.Sprintf("%#v", err), "@#?") {
			t.Errorf("%s: %d requests, %#v", location, rec.n(), err)
		}
	}
	// A transport of the caller's that returns a response without Request.
	client := NewClient(WithAPIKey("k"), WithBaseURL("http://api.test"), WithHTTPClient(&http.Client{Transport: noRequest{}}))
	if _, err := client.Agents.Get(context.Background(), "a1"); err == nil || !strings.Contains(err.Error(), "http://api.test/safe") {
		t.Errorf("err %v", err)
	}
}

type noRequest struct{}

func (noRequest) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"/safe"}}, Body: http.NoBody}, nil
}

func TestAgents_UnknownFieldsAndValuesAreKept(t *testing.T) {
	body := `{"description":5,"agent_id":"a1","workspace_id":"w","name":12,"status":"retired","publication_state":"draft","created_at":"t","updated_at":"t","new":{"x":1},"avatar":{"type":"hologram","depth":3}}`
	_, client := newRecorder(t, reply(200, body))
	agent, err := client.Agents.Get(context.Background(), "a1")
	if err != nil {
		t.Fatal(err)
	}
	avatar, _ := agent.Avatar.Get()
	if agent.Status != "retired" || agent.Name != "" || agent.Description.IsSet() || agent.AgentID != "a1" || avatar.OfOrb != nil || avatar.OfImage != nil ||
		string(avatar.RawJSON()) != `{"type":"hologram","depth":3}` || string(agent.RawJSON()) != body {
		t.Errorf("agent %+v", agent)
	}
}

func TestAgents_PagesStopOnARepeatedCursor(t *testing.T) {
	rec, client := newRecorder(t,
		reply(200, `{"sessions":[{"session_id":"s1"}],"has_more":true,"next_cursor":"c1","total":3}`),
		reply(200, `{"sessions":[null,{"session_id":"s2"}],"has_more":true,"next_cursor":"c1"}`))
	page, err := client.Agents.Sessions.List(context.Background(), &SessionsListParams{Page: Value(1)})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	it := page.Iter()
	for it.Next() {
		ids = append(ids, it.Current().SessionID)
	}
	if it.Err() != nil || strings.Join(ids, ",") != "s1,,s2" || rec.n() != 2 {
		t.Fatalf("ids %q err %v after %d requests", ids, it.Err(), rec.n())
	}
	if total, _ := page.Total.Get(); total != 3 {
		t.Errorf("total %d", total)
	}
	if q := rec.get()[1].query; q != "cursor=c1" {
		t.Errorf("second page asked with %q, want the cursor alone", q)
	}
	// A second walk over the same pages is not cut short by the first.
	ids = nil
	for it := page.Iter(); it.Next(); {
		ids = append(ids, it.Current().SessionID)
	}
	if strings.Join(ids, ",") != "s1,,s2" {
		t.Errorf("second walk %q", ids)
	}
}

// A failed NextPage leaves the page as it was: it can be asked again.
func TestAgents_NextPageCanBeAskedAgain(t *testing.T) {
	_, client := newRecorder(t,
		reply(200, `{"sessions":[],"has_more":true,"next_cursor":"c1"}`),
		reply(200, `{"sessions":[{"session_id":"s2"}],"has_more":false}`))
	page, err := client.Agents.Sessions.List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := page.NextPage(canceled); err == nil {
		t.Fatal("no error with a canceled context")
	}
	next, err := page.NextPage(context.Background())
	if err != nil || next == nil || len(next.Items) != 1 {
		t.Fatalf("next %v err %v", next, err)
	}
}

func TestAgents_PathIDs(t *testing.T) {
	rec, client := newRecorder(t, reply(200, agentJSON))
	for _, id := range []string{"", " ", ".", ".."} {
		if _, err := client.Agents.Get(context.Background(), id); err == nil {
			t.Errorf("%q was sent", id)
		}
	}
	if _, err := client.Agents.Get(context.Background(), "a/b c?d#é"); err != nil {
		t.Fatal(err)
	}
	if rec.n() != 1 || rec.get()[0].path != "/v1/agent/agents/a%2Fb%20c%3Fd%23%C3%A9" {
		t.Fatalf("requests %+v", rec.get())
	}
}

func TestAgents_TimeoutIsPerAttemptAndNotSentAgain(t *testing.T) {
	rec, client := newRecorder(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	start := time.Now()
	_, err := client.Agents.Get(context.Background(), "a1", RequestOptions{Timeout: 100 * time.Millisecond})
	var netErr net.Error
	if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("err %v, want a timeout", err)
	}
	if rec.n() != 1 || time.Since(start) > time.Second {
		t.Errorf("%d requests in %s", rec.n(), time.Since(start))
	}
}

func TestAgents_TheKeyIsNotInErrors(t *testing.T) {
	client := NewClient(WithAPIKey("secret\r\nkey"), WithBaseURL("http://127.0.0.1:1"))
	_, err := client.Agents.Get(context.Background(), "a1")
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("err %v", err)
	}
}

// A server or proxy that echoes the Authorization header in its message,
// on a call and on a list.
func TestAgents_AnEchoedKeyIsRedacted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"message":"bad header: `+r.Header.Get("Authorization")+`"}`)
	}))
	t.Cleanup(srv.Close)
	client := NewClient(WithAPIKey("short"), WithBaseURL(srv.URL))
	_, getErr := client.Agents.Get(context.Background(), "a1")
	_, listErr := client.Agents.List(context.Background(), nil)
	for _, err := range []error{getErr, listErr} {
		var api *APIError
		if !errors.As(err, &api) || strings.Contains(err.Error(), "short") || !strings.Contains(err.Error(), "[redacted]") {
			t.Fatalf("err %v", err)
		}
		if strings.Contains(api.Message, "short") || !strings.Contains(api.Body, "short") {
			t.Error("want a masked Message and the original Body")
		}
	}
}

// A query has no null: Null is left out, as absent is.
func TestAgents_NullIsLeftOutOfTheQuery(t *testing.T) {
	rec, client := newRecorder(t, reply(200, `{"agents":[],"has_more":false}`))
	_, err := client.Agents.List(context.Background(), &AgentsListParams{Page: Null[int](), IncludeArchived: Null[bool](), Search: Value("a")})
	if err != nil || rec.get()[0].query != "search=a" {
		t.Fatalf("err %v query %q", err, rec.get()[0].query)
	}
}

func TestOpt_JSON(t *testing.T) {
	var v struct {
		A Opt[string] `json:"a"`
		B Opt[string] `json:"b"`
		C Opt[string] `json:"c"`
	}
	if err := json.Unmarshal([]byte(`{"a":"x","b":null}`), &v); err != nil {
		t.Fatal(err)
	}
	if a, ok := v.A.Get(); !ok || a != "x" || !v.B.IsNull() || v.C.IsSet() || v.C.Or("d") != "d" {
		t.Errorf("%+v", v)
	}
}

// The dial (agents.calls.create, generated in a later stage) is the one
// write that is sent again: with one Idempotency-Key on every attempt, also
// while its first attempt is still in progress.
func TestAgents_ADialKeepsOneKey(t *testing.T) {
	dial := &operation{method: "POST", path: "/v1/agent/phone-calls", body: "json", retry: retryIdempotency}
	rec, client := newRecorder(t,
		reply(503, `{}`),
		reply(409, `{"reason":"idempotency_key_conflict"}`, "Retry-After", "0"),
		reply(201, `{"session_id":"s1"}`))
	var out map[string]any
	if err := client.sendOp(context.Background(), dial, nil, &out); err != nil {
		t.Fatal(err)
	}
	reqs := rec.get()
	key := reqs[0].header.Get("Idempotency-Key")
	if len(reqs) != 3 || len(key) != 36 || reqs[1].header.Get("Idempotency-Key") != key || reqs[2].header.Get("Idempotency-Key") != key {
		t.Fatalf("%d requests, keys %q %q", len(reqs), key, reqs[len(reqs)-1].header.Get("Idempotency-Key"))
	}

	rec, client = newRecorder(t, reply(409, `{"reason":"agent_not_published"}`), reply(201, `{}`))
	err := client.sendOp(context.Background(), dial, []RequestOptions{{IdempotencyKey: Value("job-1")}}, &out)
	if err == nil || rec.n() != 1 || rec.get()[0].header.Get("Idempotency-Key") != "job-1" {
		t.Fatalf("err %v after %d requests", err, rec.n())
	}
}

func TestAgents_DisclosureClipsList(t *testing.T) {
	body := `{"disclosure_clips":[{"_id":"clip_1","name":"disclosure.mp3","duration_seconds":4.2,"size_bytes":67200,"created_at":"2026-12-11T06:00:00Z"}],"total":1}`
	rec, client := newRecorder(t, reply(200, body))
	page, err := client.Agents.DisclosureClips.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var clips []AgentDisclosureClip
	for it := page.Iter(); it.Next(); {
		clips = append(clips, it.Current())
	}
	if len(clips) != 1 || clips[0].ID != "clip_1" || clips[0].DurationSeconds != 4.2 {
		t.Errorf("clips %+v", clips)
	}
	if got := rec.get()[0]; got.method != "GET" || got.path != "/v1/agent/disclosure-clips" {
		t.Errorf("sent %s %s", got.method, got.path)
	}
}

func TestAgents_CampaignExport(t *testing.T) {
	const csv = "name,status\nRenée,answered\n"
	_, client := newRecorder(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		_, _ = io.WriteString(w, csv)
	}, reply(404, `{"message":"Campaign not found"}`))

	got, err := client.Agents.Campaigns.Export(context.Background(), "campaign_1")
	if err != nil || got != csv {
		t.Errorf("export %q, err %v, want %q", got, err, csv)
	}
	_, err = client.Agents.Campaigns.Export(context.Background(), "missing")
	var api *APIError
	if !errors.As(err, &api) || api.StatusCode != 404 {
		t.Errorf("err %v, want APIError with status 404", err)
	}
}

// Campaigns.Create is sent again after a lost connection and on an
// in-flight 409, with one Idempotency-Key and the same body each time; the
// other campaign and do-not-call writes are sent once.
func TestAgents_CampaignCreateIsSentAgain(t *testing.T) {
	rec, client := newRecorder(t,
		hangUp,
		reply(409, `{"reason":"idempotency_key_conflict"}`, "Retry-After", "0"),
		reply(201, `{"id":"c1"}`))
	draft := &CampaignCreatePayload{Name: "Renewals", AgentID: "a1", PhoneNumberIDs: []string{"p1"}, CallingHours: CallingHours{Timezone: "UTC"}}
	if _, err := client.Agents.Campaigns.Create(context.Background(), draft); err != nil {
		t.Fatal(err)
	}
	reqs := rec.get()
	if len(reqs) != 3 {
		t.Fatalf("%d requests, want 3", len(reqs))
	}
	key := reqs[0].header.Get("Idempotency-Key")
	for i, r := range reqs {
		if key == "" || r.header.Get("Idempotency-Key") != key || r.body != reqs[0].body {
			t.Fatalf("request %d: key %q body %q, first key %q body %q", i, r.header.Get("Idempotency-Key"), r.body, key, reqs[0].body)
		}
	}

	if !strings.Contains(reqs[0].body, `"name":"Renewals"`) {
		t.Fatalf("body %q", reqs[0].body)
	}

	ctx := context.Background()
	numbers := []string{"+15555550123"}
	for name, write := range map[string]func(*Client) error{
		"DoNotCall.Add": func(c *Client) error {
			_, err := c.Agents.DoNotCall.Add(ctx, &DoNotCallAddParams{PhoneNumbers: numbers})
			return err
		},
		"DoNotCall.Remove": func(c *Client) error {
			_, err := c.Agents.DoNotCall.Remove(ctx, &DoNotCallRemoveParams{PhoneNumbers: numbers})
			return err
		},
		"Campaigns.Contacts.Delete": func(c *Client) error {
			return c.Agents.Campaigns.Contacts.Delete(ctx, "c1", "p1")
		},
	} {
		rec, client := newRecorder(t, hangUp, reply(200, `{}`))
		if err := write(client); err == nil || rec.n() != 1 {
			t.Fatalf("%s: err %v after %d requests, want an error after 1", name, err, rec.n())
		}
	}
}
