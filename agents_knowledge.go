// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"fmt"
)

// AgentsKnowledgeService is client.Agents.Knowledge.
type AgentsKnowledgeService struct {
	client  *Client
	Sources *AgentsKnowledgeSourcesService
	Folders *AgentsKnowledgeFoldersService
}

func newAgentsKnowledgeService(c *Client) *AgentsKnowledgeService {
	return &AgentsKnowledgeService{
		client:  c,
		Sources: newAgentsKnowledgeSourcesService(c),
		Folders: newAgentsKnowledgeFoldersService(c),
	}
}

// Format prints the service without the client's API key.
func (s AgentsKnowledgeService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsKnowledgeService", s.client)
}
