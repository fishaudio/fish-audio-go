package fishaudio

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"
)

// billingUsageReport has the shape of a live response (2026-12-20): an
// unavailable day, a legacy day with no funding breakdown, and a ledger day
// with a product roll-up item.
const billingUsageReport = `{
  "schema_version": "1", "team_id": "team_1", "from": "2026-12-14", "to": "2026-12-16",
  "timezone": "UTC", "invoice_timezone": "UTC", "currency": "USD", "amount_unit": "dollars",
  "pricing_basis": {"discounts": "after_discounts", "credits": "broken_out", "invoice_authoritative": true, "description": "d"},
  "as_of": "2026-12-16T23:10:00Z",
  "summary": {"cost_usd": "12.038940266667", "covered_by_credits_usd": null, "paid_from_balance_usd": null, "overage_usd": null, "net_of_credits_usd": null},
  "days": [
    {"date": "2026-12-14", "available": false, "source": null, "is_partial": false, "last_changed_at": null,
     "cost_usd": null, "covered_by_credits_usd": null, "paid_from_balance_usd": null, "overage_usd": null, "net_of_credits_usd": null, "items": []},
    {"date": "2026-12-15", "available": true, "source": "legacy_stats", "is_partial": false, "last_changed_at": "2026-12-16T00:31:04Z",
     "cost_usd": "0.0144", "covered_by_credits_usd": null, "paid_from_balance_usd": null, "overage_usd": null, "net_of_credits_usd": null,
     "items": [{"product": "asr", "model": "transcribe-1", "category": null, "sku": "asr:transcribe-1", "unit": "seconds", "pricing": "metered",
       "quantity": "144", "cost_usd": "0.0144", "covered_by_credits_usd": null, "paid_from_balance_usd": null, "overage_usd": null, "net_of_credits_usd": null}]},
    {"date": "2026-12-16", "available": true, "source": "ledger", "is_partial": true, "last_changed_at": "2026-12-16T23:10:00Z",
     "cost_usd": "12.024540266667", "covered_by_credits_usd": "0.58822475", "paid_from_balance_usd": "11.436315516667", "overage_usd": "0", "net_of_credits_usd": "11.436315516667",
     "items": [{"product": "tts", "model": null, "category": null, "sku": null, "unit": "bytes", "pricing": "included_free",
       "quantity": "1518", "cost_usd": "0", "covered_by_credits_usd": "0", "paid_from_balance_usd": "0", "overage_usd": "0", "net_of_credits_usd": "0"},
      {"product": "tts", "model": null, "category": null, "sku": null, "unit": "bytes", "pricing": "metered",
       "quantity": "80166935", "cost_usd": "12.024540266667", "covered_by_credits_usd": "0.58822475", "paid_from_balance_usd": "11.436315516667", "overage_usd": "0", "net_of_credits_usd": "11.436315516667"}]}
  ]
}`

func billingUsageServer(t *testing.T, seen *http.Request) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = *r
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(billingUsageReport))
	}))
	t.Cleanup(server.Close)
	return NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
}

func TestAccountService_GetBillingUsage_NilParamsSendsNoQuery(t *testing.T) {
	var seen http.Request
	client := billingUsageServer(t, &seen)
	if _, err := client.Account.GetBillingUsage(context.Background(), nil); err != nil {
		t.Fatalf("GetBillingUsage() error = %v", err)
	}
	if seen.Method != http.MethodGet || seen.URL.Path != "/v1/billing/usage" || seen.URL.RawQuery != "" {
		t.Errorf("request = %s %s?%s", seen.Method, seen.URL.Path, seen.URL.RawQuery)
	}
}

func TestAccountService_GetBillingUsage_SendsEveryParameterByItsWireName(t *testing.T) {
	var seen http.Request
	client := billingUsageServer(t, &seen)
	no := false
	_, err := client.Account.GetBillingUsage(context.Background(), &GetBillingUsageParams{
		From:             "2026-12-01",
		To:               "2026-12-16",
		GroupBy:          BillingUsageGroupByProduct,
		Product:          "tts,asr",
		Model:            "s3-pro,s2-pro",
		IncludeEmptyDays: &no,
	})
	if err != nil {
		t.Fatalf("GetBillingUsage() error = %v", err)
	}
	want := map[string]string{
		"from": "2026-12-01", "to": "2026-12-16", "group_by": "product",
		"product": "tts,asr", "model": "s3-pro,s2-pro", "include_empty_days": "false",
	}
	got := seen.URL.Query()
	if len(got) != len(want) {
		t.Errorf("query = %v, want %v", got, want)
	}
	for name, value := range want {
		if got.Get(name) != value {
			t.Errorf("%s = %q, want %q", name, got.Get(name), value)
		}
	}
}

