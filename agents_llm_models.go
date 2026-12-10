// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsLLMModelsService is client.Agents.LLMModels.
type AgentsLLMModelsService struct {
	client *Client
}

func newAgentsLLMModelsService(c *Client) *AgentsLLMModelsService {
	return &AgentsLLMModelsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsLLMModelsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsLLMModelsService", s.client)
}

// List sends GET /v1/agent/llm-models.
//
// List the LLMs your team can set as `llm.model` on an agent's config, each
// with its token rates and a reference latency. The rates are set by the LLM
// providers and change when a provider changes its pricing. The response
// carries the rates in force now.
func (s *AgentsLLMModelsService) List(ctx context.Context, opts ...RequestOptions) (*Page[LLMModel], error) {
	return list[LLMModel](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/llm-models",
		retry:  retryRead,
	}, "llm_models", opts)
}
