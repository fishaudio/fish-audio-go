package fishaudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The body on the wire is what json.Marshal writes, also for a union member
// whose tag the caller left out: its MarshalJSON fills it in.
func TestAgents_AUnionMemberIsSentAsItMarshals(t *testing.T) {
	for name, params := range map[string]PhoneNumbersCreateParams{
		"twilio": &PhoneNumberPurchasePayload{PhoneNumber: "+14155550123"},
		"sip":    &SIPNumberImportPayload{PhoneNumber: "+14155550199"},
	} {
		rec, client := newRecorder(t, reply(201, `{"phone_number_id":"p1"}`))
		if _, err := client.Agents.PhoneNumbers.Create(context.Background(), params); err != nil {
			t.Fatal(err)
		}
		want, _ := json.Marshal(params)
		if got := rec.get()[0].body; got != string(want) || !strings.Contains(got, `"provider":"`+name+`"`) {
			t.Errorf("%s: body %s, want %s", name, got, want)
		}
	}
	// A member inside another body, and an extra field after it.
	rec, client := newRecorder(t, reply(200, agentJSON))
	_, err := client.Agents.Create(context.Background(), &AgentCreatePayload{
		Name:   "n",
		Avatar: Value(AgentAvatar{OfOrb: &AgentOrbAvatar{Color1: "#000000", Color2: "#ffffff"}}),
	}, RequestOptions{AdditionalBodyParams: map[string]any{"extra": 1}})
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.get()[0].body; !strings.Contains(got, `"avatar":{"type":"orb"`) || !strings.HasSuffix(got, `,"extra":1}`) {
		t.Errorf("body %s", got)
	}
}

// Value of a nil slice or map is an empty list or object; Null is null and
// absent is left out.
func TestOpt_ValueOfANilSliceOrMap(t *testing.T) {
	for _, tc := range []struct {
		opt  any
		want string
	}{
		{Value([]string(nil)), `[]`},
		{Value(map[string]any(nil)), `{}`},
		{Value([]byte(nil)), `""`},
		{Value([]string{"a"}), `["a"]`},
		{Null[[]string](), `null`},
	} {
		if got, err := json.Marshal(tc.opt); err != nil || string(got) != tc.want {
			t.Errorf("%#v: %s %v, want %s", tc.opt, got, err, tc.want)
		}
	}
	rec, client := newRecorder(t, reply(200, agentJSON))
	_, err := client.Agents.Update(context.Background(), "a1", &AgentUpdatePayload{AllowedOrigins: Value([]string(nil))})
	if err != nil || rec.get()[0].body != `{"allowed_origins":[]}` {
		t.Errorf("err %v body %s", err, rec.get()[0].body)
	}
}

// A union member this version does not know is written back as it came.
func TestAgents_AnUnknownUnionMemberMarshalsAsItCame(t *testing.T) {
	body := `{"agent_id":"a1","name":"n","avatar":{"type":"hologram","depth":3}}`
	var agent Agent
	if err := json.Unmarshal([]byte(body), &agent); err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(agent)
	if err != nil || !strings.Contains(string(again), `"avatar":{"type":"hologram","depth":3}`) {
		t.Fatalf("%s %v", again, err)
	}
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("agent", "agent", agent)
	if !strings.Contains(log.String(), `"hologram"`) {
		t.Errorf("log %s", log.String())
	}
	if _, err := json.Marshal(AgentAvatar{}); err == nil {
		t.Error("an empty union marshals")
	}
}

func TestPageIter_CurrentOutsideTheItems(t *testing.T) {
	_, client := newRecorder(t, reply(200, `{"agents":[`+agentJSON+`],"has_more":false}`))
	page, err := client.Agents.List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	it := page.Iter()
	if got := it.Current(); got.AgentID != "" {
		t.Errorf("before Next: %+v", got)
	}
	for it.Next() {
	}
	if got := it.Current(); got.AgentID != "" || it.Err() != nil {
		t.Errorf("after the end: %+v %v", got, it.Err())
	}
}

