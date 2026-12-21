// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsDataRetentionService is client.Agents.DataRetention.
type AgentsDataRetentionService struct {
	client *Client
}

func newAgentsDataRetentionService(c *Client) *AgentsDataRetentionService {
	return &AgentsDataRetentionService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsDataRetentionService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsDataRetentionService", s.client)
}

// Get sends GET /v1/agent/agents/{agent_id}/data-retention.
//
// Read how long this agent's session content (transcripts, recordings,
// analysis and caller details) is kept, along with the team policy that bounds
// it.
//
// hours is the agent's own setting (null follows the team default, 0 deletes
// content right after each call). effective_hours is the duration applied to
// new sessions after clamping against the team policy (null means content is
// kept indefinitely). Call duration and billing records are always kept.
//
// Requires an API key with the agents:read scope (or a classic key).
func (s *AgentsDataRetentionService) Get(ctx context.Context, agentID string, opts ...RequestOptions) (*AgentDataRetention, error) {
	var out AgentDataRetention
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/agents/{agent_id}/data-retention",
		pathParams: []string{agentID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PUT /v1/agent/agents/{agent_id}/data-retention.
//
// Set how long this agent's session content is kept, in integer hours. Pass 0
// to delete content right after each call (once post-call processing
// finishes), or null to reset the agent to the team default. Values outside
// [policy.min_hours, policy.max_hours] are rejected with 422.
//
// Data retention is an agent-level compliance setting and is not versioned:
// changes apply to new sessions immediately and do not move on publish or
// rollback. Shortening the period also shortens the agent's existing unpurged
// sessions (reported in rescheduled_sessions) and cannot be undone.
// Lengthening the period or resetting to indefinite only applies to new
// sessions.
//
// Requires an API key with the agents:write scope (or a classic key) created
// by an active team owner or admin. Calls made with a key whose creator is not
// currently an active owner or admin of the team return 403.
func (s *AgentsDataRetentionService) Update(ctx context.Context, agentID string, params *AgentDataRetentionUpdatePayload, opts ...RequestOptions) (*AgentDataRetentionUpdateResult, error) {
	var out AgentDataRetentionUpdateResult
	if err := s.client.sendOp(ctx, &operation{
		method:     "PUT",
		path:       "/v1/agent/agents/{agent_id}/data-retention",
		pathParams: []string{agentID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
