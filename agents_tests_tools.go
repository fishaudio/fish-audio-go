// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsTestsToolsService is client.Agents.Tests.Tools.
type AgentsTestsToolsService struct {
	client *Client
}

func newAgentsTestsToolsService(c *Client) *AgentsTestsToolsService {
	return &AgentsTestsToolsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsTestsToolsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsTestsToolsService", s.client)
}

// List sends GET /v1/agent/agents/{agent_id}/test-tools.
//
// The tools a test can reference for this agent, exactly what a conversation
// on its draft offers. Use these ids in a test's tool mocks, assertions and
// `referenced_tool`, including integration tools such as
// `google_calendar:create_event` and the system tools the agent has turned on,
// such as `_end_call`. A system tool can be checked but never mocked.
func (s *AgentsTestsToolsService) List(ctx context.Context, agentID string, opts ...RequestOptions) (*Page[AgentTestTool], error) {
	return list[AgentTestTool](ctx, s.client, &operation{
		method:     "GET",
		path:       "/v1/agent/agents/{agent_id}/test-tools",
		pathParams: []string{agentID},
		retry:      retryRead,
	}, "tools", opts)
}
