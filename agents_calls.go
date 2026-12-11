// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsCallsService is client.Agents.Calls.
type AgentsCallsService struct {
	client *Client
}

func newAgentsCallsService(c *Client) *AgentsCallsService {
	return &AgentsCallsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsCallsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsCallsService", s.client)
}

// Create sends POST /v1/agent/phone-calls.
//
// Place an outbound call from one of your phone numbers. Platform numbers dial
// US, Canada or Japan destinations, and a domestic trunk 0 after +81 (e.g.
// +81080...) is accepted and normalized to E.164 (+8180...). Imported SIP
// numbers dial through their own termination and may attach custom INVITE
// headers with `sip_headers`. Returns immediately with the session queued for
// dialing. Subscribe to the `phone_call.dial_finished` webhook or poll `GET
// /v1/agent/sessions/{session_id}` for the dial outcome and the leg's
// `sip_call_id`. Ringing is never billed: metering starts when the callee
// answers.
//
// Errors carry a machine-readable `reason` (e.g. `destination_not_allowed`,
// `insufficient_credit`, `concurrency_limit_exceeded`).
func (s *AgentsCallsService) Create(ctx context.Context, params *PhoneCallCreatePayload, opts ...RequestOptions) (*PhoneCall, error) {
	var out PhoneCall
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/phone-calls",
		params: params,
		body:   "json",
		retry:  retryIdempotency,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
