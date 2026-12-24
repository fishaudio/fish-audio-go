package fishaudio

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The exact sentences, the same in the Python and TypeScript SDKs.
const (
	createAgentNote = "The API may have created the agent: list your agents before you create it again, or you may get two."
	createVoiceNote = "The API may have created the voice: list your voices before you create it again, or you may get two."
	updateNote      = "The API may have applied the change; sending it again is safe."
	deleteNote      = "It may already be deleted; sending it again is safe, and returns 404 if it was."
	audioNote       = "The API may have generated the audio; sending it again is safe, but may bill it twice."
	transcriptNote  = "The API may have transcribed the audio; sending it again is safe, but may bill it twice."
	keyedNote       = "Send it again with the same idempotency key within 24 hours: the API places the call once per key in that time."
)

// dropAfterRequest reads the whole request, then closes the connection
// without an answer: the request reached the API, its answer was lost.
func dropAfterRequest(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

// dropServer answers every request with dropAfterRequest.
func dropServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(dropAfterRequest))
	t.Cleanup(srv.Close)
	return srv.URL
}

// refusedURL is the URL of a port nothing listens on.
func refusedURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return "http://" + addr
}

// wantNote checks that the message ends with ". " and the sentence, and
// has it once.
func wantNote(t *testing.T, err error, sentence string) {
	t.Helper()
	if err == nil {
		t.Fatal("err = nil, want a lost connection")
	}
	msg := err.Error()
	if !strings.HasSuffix(msg, ". "+sentence) || strings.Count(msg, sentence) != 1 {
		t.Errorf("message %q\ndoes not end with %q", msg, ". "+sentence)
	}
}

// wantNoNote checks that the message has none of the notes.
func wantNoNote(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("err = nil, want a failed connection")
	}
	msg := err.Error()
	for _, s := range []string{"The API may have", "It may already be deleted", "Send it again"} {
		if strings.Contains(msg, s) {
			t.Errorf("message %q has a note, but the request was never sent", msg)
		}
	}
}

func noRetry() RequestOptions { return RequestOptions{MaxRetries: Value(0)} }

func TestLostNote_AgentsCreate(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
	_, err := client.Agents.Create(context.Background(), &AgentCreatePayload{Name: "x"})
	wantNote(t, err, createAgentNote)
	if !strings.HasPrefix(err.Error(), "POST /v1/agent/agents: connection failed: ") {
		t.Errorf("message %q, want the endpoint and the failure first", err)
	}
}

func TestLostNote_AgentsUpdate(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
	_, err := client.Agents.Update(context.Background(), "a1", &AgentUpdatePayload{Name: Value("x")})
	wantNote(t, err, updateNote)
}

func TestLostNote_AgentsDelete(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
	err := client.Agents.Delete(context.Background(), "a1")
	wantNote(t, err, deleteNote)
}

func TestLostNote_Other(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
	_, err := client.Agents.Clone(context.Background(), "a1", nil)
	wantNote(t, err, "The API may have processed POST /v1/agent/agents/{agent_id}/clone: check before you send it again.")
}

func TestLostNote_AuthTokensCreate(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
	_, err := client.Auth.Tokens.Create(context.Background(), &CreateEphemeralTokenParams{Scopes: []string{"stt:write"}})
	wantNote(t, err, "The API may have processed POST /v1/auth/tokens: check before you send it again.")
}

func TestLostNote_Keyed(t *testing.T) {
	call := &PhoneCallCreatePayload{AgentID: "a1", PhoneNumberID: "p1", ToNumber: "+14155550123"}
	t.Run("campaign with the caller's key", func(t *testing.T) {
		client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
		_, err := client.Agents.Campaigns.Create(context.Background(), &CampaignCreatePayload{},
			RequestOptions{IdempotencyKey: Value("campaign-1"), MaxRetries: Value(0)})
		wantNote(t, err, "Send it again with the same idempotency key and body within 24 hours: the API returns the campaign already created.")
	})
	t.Run("the caller's key", func(t *testing.T) {
		client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
		_, err := client.Agents.Calls.Create(context.Background(), call,
			RequestOptions{IdempotencyKey: Value("dial-1"), MaxRetries: Value(0)})
		wantNote(t, err, keyedNote)
	})
	t.Run("the caller's key as a header", func(t *testing.T) {
		client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
		_, err := client.Agents.Calls.Create(context.Background(), call,
			RequestOptions{AdditionalHeaders: map[string]string{"idempotency-key": "dial-1"}, MaxRetries: Value(0)})
		wantNote(t, err, keyedNote)
	})
	t.Run("a key the SDK made", func(t *testing.T) {
		// The caller does not know the key, so the note is the other one.
		client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
		_, err := client.Agents.Calls.Create(context.Background(), call, noRetry())
		wantNote(t, err, "The API may have processed POST /v1/agent/phone-calls: check before you send it again.")
	})
}

