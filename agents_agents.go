// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
)

// AgentsService is the Agent API: client.Agents.
type AgentsService struct {
	client   *Client
	Sessions *AgentsSessionsService
}

func newAgentsService(c *Client) *AgentsService {
	return &AgentsService{
		client:   c,
		Sessions: newAgentsSessionsService(c),
	}
}

// List sends GET /v1/agent/agents.
//
// List your team's agents, newest first. Paginate with `cursor` (follow
// `next_cursor` while `has_more` is true) or with `page` for offset pagination
// with a `total` count — the two are mutually exclusive.
func (s *AgentsService) List(ctx context.Context, params *AgentsListParams, opts ...RequestOptions) (*Page[Agent], error) {
	return list[Agent](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/agents",
		params: params,
		retry:  retryRead,
	}, "agents", opts)
}

// Create sends POST /v1/agent/agents.
//
// Create an agent, optionally with its full initial configuration inline — one
// call provisions a ready-to-publish agent. The agent starts as a draft:
// publish it before creating sessions with it.
//
// Send `template` to start from a published template (see `GET
// /v1/agent/templates`). The config is laid in this order, each layer over the
// one before it, the way `PATCH /v1/agent/agents/{agent_id}/config` applies a
// body: the platform defaults, the template's config in `template.language`
// (`en` when omitted), then the `config` of this request. A setting you send
// in `config` replaces the template's setting; a list replaces the whole list;
// `variables.defaults` replaces the whole map; the objects `llm.custom`,
// `llm.fallback` and `webhooks.conversation_init` are replaced whole. The
// values in `template.fields` are then written into `variables.defaults` one
// key at a time, over any default of the same name; an optional field you
// leave out is written as an empty string, so its `{{placeholder}}` renders as
// empty text instead of being read out as written. The result goes through the
// same checks as a `config` sent without a template, before anything is
// created. The agent records the template's key and current version, which
// every read of the agent returns as `template`.
//
// A create that fails leaves no agent behind. Errors: 422 when the template
// does not exist or is not published, has no content in the language (the
// message lists the languages it has), when `fields` has a key the template
// does not declare or leaves a required field out or blank, and when the laid
// config is not valid. 409 when `template.version` is sent and is not the
// template's current version (the message has the current one); only the
// latest version is supported for now, and earlier versions will be supported
// later.
//
// The console adds a few rules of its own when it creates an agent from a
// template: it sets `voice.speaking_language` and the summary language to the
// conversation language, switches `voice.engine` to `fish_tts` for a language
// Live 3 does not support, picks a voice for the language when the template
// names none, sets `first_message_mode` to `fixed` when there is a first
// message and no mode, and fills in `company_name`-like fields. This endpoint
// does not: write what you want in `config`. For example, a template used in
// `zh` without `voice.speaking_language` set in `config` makes an agent that
// listens and speaks in the default `en`. The template's test cases are not
// created either; take them from the template and create them with `POST
// /v1/agent/tests`.
func (s *AgentsService) Create(ctx context.Context, params *AgentCreatePayload, opts ...RequestOptions) (*Agent, error) {
	var out Agent
	if err := s.client.send(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/agents",
		params: params,
		body:   "json",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get sends GET /v1/agent/agents/{agent_id}.
//
// Fetch one agent's profile fields. The draft configuration lives at `GET
// /v1/agent/agents/{agent_id}/config`.
func (s *AgentsService) Get(ctx context.Context, agentID string, opts ...RequestOptions) (*Agent, error) {
	var out Agent
	if err := s.client.send(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/agents/{agent_id}",
		pathParams: []string{agentID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PATCH /v1/agent/agents/{agent_id}.
//
// Update agent-level fields (name, description, status, public access and
// session-override policy). Omitted fields keep their value. Conversation
// behavior — voice, prompt, recording and the rest — is draft configuration:
// use `PATCH /v1/agent/agents/{agent_id}/config`.
func (s *AgentsService) Update(ctx context.Context, agentID string, params *AgentUpdatePayload, opts ...RequestOptions) (*Agent, error) {
	var out Agent
	if err := s.client.send(ctx, &operation{
		method:     "PATCH",
		path:       "/v1/agent/agents/{agent_id}",
		pathParams: []string{agentID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/agents/{agent_id}.
//
// Delete an agent together with its configuration and version history.
// Existing session records are retained.
func (s *AgentsService) Delete(ctx context.Context, agentID string, opts ...RequestOptions) error {
	return s.client.send(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/agents/{agent_id}",
		pathParams: []string{agentID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}

// Publish sends POST /v1/agent/agents/{agent_id}/publish.
//
// Freeze the current draft into an immutable version and make it the live
// configuration for new sessions. Each new version gets the next
// version_number. If the draft already matches the live version, no version is
// created and the live version comes back with `created: false`. A publish
// that creates a version is recorded, see List Deployments.
//
// The response describes what was published: - `version_number` and
// `config_hash` identify the version. - `config` is the configuration exactly
// as published. Check your read-back against it, not against the request you
// sent. - `created` tells whether this call made a new version.
//
// Publishing copies the draft as it is stored. It does not change any field.
// Writes do normalize some values, see Update Draft Config.
//
// The body is optional: - `expected_config_hash` publishes only while the
// draft still has that config_hash. Take it from Get Draft Config or Update
// Draft Config. On a mismatch the call returns 409 with `reason:
// "draft_changed"` and the draft's current `config_hash`. Nothing is written.
// - `config` applies draft changes first, in the same shape as Update Draft
// Config. The changes and the publish are one atomic step. If either fails,
// the draft stays as it was. - With both, `expected_config_hash` is checked
// against the draft before `config` is applied. - `version_title` and
// `version_description` label a new version.
func (s *AgentsService) Publish(ctx context.Context, agentID string, params *AgentsPublishParams, opts ...RequestOptions) (*AgentPublishResult, error) {
	var out AgentPublishResult
	if err := s.client.send(ctx, &operation{
		method:     "POST",
		path:       "/v1/agent/agents/{agent_id}/publish",
		pathParams: []string{agentID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
