// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsWhatsappAccountsService is client.Agents.WhatsappAccounts.
type AgentsWhatsappAccountsService struct {
	client *Client
}

func newAgentsWhatsappAccountsService(c *Client) *AgentsWhatsappAccountsService {
	return &AgentsWhatsappAccountsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsWhatsappAccountsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsWhatsappAccountsService", s.client)
}

// List sends GET /v1/agent/whatsapp-accounts.
//
// The WhatsApp accounts of your team across all its workspaces, newest first,
// each with its connected numbers. Disconnected accounts are not listed. The
// list is not paginated. `webhook_callback_url` is repeated at the top level
// and on every account.
func (s *AgentsWhatsappAccountsService) List(ctx context.Context, opts ...RequestOptions) (*Page[WhatsAppAccount], error) {
	return list[WhatsAppAccount](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/whatsapp-accounts",
		retry:  retryRead,
	}, "accounts", opts)
}

// Create sends POST /v1/agent/whatsapp-accounts.
//
// Connect one WhatsApp Business number through your own Meta app. The number
// and its account are created in your default workspace, and any `agent_id`
// you bind must live there too. Fish checks that the access token belongs to
// your app and carries both WhatsApp permissions, reads the number from Meta,
// subscribes your app to the WABA's webhooks and turns calling on. If Meta
// refuses to turn calling on (for example before Business Verification), the
// number is still connected with `calling_enabled: false` and the reason in
// its `status_detail`. A second number of the same WABA joins the existing
// account and replaces its stored credentials with the ones you send.
//
// The response is the account with its numbers. To finish, enter its
// `webhook_callback_url` and `webhook_verify_token` in your Meta app's
// WhatsApp webhook settings; once Meta has verified them,
// `webhook_verified_at` becomes non-null (poll `GET
// /v1/agent/whatsapp-accounts/{account_id}`). `app_secret` and `access_token`
// are write-only and never returned.
//
// Errors: 422 when the credentials are wrong (the app secret, a token that
// belongs to another app, a missing WhatsApp permission or an expired token;
// the message carries Meta's reason, never the token); 409 when the number is
// already connected to the platform or the WABA is connected in another
// workspace; 403 with `reason: phone_number_limit_reached` when your team
// holds as many numbers as it may; 404 when `agent_id` is not an agent of your
// default workspace; 502 when Meta cannot be reached, times out or fails (also
// while it checks your credentials, so nothing is known about them: retry
// later), or refuses a later step; 503 when this deployment cannot store
// credentials. Nothing is stored on any of them.
func (s *AgentsWhatsappAccountsService) Create(ctx context.Context, params *WhatsAppAccountConnectPayload, opts ...RequestOptions) (*WhatsAppAccount, error) {
	var out WhatsAppAccount
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/whatsapp-accounts",
		params: params,
		body:   "json",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get sends GET /v1/agent/whatsapp-accounts/{account_id}.
//
// Fetch one WhatsApp account with its connected numbers. Poll it after
// connecting to watch `webhook_verified_at`: it turns from `null` to a
// timestamp once Meta has verified the callback URL and verify token you
// entered in your Meta app's webhook settings. 404 for an account that does
// not exist, belongs to another team, or was disconnected.
func (s *AgentsWhatsappAccountsService) Get(ctx context.Context, accountID string, opts ...RequestOptions) (*WhatsAppAccount, error) {
	var out WhatsAppAccount
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/whatsapp-accounts/{account_id}",
		pathParams: []string{accountID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/whatsapp-accounts/{account_id}.
//
// Disconnect a WhatsApp account: every number under it is released at once and
// the account is revoked (its WABA subscription is cancelled and both stored
// secrets are erased). This cannot be undone: to use the numbers again,
// connect them anew. The account and its numbers disappear from this API
// immediately. 404 for an account that does not exist, belongs to another
// team, or was already disconnected.
func (s *AgentsWhatsappAccountsService) Delete(ctx context.Context, accountID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/whatsapp-accounts/{account_id}",
		pathParams: []string{accountID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}
