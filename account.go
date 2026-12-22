package fishaudio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
)

// Credits represents the user's API credit balance.
type Credits struct {
	ID             string `json:"_id"`
	UserID         string `json:"user_id"`
	Credit         string `json:"credit"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
	HasPhoneSHA256 *bool  `json:"has_phone_sha256,omitempty"`
	HasFreeCredit  *bool  `json:"has_free_credit,omitempty"`
}

// Package represents the user's prepaid package information.
type Package struct {
	ID         string  `json:"_id"`
	UserID     string  `json:"user_id"`
	Type       string  `json:"type"`
	Total      int     `json:"total"`
	Balance    int     `json:"balance"`
	CreatedAt  string  `json:"created_at"`
	UpdatedAt  string  `json:"updated_at"`
	FinishedAt *string `json:"finished_at,omitempty"`
}

// GetCreditsParams contains parameters for getting credits.
type GetCreditsParams struct {
	// CheckFreeCredit indicates whether to check free credit availability.
	CheckFreeCredit bool
}

// BillingUsageGroupBy is the breakdown of each day of a billing usage report.
type BillingUsageGroupBy string

const (
	// BillingUsageGroupBySKU breaks a day down by product, model and SKU (the API's default).
	BillingUsageGroupBySKU BillingUsageGroupBy = "sku"
	// BillingUsageGroupByProduct rolls a day up per product and pricing mode.
	BillingUsageGroupByProduct BillingUsageGroupBy = "product"
)

// GetBillingUsageParams contains parameters for getting billing usage. Every
// field is optional; a zero field is not sent.
type GetBillingUsageParams struct {
	// From is the first UTC date, YYYY-MM-DD. The API's default is 29 days
	// before To.
	From string
	// To is the last UTC date, YYYY-MM-DD. The API's default is today. At
	// most 90 days in all, and 730 days back.
	To string
	// GroupBy is BillingUsageGroupBySKU (the API's default) or
	// BillingUsageGroupByProduct.
	GroupBy BillingUsageGroupBy
	// Product is a comma-separated product filter, such as "tts,asr".
	Product string
	// Model is a comma-separated model filter, such as "s3-pro,s2-pro".
	Model string
	// IncludeEmptyDays is whether a day with no usage is returned as a
	// zero-cost day. Default: true.
	IncludeEmptyDays *bool
	// TeamID is an optional team assertion. An API key always reads its own
	// team; passing a different TeamID returns 403 team_mismatch.
	TeamID string
}

// BillingUsage is the daily billing usage of the whole team, across all API
// keys. Amounts are exact decimal strings in USD dollars; a nil amount means
// no data. Invoices are authoritative.
type BillingUsage struct {
	SchemaVersion   string `json:"schema_version"`
	TeamID          string `json:"team_id"`
	From            string `json:"from"`
	To              string `json:"to"`
	Timezone        string `json:"timezone"`
	InvoiceTimezone string `json:"invoice_timezone"`
	Currency        string `json:"currency"`
	AmountUnit      string `json:"amount_unit"`
	// PricingBasis is nil when the API leaves it out.
	PricingBasis *BillingUsagePricingBasis `json:"pricing_basis"`
	AsOf         string                    `json:"as_of"`
	Summary      BillingUsageSummary       `json:"summary"`
	Days         []BillingUsageDay         `json:"days"`
}

// UnmarshalJSON keeps the schema's default for a field the API leaves out.
// Like the SDK's other decoders, it does not check that required fields are
// present.
func (u *BillingUsage) UnmarshalJSON(data []byte) error {
	type plain BillingUsage
	usage := plain{SchemaVersion: "1", Timezone: "UTC", InvoiceTimezone: "UTC", Currency: "USD", AmountUnit: "dollars"}
	if err := json.Unmarshal(data, &usage); err != nil {
		return err
	}
	*u = BillingUsage(usage)
	return nil
}

// BillingUsagePricingBasis says how the amounts of a report are valued.
type BillingUsagePricingBasis struct {
	// Discounts is "after_discounts": amounts are after refunds and rate discounts.
	Discounts string `json:"discounts"`
	// Credits is "broken_out": credit packages are shown in their own fields.
	Credits string `json:"credits"`
	// InvoiceAuthoritative is always true: the invoice is authoritative.
	InvoiceAuthoritative bool `json:"invoice_authoritative"`
	// Description is the rules above in words; "" when the API leaves it out
	// (the schema's default text is not copied).
	Description string `json:"description,omitempty"`
}

// UnmarshalJSON keeps the schema's default for a field the API leaves out.
func (b *BillingUsagePricingBasis) UnmarshalJSON(data []byte) error {
	type plain BillingUsagePricingBasis
	basis := plain{Discounts: "after_discounts", Credits: "broken_out", InvoiceAuthoritative: true}
	if err := json.Unmarshal(data, &basis); err != nil {
		return err
	}
	*b = BillingUsagePricingBasis(basis)
	return nil
}

// BillingUsageSummary holds the totals over the requested days. A field is
// nil when no requested day has data; the four funding fields are also nil
// when an available day in the range has no funding breakdown (Source
// "legacy_stats").
type BillingUsageSummary struct {
	// CostUSD is the metered usage cost after discounts, before credits or balance.
	CostUSD *string `json:"cost_usd"`
	// CoveredByCreditsUSD is the part of CostUSD covered by credit packages.
	CoveredByCreditsUSD *string `json:"covered_by_credits_usd"`
	// PaidFromBalanceUSD is the part of CostUSD debited from prepaid balance.
	PaidFromBalanceUSD *string `json:"paid_from_balance_usd"`
	// OverageUSD is usage beyond credit packages and prepaid balance.
	OverageUSD *string `json:"overage_usd"`
	// NetOfCreditsUSD is PaidFromBalanceUSD + OverageUSD.
	NetOfCreditsUSD *string `json:"net_of_credits_usd"`
}

// BillingUsageDay is the billing usage of one UTC day.
type BillingUsageDay struct {
	// Date is the UTC date, YYYY-MM-DD.
	Date string `json:"date"`
	// Available is whether data exists for the day; when false the amounts are nil.
	Available bool `json:"available"`
	// Source is "ledger" or "legacy_stats" (no funding breakdown); nil when unavailable.
	Source *string `json:"source"`
	// IsPartial is true only for the current UTC day.
	IsPartial bool `json:"is_partial"`
	// LastChangedAt is when the day last changed; compare it to detect restatements.
	LastChangedAt       *string `json:"last_changed_at"`
	CostUSD             *string `json:"cost_usd"`
	CoveredByCreditsUSD *string `json:"covered_by_credits_usd"`
	PaidFromBalanceUSD  *string `json:"paid_from_balance_usd"`
	OverageUSD          *string `json:"overage_usd"`
	NetOfCreditsUSD     *string `json:"net_of_credits_usd"`
	// Items is the breakdown by SKU or product; empty on a day with no usage.
	Items []BillingUsageItem `json:"items"`
}

// BillingUsageItem is one product, model or SKU of one day.
type BillingUsageItem struct {
	// Product is the product, such as "tts" or "asr".
	Product string `json:"product"`
	// Model is the canonical model, such as "s3-pro"; nil with BillingUsageGroupByProduct.
	Model *string `json:"model"`
	// Category is nil when the SKU has none.
	Category *string `json:"category"`
	// SKU is the SKU, such as "tts:s3-pro"; nil with BillingUsageGroupByProduct.
	SKU *string `json:"sku"`
	// Unit is the unit of Quantity, such as "bytes" or "seconds".
	Unit *string `json:"unit"`
	// Pricing is "metered", "included_free" or "deferred_to_invoice".
	Pricing string `json:"pricing"`
	// Quantity is the refund-adjusted quantity in Unit, an exact decimal
	// string; nil when unavailable or mixed across units.
	Quantity            *string `json:"quantity"`
	CostUSD             string  `json:"cost_usd"`
	CoveredByCreditsUSD *string `json:"covered_by_credits_usd"`
	PaidFromBalanceUSD  *string `json:"paid_from_balance_usd"`
	OverageUSD          *string `json:"overage_usd"`
	NetOfCreditsUSD     *string `json:"net_of_credits_usd"`
}

// AccountService provides account and billing operations.
type AccountService struct {
	client *Client
}

// GetCredits returns the API credit balance.
//
// Example:
//
//	credits, err := client.Account.GetCredits(ctx, nil)
//	if err != nil {
//	    return err
//	}
//	fmt.Printf("Available credits: %s\n", credits.Credit)
func (s *AccountService) GetCredits(ctx context.Context, params *GetCreditsParams) (*Credits, error) {
	path := "/wallet/self/api-credit"
	if params != nil && params.CheckFreeCredit {
		path += "?check_free_credit=true"
	}

	var result Credits
	if err := s.client.doJSONRequest(ctx, http.MethodGet, path, nil, &result, nil); err != nil {
		return nil, err
	}

	return &result, nil
}

// GetPackage returns the user's package information.
//
// Example:
//
//	pkg, err := client.Account.GetPackage(ctx)
//	if err != nil {
//	    return err
//	}
//	fmt.Printf("Balance: %d/%d\n", pkg.Balance, pkg.Total)
func (s *AccountService) GetPackage(ctx context.Context) (*Package, error) {
	var result Package
	if err := s.client.doJSONRequest(ctx, http.MethodGet, "/wallet/self/package", nil, &result, nil); err != nil {
		return nil, err
	}

	return &result, nil
}

// GetBillingUsage returns the daily billing usage and cost of the whole team,
// across all API keys. It needs a key with the billing:read scope, or a
// Classic key of a team owner, admin or billing member. Days are UTC. Past
// days can be restated: read the trailing 7 days again and compare
// LastChangedAt. params may be nil.
//
// Example:
//
//	// The last 30 UTC days up to today; set From and To for another range.
//	usage, err := client.Account.GetBillingUsage(ctx, nil)
//	if err != nil {
//		return err
//	}
//	if usage.Summary.CostUSD != nil {
//		fmt.Printf("Total: $%s\n", *usage.Summary.CostUSD)
//	}
func (s *AccountService) GetBillingUsage(ctx context.Context, params *GetBillingUsageParams) (*BillingUsage, error) {
	if params == nil {
		params = &GetBillingUsageParams{}
	}
	query := url.Values{}
	if params.From != "" {
		query.Set("from", params.From)
	}
	if params.To != "" {
		query.Set("to", params.To)
	}
	if params.GroupBy != "" {
		query.Set("group_by", string(params.GroupBy))
	}
	if params.Product != "" {
		query.Set("product", params.Product)
	}
	if params.Model != "" {
		query.Set("model", params.Model)
	}
	if params.IncludeEmptyDays != nil {
		query.Set("include_empty_days", strconv.FormatBool(*params.IncludeEmptyDays))
	}
	if params.TeamID != "" {
		query.Set("team_id", params.TeamID)
	}
	path := "/v1/billing/usage"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}

	var result BillingUsage
	if err := s.client.doJSONRequest(ctx, http.MethodGet, path, nil, &result, nil); err != nil {
		return nil, err
	}

	return &result, nil
}
