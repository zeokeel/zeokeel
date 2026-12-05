// Port of DSH packages/api/workspace-controller/src/commands.ts.
//
// Workspace command implementation and stable Remote failure mapping.

package workspacecontroller

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// WorkspaceCommands implements Workspace mutations against the
// authoritative registry.
type WorkspaceCommands struct {
	registry *workspace.WorkspaceRegistry
	// mu is the command queue (DSH `operationTail`).
	mu sync.Mutex
}

// Create creates or resolves one Workspace over an existing directory.
func (c *WorkspaceCommands) Create(request WorkspaceCreateRequest) (WorkspaceCreateValue, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fail := func(err error) (WorkspaceCreateValue, error) {
		if gateway.RemoteErrorOf(err) != nil {
			return WorkspaceCreateValue{}, err
		}
		remote := gateway.NewRemoteError(CodeInvalidPath,
			fmt.Sprintf("cannot create a Workspace at \"%s\": %s", request.Path, err.Error()),
			map[string]any{"path": request.Path})
		remote.Cause = err
		return WorkspaceCreateValue{}, remote
	}
	existing, err := c.registry.ResolveByPath(request.Path)
	if err != nil {
		return fail(err)
	}
	if existing != nil {
		return WorkspaceCreateValue{Workspace: workspaceView(existing), Created: false}, nil
	}
	created, err := c.registry.Create(request.Path, "")
	if err != nil {
		return fail(err)
	}
	return WorkspaceCreateValue{Workspace: workspaceView(created), Created: true}, nil
}

// jsTrim is JavaScript `String.prototype.trim`.
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', ' ', ' ', ' ', ' ', ' ', ' ', '　', '\ufeff':
			return true
		}
		return r >= ' ' && r <= ' '
	})
}

