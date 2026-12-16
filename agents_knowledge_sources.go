// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsKnowledgeSourcesService is client.Agents.Knowledge.Sources.
type AgentsKnowledgeSourcesService struct {
	client *Client
}

func newAgentsKnowledgeSourcesService(c *Client) *AgentsKnowledgeSourcesService {
	return &AgentsKnowledgeSourcesService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsKnowledgeSourcesService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsKnowledgeSourcesService", s.client)
}

// List sends GET /v1/agent/knowledge-sources.
//
// List your team's knowledge sources, newest first: the shared ones and the
// private ones that belong to a single agent, with no field telling them
// apart. Paginate with cursor (follow next_cursor while has_more is true) or
// with page for offset pagination with a total count — the two are mutually
// exclusive. Filter by folder with folder_id=<id>, which lists shared sources
// only (private ones are never in a folder); with folder_id=root or no
// folder_id you get every source, and the ones outside any folder have a null
// folder_id.
func (s *AgentsKnowledgeSourcesService) List(ctx context.Context, params *KnowledgeSourcesListParams, opts ...RequestOptions) (*Page[KnowledgeSourceSummary], error) {
	return list[KnowledgeSourceSummary](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/knowledge-sources",
		params: params,
		retry:  retryRead,
	}, "knowledge_sources", opts)
}

// Create sends POST /v1/agent/knowledge-sources.
//
// Upload a plain-text or Markdown file (UTF-8, up to 1 MB) as a knowledge
// source. Send multipart/form-data with the file in source; name defaults to
// the file name.
//
// Without agent_id it creates a shared knowledge source: send folder_id to put
// it in a knowledge folder (otherwise it is created outside any folder;
// folder_id=root says so explicitly), and attach it to agents via the agent
// config's knowledge_base.knowledge_source_ids.
//
// With agent_id it creates a private knowledge source of that agent and mounts
// it on the agent's draft, so there is nothing to attach afterwards; publish
// the agent to put it live. Private sources cannot go in a folder. Omit
// folder_id, pass root, or pass an empty string.
func (s *AgentsKnowledgeSourcesService) Create(ctx context.Context, params *KnowledgeSourcesCreateParams, opts ...RequestOptions) (*KnowledgeSource, error) {
	var out KnowledgeSource
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/knowledge-sources",
		params: params,
		body:   "multipart",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get sends GET /v1/agent/knowledge-sources/{source_id}.
//
// Fetch the full text and current revision number of a knowledge source. Use
// the source ID from the agent's config for both shared and private sources.
// If the source has been deleted (archived), the request returns 404.
func (s *AgentsKnowledgeSourcesService) Get(ctx context.Context, sourceID string, opts ...RequestOptions) (*KnowledgeSource, error) {
	var out KnowledgeSource
	if err := s.client.sendOp(ctx, &operation{
		method:     "GET",
		path:       "/v1/agent/knowledge-sources/{source_id}",
		pathParams: []string{sourceID},
		retry:      retryRead,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PATCH /v1/agent/knowledge-sources/{source_id}.
//
// Rename the source and/or replace its content by uploading a new file in
// source (multipart). Replacing content increments revision_number while the
// id stays stable, and every attached agent's draft picks it up immediately;
// published versions pin the revision they were published with, so republish
// each affected agent to put the new content live — that two-step (sync
// content, republish) is the nightly content-sync recipe. Send folder_id to
// move the source into a knowledge folder, or folder_id=root to take it out of
// its folder; a move alone does not create a revision. Works the same for a
// private knowledge source, except that it cannot be put in a folder.
// Uploading the bytes the current revision already holds does not create a new
// revision.
func (s *AgentsKnowledgeSourcesService) Update(ctx context.Context, sourceID string, params *KnowledgeSourcesUpdateParams, opts ...RequestOptions) (*KnowledgeSource, error) {
	var out KnowledgeSource
	if err := s.client.sendOp(ctx, &operation{
		method:     "PATCH",
		path:       "/v1/agent/knowledge-sources/{source_id}",
		pathParams: []string{sourceID},
		params:     params,
		body:       "multipart",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/knowledge-sources/{source_id}.
//
// Delete a knowledge source, shared or private. It is archived: reads of it
// return 404, and it is taken off the draft of every agent that had it (a
// private one, off its own agent's draft). Agents already published keep using
// it until they are published again, so a live agent does not change under
// you; to take it off a live agent right away, publish that agent again (any
// other unpublished changes in its draft go live with it). GET
// /v1/agent/knowledge-sources/{source_id}/agents lists the agents using it
// before you delete.
func (s *AgentsKnowledgeSourcesService) Delete(ctx context.Context, sourceID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/knowledge-sources/{source_id}",
		pathParams: []string{sourceID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}

// ListAgents sends GET /v1/agent/knowledge-sources/{source_id}/agents.
//
// Every agent that references this source in its draft or live version's
// configuration — the check before a delete. For a private knowledge source
// this is at most its own agent, and only while it is mounted.
func (s *AgentsKnowledgeSourcesService) ListAgents(ctx context.Context, sourceID string, opts ...RequestOptions) (*Page[DependentAgent], error) {
	return list[DependentAgent](ctx, s.client, &operation{
		method:     "GET",
		path:       "/v1/agent/knowledge-sources/{source_id}/agents",
		pathParams: []string{sourceID},
		retry:      retryRead,
	}, "agents", opts)
}
