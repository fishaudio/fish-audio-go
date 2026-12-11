// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsTestsBatchesService is client.Agents.Tests.Batches.
type AgentsTestsBatchesService struct {
	client *Client
}

func newAgentsTestsBatchesService(c *Client) *AgentsTestsBatchesService {
	return &AgentsTestsBatchesService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsTestsBatchesService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsTestsBatchesService", s.client)
}

// List sends GET /v1/agent/agents/{agent_id}/test-batches.
//
// The agent's test batches, newest first, with their counts by run status.
// Batches are ordered by their newest run. Two batches whose runs were created
// at the same time can come in either order of their `created_at`, which is
// the time of a batch's first run. Paginate with `cursor`, following
// `next_cursor` while `has_more` is true.
func (s *AgentsTestsBatchesService) List(ctx context.Context, agentID string, params *TestsBatchesListParams, opts ...RequestOptions) (*Page[AgentTestBatchSummary], error) {
	return list[AgentTestBatchSummary](ctx, s.client, &operation{
		method:     "GET",
		path:       "/v1/agent/agents/{agent_id}/test-batches",
		pathParams: []string{agentID},
		params:     params,
		retry:      retryRead,
	}, "batches", opts)
}

// Create sends POST /v1/agent/agents/{agent_id}/tests/run.
//
// Start a batch that runs the agent's attached tests against its current
// draft, one run per test and repeat. Say which tests with one of `all`,
// `test_ids` and `folder_id`. `all` set to `true` runs every attached test,
// `test_ids` runs the listed tests, and `folder_id` runs the attached tests of
// one test folder. A request that names none of the three still runs every
// attached test. That form is deprecated, send `all` set to `true` instead.
// Which tests run is settled when the batch starts. A simulation test repeats
// `simulation.repeat_count` times, and a `repeat_count` in the body repeats
// every selected test that many times instead. A batch starts at most 1000
// runs. Runs are queued and finish in the background, simulations take
// minutes. Poll `GET
// /v1/agent/agents/{agent_id}/test-batches/{batch_id}?include_runs=false`
// until `completed` is true, then gate on the batch's counts. To require every
// run to pass, compare `passed` with `run_count`, or require `failed`,
// `errors` and `cancelled` all to be 0. A gate on `pass_rate`, which leaves
// out runs without a verdict, should also require `cancelled` to be 0. Stop a
// batch with `POST
// /v1/agent/agents/{agent_id}/test-batches/{batch_id}/cancel`. A `name` in the
// body names the batch in the run history, and `PATCH
// /v1/agent/agents/{agent_id}/test-batches/{batch_id}` changes it later.
//
// Each run that ends `passed` or `failed` is billed a platform fee per agent
// reply plus the LLM tokens it used. A `next_reply` or `tool` run is one
// reply, with the tokens of the agent and, on `next_reply`, of the judge. A
// simulation run bills every agent reply, with the tokens of the agent, the
// simulated user and the judge. `error` and `cancelled` runs are not billed. A
// batch returns 402 when the team has no available Agent credit and does not
// have an active, unsuspended contract or an Agent overdraft exemption. A
// `folder_id` that is not a folder, or that holds no test attached to the
// agent, is a 400.
func (s *AgentsTestsBatchesService) Create(ctx context.Context, agentID string, params *TestsBatchesCreateParams, opts ...RequestOptions) (*AgentTestBatch, error) {
	var out AgentTestBatch
	if err := s.client.sendOp(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/agents/{agent_id}/tests/run",
		pathParams: []string{agentID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get sends GET /v1/agent/agents/{agent_id}/test-batches/{batch_id}.
//
// One batch with its counts by run status and, unless `include_runs=false`,
// its runs in full. `status` is `running` until every run has finished, then
// `completed`. `run_count - queued - running` runs have finished so far. Once
// it is completed, list the runs that did not pass with `GET
// /v1/agent/test-runs?batch_id=<batch_id>` and `status=failed`, `status=error`
// or `status=cancelled`.
func (s *AgentsTestsBatchesService) Get(ctx context.Context, agentID string, batchID string, params *TestsBatchesGetParams, opts ...RequestOptions) (*AgentTestBatch, error) {
	var out AgentTestBatch
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/agents/{agent_id}/test-batches/{batch_id}",
		pathParams: []string{agentID, batchID},
		params:     params,
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PATCH /v1/agent/agents/{agent_id}/test-batches/{batch_id}.
//
// Name a batch, rename it, or remove its name with `name` set to null. The
// name is what the run history shows for the batch. Two batches can have the
// same name. A batch can be renamed while it runs and after it has completed,
// and a rename changes no run, no count and no charge. The answer is the batch
// with its current counts and an empty `runs`.
func (s *AgentsTestsBatchesService) Update(ctx context.Context, agentID string, batchID string, params *AgentTestBatchUpdatePayload, opts ...RequestOptions) (*AgentTestBatch, error) {
	var out AgentTestBatch
	if err := s.client.sendOp(ctx, &operation{
		method:     "PATCH",
		path:       "/v1/agent/agents/{agent_id}/test-batches/{batch_id}",
		pathParams: []string{agentID, batchID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Cancel sends POST
// /v1/agent/agents/{agent_id}/test-batches/{batch_id}/cancel.
//
// Cancel the runs of a batch that have not started. Send no body. Runs in
// status `queued` end as `cancelled`, with the time of the cancel as their
// `finished_at`, and are not billed. Runs in progress are not interrupted.
// They finish with their result and are billed, and the batch turns
// `completed` once they have. The answer is the batch with its counts after
// the cancel and an empty `runs`. Cancelling a batch that has completed, or
// that has no queued run left, changes nothing and answers 200.
//
// Cancelled runs are counted in the batch's `cancelled`, not in `errors`, so a
// gate on a batch's counts has to look at `cancelled` as well. A batch that
// was cancelled before anything failed has `failed` and `errors` both 0.
func (s *AgentsTestsBatchesService) Cancel(ctx context.Context, agentID string, batchID string, opts ...RequestOptions) (*AgentTestBatch, error) {
	var out AgentTestBatch
	if err := s.client.sendOp(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/agents/{agent_id}/test-batches/{batch_id}/cancel",
		pathParams: []string{agentID, batchID},
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