// Rename renames one Workspace to a unique non-blank title.
func (c *WorkspaceCommands) Rename(request WorkspaceRenameRequest) (WorkspaceValue, error) {
	title := jsTrim(request.Title)
	if title == "" {
		return WorkspaceValue{}, gateway.NewRemoteError(codeBadRequest, "Workspace rename requires a non-blank title", map[string]any{})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	w, err := c.requireWorkspace(request.WorkspaceID)
	if err != nil {
		return WorkspaceValue{}, err
	}
	if title != w.Title() {
		list, err := c.registry.List()
		if err != nil {
			return WorkspaceValue{}, err
		}
		for _, candidate := range list {
			if candidate.ID() != w.ID() && candidate.Title() == title {
				return WorkspaceValue{}, gateway.NewRemoteError(CodeNameConflict,
					fmt.Sprintf("Workspace name '%s' is already in use", title), map[string]any{"name": title})
			}
		}
		if err := w.SetTitle(title); err != nil {
			return WorkspaceValue{}, err
		}
	}
	return WorkspaceValue{Workspace: workspaceView(w)}, nil
}

// Delete deletes one Workspace registration without deleting its directory
// or Sessions.
func (c *WorkspaceCommands) Delete(request WorkspaceDeleteRequest) (WorkspaceDeleteValue, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	deleted, err := c.registry.Delete(request.WorkspaceID)
	if err != nil {
		return WorkspaceDeleteValue{}, err
	}
	if !deleted {
		return WorkspaceDeleteValue{}, workspaceNotFound(request.WorkspaceID)
	}
	return WorkspaceDeleteValue{Deleted: true}, nil
}

// InsertBefore moves one Workspace within the durable registry order.
func (c *WorkspaceCommands) InsertBefore(request WorkspaceInsertBeforeRequest) (WorkspaceOrderValue, error) {
	ids, err := c.registry.InsertBefore(request.WorkspaceID, request.BeforeWorkspaceID)
	if err != nil {
		var invalid *workspace.WorkspaceOrderInvalidError
		if errors.As(err, &invalid) {
			return WorkspaceOrderValue{}, workspaceNotFound(invalid.WorkspaceID)
		}
		return WorkspaceOrderValue{}, err
	}
	return WorkspaceOrderValue{WorkspaceIDs: ids}, nil
}

// InsertSessionBefore moves one accounted Session within a Workspace's
// manual order.
func (c *WorkspaceCommands) InsertSessionBefore(request WorkspaceInsertSessionBeforeRequest) (WorkspaceValue, error) {
	w, err := c.requireWorkspace(request.WorkspaceID)
	if err != nil {
		return WorkspaceValue{}, err
	}
	if err := w.InsertSessionBefore(request.SessionID, request.BeforeSessionID); err != nil {
		var invalid *workspace.WorkspaceMoveInvalidError
		if !errors.As(err, &invalid) {
			return WorkspaceValue{}, err
		}
		details := map[string]any{"workspaceId": request.WorkspaceID, "sessionId": request.SessionID}
		if request.BeforeSessionID != "" {
			details["beforeSessionId"] = request.BeforeSessionID
		}
		remote := gateway.NewRemoteError(CodeMoveInvalid, invalid.Error(), details)
		remote.Cause = err
		return WorkspaceValue{}, remote
	}
	return WorkspaceValue{Workspace: workspaceView(w)}, nil
}

// ArchiveSession adds one known Session to the registry-global archive set.
func (c *WorkspaceCommands) ArchiveSession(request WorkspaceArchiveSessionRequest) (WorkspaceArchiveValue, error) {
	options := workspace.ArchiveSessionOptions{StopActivity: request.StopActivity != nil && *request.StopActivity}
	if err := c.registry.ArchiveSession(request.SessionID, options); err != nil {
		var unknown *workspace.WorkspaceUnknownSessionError
		var active *workspace.WorkspaceActiveSessionError
		switch {
		case errors.As(err, &unknown):
			remote := gateway.NewRemoteError(codeSessionNotFound, err.Error(), map[string]any{"sessionId": request.SessionID})
			remote.Cause = err
			return WorkspaceArchiveValue{}, remote
		case errors.As(err, &active):
			remote := gateway.NewRemoteError(CodeSessionActive, err.Error(), map[string]any{"sessionId": request.SessionID, "activity": active.Activity})
			remote.Cause = err
			return WorkspaceArchiveValue{}, remote
		}
		return WorkspaceArchiveValue{}, err
	}
	return WorkspaceArchiveValue{ArchivedSessionIDs: orEmpty(c.registry.ArchivedSessionIDs())}, nil
}

// UnarchiveSession drops one Session from the archive set (idempotent).
func (c *WorkspaceCommands) UnarchiveSession(request WorkspaceUnarchiveSessionRequest) (WorkspaceArchiveValue, error) {
	if err := c.registry.UnarchiveSession(request.SessionID); err != nil {
		return WorkspaceArchiveValue{}, err
	}
	return WorkspaceArchiveValue{ArchivedSessionIDs: orEmpty(c.registry.ArchivedSessionIDs())}, nil
}

// PinSession adds one known unarchived Session to the pin set.
func (c *WorkspaceCommands) PinSession(request WorkspacePinSessionRequest) (WorkspacePinValue, error) {
	if err := c.registry.PinSession(request.SessionID); err != nil {
		var unknown *workspace.WorkspaceUnknownSessionError
		var archived *workspace.WorkspaceArchivedSessionPinError
		switch {
		case errors.As(err, &unknown):
			remote := gateway.NewRemoteError(codeSessionNotFound, err.Error(), map[string]any{"sessionId": request.SessionID})
			remote.Cause = err
			return WorkspacePinValue{}, remote
		case errors.As(err, &archived):
			remote := gateway.NewRemoteError(codeBadRequest, err.Error(), map[string]any{})
			remote.Cause = err
			return WorkspacePinValue{}, remote
		}
		return WorkspacePinValue{}, err
	}
	return WorkspacePinValue{PinnedSessionIDs: orEmpty(c.registry.PinnedSessionIDs())}, nil
}

// UnpinSession drops one Session from the pin set (idempotent).
func (c *WorkspaceCommands) UnpinSession(request WorkspaceUnpinSessionRequest) (WorkspacePinValue, error) {
	if err := c.registry.UnpinSession(request.SessionID); err != nil {
		return WorkspacePinValue{}, err
	}
	return WorkspacePinValue{PinnedSessionIDs: orEmpty(c.registry.PinnedSessionIDs())}, nil
}

func (c *WorkspaceCommands) requireWorkspace(id workspace.WorkspaceID) (workspace.Workspace, error) {
	w, ok := c.registry.Get(id)
	if !ok {
		return nil, workspaceNotFound(id)
	}
	return w, nil
}

func workspaceNotFound(id workspace.WorkspaceID) error {
	return gateway.NewRemoteError(workspace.CodeNotFound, fmt.Sprintf("Workspace \"%s\" not found", id), map[string]any{"workspaceId": id})
}
