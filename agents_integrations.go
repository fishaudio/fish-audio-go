// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"fmt"
)

// AgentsIntegrationsService is client.Agents.Integrations.
type AgentsIntegrationsService struct {
	client      *Client
	Providers   *AgentsIntegrationsProvidersService
	Connections *AgentsIntegrationsConnectionsService
}

func newAgentsIntegrationsService(c *Client) *AgentsIntegrationsService {
	return &AgentsIntegrationsService{
		client:      c,
		Providers:   newAgentsIntegrationsProvidersService(c),
		Connections: newAgentsIntegrationsConnectionsService(c),
	}
}

// Format prints the service without the client's API key.
func (s AgentsIntegrationsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsIntegrationsService", s.client)
}