func TestAccountService_GetBillingUsage_KeepsNullAmountsNil(t *testing.T) {
	var seen http.Request
	client := billingUsageServer(t, &seen)
	usage, err := client.Account.GetBillingUsage(context.Background(), nil)
	if err != nil {
		t.Fatalf("GetBillingUsage() error = %v", err)
	}
	if usage.From != "2026-12-14" || usage.To != "2026-12-16" || !usage.PricingBasis.InvoiceAuthoritative {
		t.Errorf("usage = %+v", usage)
	}
	if usage.Summary.CostUSD == nil || *usage.Summary.CostUSD != "12.038940266667" || usage.Summary.CoveredByCreditsUSD != nil {
		t.Errorf("summary = %+v", usage.Summary)
	}
	if len(usage.Days) != 3 {
		t.Fatalf("days = %d, want 3", len(usage.Days))
	}
	unavailable, legacy, ledger := usage.Days[0], usage.Days[1], usage.Days[2]
	if unavailable.Available || unavailable.CostUSD != nil || unavailable.Source != nil || len(unavailable.Items) != 0 {
		t.Errorf("unavailable day = %+v", unavailable)
	}
	if legacy.Source == nil || *legacy.Source != "legacy_stats" || legacy.PaidFromBalanceUSD != nil {
		t.Errorf("legacy day = %+v", legacy)
	}
	item := legacy.Items[0]
	if item.SKU == nil || *item.SKU != "asr:transcribe-1" || item.Quantity == nil || *item.Quantity != "144" || item.OverageUSD != nil {
		t.Errorf("legacy item = %+v", item)
	}
	if !ledger.IsPartial || ledger.NetOfCreditsUSD == nil || *ledger.NetOfCreditsUSD != "11.436315516667" {
		t.Errorf("ledger day = %+v", ledger)
	}
	rolledUp := ledger.Items[0]
	if rolledUp.Pricing != "included_free" || rolledUp.Model != nil || rolledUp.SKU != nil || rolledUp.CostUSD != "0" {
		t.Errorf("rolled-up item = %+v", rolledUp)
	}
}

func TestAccountService_GetBillingUsage_DecodesEveryField(t *testing.T) {
	var seen http.Request
	client := billingUsageServer(t, &seen)
	usage, err := client.Account.GetBillingUsage(context.Background(), nil)
	if err != nil {
		t.Fatalf("GetBillingUsage() error = %v", err)
	}
	s := func(v string) *string { return &v }
	want := &BillingUsage{
		SchemaVersion: "1", TeamID: "team_1", From: "2026-12-14", To: "2026-12-16",
		Timezone: "UTC", InvoiceTimezone: "UTC", Currency: "USD", AmountUnit: "dollars",
		PricingBasis: BillingUsagePricingBasis{
			Discounts: "after_discounts", Credits: "broken_out", InvoiceAuthoritative: true, Description: "d",
		},
		AsOf:    "2026-12-16T23:10:00Z",
		Summary: BillingUsageSummary{CostUSD: s("12.038940266667")},
		Days: []BillingUsageDay{
			{Date: "2026-12-14", Items: []BillingUsageItem{}},
			{
				Date: "2026-12-15", Available: true, Source: s("legacy_stats"), LastChangedAt: s("2026-12-16T00:31:04Z"),
				CostUSD: s("0.0144"),
				Items: []BillingUsageItem{{
					Product: "asr", Model: s("transcribe-1"), SKU: s("asr:transcribe-1"), Unit: s("seconds"),
					Pricing: "metered", Quantity: s("144"), CostUSD: "0.0144",
				}},
			},
			{
				Date: "2026-12-16", Available: true, Source: s("ledger"), IsPartial: true, LastChangedAt: s("2026-12-16T23:10:00Z"),
				CostUSD: s("12.024540266667"), CoveredByCreditsUSD: s("0.58822475"), PaidFromBalanceUSD: s("11.436315516667"),
				OverageUSD: s("0"), NetOfCreditsUSD: s("11.436315516667"),
				Items: []BillingUsageItem{
					{
						Product: "tts", Unit: s("bytes"), Pricing: "included_free", Quantity: s("1518"), CostUSD: "0",
						CoveredByCreditsUSD: s("0"), PaidFromBalanceUSD: s("0"), OverageUSD: s("0"), NetOfCreditsUSD: s("0"),
					},
					{
						Product: "tts", Unit: s("bytes"), Pricing: "metered", Quantity: s("80166935"), CostUSD: "12.024540266667",
						CoveredByCreditsUSD: s("0.58822475"), PaidFromBalanceUSD: s("11.436315516667"), OverageUSD: s("0"),
						NetOfCreditsUSD: s("11.436315516667"),
					},
				},
			},
		},
	}
	if !reflect.DeepEqual(usage, want) {
		t.Errorf("usage =\n%+v\nwant\n%+v", usage, want)
	}
}

