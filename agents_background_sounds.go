// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsBackgroundSoundsService is client.Agents.BackgroundSounds.
type AgentsBackgroundSoundsService struct {
	client *Client
}

func newAgentsBackgroundSoundsService(c *Client) *AgentsBackgroundSoundsService {
	return &AgentsBackgroundSoundsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsBackgroundSoundsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsBackgroundSoundsService", s.client)
}

// List sends GET /v1/agent/background-sounds.
//
// List your team's uploaded background-ambience clips, newest first. Select
// one with voice.background_sound.custom_asset_id (preset custom) on an
// agent's config.
func (s *AgentsBackgroundSoundsService) List(ctx context.Context, opts ...RequestOptions) (*Page[AgentBackgroundSound], error) {
	return list[AgentBackgroundSound](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/background-sounds",
		retry:  retryRead,
	}, "background_sounds", opts)
}

// Create sends POST /v1/agent/background-sounds.
//
// Upload an mp3/wav/ogg/m4a clip, up to 10 MB and 300 seconds. Send
// multipart/form-data with the file in file. The returned id is what
// voice.background_sound.custom_asset_id names.
func (s *AgentsBackgroundSoundsService) Create(ctx context.Context, params *BackgroundSoundsCreateParams, opts ...RequestOptions) (*AgentBackgroundSound, error) {
	var out AgentBackgroundSound
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/background-sounds",
		params: params,
		body:   "multipart",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/background-sounds/{asset_id}.
//
// Deletes the clip. An agent still naming it in
// voice.background_sound.custom_asset_id falls back to silence for that
// ambience at its next session rather than failing the call.
func (s *AgentsBackgroundSoundsService) Delete(ctx context.Context, assetID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/background-sounds/{asset_id}",
		pathParams: []string{assetID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}

// GetPreview sends GET /v1/agent/background-sounds/{asset_id}/preview.
//
// Get a short-lived URL to play or download an uploaded clip. The URL points
// to the audio as it plays in calls: transcoded to mono Ogg/Opus and
// loudness-normalized, not your original upload. It works until expires_at,
// unless the clip is deleted first; after expires_at, call this again for a
// fresh one. Treat the URL as a secret and keep it out of logs.
func (s *AgentsBackgroundSoundsService) GetPreview(ctx context.Context, assetID string, opts ...RequestOptions) (*AgentBackgroundSoundPreview, error) {
	var out AgentBackgroundSoundPreview
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/background-sounds/{asset_id}/preview",
		pathParams: []string{assetID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
