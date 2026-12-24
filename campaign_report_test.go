package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const campaignReportJSON = `{
	"called": 10,
	"answered": 6,
	"call_results": [{"result": "conversation", "calls": 7}, {"result": "no_answer", "calls": 5}],
	"calls_by_attempt": [{"attempt": 1, "calls": 10, "conversations": 6}],
	"calls_by_hour": [{"hour": 9, "calls": 12, "conversations": 7}],
	"analysis_fields": [],
	"outcomes": {
		"funnels": [{"steps": [{"id": "o1", "name": "Interested", "contacts": 4}, {"id": "o2", "name": "Booked", "contacts": 2}]}],
		"others": [{"id": "o3", "name": "Wrong number", "contacts": 1}],
		"other": 1,
		"do_not_call": 0,
		"outdated": {"calls": 3, "rate_usd": "0.002", "amount_usd": "0.006"}
	},
	"not_answered": [{"called": true, "status": "pending", "contacts": 4}]
}`

func TestAgents_CampaignReport(t *testing.T) {
	// A read: the 503 is sent again.
	rec, client := newRecorder(t, reply(503, `{}`, "Retry-After", "0"), reply(200, campaignReportJSON))
	report, err := client.Agents.Campaigns.GetReport(context.Background(), "campaign_1")
	if err != nil {
		t.Fatal(err)
	}
	reqs := rec.get()
	if len(reqs) != 2 {
		t.Fatalf("%d requests, want 2", len(reqs))
	}
	if got := reqs[1]; got.method != "GET" || got.path != "/v1/agent/campaigns/campaign_1/report" || got.body != "" {
		t.Errorf("sent %s %s %q", got.method, got.path, got.body)
	}

	if report.Called != 10 || report.Answered != 6 {
		t.Errorf("called %d, answered %d", report.Called, report.Answered)
	}
	if len(report.CallResults) != 2 || report.CallResults[1].Result != "no_answer" || report.CallResults[1].Calls != 5 {
		t.Errorf("call results %+v", report.CallResults)
	}
	if len(report.CallsByAttempt) != 1 || report.CallsByAttempt[0].Conversations != 6 {
		t.Errorf("calls by attempt %+v", report.CallsByAttempt)
	}
	if len(report.CallsByHour) != 1 || report.CallsByHour[0].Hour != 9 || report.CallsByHour[0].Calls != 12 {
		t.Errorf("calls by hour %+v", report.CallsByHour)
	}
	outcomes := report.Outcomes
	if len(outcomes.Funnels) != 1 || len(outcomes.Funnels[0].Steps) != 2 {
		t.Fatalf("funnels %+v", outcomes.Funnels)
	}
	if step := outcomes.Funnels[0].Steps[1]; step.ID != "o2" || step.Name != "Booked" || step.Contacts != 2 {
		t.Errorf("step %+v", step)
	}
	if len(outcomes.Others) != 1 || outcomes.Others[0].Contacts != 1 || outcomes.Other != 1 {
		t.Errorf("others %+v, other %d", outcomes.Others, outcomes.Other)
	}
	if got := outcomes.Outdated; got.Calls != 3 || got.RateUSD != "0.002" || got.AmountUSD != "0.006" {
		t.Errorf("outdated %+v", got)
	}
	if len(report.NotAnswered) != 1 || !report.NotAnswered[0].Called || report.NotAnswered[0].Contacts != 4 {
		t.Errorf("not answered %+v", report.NotAnswered)
	}
}

func TestAgents_CampaignReportNotFound(t *testing.T) {
	_, client := newRecorder(t, reply(404, `{"status":404,"reason":"campaign_not_found","message":"Campaign not found"}`))
	report, err := client.Agents.Campaigns.GetReport(context.Background(), "missing")
	var notFound *NotFoundError
	if !errors.As(err, &notFound) || notFound.Reason != "campaign_not_found" || report != nil {
		t.Errorf("report %v, err %v, want a NotFoundError with reason campaign_not_found", report, err)
	}
}

