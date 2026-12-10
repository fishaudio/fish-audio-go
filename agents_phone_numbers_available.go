// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsPhoneNumbersAvailableService is client.Agents.PhoneNumbers.Available.
type AgentsPhoneNumbersAvailableService struct {
	client *Client
}

func newAgentsPhoneNumbersAvailableService(c *Client) *AgentsPhoneNumbersAvailableService {
	return &AgentsPhoneNumbersAvailableService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsPhoneNumbersAvailableService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsPhoneNumbersAvailableService", s.client)
}

// List sends GET /v1/agent/available-phone-numbers.
//
// Search the purchasable number inventory. Buy an entry with `POST
// /v1/agent/phone-numbers`; availability is not a reservation, so a listed
// number can still be claimed by someone else first.
func (s *AgentsPhoneNumbersAvailableService) List(ctx context.Context, params *PhoneNumbersAvailableListParams, opts ...RequestOptions) (*Page[map[string]any], error) {
	return list[map[string]any](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/available-phone-numbers",
		params: params,
		retry:  retryRead,
	}, "available_phone_numbers", opts)
}
