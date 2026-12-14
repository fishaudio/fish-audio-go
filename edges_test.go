package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// The cases a caller meets less often: each asserts what the caller sees.

func TestEdges_DialKeys(t *testing.T) {
	dial := &operation{method: "POST", path: "/v1/agent/phone-calls", body: "json", retry: retryIdempotency}
	for name, opts := range map[string]RequestOptions{
		"null":  {IdempotencyKey: Null[string]()},
		"blank": {IdempotencyKey: Value("  ")},
	} {
		rec, client := newRecorder(t, reply(201, `{}`))
		if err := client.sendOp(context.Background(), dial, []RequestOptions{opts}, &map[string]any{}); err == nil || rec.n() != 0 {
			t.Errorf("%s key: err %v after %d requests, want an error before any", name, err, rec.n())
		}
	}
	rec, client := newRecorder(t, reply(201, `{}`))
	opts := RequestOptions{AdditionalHeaders: map[string]string{"idempotency-key": "from-header", "User-Agent": "my-app/2"}}
	if err := client.sendOp(context.Background(), dial, []RequestOptions{opts}, &map[string]any{}); err != nil {
		t.Fatal(err)
	}
	h := rec.get()[0].header
	if h.Get("Idempotency-Key") != "from-header" || !strings.Contains(h.Get("User-Agent"), "my-app/2") || !strings.Contains(h.Get("User-Agent"), "fish-audio") {
		t.Errorf("key %q user agent %q", h.Get("Idempotency-Key"), h.Get("User-Agent"))
	}
}

type echoKey struct{}

func (echoKey) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("proxy refused %s", r.Header.Get("Authorization"))
}

func TestEdges_AKeyInATransportErrorIsRedacted(t *testing.T) {
	// Echo the handshake's Authorization header too.
	old := wsProxy
	wsProxy = func(r *http.Request) (*url.URL, error) {
		_, err := (echoKey{}).RoundTrip(r)
		return nil, err
	}
	t.Cleanup(func() { wsProxy = old })

	const key = "synthetic-marker"
	client := NewClient(WithAPIKey(key), WithBaseURL("http://127.0.0.1:1"), WithHTTPClient(&http.Client{Transport: echoKey{}}), WithMaxRetries(0))
	for _, f := range probeFamilies {
		err := f.call(context.Background(), client)
		var ce *APIConnectionError
		if !errors.As(err, &ce) || errors.Unwrap(err) == nil {
			t.Errorf("%s: want a connection error with its cause, got %v", f.name, err)
			continue
		}
		for _, e := range []error{err, ce} {
			if strings.Contains(e.Error(), key) || !strings.Contains(e.Error(), "[redacted]") {
				t.Errorf("%s: %T did not mask the key", f.name, e)
			}
		}
	}
}

// The file's reader can return an error another call still uses.
func TestEdges_RedactingAnUploadLeavesTheReaderErrorAlone(t *testing.T) {
	const key = "synthetic-marker"
	client := NewClient(WithAPIKey(key), WithBaseURL("http://127.0.0.1:1"))
	for _, saved := range []error{
		&APIConnectionError{err: errors.New(key)},
		&BadRequestError{APIError: &APIError{StatusCode: 400, Message: key}},
	} {
		before := saved.Error()
		done := make(chan error, 2)
		for range cap(done) {
			go func() {
				file := File{Name: "faq.txt", Content: iotest.ErrReader(saved)}
				_, err := client.Request(context.Background(), "POST", "/upload", &RequestParams{Form: map[string]any{"file": file}})
				done <- err
			}()
		}
		for range cap(done) {
			if err := <-done; !errors.Is(err, saved) || strings.Contains(err.Error(), key) {
				t.Errorf("upload error = %v, want masked text with the original cause", err)
			}
		}
		if saved.Error() != before {
			t.Errorf("upload changed the reader's %T", saved)
		}
	}
}

func TestEdges_ARetryWaitEndsWithTheContext(t *testing.T) {
	rec, client := newRecorder(t, reply(503, `{}`, "Retry-After", "5"))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := client.Agents.Get(ctx, "a1")
	if !errors.Is(err, context.DeadlineExceeded) || rec.n() != 1 || time.Since(start) > 2*time.Second {
		t.Fatalf("err %v after %d requests and %s", err, rec.n(), time.Since(start))
	}
}

func TestEdges_ABadBaseURL(t *testing.T) {
	client := NewClient(WithAPIKey("k"), WithBaseURL("http://[::1"))
	if _, err := client.Agents.Get(context.Background(), "a1"); err == nil || !strings.Contains(err.Error(), "cannot build") {
		t.Fatalf("err %v", err)
	}
}

