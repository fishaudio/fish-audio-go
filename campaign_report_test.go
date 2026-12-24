package fishaudio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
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