// An absent Opt is not sent, wherever the caller puts it.
func TestAgents_AbsentExtrasAreLeftOut(t *testing.T) {
	rec, client := newRecorder(t, reply(200, agentJSON))
	_, err := client.Agents.Update(context.Background(), "a1", &AgentUpdatePayload{Name: Value("n"), Description: Value("d")},
		RequestOptions{AdditionalBodyParams: map[string]any{"extra": Opt[string]{}, "description": Opt[string]{}, "kept": Null[int]()}})
	if err != nil || rec.get()[0].body != `{"name":"n","kept":null}` {
		t.Errorf("err %v body %s", err, rec.get()[0].body)
	}
	_, err = client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Body: map[string]Opt[string]{"a": Value("x"), "b": {}}},
		RequestOptions{AdditionalBodyParams: map[string]any{"c": Opt[int]{}}})
	if err != nil || rec.get()[1].body != `{"a":"x"}` {
		t.Errorf("err %v body %s", err, rec.get()[1].body)
	}
	if !(Opt[string]{}).IsZero() || Null[string]().IsZero() || Value("").IsZero() {
		t.Error("IsZero is not absent")
	}
}

// IdempotencyKey is for the dial; Client.Request sends it as the header.
func TestAgents_IdempotencyKeyOnlyWhereItApplies(t *testing.T) {
	rec, client := newRecorder(t, reply(200, agentJSON))
	_, err := client.Agents.Get(context.Background(), "a1", RequestOptions{IdempotencyKey: Value("job-42")})
	var sdk FishAudioError
	if err == nil || !strings.Contains(err.Error(), "IdempotencyKey applies only to Agents.Calls.Create") || !errors.As(err, &sdk) || rec.n() != 0 {
		t.Fatalf("err %v after %d requests", err, rec.n())
	}
	if _, err := client.Request(context.Background(), "POST", "/v1/agent/phone-calls", &RequestParams{Body: map[string]any{}},
		RequestOptions{IdempotencyKey: Value("job-42")}); err != nil {
		t.Fatal(err)
	}
	if got := rec.get()[0].header.Get("Idempotency-Key"); got != "job-42" || rec.n() != 1 {
		t.Errorf("key %q after %d requests", got, rec.n())
	}
	for _, key := range []Opt[string]{Null[string](), Value(" ")} {
		if _, err := client.Request(context.Background(), "POST", "/v1/x", nil, RequestOptions{IdempotencyKey: key}); err == nil {
			t.Errorf("%#v: no error", key)
		}
	}
}

