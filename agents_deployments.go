// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsDeploymentsService is client.Agents.Deployments.
type AgentsDeploymentsService struct {
	client *Client
}

func newAgentsDeploymentsService(c *Client) *AgentsDeploymentsService {
	return &AgentsDeploymentsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsDeploymentsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsDeploymentsService", s.client)
}

// List sends GET /v1/agent/agents/{agent_id}/deployments.
//
// Every change of the agent's live version, newest first: each publish that
// created a version and each rollback. Use it to see what was live when, and
// who or what moved it (`source`: `console`, `api`, or `unknown` for changes
// from before deployments were recorded).
//
// Paginate with `cursor` (from `next_cursor`) or `page`; the two are mutually
// exclusive.
func (s *AgentsDeploymentsService) List(ctx context.Context, agentID string, params *DeploymentsListParams, opts ...RequestOptions) (*Page[AgentDeployment], error) {
	return list[AgentDeployment](ctx, s.client, &operation{
		method:     "GET",
		path:       "/v1/agent/agents/{agent_id}/deployments",
		pathParams: []string{agentID},
		params:     params,
		retry:      retryRead,
	}, "deployments", opts)
}
