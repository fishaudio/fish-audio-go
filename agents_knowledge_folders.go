// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsKnowledgeFoldersService is client.Agents.Knowledge.Folders.
type AgentsKnowledgeFoldersService struct {
	client *Client
}

func newAgentsKnowledgeFoldersService(c *Client) *AgentsKnowledgeFoldersService {
	return &AgentsKnowledgeFoldersService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsKnowledgeFoldersService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsKnowledgeFoldersService", s.client)
}

// List sends GET /v1/agent/knowledge-folders.
//
// List your team's knowledge folders across all workspaces, newest first.
// Folder names are unique per workspace, so two workspaces can each have a
// "Support" folder: tell them apart by `workspace_id`. Paginate with `cursor`
// (follow `next_cursor` while `has_more` is true) or with `page` for offset
// pagination with a `total` count — the two are mutually exclusive. To list
// the sources in a folder, call `GET
// /v1/agent/knowledge-sources?folder_id=<folder_id>`; pass
// `include_total=true` there for a count.
func (s *AgentsKnowledgeFoldersService) List(ctx context.Context, params *KnowledgeFoldersListParams, opts ...RequestOptions) (*Page[KnowledgeFolder], error) {
	return list[KnowledgeFolder](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/knowledge-folders",
		params: params,
		retry:  retryRead,
	}, "folders", opts)
}

// Create sends POST /v1/agent/knowledge-folders.
//
// Create a folder in the API key owner's default workspace. Returns 409 if
// that workspace already has a folder with the same name (compared exactly,
// case-sensitive). Put knowledge sources in it by passing `folder_id` when you
// create or update them.
func (s *AgentsKnowledgeFoldersService) Create(ctx context.Context, params *KnowledgeFolderPayload, opts ...RequestOptions) (*KnowledgeFolder, error) {
	var out KnowledgeFolder
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/knowledge-folders",
		params: params,
		body:   "json",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PATCH /v1/agent/knowledge-folders/{folder_id}.
//
// Rename a folder. The name must be free within the folder's own workspace
// (409 otherwise); renaming a folder to its current name succeeds.
func (s *AgentsKnowledgeFoldersService) Update(ctx context.Context, folderID string, params *KnowledgeFolderPayload, opts ...RequestOptions) (*KnowledgeFolder, error) {
	var out KnowledgeFolder
	if err := s.client.sendOp(ctx, &operation{
		method:     "PATCH",
		path:       "/v1/agent/knowledge-folders/{folder_id}",
		pathParams: []string{folderID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/knowledge-folders/{folder_id}.
//
// Delete a folder, empty or not. The knowledge sources inside it are not
// deleted: they are taken out of the folder (`folder_id` becomes null).
func (s *AgentsKnowledgeFoldersService) Delete(ctx context.Context, folderID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/knowledge-folders/{folder_id}",
		pathParams: []string{folderID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}
