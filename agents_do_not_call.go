// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsDoNotCallService is client.Agents.DoNotCall.
type AgentsDoNotCallService struct {
	client *Client
}

func newAgentsDoNotCallService(c *Client) *AgentsDoNotCallService {
	return &AgentsDoNotCallService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsDoNotCallService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsDoNotCallService", s.client)
}

// List sends GET /v1/agent/do-not-call.
//
// The numbers a workspace's outbound calls never dial, newest first. A number
// gets on the list when the person asks not to be called again during an
// outbound call, or when you add it.
func (s *AgentsDoNotCallService) List(ctx context.Context, params *DoNotCallListParams, opts ...RequestOptions) (*Page[DoNotCallEntry], error) {
	return list[DoNotCallEntry](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/do-not-call",
		params: params,
		retry:  retryRead,
	}, "entries", opts)
}

// Add sends POST /v1/agent/do-not-call.
//
// Put up to 10,000 numbers on the list. Outbound calls from the workspace to a
// listed number are refused with the reason do_not_call. Numbers already on
// the list are left as they are, a number sent twice counts once, and values
// that are not numbers in E.164 come back in invalid while the rest are added.
func (s *AgentsDoNotCallService) Add(ctx context.Context, params *DoNotCallAddParams, opts ...RequestOptions) (*DoNotCallAddResult, error) {
	var out DoNotCallAddResult
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/do-not-call",
		params: params,
		body:   "json",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Remove sends POST /v1/agent/do-not-call/remove.
//
// Take up to 10,000 numbers off the list by number. They can be called again.
func (s *AgentsDoNotCallService) Remove(ctx context.Context, params *DoNotCallRemoveParams, opts ...RequestOptions) (*DoNotCallRemoveResult, error) {
	var out DoNotCallRemoveResult
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/do-not-call/remove",
		params: params,
		body:   "json",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/do-not-call/{entry_id}.
//
// Take one entry off the list. Its number can be called again.
func (s *AgentsDoNotCallService) Delete(ctx context.Context, entryID string, params *DoNotCallDeleteParams, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/do-not-call/{entry_id}",
		pathParams: []string{entryID},
		params:     params,
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}
