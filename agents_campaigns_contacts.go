// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsCampaignsContactsService is client.Agents.Campaigns.Contacts.
type AgentsCampaignsContactsService struct {
	client *Client
}

func newAgentsCampaignsContactsService(c *Client) *AgentsCampaignsContactsService {
	return &AgentsCampaignsContactsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsCampaignsContactsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsCampaignsContactsService", s.client)
}

// List sends GET /v1/agent/campaigns/{campaign_id}/contacts.
//
// A campaign's contacts in the order they were added, each with its last call.
func (s *AgentsCampaignsContactsService) List(ctx context.Context, campaignID string, params *CampaignsContactsListParams, opts ...RequestOptions) (*Page[CampaignContactSummary], error) {
	return list[CampaignContactSummary](ctx, s.client, &operation{
		method:     "GET",
		path:       "/v1/agent/campaigns/{campaign_id}/contacts",
		pathParams: []string{campaignID},
		params:     params,
		retry:      retryRead,
	}, "contacts", opts)
}

// Add sends POST /v1/agent/campaigns/{campaign_id}/contacts.
//
// Add up to 10,000 contacts. A row that cannot be called is left out and comes
// back in rejected with its reason, and the others are added. A number already
// in the campaign is rejected as duplicate, so sending the same rows again is
// safe.
func (s *AgentsCampaignsContactsService) Add(ctx context.Context, campaignID string, params *CampaignContactsAddPayload, opts ...RequestOptions) (*CampaignContactsAddResult, error) {
	var out CampaignContactsAddResult
	if err := s.client.sendOp(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/campaigns/{campaign_id}/contacts",
		pathParams: []string{campaignID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get sends GET /v1/agent/campaigns/{campaign_id}/contacts/{contact_id}.
//
// One contact with every call placed to it.
func (s *AgentsCampaignsContactsService) Get(ctx context.Context, campaignID string, contactID string, opts ...RequestOptions) (*CampaignContact, error) {
	var out CampaignContact
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/campaigns/{campaign_id}/contacts/{contact_id}",
		pathParams: []string{campaignID, contactID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/campaigns/{campaign_id}/contacts/{contact_id}.
//
// Place no more calls to a contact. A contact whose call is in progress is
// removed when that call ends.
func (s *AgentsCampaignsContactsService) Delete(ctx context.Context, campaignID string, contactID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/campaigns/{campaign_id}/contacts/{contact_id}",
		pathParams: []string{campaignID, contactID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}

// Clear sends DELETE /v1/agent/campaigns/{campaign_id}/contacts.
//
// Remove every contact of a draft campaign.
func (s *AgentsCampaignsContactsService) Clear(ctx context.Context, campaignID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/campaigns/{campaign_id}/contacts",
		pathParams: []string{campaignID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}