func TestEdges_ABodyCutShort(t *testing.T) {
	rec, client := newRecorder(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, `{"agent_id":`)
	})
	_, err := client.Agents.Get(context.Background(), "a1", RequestOptions{MaxRetries: Value(1)})
	var api *APIError
	if !errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &api) || rec.n() != 2 {
		t.Fatalf("err %v after %d requests, want a lost connection, read again once", err, rec.n())
	}
}

func TestEdges_ATimeoutSaysSo(t *testing.T) {
	_, client := newRecorder(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	_, err := client.Agents.Get(context.Background(), "a1", RequestOptions{Timeout: 20 * time.Millisecond})
	var timeout interface{ Timeout() bool }
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("err %v, want Timeout() true", err)
	}
}

func TestEdges_Bodies(t *testing.T) {
	ctx := context.Background()
	_, client := newRecorder(t, reply(200, `{}`))
	get := &operation{method: "GET", path: "/v1/x"}
	if err := client.sendOp(ctx, get, []RequestOptions{{AdditionalBodyParams: map[string]any{"a": 1}}}, &map[string]any{}); err == nil {
		t.Error("extra body fields on a GET are sent")
	}
	if err := client.sendOp(ctx, &operation{method: "POST", path: "/v1/x", body: "xml"}, nil, &map[string]any{}); err == nil {
		t.Error("an unknown body kind is sent")
	}
	if err := client.sendOp(ctx, &operation{method: "GET", path: "/v1/{a}"}, nil, &map[string]any{}); err != nil {
		t.Errorf("a path without ids: %v", err)
	}
	if err := client.sendOp(ctx, &operation{method: "GET", path: "/v1/x", pathParams: []string{"a"}}, nil, &map[string]any{}); err == nil {
		t.Error("an id with no place in the path is ignored")
	}
	_, err := client.Agents.Create(ctx, &AgentCreatePayload{Name: "n"}, RequestOptions{AdditionalBodyParams: map[string]any{"x": make(chan int)}})
	if err == nil || !strings.Contains(err.Error(), `AdditionalBodyParams["x"]`) {
		t.Errorf("an extra field that is not JSON: %v", err)
	}
	jsonOp := &operation{method: "POST", path: "/v1/x", body: "json", params: &struct {
		F func() `json:"f"`
	}{}}
	if err := client.sendOp(ctx, jsonOp, nil, &map[string]any{}); err == nil {
		t.Error("a params field that is not JSON is sent")
	}
	var o Opt[string]
	if o.UnmarshalJSON([]byte(`"a`)) == nil || o.IsSet() {
		t.Error("a broken string is read")
	}
	if _, err := marshalObject(&struct {
		F func() `json:"f"`
	}{}); err == nil {
		t.Error("a field that is not JSON is marshaled")
	}
	var agent Agent
	if agent.UnmarshalJSON([]byte(`{"agent_id":`)) == nil {
		t.Error("broken JSON is read")
	}
	var avatar AgentAvatar
	for _, data := range []string{`[1]`, `{"type":1}`} {
		if err := json.Unmarshal([]byte(data), &avatar); err != nil || avatar.OfOrb != nil || avatar.OfImage != nil {
			t.Errorf("%s: err %v, want no member and no error", data, err)
		}
	}
	rec, client := newRecorder(t, reply(200, `{"agent_id":`))
	if _, err := client.Agents.Get(ctx, "a1"); err == nil {
		t.Error("a broken object is read")
	}
	_ = rec
}

