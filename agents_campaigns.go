// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsCampaignsService is client.Agents.Campaigns.
type AgentsCampaignsService struct {
	client   *Client
	Contacts *AgentsCampaignsContactsService
}

func newAgentsCampaignsService(c *Client) *AgentsCampaignsService {
	return &AgentsCampaignsService{
		client:   c,
		Contacts: newAgentsCampaignsContactsService(c),
	}
}

// Format prints the service without the client's API key.
func (s AgentsCampaignsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsCampaignsService", s.client)
}

// List sends GET /v1/agent/campaigns.
//
// Your team's campaigns with their counts, newest first.
func (s *AgentsCampaignsService) List(ctx context.Context, params *CampaignsListParams, opts ...RequestOptions) (*Page[Campaign], error) {
	return list[Campaign](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/campaigns",
		params: params,
		retry:  retryRead,
	}, "campaigns", opts)
}

// Create sends POST /v1/agent/campaigns.
//
// Create an outbound campaign as a draft. It calls nobody until it is started.
// The campaign belongs to the workspace of its phone number, and its agent has
// to be in that workspace.
func (s *AgentsCampaignsService) Create(ctx context.Context, params *CampaignCreatePayload, opts ...RequestOptions) (*Campaign, error) {
	var out Campaign
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/campaigns",
		params: params,
		body:   "json",
		retry:  retryIdempotency,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get sends GET /v1/agent/campaigns/{campaign_id}.
//
// One campaign with its counts.
func (s *AgentsCampaignsService) Get(ctx context.Context, campaignID string, opts ...RequestOptions) (*Campaign, error) {
	var out Campaign
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/campaigns/{campaign_id}",
		pathParams: []string{campaignID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PATCH /v1/agent/campaigns/{campaign_id}.
//
// Change the fields sent. A draft takes any of them. A scheduled, running or
// completed campaign takes name, max_concurrency, voicemail_message_on and
// calling_hours.excluded_dates. A paused one also takes agent_id,
// phone_number_ids, calling_hours and default_dynamic_variables.
func (s *AgentsCampaignsService) Update(ctx context.Context, campaignID string, params *CampaignUpdatePayload, opts ...RequestOptions) (*Campaign, error) {
	var out Campaign
	if err := s.client.sendOp(ctx, &operation{
		method:     "PATCH",
		path:       "/v1/agent/campaigns/{campaign_id}",
		pathParams: []string{campaignID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/campaigns/{campaign_id}.
//
// Delete a draft, completed or stopped campaign and its contacts. The sessions
// of its calls stay.
func (s *AgentsCampaignsService) Delete(ctx context.Context, campaignID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/campaigns/{campaign_id}",
		pathParams: []string{campaignID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}

// Start sends POST /v1/agent/campaigns/{campaign_id}/start.
//
// Start a draft. It runs at once, or is scheduled when start_at is still
// ahead. Calling it again changes nothing.
func (s *AgentsCampaignsService) Start(ctx context.Context, campaignID string, opts ...RequestOptions) (*Campaign, error) {
	var out Campaign
	if err := s.client.sendOp(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/campaigns/{campaign_id}/start",
		pathParams: []string{campaignID},
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Pause sends POST /v1/agent/campaigns/{campaign_id}/pause.
//
// Place no new calls. Calls in progress finish.
func (s *AgentsCampaignsService) Pause(ctx context.Context, campaignID string, opts ...RequestOptions) (*Campaign, error) {
	var out Campaign
	if err := s.client.sendOp(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/campaigns/{campaign_id}/pause",
		pathParams: []string{campaignID},
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Resume sends POST /v1/agent/campaigns/{campaign_id}/resume.
//
// Dial again. A campaign the platform paused is checked first and stays
// paused, with its reason, while the cause still holds.
func (s *AgentsCampaignsService) Resume(ctx context.Context, campaignID string, opts ...RequestOptions) (*Campaign, error) {
	var out Campaign
	if err := s.client.sendOp(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/campaigns/{campaign_id}/resume",
		pathParams: []string{campaignID},
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Stop sends POST /v1/agent/campaigns/{campaign_id}/stop.
//
// End the campaign for good: contacts still waiting are canceled, and calls in
// progress finish. A stopped campaign cannot be resumed.
func (s *AgentsCampaignsService) Stop(ctx context.Context, campaignID string, opts ...RequestOptions) (*Campaign, error) {
	var out Campaign
	if err := s.client.sendOp(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/campaigns/{campaign_id}/stop",
		pathParams: []string{campaignID},
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Export sends GET /v1/agent/campaigns/{campaign_id}/export.
//
// Every contact as a CSV row: its number, status, calls and next call, its own
// variables as var. columns, and the post-call analysis of its last answered
// call.
func (s *AgentsCampaignsService) Export(ctx context.Context, campaignID string, opts ...RequestOptions) (string, error) {
	var out string
	err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/campaigns/{campaign_id}/export",
		pathParams: []string{campaignID},
		retry:      retryRead,
		text:       true,
	}, opts, &out)
	return out, err
}
