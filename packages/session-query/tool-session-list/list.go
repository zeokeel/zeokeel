// Port of DSH packages/session-query/tool-session-list/src/list.ts.
//
// Header-only selection and cached metadata for the read-only listing tools.

package toolsessionlist

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
)

// PageInput is the optional model pagination arguments (nil = omitted).
type PageInput struct {
	Limit  *float64 `json:"limit,omitempty"`
	Offset *float64 `json:"offset,omitempty"`
}

// SessionListInput is the optional Session selection arguments.
type SessionListInput struct {
	WorkspaceID *string  `json:"workspace_id,omitempty"`
	Archived    *bool    `json:"archived,omitempty"`
	Limit       *float64 `json:"limit,omitempty"`
	Offset      *float64 `json:"offset,omitempty"`
}

// WorkspaceListItem is one `list_workspace` row (DSH field order).
type WorkspaceListItem struct {
	WorkspaceID workspace.WorkspaceID `json:"workspace_id"`
	Title       string                `json:"title"`
	Path        string                `json:"path"`
	CreatedAt   string                `json:"created_at"`
	UpdatedAt   string                `json:"updated_at"`
}

// SessionListItem is one `list_session` row (DSH field order); Title nil is null.
type SessionListItem struct {
	SessionID session.SessionID `json:"session_id"`
	Title     *string           `json:"title"`
	CreatedAt string            `json:"created_at"`
	UpdatedAt string            `json:"updated_at"`
}

// DEFAULT_PAGE_LIMIT is the entries per page when the model passes no
// `limit`; part of the model-visible schema.
const DEFAULT_PAGE_LIMIT = 20

// MAX_PAGE_LIMIT is the largest accepted `limit`; part of the model-visible schema.
const MAX_PAGE_LIMIT = 100

const maxSafeInteger = 1<<53 - 1

func isSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) && math.Abs(value) <= maxSafeInteger
}

// ResolvePage resolves pagination before reading any registry or
// persistence data: the validated count and starting index.
func ResolvePage(input PageInput) (limit, offset int, err error) {
	l, o := float64(DEFAULT_PAGE_LIMIT), 0.0
	if input.Limit != nil {
		l = *input.Limit
	}
	if input.Offset != nil {
		o = *input.Offset
	}
	if !isSafeInteger(l) || l < 1 || l > MAX_PAGE_LIMIT {
		return 0, 0, tools.NewToolArgsError([]string{fmt.Sprintf("limit must be an integer from 1 to %d", MAX_PAGE_LIMIT)})
	}
	if !isSafeInteger(o) || o < 0 {
		return 0, 0, tools.NewToolArgsError([]string{"offset must be a non-negative safe integer"})
	}
	return int(l), int(o), nil
}

// page slices items like Array.prototype.slice(offset, offset+limit).
func page[T any](items []T, offset, limit int) []T {
	if offset >= len(items) {
		return []T{}
	}
	end := offset + limit
	if end > len(items) || end < offset {
		end = len(items)
	}
	return items[offset:end]
}

