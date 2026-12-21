package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// CreateFromURL refuses, before any request, a call without params or a URL.
// Its params have no field that takes a source or a file.
func TestAgents_CreateFromURLRefusesBeforeSending(t *testing.T) {
	for _, c := range []struct {
		name    string
		params  *KnowledgeSourcesCreateFromURLParams
		message string
	}{
		{"nil params", nil, "fishaudio: CreateFromURL needs params: url is required and cannot be blank"},
		{"empty params", &KnowledgeSourcesCreateFromURLParams{}, "fishaudio: url is required and cannot be blank"},
		{"blank url", &KnowledgeSourcesCreateFromURLParams{URL: " \t\n"}, "url is required and cannot be blank"},
	} {
		rec, client := newRecorder(t, reply(201, webSourceJSON))
		_, err := client.Agents.Knowledge.Sources.CreateFromURL(context.Background(), c.params)
		var input *inputError
		if !errors.As(err, &input) || !strings.Contains(err.Error(), c.message) || rec.n() != 0 {
			t.Errorf("%s: %T %v after %d requests, want an input error with %q before any request", c.name, err, err, rec.n(), c.message)
		}
	}
}

// AdditionalBodyParams are sent as on every other method: a caller who
// overrides fields owns the result.
func TestAgents_CreateFromURLSendsAdditionalBodyParamsAsGiven(t *testing.T) {
	rec, client := newRecorder(t, reply(201, webSourceJSON))
	_, err := client.Agents.Knowledge.Sources.CreateFromURL(context.Background(),
		&KnowledgeSourcesCreateFromURLParams{URL: "https://example.com"},
		RequestOptions{AdditionalBodyParams: map[string]any{"url": " ", "source": "x"}})
	if err != nil || rec.n() != 1 {
		t.Fatalf("err %v after %d requests, want one request", err, rec.n())
	}
	body := rec.get()[0].body
	for _, part := range []string{"name=\"url\"\r\n\r\n \r\n", "name=\"source\"\r\n\r\nx\r\n"} {
		if !strings.Contains(body, part) {
			t.Errorf("no %q in:\n%s", part, body)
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

	var full CampaignContact
	if err := json.Unmarshal([]byte(`{"id":"c1","timezone":"Asia/Taipei","resolved_timezone":"America/New_York"}`), &full); err != nil {
		t.Fatal(err)
	}
	if tz, _ := full.Timezone.Get(); tz != "Asia/Taipei" {
		t.Errorf("campaign contact timezone %+v", full.Timezone)
	}
	if tz, _ := full.ResolvedTimezone.Get(); tz != "America/New_York" {
		t.Errorf("campaign contact resolved_timezone %+v", full.ResolvedTimezone)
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

func TestAgents_DataRetentionGetErrorIsReturned(t *testing.T) {
	rec, client := newRecorder(t, reply(404, `{"message":"Agent not found"}`))
	got, err := client.Agents.DataRetention.Get(context.Background(), "missing")
	var notFound *NotFoundError
	if got != nil || !errors.As(err, &notFound) || rec.n() != 1 {
		t.Errorf("got %v, %T %v after %d requests, want nil and a *NotFoundError after 1", got, err, err, rec.n())
	}
}

// The new types print their fields, keep the JSON they were decoded from,
// and the update payload reads back what it writes.
func TestAgents_DataRetentionTypesPrintAndKeepTheirJSON(t *testing.T) {
	var retention AgentDataRetention
	if err := json.Unmarshal([]byte(retentionJSON), &retention); err != nil {
		t.Fatal(err)
	}
	if got := string(retention.Policy.RawJSON()); got != `{"zero_data_retention":false,"default_hours":null,"min_hours":0,"max_hours":8784}` {
		t.Errorf("policy RawJSON %s", got)
	}
	var payload AgentDataRetentionUpdatePayload
	if err := json.Unmarshal([]byte(`{"hours":24}`), &payload); err != nil {
		t.Fatal(err)
	}
	if h, ok := payload.Hours.Get(); !ok || h != 24 || string(payload.RawJSON()) != `{"hours":24}` {
		t.Errorf("payload %v, RawJSON %s", payload.Hours, payload.RawJSON())
	}
	result := AgentDataRetentionUpdateResult{AgentID: "a1"}
	for _, c := range []struct {
		value any
		want  string
	}{
		{retention, "a1"},
		{retention.Policy, "8784"},
		{payload, "24"},
		{result, "a1"},
		{KnowledgeSourcesCreateFromURLParams{URL: "https://example.com"}, "https://example.com"},
	} {
		if got := fmt.Sprintf("%v", c.value); !strings.Contains(got, c.want) {
			t.Errorf("%T prints %s, want %q in it", c.value, got, c.want)
		}
	}
}

// Configured and effective hours are two fields: each reads its own value, on
// both the read and the update.
func TestAgents_DataRetentionReadsConfiguredAndEffectiveHoursApart(t *testing.T) {
	rec, client := newRecorder(t,
		reply(200, `{"agent_id":"a1","hours":24,"effective_hours":48,"policy":{}}`),
		reply(200, `{"agent_id":"a1","hours":72,"effective_hours":168,"policy":{},"rescheduled_sessions":0}`))
	got, err := client.Agents.DataRetention.Get(context.Background(), "a1")
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := got.Hours.Get(); h != 24 {
		t.Errorf("get hours %+v, want 24", got.Hours)
	}
	if h, _ := got.EffectiveHours.Get(); h != 48 {
		t.Errorf("get effective_hours %+v, want 48", got.EffectiveHours)
	}
	updated, err := client.Agents.DataRetention.Update(context.Background(), "a1", &AgentDataRetentionUpdatePayload{Hours: Value(72)})
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := updated.Hours.Get(); h != 72 {
		t.Errorf("update hours %+v, want 72", updated.Hours)
	}
	if h, _ := updated.EffectiveHours.Get(); h != 168 {
		t.Errorf("update effective_hours %+v, want 168", updated.EffectiveHours)
	}
	if rec.n() != 2 {
		t.Errorf("%d requests, want 2", rec.n())
	}
}

// A URL-only call sends the url and nothing else: an omitted refresh
// frequency is left to the API, never filled in.
func TestAgents_CreateFromURLWithOnlyAURLSendsOnlyTheURL(t *testing.T) {
	rec, client := newRecorder(t, reply(201, webSourceJSON))
	_, err := client.Agents.Knowledge.Sources.CreateFromURL(context.Background(),
		&KnowledgeSourcesCreateFromURLParams{URL: "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	body := rec.get()[0].body
	if strings.Count(body, "Content-Disposition: form-data;") != 1 ||
		!strings.Contains(body, "Content-Disposition: form-data; name=\"url\"\r\n\r\nhttps://example.com\r\n") {
		t.Errorf("want exactly one part, url:\n%s", body)
	}
}

// A rename leaves the refresh frequency out of the form, so the API keeps it.
func TestAgents_KnowledgeSourceRenameLeavesRefreshFrequencyOut(t *testing.T) {
	rec, client := newRecorder(t, reply(200, webSourceJSON))
	_, err := client.Agents.Knowledge.Sources.Update(context.Background(), "s1",
		&KnowledgeSourcesUpdateParams{Name: Value("faq")})
	if err != nil {
		t.Fatal(err)
	}
	body := rec.get()[0].body
	if strings.Contains(body, "refresh_frequency") || !strings.Contains(body, "name=\"name\"\r\n\r\nfaq\r\n") {
		t.Errorf("want name and no refresh_frequency:\n%s", body)
	}
}

// A typed frequency-only update sends one form field, refresh_frequency.
func TestAgents_KnowledgeSourceUpdateSendsOnlyRefreshFrequency(t *testing.T) {
	rec, client := newRecorder(t, reply(200, webSourceJSON))
	_, err := client.Agents.Knowledge.Sources.Update(context.Background(), "s1",
		&KnowledgeSourcesUpdateParams{RefreshFrequency: Value("weekly")})
	if err != nil {
		t.Fatal(err)
	}
	r := rec.get()[0]
	if r.method != "PATCH" || r.path != "/v1/agent/knowledge-sources/s1" ||
		strings.Count(r.body, "Content-Disposition: form-data;") != 1 ||
		!strings.Contains(r.body, "Content-Disposition: form-data; name=\"refresh_frequency\"\r\n\r\nweekly\r\n") {
		t.Errorf("sent %s %s, want one part refresh_frequency=weekly:\n%s", r.method, r.path, r.body)
	}
}

// The frequency a source was read with, or a constant, goes into an update
// as it is: no conversion.
func TestAgents_KnowledgeSourceRefreshFrequencyFromResponse(t *testing.T) {
	rec, client := newRecorder(t, reply(200, webSourceJSON), reply(200, webSourceJSON), reply(200, webSourceJSON))
	src, err := client.Agents.Knowledge.Sources.Get(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []Opt[string]{src.RefreshFrequency, Value(KnowledgeSourceRefreshFrequencyWeekly)} {
		if _, err := client.Agents.Knowledge.Sources.Update(context.Background(), "s1",
			&KnowledgeSourcesUpdateParams{RefreshFrequency: f}); err != nil {
			t.Fatal(err)
		}
	}
	sent := rec.get()
	if len(sent) != 3 || !strings.Contains(sent[1].body, "\r\n\r\n"+src.RefreshFrequency.Or("")+"\r\n") ||
		!strings.Contains(sent[2].body, "\r\n\r\nweekly\r\n") {
		t.Errorf("sent %d requests, want the source's frequency then weekly", len(sent))
	}
}