func TestEdges_Query(t *testing.T) {
	rec, client := newRecorder(t, reply(200, `{}`))
	_, err := client.Request(context.Background(), "GET", "/v1/x", &RequestParams{Query: map[string]any{"f": 1.5, "u": uint8(3), "n": nil}},
		RequestOptions{AdditionalQueryParams: map[string]string{"extra": "1"}})
	if err != nil || rec.get()[0].query != "extra=1&f=1.5&u=3" {
		t.Fatalf("query %q err %v", rec.get()[0].query, err)
	}
	if _, err := client.Request(context.Background(), "GET", "/v1/x", nil); err != nil {
		t.Errorf("nil params: %v", err)
	}
	if _, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Body: make(chan int)}); err == nil {
		t.Error("a Body that is not JSON is sent")
	}
	if _, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Body: []int{1}}, RequestOptions{AdditionalBodyParams: map[string]any{"a": 1}}); err == nil {
		t.Error("extra fields are added to a list")
	}
	if _, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Body: []int{1}}); err != nil || rec.get()[len(rec.get())-1].body != "[1]" {
		t.Errorf("a list body: %v", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("disk gone") }

func TestEdges_Forms(t *testing.T) {
	rec, client := newRecorder(t, reply(200, `{}`))
	form := map[string]any{
		"file":  &File{Name: "notes", Content: strings.NewReader("x"), ContentType: "text/csv"},
		"tags":  []string{"a", "b"},
		"empty": nil,
	}
	if _, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Form: form}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Form: map[string]any{"a": "1"}},
		RequestOptions{AdditionalBodyParams: map[string]any{"b": "2"}}); err != nil || !strings.Contains(rec.get()[1].body, `name="b"`) {
		t.Errorf("extra fields in a form: %v", err)
	}
	body := rec.get()[0].body
	if !strings.Contains(body, "Content-Type: text/csv") || strings.Count(body, `name="tags"`) != 2 || strings.Contains(body, `name="empty"`) {
		t.Errorf("form %q", body)
	}
	for name, f := range map[string]File{
		"no content": {Name: "a.txt"},
		"no name":    {Content: strings.NewReader("x")},
		"unreadable": {Name: "a.txt", Content: failingReader{}},
	} {
		if _, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Form: map[string]any{"file": f}}); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
	if _, err := client.Agents.Knowledge.Sources.Create(context.Background(), &KnowledgeSourcesCreateParams{Source: File{Name: "a.md", Content: strings.NewReader("# a")}}); err != nil {
		t.Errorf("a file without the optional fields: %v", err)
	}
}

func TestEdges_Pages(t *testing.T) {
	ctx := context.Background()
	for _, body := range []string{`[]`, `{"agents":5}`} {
		_, client := newRecorder(t, reply(200, body))
		if _, err := client.Agents.List(ctx, nil); err == nil {
			t.Errorf("%s is read as a page", body)
		}
	}
	_, client := newRecorder(t, reply(200, " {\"agents\": \n[], \"next_cursor\":true, \"total\":\"x\", \"has_more\":true}"))
	page, err := client.Agents.List(ctx, nil)
	if err != nil || page.NextCursor.IsSet() || page.Total.IsSet() {
		t.Fatalf("page %+v err %v", page, err)
	}
	var zero Page[Agent]
	if it := zero.Iter(); it.Next() || it.Err() != nil {
		t.Error("an empty page has items")
	}
	rec, client := newRecorder(t,
		reply(200, `{"agents":[`+agentJSON+`],"has_more":true,"next_cursor":"c1"}`),
		reply(200, `{"agents":[`+agentJSON+`],"has_more":true,"next_cursor":"c2"}`),
		reply(200, `{"agents":[`+agentJSON+`],"has_more":false}`))
	page, _ = client.Agents.List(ctx, nil)
	n := 0
	for it := page.Iter(); it.Next(); {
		n++
	}
	if n != 3 || rec.n() != 3 {
		t.Errorf("%d items from %d pages", n, rec.n())
	}
}

func TestEdges_Errors(t *testing.T) {
	if (&ConflictError{}).Unwrap() != nil {
		t.Error("an empty ConflictError unwraps to something")
	}
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{
		"1e300":                         time.Duration(1<<63 - 1),
		"Thu, 10 Dec 2026 00:00:30 GMT": 30 * time.Second,
		"Wed, 09 Dec 2026 00:00:00 GMT": 0,
	} {
		if got, ok := retryAfterHeader(value, now); !ok || got != want {
			t.Errorf("%q: %s %v, want %s", value, got, ok, want)
		}
	}
}

func TestEdges_BatchWait(t *testing.T) {
	fastPoll(t)
	_, client := newRecorder(t, reply(404, `{"detail":"no batch"}`))
	var notFound *NotFoundError
	if _, err := client.Agents.Tests.Batches.Wait(context.Background(), "a1", "b1"); !errors.As(err, &notFound) {
		t.Errorf("err %v, want NotFoundError", err)
	}
	_, client = newRecorder(t, reply(200, `{"batch_id":"b1","completed":true}`), reply(500, `{}`))
	if _, err := client.Agents.Tests.Batches.Wait(context.Background(), "a1", "b1", RequestOptions{MaxRetries: Value(0)}); err == nil {
		t.Error("a failed full read is ignored")
	}
	hang := func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	for name, first := range map[string]string{
		"a summary read": `{"batch_id":"b1","completed":false,"queued":2}`,
		"the full read":  `{"batch_id":"b1","completed":true,"queued":2}`,
	} {
		rec, client := newRecorder(t, reply(200, first), hang)
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		var timedOut *BatchTimeoutError
		_, err := client.Agents.Tests.Batches.Wait(ctx, "a1", "b1")
		cancel()
		if !errors.As(err, &timedOut) || timedOut.Batch.Queued != 2 || rec.n() != 2 {
			t.Errorf("a deadline during %s: %v after %d reads", name, err, rec.n())
		}
	}
	rec, client := newRecorder(t, reply(200, `{}`))
	if _, err := client.Agents.Tests.Batches.Wait(context.Background(), "a1", "b1",
		RequestOptions{AdditionalQueryParams: map[string]string{"include_runs": "false"}}); err == nil || rec.n() != 0 {
		t.Errorf("include_runs set by the caller: %v", err)
	}
	(&BatchTimeoutError{}).IsFishAudioError()
	err := error(&BatchTimeoutError{msg: "still running"})
	var fishErr interface{ IsFishAudioError() }
	var timeout interface{ Timeout() bool }
	if err.Error() != "still running" || !errors.As(err, &fishErr) || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Errorf("BatchTimeoutError %v", err)
	}
}

