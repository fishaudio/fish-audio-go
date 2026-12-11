// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsTestsRunsService is client.Agents.Tests.Runs.
type AgentsTestsRunsService struct {
	client *Client
}

func newAgentsTestsRunsService(c *Client) *AgentsTestsRunsService {
	return &AgentsTestsRunsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsTestsRunsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsTestsRunsService", s.client)
}

// List sends GET /v1/agent/test-runs.
//
// Your team's test runs, newest first, filtered by agent, test, batch, status
// or test type. `status` takes one value, so `status=error` lists the runs
// that ended in an error and leaves out the `cancelled` ones. Items leave out
// the conversation and the judge's output. Fetch one run with `GET
// /v1/agent/test-runs/{run_id}` for those. Paginate with `cursor` (follow
// `next_cursor` while `has_more` is true) or with `page` for offset pagination
// with a `total` count. The two are mutually exclusive.
func (s *AgentsTestsRunsService) List(ctx context.Context, params *TestsRunsListParams, opts ...RequestOptions) (*Page[AgentTestRunSummary], error) {
	return list[AgentTestRunSummary](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/test-runs",
		params: params,
		retry:  retryRead,
	}, "runs", opts)
}

// Get sends GET /v1/agent/test-runs/{run_id}.
//
// Fetch one test run. Runs start `queued` and end `passed`, `failed`, `error`
// or `cancelled`. A simulation run takes minutes, so poll until it finishes. A
// `cancelled` run never started because its batch was cancelled first. It has
// no `started_at`, its `finished_at` is the time of the cancel, and it is not
// billed.
func (s *AgentsTestsRunsService) Get(ctx context.Context, runID string, opts ...RequestOptions) (*AgentTestRun, error) {
	var out AgentTestRun
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/test-runs/{run_id}",
		pathParams: []string{runID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
