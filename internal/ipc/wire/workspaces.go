package wire

// PathWorkspacePurge deletes the local archive of a login's workspace.
const PathWorkspacePurge = "/v1/workspaces/purge"

// WorkspacePurgeRequest is the POST /v1/workspaces/purge body.
type WorkspacePurgeRequest struct {
	Login string `json:"login"`
}

// WorkspacePurge is the POST /v1/workspaces/purge reply.
type WorkspacePurge struct {
	Login     string `json:"login"`
	TeamID    string `json:"team_id"`
	Workspace string `json:"workspace"`
	// Deleted counts the rows removed per table; tables with none are omitted.
	Deleted map[string]int64 `json:"deleted"`
	// Revision is the registry revision the daemon reloaded after the purge.
	Revision uint64 `json:"revision"`
}