func TestAccountService_GetBillingUsage_FieldsTheAPIMayLeaveOutHaveDefaults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"team_id": "team_1", "from": "2026-12-16", "to": "2026-12-16", "as_of": "2026-12-16T23:10:00Z",
		  "pricing_basis": {"discounts": "after_discounts"},
		  "summary": {"cost_usd": null, "covered_by_credits_usd": null, "paid_from_balance_usd": null, "overage_usd": null, "net_of_credits_usd": null}}`))
	}))
	defer server.Close()

	usage, err := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL)).Account.GetBillingUsage(context.Background(), nil)
	if err != nil {
		t.Fatalf("GetBillingUsage() error = %v", err)
	}
	if usage.SchemaVersion != "1" || usage.Timezone != "UTC" || usage.InvoiceTimezone != "UTC" ||
		usage.Currency != "USD" || usage.AmountUnit != "dollars" || len(usage.Days) != 0 {
		t.Errorf("usage = %+v", usage)
	}
	want := BillingUsagePricingBasis{Discounts: "after_discounts", Credits: "broken_out", InvoiceAuthoritative: true}
	if usage.PricingBasis != want {
		t.Errorf("pricing basis = %+v, want %+v", usage.PricingBasis, want)
	}
}

func TestBillingUsageGroupBy_WireValues(t *testing.T) {
	if BillingUsageGroupBySKU != "sku" || BillingUsageGroupByProduct != "product" {
		t.Errorf("group_by values = %q, %q", BillingUsageGroupBySKU, BillingUsageGroupByProduct)
	}
}

func TestAccountService_GetBillingUsage_MissingScopeIsPermissionError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code": "api_key_scope_forbidden", "required_scope": "billing:read", "message": "This API key is missing required scope: billing:read."}`))
	}))
	defer server.Close()

	client := NewClient(WithAPIKey("test-key"), WithBaseURL(server.URL))
	usage, err := client.Account.GetBillingUsage(context.Background(), nil)
	var permission *PermissionError
	if usage != nil || !errors.As(err, &permission) || permission.StatusCode != http.StatusForbidden {
		t.Fatalf("GetBillingUsage() = %v, %v; want a *PermissionError", usage, err)
	}
}

// TestAccountService_GetBillingUsage_Live reads one week of the test team's
// usage (a read, no cost). It runs only when FISH_LIVE_TESTS=1 and
// FISH_API_KEY, a key with billing:read, are set.
func TestAccountService_GetBillingUsage_Live(t *testing.T) {
	key := os.Getenv("FISH_API_KEY")
	if os.Getenv("FISH_LIVE_TESTS") != "1" || key == "" {
		t.Skip("set FISH_LIVE_TESTS=1 and FISH_API_KEY to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	// The last 7 completed UTC days: the API reads at most 730 days back.
	today := time.Now().UTC()
	from, to := today.AddDate(0, 0, -7).Format(time.DateOnly), today.AddDate(0, 0, -1).Format(time.DateOnly)
	usage, err := NewClient(WithAPIKey(key)).Account.GetBillingUsage(ctx, &GetBillingUsageParams{
		From: from, To: to, GroupBy: BillingUsageGroupByProduct,
	})
	if err != nil {
		t.Fatalf("GetBillingUsage() error = %v", err)
	}
	if usage.From != from || usage.To != to || usage.Currency != "USD" || len(usage.Days) != 7 {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Days[0].Date != from {
		t.Errorf("first day = %q", usage.Days[0].Date)
	}
	for _, day := range usage.Days {
		for _, item := range day.Items {
			if item.SKU != nil || item.CostUSD == "" {
				t.Errorf("%s item = %+v", day.Date, item)
			}
		}
	}
}