func TestAgents_CampaignRejudgeOutcomes(t *testing.T) {
	rec, client := newRecorder(t, reply(200, `{"calls":3,"rate_usd":"0.002","amount_usd":"0.006"}`))
	charged, err := client.Agents.Campaigns.RejudgeOutcomes(context.Background(), "campaign_1")
	if err != nil {
		t.Fatal(err)
	}
	if charged.Calls != 3 || charged.RateUSD != "0.002" || charged.AmountUSD != "0.006" {
		t.Errorf("charged %+v", charged)
	}
	if got := rec.get()[0]; got.method != "POST" || got.path != "/v1/agent/campaigns/campaign_1/outcomes/rejudge" || got.body != "" {
		t.Errorf("sent %s %s %q", got.method, got.path, got.body)
	}
}

func TestAgents_CampaignRejudgeOutcomesRefused(t *testing.T) {
	_, client := newRecorder(t,
		reply(402, `{"reason":"insufficient_credit","message":"The balance does not cover sorting these calls again"}`),
		reply(409, `{"reason":"outcomes_changed","message":"Nothing was charged."}`))

	_, err := client.Agents.Campaigns.RejudgeOutcomes(context.Background(), "campaign_1")
	var payment *PaymentRequiredError
	if !errors.As(err, &payment) || payment.Reason != "insufficient_credit" {
		t.Errorf("err %v, want a PaymentRequiredError with reason insufficient_credit", err)
	}
	_, err = client.Agents.Campaigns.RejudgeOutcomes(context.Background(), "campaign_1")
	var conflict *ConflictError
	if !errors.As(err, &conflict) || conflict.Reason != "outcomes_changed" {
		t.Errorf("err %v, want a ConflictError with reason outcomes_changed", err)
	}
}

// It charges, so it is sent once whatever MaxRetries says: a second answer
// would say 0 calls after the first one charged.
func TestAgents_CampaignRejudgeOutcomesIsSentOnce(t *testing.T) {
	for name, fail := range map[string]func(http.ResponseWriter, *http.Request){
		"503":             reply(503, `{"reason":"billing_maintenance"}`, "Retry-After", "0"),
		"429":             reply(429, `{}`, "Retry-After", "0"),
		"lost connection": hangUp,
	} {
		t.Run(name, func(t *testing.T) {
			rec, client := newRecorder(t, fail, reply(200, `{"calls":0,"rate_usd":"0.002","amount_usd":"0"}`))
			_, err := client.Agents.Campaigns.RejudgeOutcomes(context.Background(), "campaign_1", RequestOptions{MaxRetries: Value(5)})
			if err == nil || rec.n() != 1 {
				t.Fatalf("err %v after %d requests, want an error after 1", err, rec.n())
			}
		})
	}
}

func TestLostNote_CampaignRejudgeOutcomes(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
	_, err := client.Agents.Campaigns.RejudgeOutcomes(context.Background(), "campaign_1")
	wantNote(t, err, "The API may have processed POST /v1/agent/campaigns/{campaign_id}/outcomes/rejudge: check before you send it again.")
}

