// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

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
