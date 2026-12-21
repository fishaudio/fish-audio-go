package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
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

func TestAgents_AWebPageSourceIsAFormWithoutAFile(t *testing.T) {
	rec, client := newRecorder(t, reply(201, webSourceJSON))
	got, err := client.Agents.Knowledge.Sources.Create(context.Background(), &KnowledgeSourcesCreateParams{
		URL:              Value("https://example.com"),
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

// Code written for v1.13, when the file was required, builds and sends the
// same request: Source is still a plain File.
func TestAgents_AKnowledgeSourceFileIsStillAPlainFile(t *testing.T) {
	// A compile-time check: the v1.13 literal, a File and not an Opt[File].
	_ = KnowledgeSourcesCreateParams{Source: File{Name: "faq.md"}}

	rec, client := newRecorder(t, reply(201, `{"knowledge_source_id":"s1"}`))
	_, err := client.Agents.Knowledge.Sources.Create(context.Background(), &KnowledgeSourcesCreateParams{
		Source: File{Name: "faq.md", Content: strings.NewReader("We open at 9.")},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := rec.get()[0].body
	if !strings.Contains(body, `name="source"; filename="faq.md"`) || !strings.Contains(body, "We open at 9.") || strings.Contains(body, `name="url"`) {
		t.Errorf("body %s", body)
	}
}

// Neither a file nor a URL, or both: the API refuses it with a 422, as in the
// Python and TypeScript SDKs; the SDK sends no empty file in its place.
func TestAgents_AKnowledgeSourceNeedsAFileOrAURL(t *testing.T) {
	for name, params := range map[string]*KnowledgeSourcesCreateParams{
		"neither": {Name: Value("faq")},
		"both":    {Source: File{Name: "faq.md", Content: strings.NewReader("x")}, URL: Value("https://example.com")},
	} {
		rec, client := newRecorder(t, reply(422, `{"status":422,"message":"Send a file in `+"`source`"+` or a web page address in `+"`url`"+`"}`))
		_, err := client.Agents.Knowledge.Sources.Create(context.Background(), params)
		var invalid *ValidationError
		if !errors.As(err, &invalid) || rec.n() != 1 {
			t.Errorf("%s: %T %v after %d requests, want *ValidationError after 1", name, err, err, rec.n())
		}
		if name == "neither" && strings.Contains(rec.get()[0].body, `name="source"`) {
			t.Errorf("neither: a source part was sent: %s", rec.get()[0].body)
		}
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
