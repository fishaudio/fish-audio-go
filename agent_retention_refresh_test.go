package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const retentionJSON = `{"agent_id":"a1","hours":null,"effective_hours":null,"policy":{"zero_data_retention":false,"default_hours":null,"min_hours":0,"max_hours":8784}}`

const webSourceJSON = `{"knowledge_source_id":"s1","source_url":"https://example.com","last_fetched_at":"2026-12-21T03:10:14.786008Z","refresh_frequency":"daily","next_refresh_at":null,"refresh_error":null}`

func TestAgents_DataRetentionGetIsAReadAndKeepsNull(t *testing.T) {
	rec, client := newRecorder(t, reply(503, `{}`, "Retry-After", "0"), reply(200, retentionJSON))
	got, err := client.Agents.DataRetention.Get(context.Background(), "a1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.n() != 2 || rec.get()[1].method != "GET" || rec.get()[1].path != "/v1/agent/agents/a1/data-retention" {
		t.Errorf("requests %+v", rec.get())
	}
	if !got.Hours.IsNull() || !got.EffectiveHours.IsNull() || !got.Policy.DefaultHours.IsNull() || got.Policy.MaxHours != 8784 {
		t.Errorf("got %+v", got)
	}
}

func TestAgents_DataRetentionUpdateSendsHoursOrNullOnce(t *testing.T) {
	for want, hours := range map[string]Opt[int]{
		`{"hours":null}`: Null[int](),
		`{"hours":0}`:    Value(0),
		`{"hours":24}`:   Value(24),
	} {
		rec, client := newRecorder(t, reply(200, `{"agent_id":"a1","hours":24,"effective_hours":24,"policy":{},"rescheduled_sessions":3}`))
		got, err := client.Agents.DataRetention.Update(context.Background(), "a1", &AgentDataRetentionUpdatePayload{Hours: hours})
		if err != nil {
			t.Fatal(err)
		}
		r := rec.get()[0]
		if r.method != "PUT" || r.path != "/v1/agent/agents/a1/data-retention" || r.body != want {
			t.Errorf("sent %s %s %s, want body %s", r.method, r.path, r.body, want)
		}
		if n, _ := got.RescheduledSessions.Get(); n != 3 {
			t.Errorf("rescheduled_sessions %+v", got.RescheduledSessions)
		}
	}

	rec, client := newRecorder(t, reply(503, `{}`))
	_, err := client.Agents.DataRetention.Update(context.Background(), "a1", &AgentDataRetentionUpdatePayload{Hours: Value(24)}, RequestOptions{MaxRetries: Value(5)})
	if err == nil || rec.n() != 1 {
		t.Errorf("err %v after %d requests, want an error after 1", err, rec.n())
	}

	_, client = newRecorder(t, reply(422, `{"status":422,"message":"Data retention must be between 0 and 8784 hours"}`))
	_, err = client.Agents.DataRetention.Update(context.Background(), "a1", &AgentDataRetentionUpdatePayload{Hours: Value(1 << 30)})
	var invalid *ValidationError
	if !errors.As(err, &invalid) {
		t.Errorf("err %T %v, want *ValidationError", err, err)
	}
}

