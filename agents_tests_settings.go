// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsTestsSettingsService is client.Agents.Tests.Settings.
type AgentsTestsSettingsService struct {
	client *Client
}

func newAgentsTestsSettingsService(c *Client) *AgentsTestsSettingsService {
	return &AgentsTestsSettingsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsTestsSettingsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsTestsSettingsService", s.client)
}

// Get sends GET /v1/agent/test-settings.
//
// Get the Tests settings of a workspace, the defaults every test in it uses
// unless the test sets its own. `judge` judges the Single Turn and Simulation
// tests without a `judge` of their own.
func (s *AgentsTestsSettingsService) Get(ctx context.Context, params *TestsSettingsGetParams, opts ...RequestOptions) (*AgentTestSettings, error) {
	var out AgentTestSettings
	if err := s.client.sendOp(ctx, &operation{
		method: "GET",
		path:   "/v1/agent/test-settings",
		params: params,
		retry:  retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PATCH /v1/agent/test-settings.
//
// Change the Tests settings of a workspace. Only the fields you send change. A
// test run picks its judge when it starts, so runs already started keep the
// judge they started with.
func (s *AgentsTestsSettingsService) Update(ctx context.Context, params *TestsSettingsUpdateParams, opts ...RequestOptions) (*AgentTestSettings, error) {
	var out AgentTestSettings
	if err := s.client.sendOp(ctx, &operation{
		method: "PATCH",
		path:   "/v1/agent/test-settings",
		params: params,
		body:   "json",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
