// Port of DSH packages/api/workspace-controller/src/feed.ts.
//
// Reconnect-safe Workspace baseline and increment producer.

package workspacecontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// Frame types.
const (
	FrameBaseline = "baseline"
	FrameReplace  = "replace"
	FrameUpsert   = "upsert"
	FrameRemove   = "remove"
	FrameOrder    = "order"
	FrameArchived = "archived"
	FramePinned   = "pinned"
)

func orEmpty[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

// MarshalJSON writes the frame's own members in DSH order.
func (f WorkspaceFollowFrame) MarshalJSON() ([]byte, error) {
	switch f.Type {
	case FrameBaseline, FrameReplace:
		return json.Marshal(struct {
			Type  string             `json:"type"`
			Value *WorkspaceBaseline `json:"value"`
		}{f.Type, f.Value})
	case FrameUpsert:
		return json.Marshal(struct {
			Type      string         `json:"type"`
			Workspace *WorkspaceView `json:"workspace"`
		}{f.Type, f.Workspace})
	case FrameRemove:
		return json.Marshal(struct {
			Type        string                `json:"type"`
			WorkspaceID workspace.WorkspaceID `json:"workspaceId"`
		}{f.Type, f.WorkspaceID})
	case FrameOrder:
		return json.Marshal(struct {
			Type         string                  `json:"type"`
			WorkspaceIDs []workspace.WorkspaceID `json:"workspaceIds"`
		}{f.Type, orEmpty(f.WorkspaceIDs)})
	case FrameArchived:
		return json.Marshal(struct {
			Type               string              `json:"type"`
			ArchivedSessionIDs []session.SessionID `json:"archivedSessionIds"`
		}{f.Type, orEmpty(f.ArchivedSessionIDs)})
	case FramePinned:
		return json.Marshal(struct {
			Type             string              `json:"type"`
			PinnedSessionIDs []session.SessionID `json:"pinnedSessionIds"`
		}{f.Type, orEmpty(f.PinnedSessionIDs)})
	}
	return nil, fmt.Errorf("unreachable Workspace follow frame type %q", f.Type)
}

// MarshalJSON keeps `sessionIds` an array.
func (v WorkspaceView) MarshalJSON() ([]byte, error) {
	type plain WorkspaceView
	v.SessionIDs = orEmpty(v.SessionIDs)
	return json.Marshal(plain(v))
}

// MarshalJSON keeps every list an array.
func (b WorkspaceBaseline) MarshalJSON() ([]byte, error) {
	type plain WorkspaceBaseline
	b.Items = orEmpty(b.Items)
	b.ArchivedSessionIDs = orEmpty(b.ArchivedSessionIDs)
	b.PinnedSessionIDs = orEmpty(b.PinnedSessionIDs)
	return json.Marshal(plain(b))
}

// workspaceView projects one authoritative Workspace entity into its Remote value.
func workspaceView(w workspace.Workspace) WorkspaceView {
	return WorkspaceView{
		WorkspaceID: w.ID(),
		Path:        w.Path(),
		Title:       w.Title(),
		SessionIDs:  slices.Clone(w.SessionIDs()),
		CreatedAt:   w.CreatedAt(),
		UpdatedAt:   w.UpdatedAt(),
	}
}

func changedWorkspaceView(workspaceID string, value any) (WorkspaceView, error) {
	record, ok := value.(workspace.WorkspaceRecord)
	if !ok {
		return WorkspaceView{}, fmt.Errorf("unexpected Workspace record %T", value)
	}
	return WorkspaceView{
		WorkspaceID: workspace.WorkspaceID(workspaceID),
		Path:        record.Path,
		Title:       record.Title,
		SessionIDs:  slices.Clone(record.SessionIDs),
		CreatedAt:   record.CreatedAt,
		UpdatedAt:   record.UpdatedAt,
	}, nil
}

// WorkspaceFeed owns Workspace domain observation and all active follow
// generations.
type WorkspaceFeed struct {
	ctx      cordis.Context
	registry *workspace.WorkspaceRegistry

	mu        sync.Mutex
	followers map[*follower]struct{}
	knownIDs  map[string]bool
	order     []string
	archived  []string
	pinned    []string
}

func strs[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = string(value)
	}
	return out
}

// NewWorkspaceFeed starts observing `domain/changed` on ctx.
func NewWorkspaceFeed(ctx cordis.Context, registry *workspace.WorkspaceRegistry) (*WorkspaceFeed, error) {
	list, err := registry.List()
	if err != nil {
		return nil, err
	}
	f := &WorkspaceFeed{ctx: ctx, registry: registry, followers: map[*follower]struct{}{}, knownIDs: map[string]bool{}}
	for _, w := range list {
		f.knownIDs[string(w.ID())] = true
		f.order = append(f.order, string(w.ID()))
	}
	f.archived = strs(registry.ArchivedSessionIDs())
	f.pinned = strs(registry.PinnedSessionIDs())
	if _, err := ctx.On(storagedomain.EventChanged, func(args []cordis.Value) cordis.EventResult {
		if change, ok := args[0].(storagedomain.DomainChanged); ok {
			if err := f.changed(change); err != nil {
				panic(err)
			}
		}
		return cordis.Continue()
	}); err != nil {
		return nil, err
	}
	if _, err := ctx.EffectLabeled("workspace-controller.feed", func() cordis.Effect {
		return cordis.Effect{func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			for follower := range f.followers {
				follower.close()
			}
			clear(f.followers)
		}}
	}); err != nil {
		return nil, err
	}
	return f, nil
}