func TestLostNote_ClientRequestIsOther(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
	// Even on the path of an operation tagged create.
	_, err := client.Request(context.Background(), "POST", "/v1/agent/agents", &RequestParams{Body: map[string]any{"name": "x"}})
	wantNote(t, err, "The API may have processed POST /v1/agent/agents: check before you send it again.")

	_, err = client.Request(context.Background(), "delete", "/v1/things/t1", nil)
	wantNote(t, err, "The API may have processed DELETE /v1/things/t1: check before you send it again.")
}

func TestLostNote_AgentsTimeoutHasTheNote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(srv.URL))
	err := client.Agents.Delete(context.Background(), "a1", RequestOptions{Timeout: 100 * time.Millisecond})
	wantNote(t, err, deleteNote)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(%v, context.DeadlineExceeded) = false", err)
	}
}

func TestLostNote_AgentsRefusedHasNone(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(refusedURL(t)))
	_, err := client.Agents.Create(context.Background(), &AgentCreatePayload{Name: "x"})
	wantNoNote(t, err)
}

// A write the table lacks gets the other sentence at runtime, never one
// that says it is safe to send again.
func TestLostNote_AnUntaggedWriteIsOther(t *testing.T) {
	a := &attempt{op: &operation{method: "DELETE", path: "/v1/agent/new-things/{thing_id}", retry: retryNever}}
	want := ". The API may have processed DELETE /v1/agent/new-things/{thing_id}: check before you send it again."
	if got := a.lostNote(); got != want {
		t.Errorf("note %q, want %q", got, want)
	}
	if got := (lostNote{kind: noteCreate}).sentence("POST", "/x", false); !strings.HasPrefix(got, "The API may have processed POST /x") {
		t.Errorf("a create without a noun gives %q, want the other sentence", got)
	}
}

// generatedWrites returns every operation of the generated Agent services
// that is not a read, as "Service.Method" by endpoint.
func generatedWrites(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("agents_*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no agents_*.go files: %v", err)
	}
	writes := map[string]string{}
	reads := 0
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Body == nil {
				continue
			}
			star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			recv := star.X.(*ast.Ident).Name
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				lit, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				if id, ok := lit.Type.(*ast.Ident); !ok || id.Name != "operation" {
					return true
				}
				var method, path, retry string
				for _, e := range lit.Elts {
					kv := e.(*ast.KeyValueExpr)
					switch kv.Key.(*ast.Ident).Name {
					case "method":
						method, _ = strconv.Unquote(kv.Value.(*ast.BasicLit).Value)
					case "path":
						path, _ = strconv.Unquote(kv.Value.(*ast.BasicLit).Value)
					case "retry":
						retry = kv.Value.(*ast.Ident).Name
					}
				}
				if method == "" || path == "" || retry == "" {
					t.Errorf("%s.%s: an operation without a method, path or retry class", recv, fn.Name.Name)
					return true
				}
				if retry == "retryRead" {
					reads++
				} else {
					writes[method+" "+path] = recv + "." + fn.Name.Name
				}
				return true
			})
		}
	}
	if reads+len(writes) != 120 {
		t.Errorf("found %d reads and %d writes, want 120 operations in all; update this test if the API grew",
			reads, len(writes))
	}
	return writes
}

