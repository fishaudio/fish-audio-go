// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsDisclosureClipsService is client.Agents.DisclosureClips.
type AgentsDisclosureClipsService struct {
	client *Client
}

func newAgentsDisclosureClipsService(c *Client) *AgentsDisclosureClipsService {
	return &AgentsDisclosureClipsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsDisclosureClipsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsDisclosureClipsService", s.client)
}

// List sends GET /v1/agent/disclosure-clips.
//
// List your team's uploaded disclosure clips, newest first. Select one with
// prompt.disclosure.audio_asset_id (mode audio) on an agent's config.
func (s *AgentsDisclosureClipsService) List(ctx context.Context, opts ...RequestOptions) (*Page[AgentDisclosureClip], error) {
	return list[AgentDisclosureClip](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/disclosure-clips",
		retry:  retryRead,
	}, "disclosure_clips", opts)
}

// Create sends POST /v1/agent/disclosure-clips.
//
// Upload a recording of your disclosure as an mp3/wav/ogg/m4a clip, up to 10
// MB and 90 seconds. Send multipart/form-data with the file in file. The
// returned id is what prompt.disclosure.audio_asset_id names.
func (s *AgentsDisclosureClipsService) Create(ctx context.Context, params *DisclosureClipsCreateParams, opts ...RequestOptions) (*AgentDisclosureClip, error) {
	var out AgentDisclosureClip
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/disclosure-clips",
		params: params,
		body:   "multipart",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/disclosure-clips/{asset_id}.
//
// Deletes the clip. An agent still naming it in
// prompt.disclosure.audio_asset_id says the disclosure's text in its own voice
// from its next session on, rather than failing the call.
func (s *AgentsDisclosureClipsService) Delete(ctx context.Context, assetID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/disclosure-clips/{asset_id}",
		pathParams: []string{assetID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}