func TestAgents_CampaignExportWithParams(t *testing.T) {
	rec, client := newRecorder(t, reply(200, "a"), reply(200, "b"), reply(200, "c"))
	ctx := context.Background()
	if _, err := client.Agents.Campaigns.ExportWithParams(ctx, "c1", &CampaignsExportParams{
		Outcome:    Value("do_not_call"),
		FunnelStep: Value("o2"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Agents.Campaigns.ExportWithParams(ctx, "c1", nil); err != nil {
		t.Fatal(err)
	}
	// The released form: no filter, options still last.
	if _, err := client.Agents.Campaigns.Export(ctx, "c1", RequestOptions{AdditionalHeaders: map[string]string{"X-Test": "1"}}); err != nil {
		t.Fatal(err)
	}
	reqs := rec.get()
	for i, want := range []string{"funnel_step=o2&outcome=do_not_call", "", ""} {
		if reqs[i].path != "/v1/agent/campaigns/c1/export" || reqs[i].query != want {
			t.Errorf("request %d: %s?%s, want query %q", i, reqs[i].path, reqs[i].query, want)
		}
	}
	if reqs[2].header.Get("X-Test") != "1" {
		t.Error("Export dropped its RequestOptions")
	}
}

// What the guide shows: the outcomes of Get, sent back with their ids, and one
// added without. An id left out would make a new outcome of an old one.
func TestAgents_CampaignOutcomesAreSentBackWithTheirIDs(t *testing.T) {
	rec, client := newRecorder(t, reply(200, `{"id":"c1","outcomes":{
		"funnels":[{"steps":[{"id":"o1","name":"Interested","prompt":"wants to know more"},{"id":"o2","name":"Booked","prompt":""}]}],
		"others":[{"id":"o3","name":"Wrong number","prompt":""}]
	}}`), reply(200, `{"id":"c1"}`))
	ctx := context.Background()
	campaign, err := client.Agents.Campaigns.Get(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	var outcomes CampaignOutcomesInput
	if err := json.Unmarshal(campaign.Outcomes.RawJSON(), &outcomes); err != nil {
		t.Fatal(err)
	}
	funnels, _ := outcomes.Funnels.Get()
	if id, _ := funnels[0].Steps[0].ID.Get(); id != "o1" {
		t.Errorf("ID of the first step is %q, want o1", id)
	}
	others, _ := outcomes.Others.Get()
	others[0].Name = "Wrong person"
	outcomes.Others = Value(append(others, CampaignOutcomeInput{Name: "Moved away"}))
	if _, err := client.Agents.Campaigns.Update(ctx, "c1", &CampaignUpdatePayload{Outcomes: Value(outcomes)}); err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, "body", []byte(rec.get()[1].body), []byte(`{"outcomes":{
		"funnels":[{"steps":[{"id":"o1","name":"Interested","prompt":"wants to know more"},{"id":"o2","name":"Booked","prompt":""}]}],
		"others":[{"id":"o3","name":"Wrong person","prompt":""},{"name":"Moved away"}]
	}}`))

	// Written by hand, an ID goes out under the API's name for it.
	body, err := json.Marshal(CampaignOutcomeInput{ID: Value("o3"), Name: "Wrong person", Prompt: Value("not them")})
	if err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, "outcome", body, []byte(`{"id":"o3","name":"Wrong person","prompt":"not them"}`))
}

// Not "sending it again is safe": outcomes sent without ids are new each time.
func TestLostNote_CampaignUpdate(t *testing.T) {
	client := NewClient(WithAPIKey("test-key"), WithBaseURL(dropServer(t)))
	_, err := client.Agents.Campaigns.Update(context.Background(), "c1", &CampaignUpdatePayload{Name: Value("x")})
	wantNote(t, err, "The API may have processed PATCH /v1/agent/campaigns/{campaign_id}: check before you send it again.")
}

// The former names of the override types are the same types as the names that
// replace them, so a value of either goes where the other is asked for.
func TestFormerOverrideNamesAreAliases(t *testing.T) {
	for _, pair := range [][2]any{
		{AgentLLMCustomPayload{}, AgentLLMCustomConfig{}},
		{AgentLLMFallbackPayload{}, AgentLLMFallback{}},
		{AgentLLMFallbackPayloadMode(""), AgentLLMFallbackMode("")},
		{AgentLLMFallbackModelPayload{}, AgentLLMFallbackModel{}},
		{AgentLLMFallbackModelPayloadModel(""), AgentLLMFallbackModelModel("")},
		{AgentSessionASROverridesPayload{}, AgentASRPatch{}},
		{AgentSessionASROverridesPayloadModel(""), AgentASRPatchModel("")},
		{AgentSessionLLMOverridesPayload{}, AgentLLMPatch{}},
	} {
		if former, now := reflect.TypeOf(pair[0]), reflect.TypeOf(pair[1]); former != now {
			t.Errorf("%v is not %v", former, now)
		}
	}
	const gemma = "google/gemma-4-26b-a4b-it"
	if AgentLLMFallbackModelPayloadModelGoogleGemma426bA4bIt != gemma || AgentLLMFallbackModelModelGoogleGemma426bA4bIt != gemma ||
		AgentLLMPatchModelGoogleGemma426bA4bIt != gemma || LLMModelIDGoogleGemma426bA4bIt != gemma {
		t.Errorf("a released model constant is not %q", gemma)
	}
}

// The overrides can hold the key of a custom LLM: a log line of a request or
// of an inbound answer does not show it, and the wire form still has it.
func TestSlogHidesTheKeyInOverrides(t *testing.T) {
	overrides := Value(AgentSessionOverridesPayload{LLM: Value(AgentLLMPatch{
		Custom: Value(AgentLLMCustomConfig{APIKey: Value(formatSecret)}),
	})})
	for name, v := range map[string]any{
		"AgentSessionCreatePayload":  AgentSessionCreatePayload{AgentID: "a1", Overrides: overrides},
		"*AgentSessionCreatePayload": &AgentSessionCreatePayload{AgentID: "a1", Overrides: overrides},
		"PhoneCallCreatePayload":     PhoneCallCreatePayload{AgentID: "a1", Overrides: overrides},
		"InboundCallResponse":        InboundCallResponse{Overrides: overrides},
		"*InboundCallResponse":       &InboundCallResponse{Overrides: overrides},
	} {
		sloggedWithout(t, name, v, "APIKey:[redacted]")
		if body, err := json.Marshal(v); err != nil || !strings.Contains(string(body), formatSecret) {
			t.Errorf("%s: MarshalJSON lost the key: %s, %v", name, body, err)
		}
	}
}

func TestInboundCallResponse(t *testing.T) {
	for name, tt := range map[string]struct {
		response InboundCallResponse
		want     string
	}{
		"nothing set": {InboundCallResponse{}, `{}`},
		"as before":   {InboundCallResponse{DynamicVariables: Value(map[string]any{"name": "Renée"})}, `{"dynamic_variables":{"name":"Renée"}}`},
		"every field": {InboundCallResponse{
			DynamicVariables: Value(map[string]any{"name": "Renée"}),
			Overrides: Value(AgentSessionOverridesPayload{
				Prompt: Value(AgentPromptPatch{FirstMessage: Value("Hi Renée!")}),
			}),
			EndUserID:    Value("customer-42"),
			Metadata:     Value(map[string]any{"plan": "pro"}),
			LLMExtraBody: Value(map[string]any{"tenant": "acme"}),
		}, `{
			"dynamic_variables": {"name": "Renée"},
			"overrides": {"prompt": {"first_message": "Hi Renée!"}},
			"end_user_id": "customer-42",
			"metadata": {"plan": "pro"},
			"llm_extra_body": {"tenant": "acme"}
		}`},
	} {
		t.Run(name, func(t *testing.T) {
			body, err := json.Marshal(tt.response)
			if err != nil {
				t.Fatal(err)
			}
			assertSameJSON(t, "answer", body, []byte(tt.want))

			var back InboundCallResponse
			if err := json.Unmarshal(body, &back); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(back.EndUserID, tt.response.EndUserID) || !reflect.DeepEqual(back.Metadata, tt.response.Metadata) ||
				!reflect.DeepEqual(back.LLMExtraBody, tt.response.LLMExtraBody) || back.Overrides.IsSet() != tt.response.Overrides.IsSet() {
				t.Errorf("read back %+v, want %+v", back, tt.response)
			}
		})
	}
}
