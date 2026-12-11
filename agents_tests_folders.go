// Code generated from the Fish Audio API specification. DO NOT EDIT.

package fishaudio

import (
	"context"
	"fmt"
)

// AgentsTestsFoldersService is client.Agents.Tests.Folders.
type AgentsTestsFoldersService struct {
	client *Client
}

func newAgentsTestsFoldersService(c *Client) *AgentsTestsFoldersService {
	return &AgentsTestsFoldersService{
		client: c,
	}
}

// Format prints the service without the client's API key.
func (s AgentsTestsFoldersService) Format(f fmt.State, _ rune) {
	formatService(f, "AgentsTestsFoldersService", s.client)
}

// List sends GET /v1/agent/test-folders.
//
// List your team's test folders across all workspaces, newest first. A folder
// holds tests, one level deep, and is shared by every agent of its workspace.
// Folder names are unique per workspace, so two workspaces can each have a
// "Billing" folder. Tell them apart by `workspace_id`. Paginate with `cursor`
// (follow `next_cursor` while `has_more` is true) or with `page` for offset
// pagination with a `total` count. The two are mutually exclusive. To list the
// tests in a folder, call `GET /v1/agent/tests?folder_id=<folder_id>`, and
// pass `include_total=true` there for a count.
func (s *AgentsTestsFoldersService) List(ctx context.Context, params *TestsFoldersListParams, opts ...RequestOptions) (*Page[TestFolder], error) {
	return list[TestFolder](ctx, s.client, &operation{
		method: "GET",
		path:   "/v1/agent/test-folders",
		params: params,
		retry:  retryRead,
	}, "folders", opts)
}

// Create sends POST /v1/agent/test-folders.
//
// Create a folder in the API key owner's default workspace. Returns 409 if
// that workspace already has a folder with the same name (compared exactly,
// case-sensitive). Put tests in it by passing `folder_id` when you create or
// update them. A test is in one folder at most.
func (s *AgentsTestsFoldersService) Create(ctx context.Context, params *TestFolderPayload, opts ...RequestOptions) (*TestFolder, error) {
	var out TestFolder
	if err := s.client.sendOp(ctx, &operation{
		method: "POST",
		path:   "/v1/agent/test-folders",
		params: params,
		body:   "json",
		retry:  retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update sends PATCH /v1/agent/test-folders/{folder_id}.
//
// Rename a folder. The name must be free within the folder's own workspace
// (409 otherwise). Renaming a folder to its current name succeeds.
func (s *AgentsTestsFoldersService) Update(ctx context.Context, folderID string, params *TestFolderPayload, opts ...RequestOptions) (*TestFolder, error) {
	var out TestFolder
	if err := s.client.sendOp(ctx, &operation{
		method:     "PATCH",
		path:       "/v1/agent/test-folders/{folder_id}",
		pathParams: []string{folderID},
		params:     params,
		body:       "json",
		retry:      retryNever,
	}, opts, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete sends DELETE /v1/agent/test-folders/{folder_id}.
//
// Delete a folder, empty or not. The tests inside it are not deleted. They are
// taken out of the folder (`folder_id` becomes null) and stay attached to
// their agents.
func (s *AgentsTestsFoldersService) Delete(ctx context.Context, folderID string, opts ...RequestOptions) error {
	return s.client.sendOp(ctx, &operation{
		method:     "DELETE",
		path:       "/v1/agent/test-folders/{folder_id}",
		pathParams: []string{folderID},
		retry:      retryNever,
		noContent:  true,
	}, opts, nil)
}
