// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
	"time"
)

// AgentsToolsService is client.Agents.Tools.
type AgentsToolsService struct {
	client *Client
}

func newAgentsToolsService(c *Client) *AgentsToolsService {
	return &AgentsToolsService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsToolsService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsToolsService", s.client)
}

// List sends GET /v1/agent/tools.
//
// List your team's tools, newest first. Filter with `agent_id` to see one
// agent's attached tools. Paginate with `cursor` (follow `next_cursor` while
// `has_more` is true) or with `page` for offset pagination with a `total`
// count — the two are mutually exclusive.
func (s *AgentsToolsService) List(ctx context.Context, params *ToolsListParams, opts ...RequestOptions) (*Page[AgentToolSummary], error) {
	return list[AgentToolSummary](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/tools",
		params: params,
		retry:  retryRead,
	}, "tools", opts)
}

// Create sends POST /v1/agent/tools.
//
// Create a workspace tool. `tool_type: webhook` calls your HTTP endpoint
// during conversations; `tool_type: client` is executed by your own frontend
// through the SDK (no URL). Describe the call with `parameters` (a JSON Schema
// object, checked at call time under `parameter_mode: strict`) or the older
// `arguments` list (every argument a required string, unchecked). Attach it to
// agents via the agent config's `tools.tool_ids`. Credential headers
// (authorization_bearer / authorization_basic, and custom headers whose name
// looks like a credential, such as `X-Api-Key` or `X-Webhook-Token`) are
// write-only and read back as `has_secret`.
//
// Only what `body_template`, `url` and `headers` reference is sent to the
// endpoint. A non-GET tool with no `body_template` sends no body, so its
// parameters are lost unless the URL or headers use them; the response then
// lists them under `warnings` (as do Get Tool and Update Tool). The tool is
// still saved.
func (s *AgentsToolsService) Create(ctx context.Context, params *AgentToolCreatePayload, opts ...RequestOptions) (*AgentTool, error) {
	var out AgentTool
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/tools",
		params: params,
		body:   "json",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get sends GET /v1/agent/tools/{tool_id}.
//
// Fetch one tool's full definition. Credential header values are never
// returned — each credential header (including a custom header whose name
// looks like a credential) reports `has_secret` instead.
func (s *AgentsToolsService) Get(ctx context.Context, toolID string, opts ...RequestOptions) (*AgentTool, error) {
	var out AgentTool
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/tools/{tool_id}",
		pathParams: []string{toolID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PATCH /v1/agent/tools/{tool_id}.
//
// Patch tool fields; omitted fields keep their value (null is rejected — send
// an empty string to clear a text field). `headers` replaces the header list
// wholesale, and a header left out is deleted. To change one header, take the
// `headers` that Get Tool returned, change that one and send the whole list
// back: write-only headers (credentials) come back with `value: null`, and
// sending that null keeps the stored value, matched by name (case-insensitive)
// and kind. To replace a credential give its new value; to clear it send an
// empty string. Sending null for a header with no stored value of that name
// and kind returns 422, as does null on a header that is not write-only.
// Attached agents' drafts pick up the change immediately; published versions
// stay frozen until re-published, except for credential values: a new
// authorization_bearer / authorization_basic value reaches published versions
// at their next session, as long as the header keeps its name and kind. Calls
// already in progress keep the value they started with.
func (s *AgentsToolsService) Update(ctx context.Context, toolID string, params *AgentToolUpdatePayload, opts ...RequestOptions) (*AgentTool, error) {
	var out AgentTool
	if err := s.client.sendOp(ctx, &operation{
		method:     "PATCH",
		path:       "/v1/agent/tools/{tool_id}",
		pathParams: []string{toolID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/tools/{tool_id}.
//
// Delete a tool. Returns 409 while any agent's draft configuration still
// references it — check `GET /v1/agent/tools/{tool_id}/agents` and detach it
// via the agent config first, so a delete can never silently change agent
// behavior.
func (s *AgentsToolsService) Delete(ctx context.Context, toolID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/tools/{tool_id}",
		pathParams: []string{toolID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}

// Test sends POST /v1/agent/tools/{tool_id}/test.
//
// Call a webhook tool's endpoint once, the way an agent would during a
// conversation: the stored method, URL, headers (credentials included), body
// template and request signing are applied to `arguments`, and the response
// comes back in the result. `{{name}}` placeholders in the URL are filled in
// from `arguments` too, with each value URI-encoded as in JavaScript's
// `encodeURIComponent`; a placeholder with no value becomes empty. The URL is
// checked again after that, so a host that is not allowed returns 400. **This
// is a real request to your endpoint and can have side effects**, such as
// creating a record.
//
// The body is optional; leaving it out is the same as sending `{}`. Unknown
// request fields return 422. Client tools have no server-side request and
// return 400, as does a URL or host that is not allowed or a header that does
// not render to a valid value.
//
// A failure to reach your endpoint is not an HTTP error: the call returns 200
// and `error` says what went wrong.
//
// Each team can make 30 of these calls per minute; the 31st within the same
// minute returns 429 and the count starts again the next minute.
func (s *AgentsToolsService) Test(ctx context.Context, toolID string, params *ToolsTestParams, opts ...RequestOptions) (*AgentToolTestResult, error) {
	var out AgentToolTestResult
	if err := s.client.sendOp(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/tools/{tool_id}/test",
		pathParams: []string{toolID},
		params:     params,
		body:       "json",
		retry:      retryNever,
		timeout:    330 * time.Second,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSigningSecret sends DELETE /v1/agent/tools/{tool_id}/signing-secret.
//
// Stop signing this tool's requests and delete its secrets.
func (s *AgentsToolsService) DeleteSigningSecret(ctx context.Context, toolID string, opts ...RequestOptions) (*AgentWebhookToolSigningStatus, error) {
	var out AgentWebhookToolSigningStatus
	if err := s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/tools/{tool_id}/signing-secret",
		pathParams: []string{toolID},
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RotateSigningSecret sends POST
// /v1/agent/tools/{tool_id}/signing-secret/rotate.
//
// Turn on request signing for a webhook tool, or replace its secret. The
// response returns the new secret once. The replaced secret keeps signing next
// to the new one for `previous_secret_expires_in_seconds` (default 24 hours),
// so you can deploy the new secret without dropping a request. Returns 409
// while a previous secret is still active: revoke it first. The change reaches
// every agent using the tool at its next session, published versions included.
//
// Signed requests carry `X-Fish-Webhook-Signature: t=<unix>,v1=<hex>`, the
// same header and scheme as post-call webhooks. Each `v1` is the hex
// HMAC-SHA256 of `{t}.{body}` with one secret, where `body` is the exact
// request body (empty for GET). Check every `v1` entry: during a rotation
// window there are two, the new secret's first. Reject a request whose `t` is
// more than 5 minutes off your clock.
func (s *AgentsToolsService) RotateSigningSecret(ctx context.Context, toolID string, params *AgentWebhookToolSigningSecretRotatePayload, opts ...RequestOptions) (*AgentToolSigningSecret, error) {
	var out AgentToolSigningSecret
	if err := s.client.sendOp(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/tools/{tool_id}/signing-secret/rotate",
		pathParams: []string{toolID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeletePreviousSigningSecret sends DELETE
// /v1/agent/tools/{tool_id}/signing-secret/previous.
//
// End a rotation window now. Only the current secret signs from the next
// session on.
func (s *AgentsToolsService) DeletePreviousSigningSecret(ctx context.Context, toolID string, opts ...RequestOptions) (*AgentWebhookToolSigningStatus, error) {
	var out AgentWebhookToolSigningStatus
	if err := s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/tools/{tool_id}/signing-secret/previous",
		pathParams: []string{toolID},
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListAgents sends GET /v1/agent/tools/{tool_id}/agents.
//
// Every agent whose draft configuration references this tool — the pre-flight
// check before a delete. Published versions keep executing their frozen tool
// snapshot, so only draft references block deletion.
func (s *AgentsToolsService) ListAgents(ctx context.Context, toolID string, opts ...RequestOptions) (*Page[DependentAgent], error) {
	return list[DependentAgent](ctx, s.client, &operation{
		method:     "GET",
		path:       "/v1/agent/tools/{tool_id}/agents",
		pathParams: []string{toolID},
		retry:      retryRead,
	}, "agents", opts)
}