// Baseline reads the complete current projection synchronously.
func (f *WorkspaceFeed) Baseline() (WorkspaceBaseline, error) {
	list, err := f.registry.List()
	if err != nil {
		return WorkspaceBaseline{}, err
	}
	items := make([]WorkspaceView, len(list))
	for i, w := range list {
		items[i] = workspaceView(w)
	}
	return WorkspaceBaseline{
		Items:              items,
		ArchivedSessionIDs: f.registry.ArchivedSessionIDs(),
		PinnedSessionIDs:   f.registry.PinnedSessionIDs(),
	}, nil
}

// Follow opens one generation beginning with a complete baseline; it returns
// when signal ends or the feed closes.
func (f *WorkspaceFeed) Follow(signal context.Context, yield func(WorkspaceFollowFrame) error) error {
	if err := context.Cause(signal); err != nil {
		return err
	}
	follower := newFollower()
	// The baseline and the registration are one step, so no committed
	// change falls between them.
	f.mu.Lock()
	baseline, err := f.Baseline()
	if err == nil {
		f.followers[follower] = struct{}{}
	}
	f.mu.Unlock()
	if err != nil {
		return err
	}
	defer func() {
		f.mu.Lock()
		delete(f.followers, follower)
		f.mu.Unlock()
		follower.close()
	}()
	if err := yield(WorkspaceFollowFrame{Type: FrameBaseline, Value: &baseline}); err != nil {
		return err
	}
	for {
		frame, ok := follower.read(signal)
		if !ok {
			return nil
		}
		if err := yield(frame); err != nil {
			return err
		}
	}
}

func (f *WorkspaceFeed) changed(change storagedomain.DomainChanged) error {
	if change.Domain != workspace.WorkspaceDomainSpec.Name {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if change.Table == "" {
		if change.Operation != storagedomain.OperationPut {
			return nil
		}
		state, ok := change.Value.(workspace.WorkspaceDomainState)
		if !ok {
			return fmt.Errorf("unexpected Workspace registry state %T", change.Value)
		}
		nextOrder := strs(state.WorkspaceIDs)
		orderChanged := !slices.Equal(f.order, nextOrder)
		for _, id := range state.WorkspaceIDs {
			if f.knownIDs[string(id)] {
				continue
			}
			w, ok := f.registry.Get(id)
			if !ok {
				return fmt.Errorf("committed Workspace registry references missing Workspace %q", id)
			}
			f.knownIDs[string(id)] = true
			view := workspaceView(w)
			f.publish(WorkspaceFollowFrame{Type: FrameUpsert, Workspace: &view})
		}
		f.order = nextOrder
		if orderChanged {
			f.publish(WorkspaceFollowFrame{Type: FrameOrder, WorkspaceIDs: slices.Clone(state.WorkspaceIDs)})
		}
		if next := strs(state.ArchivedSessionIDs); !slices.Equal(f.archived, next) {
			f.archived = next
			f.publish(WorkspaceFollowFrame{Type: FrameArchived, ArchivedSessionIDs: slices.Clone(state.ArchivedSessionIDs)})
		}
		if next := strs(state.PinnedSessionIDs); !slices.Equal(f.pinned, next) {
			f.pinned = next
			f.publish(WorkspaceFollowFrame{Type: FramePinned, PinnedSessionIDs: slices.Clone(state.PinnedSessionIDs)})
		}
		return nil
	}
	if change.Table != "workspaces" {
		return nil
	}
	if change.Operation == storagedomain.OperationDeleted {
		if !f.knownIDs[change.Key] {
			return nil
		}
		delete(f.knownIDs, change.Key)
		f.publish(WorkspaceFollowFrame{Type: FrameRemove, WorkspaceID: workspace.WorkspaceID(change.Key)})
		return nil
	}
	if !f.knownIDs[change.Key] {
		return nil
	}
	view, err := changedWorkspaceView(change.Key, change.Value)
	if err != nil {
		return err
	}
	f.publish(WorkspaceFollowFrame{Type: FrameUpsert, Workspace: &view})
	return nil
}

// publish must be called with f.mu held.
func (f *WorkspaceFeed) publish(frame WorkspaceFollowFrame) {
	for follower := range f.followers {
		follower.push(frame)
	}
}

// follower is one generation's unbounded frame queue.
type follower struct {
	mu     sync.Mutex
	frames []WorkspaceFollowFrame
	wake   chan struct{}
	closed bool
}

func newFollower() *follower { return &follower{wake: make(chan struct{}, 1)} }

func (f *follower) notify() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *follower) push(frame WorkspaceFollowFrame) {
	f.mu.Lock()
	if !f.closed {
		f.frames = append(f.frames, frame)
	}
	f.mu.Unlock()
	f.notify()
}

func (f *follower) close() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.notify()
}

// read pops the next frame, waiting; ok false once closed or aborted.
func (f *follower) read(signal context.Context) (WorkspaceFollowFrame, bool) {
	for {
		f.mu.Lock()
		if f.closed || signal.Err() != nil {
			f.mu.Unlock()
			return WorkspaceFollowFrame{}, false
		}
		if len(f.frames) > 0 {
			frame := f.frames[0]
			f.frames = f.frames[1:]
			f.mu.Unlock()
			return frame, true
		}
		f.mu.Unlock()
		select {
		case <-f.wake:
		case <-signal.Done():
		}
	}
}