// isoString is `new Date(ms).toISOString()`.
func isoString(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func aborted(signal context.Context) error {
	if signal == nil {
		return nil
	}
	if err := signal.Err(); err != nil {
		if cause := context.Cause(signal); cause != nil {
			return cause
		}
		return err
	}
	return nil
}

// ListWorkspaces reads one page of the authoritative Workspace order,
// including empty records.
func ListWorkspaces(ctx cordis.Context, input PageInput, signal context.Context) ([]WorkspaceListItem, error) {
	limit, offset, err := ResolvePage(input)
	if err != nil {
		return nil, err
	}
	if err := aborted(signal); err != nil {
		return nil, err
	}
	registry, ok := cordis.Get(ctx, workspace.Key)
	if !ok {
		return nil, fmt.Errorf("tool-session-list: workspaceRegistry service is unavailable")
	}
	workspaces, err := registry.List()
	if err != nil {
		return nil, err
	}
	out := []WorkspaceListItem{}
	for _, w := range page(workspaces, offset, limit) {
		out = append(out, WorkspaceListItem{
			WorkspaceID: w.ID(),
			Title:       w.Title(),
			Path:        w.Path(),
			CreatedAt:   w.CreatedAt(),
			UpdatedAt:   w.UpdatedAt(),
		})
	}
	return out, nil
}

// ListSessions lists live and persisted Session metadata without opening
// cold logs or activating Agents. A Workspace selection reads only its
// members' indexed headers; an unscoped call enumerates the corpus headers.
// Subagent Sessions are excluded.
func ListSessions(ctx cordis.Context, input SessionListInput, signal context.Context) ([]SessionListItem, error) {
	limit, offset, err := ResolvePage(PageInput{Limit: input.Limit, Offset: input.Offset})
	if err != nil {
		return nil, err
	}
	if err := aborted(signal); err != nil {
		return nil, err
	}
	registry, ok := cordis.Get(ctx, workspace.Key)
	if !ok {
		return nil, fmt.Errorf("tool-session-list: workspaceRegistry service is unavailable")
	}
	var headers []session.SessionHeader
	if input.WorkspaceID == nil {
		query, ok := cordis.Get(ctx, sessionquery.Key)
		if !ok {
			return nil, fmt.Errorf("tool-session-list: sessionQuery service is unavailable")
		}
		records, err := query.ListSessions(signal)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			headers = append(headers, record.Header)
		}
		if err := aborted(signal); err != nil {
			return nil, err
		}
	} else {
		w, ok := registry.Get(workspace.WorkspaceID(*input.WorkspaceID))
		if !ok {
			quoted, _ := json.Marshal(*input.WorkspaceID)
			return nil, tools.NewToolArgsError([]string{fmt.Sprintf("workspace_id %s is not registered; use list_workspace to find a workspace", quoted)})
		}
		headers = w.GetSessionHeaders()
	}
	archived := map[session.SessionID]bool{}
	for _, id := range registry.ArchivedSessionIDs() {
		archived[id] = true
	}
	wantArchived := input.Archived != nil && *input.Archived
	type row struct {
		item      SessionListItem
		updatedAt int64
	}
	rows := []row{}
	for _, header := range headers {
		if header.Origin == session.OriginSubagent {
			continue
		}
		if archived[header.ID] != wantArchived {
			continue
		}
		title, lastPromptAt, err := readListMetadata(ctx, header)
		if err != nil {
			return nil, err
		}
		updatedAt := header.CreatedAt
		last := int64(0)
		if lastPromptAt != nil {
			last = *lastPromptAt
		}
		if last > updatedAt {
			updatedAt = last
		}
		rows = append(rows, row{
			item: SessionListItem{
				SessionID: header.ID,
				Title:     title,
				CreatedAt: isoString(header.CreatedAt),
			},
			updatedAt: updatedAt,
		})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].updatedAt != rows[j].updatedAt {
			return rows[i].updatedAt > rows[j].updatedAt
		}
		return rows[i].item.SessionID < rows[j].item.SessionID
	})
	out := []SessionListItem{}
	for _, r := range page(rows, offset, limit) {
		item := r.item
		item.UpdatedAt = isoString(r.updatedAt)
		out = append(out, item)
	}
	return out, nil
}

// titleOf reads a `title` projection value (`string | null`).
func titleOf(values sessionprojection.SessionProjectionValues) *string {
	switch value := values["title"].(type) {
	case *string:
		if value != nil {
			title := *value
			return &title
		}
	case string:
		return &value
	}
	return nil
}

// lastPromptAtOf reads `sessionListMetadata.lastPromptAt`.
func lastPromptAtOf(values sessionprojection.SessionProjectionValues) *int64 {
	switch value := values["sessionListMetadata"].(type) {
	case *sessionquery.SessionListMetadata:
		if value != nil {
			return value.LastPromptAt
		}
	case sessionquery.SessionListMetadata:
		return value.LastPromptAt
	}
	return nil
}

func readListMetadata(ctx cordis.Context, header session.SessionHeader) (*string, *int64, error) {
	if sessions, ok := cordis.Get(ctx, session.Key); ok {
		if live, ok := sessions.Get(header.ID); ok {
			projections, ok := cordis.Get(ctx, sessionprojection.Key)
			if !ok {
				return nil, nil, fmt.Errorf("tool-session-list: sessionProjections service is unavailable")
			}
			snapshot, err := projections.Snapshot(live, sessionprojection.KeySelection("title"))
			if err != nil {
				return nil, nil, err
			}
			var lastPromptAt *int64
			if query, ok := cordis.Get(ctx, sessionquery.Key); ok {
				if metadata := query.GetListMetadata(live); metadata != nil {
					lastPromptAt = metadata.LastPromptAt
				}
			}
			return titleOf(snapshot.Values), lastPromptAt, nil
		}
	}
	cache, ok := cordis.Get(ctx, sessionprojectioncache.Key)
	if !ok || cache == nil {
		return nil, nil, nil
	}
	snapshot, found, err := cache.CachedSnapshot(header, sessionprojection.KeySelection("title", "sessionListMetadata"))
	if err != nil {
		return nil, nil, err
	}
	if !found {
		snapshot, found, err = cache.CachedPredecessorTitle(header)
		if err != nil {
			return nil, nil, err
		}
	}
	if !found {
		return nil, nil, nil
	}
	return titleOf(snapshot.Values), lastPromptAtOf(snapshot.Values), nil
}