// Every write of client.Agents has its own tag, and every tag names a write.
func TestLostNote_EveryAgentWriteHasATag(t *testing.T) {
	writes := generatedWrites(t)
	var missing, stale []string
	for endpoint, name := range writes {
		if _, ok := agentWriteNotes[endpoint]; !ok {
			missing = append(missing, name+" ("+endpoint+")")
		}
	}
	for endpoint := range agentWriteNotes {
		if _, ok := writes[endpoint]; !ok {
			stale = append(stale, endpoint)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("writes without a tag in agentWriteNotes:\n%s", strings.Join(missing, "\n"))
	}
	if len(stale) > 0 {
		t.Errorf("tags of no generated write:\n%s", strings.Join(stale, "\n"))
	}
	counts := map[noteKind]int{}
	for _, n := range agentWriteNotes {
		counts[n.kind]++
	}
	want := map[noteKind]int{noteCreate: 6, noteUpdate: 14, noteDelete: 10, noteKeyed: 2, noteOther: 40}
	for kind, n := range want {
		if counts[kind] != n {
			t.Errorf("%d writes of kind %d, want %d", counts[kind], kind, n)
		}
	}
}

// TTS, ASR and voices, sent with net/http.

func TestLostNote_TTS(t *testing.T) {
	for name, opts := range map[string][]ClientOption{
		"with the audio time limit": nil,
		"with the caller's client":  {WithHTTPClient(&http.Client{})},
	} {
		t.Run(name, func(t *testing.T) {
			client := NewClient(append([]ClientOption{WithAPIKey("test-key"), WithBaseURL(dropServer(t))}, opts...)...)
			_, err := client.TTS.Convert(context.Background(), &ConvertParams{Text: "hello"})
			wantNote(t, err, audioNote)
			wantSameChain(t, err, true)

			client = NewClient(append([]ClientOption{WithAPIKey("test-key"), WithBaseURL(refusedURL(t))}, opts...)...)
			_, err = client.TTS.Convert(context.Background(), &ConvertParams{Text: "hello"})
			wantNoNote(t, err)
		})
	}
}

func TestLostNote_ASR(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
	_, err := client.ASR.Transcribe(context.Background(), []byte("audio"), nil)
	wantNote(t, err, transcriptNote)
	wantSameChain(t, err, true)

	client = NewClient(WithAPIKey("test-key"), WithBaseURL(refusedURL(t)))
	_, err = client.ASR.Transcribe(context.Background(), []byte("audio"), nil)
	wantNoNote(t, err)
}

func TestLostNote_Voices(t *testing.T) {
	calls := map[string]struct {
		call func(*Client) error
		note string
		// wrapped: the error is "request failed: " and the *url.Error, as
		// before; else the *url.Error itself.
		wrapped bool
	}{
		"Create": {func(c *Client) error {
			_, err := c.Voices.Create(context.Background(), &CreateVoiceParams{Title: "v", Voices: [][]byte{[]byte("a")}})
			return err
		}, createVoiceNote, false},
		"Update": {func(c *Client) error {
			return c.Voices.Update(context.Background(), "v1", &UpdateVoiceParams{Title: "v"})
		}, updateNote, false},
		"Delete": {func(c *Client) error { return c.Voices.Delete(context.Background(), "v1") }, deleteNote, true},
	}
	for name, tc := range calls {
		t.Run(name, func(t *testing.T) {
			err := tc.call(NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t))))
			wantNote(t, err, tc.note)
			wantSameChain(t, err, tc.wrapped)

			err = tc.call(NewClient(WithAPIKey("test-key"), WithBaseURL(refusedURL(t))))
			wantNoNote(t, err)
		})
	}
}

// wantSameChain checks that the error of a lost connection is found by the
// errors.Is, errors.As and type checks it was found by before the note.
func wantSameChain(t *testing.T, err error, wrapped bool) {
	t.Helper()
	var ue *url.Error
	if !errors.As(err, &ue) {
		t.Fatalf("errors.As(%v, *url.Error) = false", err)
	}
	if wrapped {
		if !strings.HasPrefix(err.Error(), "request failed: ") || errors.Unwrap(err) != error(ue) {
			t.Errorf("error %q (%T) does not wrap the *url.Error directly", err, err)
		}
	} else if _, ok := err.(*url.Error); !ok {
		t.Errorf("error is %T, want *url.Error", err)
	}
	// The test server closes the connection after the request: io.EOF.
	if !errors.Is(err, io.EOF) {
		t.Errorf("errors.Is(%v, io.EOF) = false", err)
	}
	if wrapped && ue.Err != io.EOF {
		t.Errorf("url.Error.Err is %T, want io.EOF itself", ue.Err)
	}
	if ue.Timeout() {
		t.Errorf("Timeout() = true for a lost connection")
	}
	var conn *APIConnectionError
	if !errors.As(err, &conn) || conn.Timeout() {
		t.Errorf("errors.As(%v, *APIConnectionError) = false, or its Timeout() is true", err)
	}
}

// A voice write whose answer does not come within the client's time limit:
// the note is there, and Timeout() is still true.
func TestLostNote_VoicesTimeoutKeepsTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Timeout: 100 * time.Millisecond}))
	err := client.Voices.Update(context.Background(), "v1", &UpdateVoiceParams{Title: "v"})
	wantNote(t, err, updateNote)
	ue, ok := err.(*url.Error)
	if !ok || !ue.Timeout() {
		t.Errorf("error %T %v, want a *url.Error with Timeout() true", err, err)
	}
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Errorf("errors.As(%v, net.Error) with Timeout() = false", err)
	}
}

// A call the caller canceled says nothing of what the API may have done.
func TestLostNote_CanceledHasNone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(srv.URL))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := client.Voices.Delete(ctx, "v1")
	wantNoNote(t, err)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("errors.Is(%v, context.DeadlineExceeded) = false", err)
	}
}

// A TLS handshake that fails sends no request, so there is no note.
func TestLostNote_TLSHandshakeHasNone(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(dropAfterRequest))
	t.Cleanup(srv.Close)
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(srv.URL))
	_, err := client.Voices.Create(context.Background(), &CreateVoiceParams{Title: "v", Voices: [][]byte{[]byte("a")}})
	wantNoNote(t, err)
	_, err = client.TTS.Convert(context.Background(), &ConvertParams{Text: "hello"})
	wantNoNote(t, err)
	_, err = client.Agents.Create(context.Background(), &AgentCreatePayload{Name: "x"})
	wantNoNote(t, err)
}