func TestAgents_CreateFromURLIsAFormWithoutAFile(t *testing.T) {
	rec, client := newRecorder(t, reply(201, webSourceJSON))
	got, err := client.Agents.Knowledge.Sources.CreateFromURL(context.Background(), &KnowledgeSourcesCreateFromURLParams{
		URL:              "https://example.com",
		RefreshFrequency: Value("daily"),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := rec.get()[0]
	if !strings.HasPrefix(r.header.Get("Content-Type"), "multipart/form-data; boundary=") ||
		!strings.Contains(r.body, "name=\"url\"\r\n\r\nhttps://example.com") ||
		!strings.Contains(r.body, "name=\"refresh_frequency\"\r\n\r\ndaily") ||
		strings.Contains(r.body, "filename=") || strings.Contains(r.body, `name="source"`) {
		t.Errorf("sent %s\n%s", r.header.Get("Content-Type"), r.body)
	}
	if u, _ := got.SourceURL.Get(); u != "https://example.com" || !got.NextRefreshAt.IsNull() {
		t.Errorf("got %+v", got)
	}
}

// A valid call sends exactly the fields it was given: url and
// refresh_frequency here, nothing else.
func TestAgents_CreateFromURLSendsOnlyItsFields(t *testing.T) {
	rec, client := newRecorder(t, reply(201, webSourceJSON))
	_, err := client.Agents.Knowledge.Sources.CreateFromURL(context.Background(), &KnowledgeSourcesCreateFromURLParams{
		URL:              "https://example.com",
		RefreshFrequency: Value("daily"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(rec.get()[0].body, "Content-Disposition: form-data;"); got != 2 {
		t.Errorf("%d parts, want 2 (url, refresh_frequency):\n%s", got, rec.get()[0].body)
	}
}

func TestAgents_CreateFromURLIsSentOnce(t *testing.T) {
	rec, client := newRecorder(t, reply(503, `{}`))
	_, err := client.Agents.Knowledge.Sources.CreateFromURL(context.Background(),
		&KnowledgeSourcesCreateFromURLParams{URL: "https://example.com"}, RequestOptions{MaxRetries: Value(5)})
	if err == nil || rec.n() != 1 {
		t.Errorf("err %v after %d requests, want an error after 1", err, rec.n())
	}
}

// CreateFromURL refuses, before any request, a call without a URL, with a
// source or a file, also when the extra body fields bring them in.
func TestAgents_CreateFromURLRefusesBeforeSending(t *testing.T) {
	file := func() File { return File{Name: "faq.md", Content: strings.NewReader("payload")} }
	url := &KnowledgeSourcesCreateFromURLParams{URL: "https://example.com"}
	extra := func(fields map[string]any) []RequestOptions {
		return []RequestOptions{{AdditionalBodyParams: fields}}
	}
	for _, c := range []struct {
		name    string
		params  *KnowledgeSourcesCreateFromURLParams
		opts    []RequestOptions
		message string
	}{
		// (1) the URL is missing, empty or blank
		{"nil params", nil, nil, "fishaudio: CreateFromURL needs params: url is required and cannot be blank"},
		{"empty params", &KnowledgeSourcesCreateFromURLParams{}, nil, "fishaudio: url is required and cannot be blank"},
		{"blank url", &KnowledgeSourcesCreateFromURLParams{URL: " \t\n"}, nil, "url is required and cannot be blank"},
		// (2) a source or a file
		{"a source file", url, extra(map[string]any{"source": file()}), "fishaudio: CreateFromURL takes no source; to upload a file use Create"},
		{"a source text", url, extra(map[string]any{"source": "hello"}), "CreateFromURL takes no source"},
		{"a source *File", url, extra(map[string]any{"source": &File{Name: "a.md", Content: strings.NewReader("x")}}), "CreateFromURL takes no source"},
		{"a file in another field", url, extra(map[string]any{"name": file()}), "fishaudio: CreateFromURL takes no file in name; to upload a file use Create"},
		// (3) the extra body fields remove, blank or replace the URL
		{"url removed", url, extra(map[string]any{"url": nil, "source": file()}), "url is required and cannot be blank"},
		{"url removed alone", url, extra(map[string]any{"url": nil}), "url is required and cannot be blank"},
		{"url absent", url, extra(map[string]any{"url": Opt[string]{}}), "url is required and cannot be blank"},
		{"url blanked", url, extra(map[string]any{"url": "  "}), "url is required and cannot be blank"},
		{"url blanked as an Opt", url, extra(map[string]any{"url": Value("")}), "url is required and cannot be blank"},
		{"url as a file", url, extra(map[string]any{"url": file()}), "takes no file in url"},
	} {
		rec, client := newRecorder(t, reply(201, webSourceJSON))
		_, err := client.Agents.Knowledge.Sources.CreateFromURL(context.Background(), c.params, c.opts...)
		var input *inputError
		if !errors.As(err, &input) || !strings.Contains(err.Error(), c.message) || rec.n() != 0 {
			t.Errorf("%s: %T %v after %d requests, want an input error with %q before any request", c.name, err, err, rec.n(), c.message)
		}
	}
}

// The two create methods take each other's fields in no form: the URL method
// has no file field, the file method no url.
func TestAgents_CreateParamsAreSplit(t *testing.T) {
	fields := func(v any) map[string]string {
		out := map[string]string{}
		ty := reflect.TypeOf(v)
		for i := 0; i < ty.NumField(); i++ {
			out[ty.Field(i).Name] = ty.Field(i).Type.String() + " " + ty.Field(i).Tag.Get("form")
		}
		return out
	}
	for _, c := range []struct {
		params any
		want   map[string]string
	}{
		{KnowledgeSourcesCreateFromURLParams{}, map[string]string{
			"URL":              "string url",
			"RefreshFrequency": "fishaudio.Opt[string] refresh_frequency",
			"Name":             "fishaudio.Opt[string] name",
			"Description":      "fishaudio.Opt[string] description",
			"FolderID":         "fishaudio.Opt[string] folder_id",
			"AgentID":          "fishaudio.Opt[string] agent_id",
		}},
		{KnowledgeSourcesCreateParams{}, map[string]string{
			"Source":      "fishaudio.File source",
			"Name":        "fishaudio.Opt[string] name",
			"Description": "fishaudio.Opt[string] description",
			"FolderID":    "fishaudio.Opt[string] folder_id",
			"AgentID":     "fishaudio.Opt[string] agent_id",
		}},
	} {
		if got := fields(c.params); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%T fields %v, want %v", c.params, got, c.want)
		}
	}
}

func TestAgents_RefreshPostsNothingOnce(t *testing.T) {
	rec, client := newRecorder(t, reply(200, webSourceJSON), reply(503, `{}`))
	got, err := client.Agents.Knowledge.Sources.Refresh(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	r := rec.get()[0]
	if r.method != "POST" || r.path != "/v1/agent/knowledge-sources/s1/refresh" || r.body != "" {
		t.Errorf("sent %s %s %q", r.method, r.path, r.body)
	}
	if at, _ := got.LastFetchedAt.Get(); at != "2026-12-21T03:10:14.786008Z" {
		t.Errorf("last_fetched_at %+v", got.LastFetchedAt)
	}
	_, err = client.Agents.Knowledge.Sources.Refresh(context.Background(), "s1", RequestOptions{MaxRetries: Value(5)})
	if err == nil || rec.n() != 2 {
		t.Errorf("err %v after %d requests, want an error after 2", err, rec.n())
	}
}

// Create without a file is refused before anything is sent, as before
// CreateFromURL existed: a web page goes through CreateFromURL.
func TestAgents_CreateWithoutAFileSendsNothing(t *testing.T) {
	rec, client := newRecorder(t, reply(201, `{"knowledge_source_id":"s1"}`))
	_, err := client.Agents.Knowledge.Sources.Create(context.Background(), &KnowledgeSourcesCreateParams{Name: Value("faq")})
	var input *inputError
	if !errors.As(err, &input) || rec.n() != 0 {
		t.Errorf("%T %v after %d requests, want an input error before any request", err, err, rec.n())
	}
}

// An empty payload sends {}: an absent Hours is left out, never sent as null,
// which would reset the agent to the team default.
func TestAgents_DataRetentionUpdateEmptyPayloadSendsAnEmptyObject(t *testing.T) {
	rec, client := newRecorder(t, reply(422, `{"status":422,"message":"hours is required"}`))
	_, err := client.Agents.DataRetention.Update(context.Background(), "a1", &AgentDataRetentionUpdatePayload{})
	var invalid *ValidationError
	if !errors.As(err, &invalid) {
		t.Errorf("err %T %v, want *ValidationError", err, err)
	}
	if rec.n() != 1 || rec.get()[0].body != `{}` {
		t.Errorf("sent %+v, want one request with body {}", rec.get())
	}
}

// The response fields added with data retention and web page sources decode.
func TestAgents_NewResponseFieldsDecode(t *testing.T) {
	var next CampaignNextCall
	if err := json.Unmarshal([]byte(`{"at":"2026-12-21T09:00:00Z","callback":false,"reason":"calling_hours","timezone":"Asia/Taipei"}`), &next); err != nil {
		t.Fatal(err)
	}
	if r, _ := next.Reason.Get(); r != CampaignNextCallReasonCallingHours {
		t.Errorf("reason %+v", next.Reason)
	}
	if tz, _ := next.Timezone.Get(); tz != "Asia/Taipei" {
		t.Errorf("timezone %+v", next.Timezone)
	}

	var contact CampaignContactSummary
	if err := json.Unmarshal([]byte(`{"id":"c1","timezone":null,"resolved_timezone":"America/New_York"}`), &contact); err != nil {
		t.Fatal(err)
	}
	if tz, _ := contact.ResolvedTimezone.Get(); tz != "America/New_York" || !contact.Timezone.IsNull() {
		t.Errorf("contact %+v", contact)
	}

	var snapshot AgentKnowledgeSourceSnapshot
	if err := json.Unmarshal([]byte(`{"knowledge_source_id":"s1","revision_number":3,"follows_latest":true}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	if f, ok := snapshot.FollowsLatest.Get(); !ok || !f {
		t.Errorf("follows_latest %+v", snapshot.FollowsLatest)
	}

	const fields = `"source_url":"https://example.com","last_fetched_at":"2026-12-21T03:10:14Z","refresh_frequency":"weekly","next_refresh_at":"2026-12-28T03:10:14Z","refresh_error":"page answered 500"`
	var summary KnowledgeSourceSummary
	if err := json.Unmarshal([]byte(`{"knowledge_source_id":"s1",`+fields+`}`), &summary); err != nil {
		t.Fatal(err)
	}
	var source KnowledgeSource
	if err := json.Unmarshal([]byte(`{"knowledge_source_id":"s1",`+fields+`}`), &source); err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][5]Opt[string]{
		"summary": {summary.SourceURL, summary.LastFetchedAt, Value(string(summary.RefreshFrequency.Or(""))), summary.NextRefreshAt, summary.RefreshError},
		"source":  {source.SourceURL, source.LastFetchedAt, Value(string(source.RefreshFrequency.Or(""))), source.NextRefreshAt, source.RefreshError},
	} {
		want := [5]string{"https://example.com", "2026-12-21T03:10:14Z", "weekly", "2026-12-28T03:10:14Z", "page answered 500"}
		for i, o := range got {
			if v, _ := o.Get(); v != want[i] {
				t.Errorf("%s field %d = %+v, want %q", name, i, o, want[i])
			}
		}
	}
}
