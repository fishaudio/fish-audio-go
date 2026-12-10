// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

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