// A File in an Opt is a file part; nil params of a file upload are refused
// as empty params are.
func TestAgents_FilesInOptAreFileParts(t *testing.T) {
	rec, client := newRecorder(t, reply(200, `{}`))
	file := func(name string) File { return File{Name: name, Content: strings.NewReader("data of " + name)} }
	f2 := file("b.txt")
	_, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Form: map[string]any{
		"a": Value(file("a.mp3")), "b": Value(&f2), "c": Opt[File]{}, "d": Value("text"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	parts := formParts(t, rec.get()[0])
	if parts["a"] != "a.mp3 audio/mpeg: data of a.mp3" || parts["b"] != "b.txt text/plain: data of b.txt" || parts["d"] != "text" || len(parts) != 3 {
		t.Errorf("parts %q", parts)
	}
	_, err = client.Agents.Knowledge.Sources.Update(context.Background(), "s1", nil,
		RequestOptions{AdditionalBodyParams: map[string]any{"source": Value(file("faq.md"))}})
	if parts := formParts(t, rec.get()[1]); err != nil || parts["source"] != "faq.md text/markdown: data of faq.md" {
		t.Errorf("err %v parts %q", err, parts)
	}
	n := rec.n()
	_, err = client.Agents.BackgroundSounds.Create(context.Background(), nil)
	var sdk FishAudioError
	if err == nil || !errors.As(err, &sdk) || rec.n() != n {
		t.Errorf("nil params: err %v after %d requests", err, rec.n()-n)
	}
}

// formParts returns each part of a recorded multipart body: a file as
// "name type: content", a field as its text.
func formParts(t *testing.T, r recorded) map[string]string {
	t.Helper()
	_, params, err := mime.ParseMediaType(r.header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	reader := multipart.NewReader(strings.NewReader(r.body), params["boundary"])
	for {
		p, err := reader.NextPart()
		if err == io.EOF {
			return parts
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(p)
		if p.FileName() != "" {
			parts[p.FormName()] = fmt.Sprintf("%s %s: %s", p.FileName(), p.Header.Get("Content-Type"), data)
		} else {
			parts[p.FormName()] = string(data)
		}
	}
}

type keyEcho struct{}

func (keyEcho) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("proxy refused %q", r.Header.Get("Authorization"))
}

// Every error the Agent API returns is a FishAudioError.
func TestAgents_ErrorsAreFishAudioErrors(t *testing.T) {
	ctx := context.Background()
	_, slow := newRecorder(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	_, timeout := slow.Agents.Get(ctx, "a1", RequestOptions{Timeout: 50 * time.Millisecond})
	_, refused := NewClient(WithAPIKey("k"), WithBaseURL("http://127.0.0.1:1"), WithMaxRetries(0)).Agents.Get(ctx, "a1")
	_, redacted := NewClient(WithAPIKey("k-secret"), WithBaseURL("http://127.0.0.1:1"), WithHTTPClient(&http.Client{Transport: keyEcho{}}), WithMaxRetries(0)).Agents.Get(ctx, "a1")
	_, badID := slow.Agents.Get(ctx, "..")
	_, badPath := slow.Request(ctx, "GET", "x", nil)
	// A missing file is refused before anything is sent: a server that answers
	// at once, so a request that went out cannot pass as a timeout.
	fileRec, fileClient := newRecorder(t, reply(201, `{"knowledge_source_id":"s1"}`))
	_, noFile := fileClient.Agents.Knowledge.Sources.Create(ctx, &KnowledgeSourcesCreateParams{})
	var input *inputError
	if !errors.As(noFile, &input) || fileRec.n() != 0 {
		t.Errorf("file: %T %v after %d requests, want an input error before any request", noFile, noFile, fileRec.n())
	}
	for name, err := range map[string]error{"timeout": timeout, "connection": refused, "redacted": redacted, "id": badID, "path": badPath, "file": noFile} {
		var sdk FishAudioError
		if err == nil || !errors.As(err, &sdk) || strings.Contains(err.Error(), "k-secret") {
			t.Errorf("%s: %T %v", name, err, err)
			continue
		}
		sdk.IsFishAudioError()
	}
	// The cause of a refused input stays reachable.
	_, err := slow.Agents.Update(ctx, "a1", nil, RequestOptions{AdditionalBodyParams: map[string]any{"f": func() {}}})
	var unsupported *json.UnsupportedTypeError
	if !errors.As(err, &unsupported) {
		t.Errorf("err %v", err)
	}
}

type failingBody struct{ data string }

func (b *failingBody) MarshalJSON() ([]byte, error) {
	if b.data == "" {
		return nil, errors.New("no data")
	}
	return []byte(b.data), nil
}

// A body that writes itself must write an object.
func TestAgents_BodyFieldsOfAMarshaler(t *testing.T) {
	for _, data := range []string{"", `[1]`, `{"a":}`, `{"a":1`, `{"a"`} {
		if _, err := bodyFields(&failingBody{data}); err == nil {
			t.Errorf("%q: no error", data)
		}
	}
	fields, err := bodyFields(&failingBody{`{"b":1,"a":[2]}`})
	if err != nil || len(fields) != 2 || fields[0].name != "b" || string(fields[1].value) != "[2]" {
		t.Errorf("%v %v", fields, err)
	}
}

// Only entries that are objects with a field of a FieldError are kept.
func TestAPIError_ErrorsKeepsFieldEntries(t *testing.T) {
	err := newAPIError(422, "422", `{"errors":[null,"bad",7,{},{"field":"name","message":"required"},{"message":"too long"}]}`, nil)
	var api *ValidationError
	if !errors.As(err, &api) || len(api.Errors) != 2 || api.Errors[0].Field != "name" || api.Errors[1].Message != "too long" {
		t.Errorf("%+v", err)
	}
}

// Without a key no Authorization is sent; a key is trimmed.
func TestClient_KeyHeader(t *testing.T) {
	t.Setenv("FISH_API_KEY", "")
	rec := &recorder{replies: []func(http.ResponseWriter, *http.Request){reply(200, `{"agent_id":"a1"}`)}}
	server := httptest.NewServer(rec)
	t.Cleanup(server.Close)
	srv := server.URL
	if _, err := NewClient(WithBaseURL(srv)).Agents.GetWidget(context.Background(), "a1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.get()[0].header["Authorization"]; ok {
		t.Errorf("Authorization %q", rec.get()[0].header.Get("Authorization"))
	}
	if h, err := handshakeHeader(nil, "", "m"); err != nil || h.Get("Authorization") != "" || len(h.Values("Authorization")) != 0 {
		t.Errorf("handshake %v, err %v", h, err)
	}
	if h, err := handshakeHeader(http.Header{"Authorization": {"Basic x"}}, "", "m"); err != nil || h.Get("Authorization") != "Basic x" {
		t.Errorf("handshake %v, err %v", h, err)
	}
	if c := NewClient(WithAPIKey(" k1\n")); c.apiKey != "k1" {
		t.Errorf("key %q", c.apiKey)
	}
	t.Setenv("FISH_API_KEY", "k2\n")
	_, err := NewClient(WithBaseURL(srv)).Agents.GetWidget(context.Background(), "a1")
	if got := rec.get()[1].header.Get("Authorization"); err != nil || got != "Bearer k2" {
		t.Errorf("err %v Authorization %q", err, got)
	}
}

// A nil *Opt is absent: left out of a Body, a Form and AdditionalBodyParams.
func TestAgents_ANilOptPointerIsLeftOut(t *testing.T) {
	var p *Opt[int]
	rec, client := newRecorder(t, reply(200, `{}`), reply(200, `{}`), reply(200, `{}`), reply(200, agentJSON))
	if _, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Body: map[string]any{"p": p, "a": 1}}); err != nil {
		t.Fatal(err)
	}
	if got := rec.get()[0].body; got != `{"a":1}` {
		t.Errorf("Body: %s", got)
	}
	if _, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Body: map[string]any{"a": 1}},
		RequestOptions{AdditionalBodyParams: map[string]any{"p": p}}); err != nil {
		t.Fatal(err)
	}
	if got := rec.get()[1].body; got != `{"a":1}` {
		t.Errorf("AdditionalBodyParams: %s", got)
	}
	if _, err := client.Request(context.Background(), "POST", "/v1/x", &RequestParams{Form: map[string]any{"p": p, "a": "1"}}); err != nil {
		t.Fatal(err)
	}
	if got := rec.get()[2].body; strings.Contains(got, `name="p"`) || !strings.Contains(got, `name="a"`) {
		t.Errorf("Form: %s", got)
	}
	_, err := client.Agents.Update(context.Background(), "a1", &AgentUpdatePayload{Name: Value("n")},
		RequestOptions{AdditionalBodyParams: map[string]any{"name": p}})
	if err != nil || rec.get()[3].body != `{}` {
		t.Errorf("err %v body %s", err, rec.get()[3].body)
	}
}

