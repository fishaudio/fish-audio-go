// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsTemplatesService is client.Agents.Templates.
type AgentsTemplatesService struct {
	client *Client
}

func newAgentsTemplatesService(c *Client) *AgentsTemplatesService {
	return &AgentsTemplatesService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsTemplatesService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsTemplatesService", s.client)
}

// List sends GET /v1/agent/templates.
//
// List the agent templates the platform has published, ordered by their
// position in the console's gallery, then by key. Templates are the same for
// every team. Each carries its name, description and tags in every UI language
// it has, and the conversation languages it has content in. Read one with `GET
// /v1/agent/templates/{key}` for the rest.
//
// Unlike the other lists, this one is not paginated: the templates are a small
// set the platform maintains, and the response has no cursor. Every published
// template is in `templates`.
func (s *AgentsTemplatesService) List(ctx context.Context, opts ...RequestOptions) (*Page[AgentTemplateSummary], error) {
	return list[AgentTemplateSummary](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/templates",
		retry:  retryRead,
	}, "templates", opts)
}

// Get sends GET /v1/agent/templates/{key}.
//
// Read one published agent template in full: the fields to fill in, its text
// in every UI language it has, and for each conversation language the agent
// config and the simulation tests an agent made from it has. Nothing is chosen
// for the caller, no language is asked for.
//
// Each `config` is in the shape of the body of `PATCH
// /v1/agent/agents/{agent_id}/config` and holds only the settings the template
// sets. Settings that request does not take are not in it. A key that is not a
// template, or not published, is a 404.
func (s *AgentsTemplatesService) Get(ctx context.Context, key string, opts ...RequestOptions) (*AgentTemplate, error) {
	var out AgentTemplate
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/templates/{key}",
		pathParams: []string{key},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
