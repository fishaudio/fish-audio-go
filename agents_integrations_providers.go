// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsIntegrationsProvidersService is client.Agents.Integrations.Providers.
type AgentsIntegrationsProvidersService struct {
	client *Client
}

func newAgentsIntegrationsProvidersService(c *Client) *AgentsIntegrationsProvidersService {
	return &AgentsIntegrationsProvidersService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsIntegrationsProvidersService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsIntegrationsProvidersService", s.client)
}

// List sends GET /v1/agent/integration-providers.
//
// List the third-party providers an agent can connect to: how each one
// authenticates, what the token form asks for, the tools it adds to an agent
// and the options it offers. A provider with a credential takes a pasted
// token; one without it connects in the dashboard, through OAuth or, for a
// remote MCP server (auth_kind mcp), by its address. An MCP server lists its
// own tools, so tools is empty for it here. The catalogue is short, so it
// comes back in one page: has_more is always false.
func (s *AgentsIntegrationsProvidersService) List(ctx context.Context, opts ...RequestOptions) (*Page[IntegrationProvider], error) {
	return list[IntegrationProvider](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/integration-providers",
		retry:  retryRead,
	}, "providers", opts)
}