// Value of a nil json.RawMessage is null, as encoding/json writes it.
func TestOpt_ValueOfANilRawMessage(t *testing.T) {
	if got, err := json.Marshal(Value(json.RawMessage(nil))); err != nil || string(got) != `null` {
		t.Errorf("%s %v", got, err)
	}
}

// An entry with only "in" and "code" is kept.
func TestAPIError_ErrorsKeepsEntriesWithAnyField(t *testing.T) {
	err := newAPIError(422, "422", `{"errors":[{},{"in":"body","code":"too_large"},{"other":1}]}`, nil)
	var api *ValidationError
	if !errors.As(err, &api) || len(api.Errors) != 1 || api.Errors[0].In != "body" || api.Errors[0].Code != "too_large" {
		t.Errorf("%+v", api)
	}
}

// A known member the caller took out is not written back from RawJSON.
func TestAgents_AClearedKnownUnionMemberIsNotSent(t *testing.T) {
	var avatar AgentAvatar
	if err := json.Unmarshal([]byte(`{"type":"orb","color1":"red"}`), &avatar); err != nil || avatar.OfOrb == nil {
		t.Fatal(err)
	}
	avatar.OfOrb = nil
	if got, err := json.Marshal(avatar); err == nil {
		t.Errorf("cleared member marshals: %s", got)
	}
}

