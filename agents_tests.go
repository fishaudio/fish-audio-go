// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsTestsService is client.Agents.Tests.
type AgentsTestsService struct {
	client   *Client
	Settings *AgentsTestsSettingsService
	Folders  *AgentsTestsFoldersService
	Batches  *AgentsTestsBatchesService
	Tools    *AgentsTestsToolsService
	Runs     *AgentsTestsRunsService
}

func newAgentsTestsService(c *Client) *AgentsTestsService {
	return &AgentsTestsService{
		client:   c,
		Settings: newAgentsTestsSettingsService(c),
		Folders:  newAgentsTestsFoldersService(c),
		Batches:  newAgentsTestsBatchesService(c),
		Tools:    newAgentsTestsToolsService(c),
		Runs:     newAgentsTestsRunsService(c),
	}
}

// Format prints the service without the client's API key.
func (s AgentsTestsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsTestsService", s.client)
}

// List sends GET /v1/agent/tests.
//
// List your team's tests, newest first. Filter with `agent_id` to see the
// tests attached to one agent, and with `folder_id` to see the tests in one
// test folder. Tests outside any folder have a null `folder_id`. Paginate with
// `cursor` (follow `next_cursor` while `has_more` is true) or with `page` for
// offset pagination with a `total` count. The two are mutually exclusive.
func (s *AgentsTestsService) List(ctx context.Context, params *TestsListParams, opts ...RequestOptions) (*Page[AgentTestSummary], error) {
	return list[AgentTestSummary](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/tests",
		params: params,
		retry:  retryRead,
	}, "tests", opts)
}

// Create sends POST /v1/agent/tests.
//
// Create a test: `next_reply` judges the agent's next reply against an
// expectation, `tool` checks the tool the agent calls next, and `simulation`
// lets a simulated user hold a whole conversation that is scored against
// success conditions. Pass `agent_ids` to attach the test right away.
// `channel` sets the channel a `next_reply` or `tool` test plays.
//
// The body of `GET /v1/agent/tests/{test_id}` posts back as is, so tests can
// be exported and imported. Tool references use your workspace's tool ids
// (list them with `GET /v1/agent/agents/{agent_id}/test-tools`), so an export
// imports cleanly within the same team and needs its tool ids remapped
// elsewhere. System tools go by their tool name, the same in every team.
// `folder_id` puts the test in a test folder of the workspace it is created
// in. An id that is no folder there, as in an export from another team, is
// ignored and the test is created outside any folder.
func (s *AgentsTestsService) Create(ctx context.Context, params *AgentTestCreatePayload, opts ...RequestOptions) (*AgentTest, error) {
	var out AgentTest
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/tests",
		params: params,
		body:   "json",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get sends GET /v1/agent/tests/{test_id}.
//
// Fetch one test's full definition. The body is also the export format: post
// it to `POST /v1/agent/tests` to create a copy.
func (s *AgentsTestsService) Get(ctx context.Context, testID string, opts ...RequestOptions) (*AgentTest, error) {
	var out AgentTest
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/tests/{test_id}",
		pathParams: []string{testID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PATCH /v1/agent/tests/{test_id}.
//
// Patch test fields. Omitted fields keep their value and null is rejected,
// except `referenced_tool: null`, which turns a `tool` test into a check that
// the agent calls no tool at all, and `folder_id: null`, which takes the test
// out of its folder. A request that only sends `folder_id` moves the test and
// leaves its `updated_at`. Attach and detach agents with `PUT` and `DELETE
// /v1/agent/agents/{agent_id}/tests/{test_id}`.
func (s *AgentsTestsService) Update(ctx context.Context, testID string, params *AgentTestUpdatePayload, opts ...RequestOptions) (*AgentTest, error) {
	var out AgentTest
	if err := s.client.sendOp(ctx, &operation{
		method:     "PATCH",
		path:       "/v1/agent/tests/{test_id}",
		pathParams: []string{testID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/tests/{test_id}.
//
// Delete a test and detach it from every agent. Its past runs stay readable.
func (s *AgentsTestsService) Delete(ctx context.Context, testID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/tests/{test_id}",
		pathParams: []string{testID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}

// Attach sends PUT /v1/agent/agents/{agent_id}/tests/{test_id}.
//
// Attach a test to an agent so the agent's test runs include it. Attaching an
// attached test does nothing. The agent and the test must be in the same
// workspace.
func (s *AgentsTestsService) Attach(ctx context.Context, agentID string, testID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "PUT",
		path:       "/v1/agent/agents/{agent_id}/tests/{test_id}",
		pathParams: []string{agentID, testID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}

// Detach sends DELETE /v1/agent/agents/{agent_id}/tests/{test_id}.
//
// Detach a test from an agent. The test itself stays in your library.
// Detaching a test that is not attached does nothing.
func (s *AgentsTestsService) Detach(ctx context.Context, agentID string, testID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/agents/{agent_id}/tests/{test_id}",
		pathParams: []string{agentID, testID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}