func TestEdges_CallerMistakes(t *testing.T) {
	ctx := context.Background()
	rec, client := newRecorder(t, reply(200, `{}`))
	for name, call := range map[string]func() error{
		"a fragment": func() error { _, err := client.Request(ctx, "DELETE", "/v1/agent/agents/a#b", nil); return err },
		"no method":  func() error { _, err := client.Request(ctx, "", "/v1/x", &RequestParams{Body: 1}); return err },
		"a line break": func() error {
			_, err := client.Request(ctx, "POST", "/v1/x", &RequestParams{Form: map[string]any{"f": File{Name: "a\nb.txt", Content: strings.NewReader("x")}}})
			return err
		},
		"a line break in a type": func() error {
			_, err := client.Request(ctx, "POST", "/v1/x", &RequestParams{Form: map[string]any{"f": File{Name: "a.txt", ContentType: "text/plain\r\nX: 1", Content: strings.NewReader("x")}}})
			return err
		},
		"a line break in a field name": func() error {
			_, err := client.Request(ctx, "POST", "/v1/x", &RequestParams{Form: map[string]any{"a\nb": "1"}})
			return err
		},
	} {
		if err := call(); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
	if rec.n() != 0 {
		t.Fatalf("%d requests sent", rec.n())
	}

	var none *File
	_, err := client.Request(ctx, "GET", "/v1/x", &RequestParams{Query: map[string]any{"xs": []any{nil, "a"}, "p": none}})
	if err != nil || rec.get()[0].query != "xs=a" {
		t.Errorf("nil query values: %q %v", rec.get()[0].query, err)
	}
	if _, err := client.Request(ctx, "POST", "/v1/x", &RequestParams{Form: map[string]any{"file": none, "a": "1"}}); err != nil || strings.Contains(rec.get()[1].body, `name="file"`) {
		t.Errorf("a nil *File: %v", err)
	}

	// An extra body field replaces a typed field of the same name, also a file.
	_, err = client.Agents.Knowledge.Sources.Create(ctx, &KnowledgeSourcesCreateParams{
		Source: File{Name: "old.md", Content: strings.NewReader("old content")},
		Name:   Value("old"),
	}, RequestOptions{AdditionalBodyParams: map[string]any{
		"name":   "new",
		"source": File{Name: "new.md", Content: strings.NewReader("new content")},
	}})
	body := rec.get()[2].body
	if err != nil || strings.Contains(body, "old") || strings.Count(body, `name="name"`) != 1 || !strings.Contains(body, "new content") {
		t.Errorf("err %v, form %q", err, body)
	}
}

func TestEdges_AWholeNumberCursorIsFollowed(t *testing.T) {
	rec, client := newRecorder(t,
		reply(200, `{"agents":[`+agentJSON+`],"has_more":true,"next_cursor":5}`),
		reply(200, `{"agents":[`+agentJSON+`],"has_more":true,"next_cursor":1.5}`))
	page, err := client.Agents.List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for it := page.Iter(); it.Next(); {
		n++
	}
	if n != 2 || rec.n() != 2 || !strings.Contains(rec.get()[1].query, "cursor=5") {
		t.Errorf("%d items from %d pages, second query %q", n, rec.n(), rec.get()[1].query)
	}
}

func TestEdges_NumberCursors(t *testing.T) {
	for raw, want := range map[string]string{"5": "5", "5.0": "5", "5e0": "5", "-0": "0", "9223372036854775808": "9223372036854775808", "1.5": "", "1e999": "", `"x"`: "", "true": ""} {
		got := wholeNumberCursor(json.RawMessage(raw))
		if got.Or("") != want || got.IsSet() != (want != "") {
			t.Errorf("%s: got %v", raw, got)
		}
	}
}