// Only WithAPIKey("") falls back to FISH_API_KEY; a key of spaces is no key.
func TestClient_AKeyOfSpacesDoesNotFallBack(t *testing.T) {
	t.Setenv("FISH_API_KEY", "k2\n")
	if c := NewClient(WithAPIKey("  ")); c.apiKey != "" {
		t.Errorf("key %q", c.apiKey)
	}
	if c := NewClient(); c.apiKey != "k2" {
		t.Errorf("key %q", c.apiKey)
	}
}

// A transfer destination's post_dial_digits, warm_connected_tone and fixed
// warm_connected_announcement fields are sent as set and read back from the
// config.
func TestAgents_TransferDestinationKeysAndConnectedLine(t *testing.T) {
	const dest = `{"type":"phone","phone_number":"+14155550100","post_dial_digits":"ww1w{{extension}}#",` +
		`"warm_connected_tone":true,"warm_connected_announcement_mode":"fixed",` +
		`"warm_connected_announcement_message":"Connecting you."}`
	rec, client := newRecorder(t, reply(200, `{"agent_id":"a1","conversation":{"transfer_destinations":[`+dest+`]}}`))
	cfg, err := client.Agents.Config.Update(context.Background(), "a1", &AgentConfigPatch{
		Conversation: Value(AgentConversationPatch{
			TransferDestinations: Value([]AgentTransferDestinationPatch{{
				Type:                             Value(AgentTransferDestinationPatchTypePhone),
				PhoneNumber:                      Value("+14155550100"),
				PostDialDigits:                   Value("ww1w{{extension}}#"),
				WarmConnectedTone:                Value(true),
				WarmConnectedAnnouncementMode:    Value(AgentTransferDestinationPatchWarmConnectedAnnouncementModeFixed),
				WarmConnectedAnnouncementMessage: Value("Connecting you."),
			}}),
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"conversation":{"transfer_destinations":[` + dest + `]}}`; rec.get()[0].body != want {
		t.Errorf("body %s\nwant %s", rec.get()[0].body, want)
	}
	got, _ := cfg.Conversation.TransferDestinations.Get()
	if len(got) != 1 || got[0].PostDialDigits.Or("") != "ww1w{{extension}}#" || !got[0].WarmConnectedTone.Or(false) ||
		got[0].WarmConnectedAnnouncementMode.Or("") != AgentTransferDestinationWarmConnectedAnnouncementModeFixed ||
		got[0].WarmConnectedAnnouncementMessage.Or("") != "Connecting you." {
		t.Errorf("read back %+v", got)
	}
}