// The wrapper of a voice write's *url.Error answers errors.As for net.Error
// exactly when the error it wraps does.
func TestLostNote_NotedKeepsNetError(t *testing.T) {
	var netErr net.Error
	if errors.As(noted(io.EOF, ". n"), &netErr) {
		t.Error("a noted io.EOF is a net.Error")
	}
	inner := &net.OpError{Op: "read", Err: context.DeadlineExceeded}
	n := noted(inner, ". n")
	if !errors.As(n, &netErr) || netErr != n || !netErr.Timeout() {
		t.Errorf("a noted *net.OpError: errors.As net.Error %v, Timeout %v", netErr, netErr != nil && netErr.Timeout())
	}
	//nolint:staticcheck // Temporary is checked to answer as the wrapped error does
	if netErr.Temporary() != inner.Temporary() {
		t.Errorf("Temporary %v, want %v", netErr.Temporary(), inner.Temporary())
	}
	if !errors.Is(n, context.DeadlineExceeded) || errors.Unwrap(n) != error(inner) || n.Error() != inner.Error()+". n" {
		t.Errorf("noted %q does not wrap %q", n, inner)
	}
}

// withNote leaves an error that is not a *url.Error itself as it is.
func TestLostNote_WithNoteLeavesOtherErrors(t *testing.T) {
	w := &writeNote{ctx: context.Background(), method: "PATCH", path: "/model/{voice_id}", note: updated}
	w.written.Store(true)
	wrapped := fmt.Errorf("x: %w", &url.Error{Op: "Patch", URL: "u", Err: io.EOF})
	if got := w.withNote(wrapped); got != wrapped {
		t.Errorf("withNote changed %v to %v", wrapped, got)
	}
	if got := w.withNote(io.EOF); got != io.EOF {
		t.Errorf("withNote changed io.EOF to %v", got)
	}
}

// Voices.Delete still reports a request it cannot build.
func TestLostNote_VoicesDeleteBadBaseURL(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL("http://bad\x7fhost"))
	if err := client.Voices.Delete(context.Background(), "v1"); err == nil || !strings.Contains(err.Error(), "failed to create request") {
		t.Errorf("err = %v, want the request that cannot be built", err)
	}
}

// Each campaign, do-not-call and batch session delete write by name, so
// that two swapped tags fail too.
func TestLostNote_CampaignAndDoNotCallTags(t *testing.T) {
	c := "/v1/agent/campaigns/{campaign_id}"
	want := map[string]noteKind{
		"POST /v1/agent/campaigns":                noteKeyed,
		"PATCH " + c:                              noteOther,
		"DELETE " + c:                             noteDelete,
		"POST " + c + "/start":                    noteUpdate,
		"POST " + c + "/pause":                    noteOther,
		"POST " + c + "/resume":                   noteOther,
		"POST " + c + "/stop":                     noteOther,
		"POST " + c + "/outcomes/rejudge":         noteOther,
		"POST " + c + "/contacts":                 noteUpdate,
		"DELETE " + c + "/contacts":               noteOther,
		"DELETE " + c + "/contacts/{contact_id}":  noteOther,
		"POST /v1/agent/do-not-call":              noteUpdate,
		"POST /v1/agent/do-not-call/remove":       noteOther,
		"DELETE /v1/agent/do-not-call/{entry_id}": noteDelete,
		"POST /v1/agent/sessions/delete":          noteUpdate,
	}
	for endpoint, kind := range want {
		n, ok := agentWriteNotes[endpoint]
		if !ok || n.kind != kind {
			t.Errorf("%s: tag %v (found %v), want %v", endpoint, n.kind, ok, kind)
		}
	}
}

// The data retention and knowledge source writes by name, so that two
// swapped tags fail too.
func TestLostNote_DataRetentionAndKnowledgeSourceTags(t *testing.T) {
	s := "/v1/agent/knowledge-sources"
	want := map[string]noteKind{
		"PUT /v1/agent/agents/{agent_id}/data-retention": noteUpdate,
		"POST " + s:                          noteCreate,
		"PATCH " + s + "/{source_id}":        noteUpdate,
		"DELETE " + s + "/{source_id}":       noteDelete,
		"POST " + s + "/{source_id}/refresh": noteOther,
	}
	for endpoint, kind := range want {
		n, ok := agentWriteNotes[endpoint]
		if !ok || n.kind != kind {
			t.Errorf("%s: tag %v (found %v), want %v", endpoint, n.kind, ok, kind)
		}
	}
}
