// Port of DSH packages/subagent/subagent/src/list-children.ts.
//
// Direct-child and recursive descendant discovery from parent-owned catalogs.
// Each catalog read releases its Session observation before the next branch.

package subagent

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// listChildren reads one parent's durable catalog through a live-preferred
// Session observation.
func listChildren(ctx cordis.Context, parentSessionID session.SessionID, signal context.Context) ([]CatalogEntry, error) {
	engine, ok := cordis.Get(ctx, sessionquery.Key)
	if !ok || engine == nil {
		return nil, NewSubagentError(
			"listing subagents requires the sessionQuery service (load @deepseek-ai/dsh-session-query)",
			CodeControlQueryUnavailable, nil)
	}
	parent, err := engine.ObserveSession(parentSessionID, sessionquery.SessionObservationOptions{Signal: signal})
	if err != nil {
		return nil, err
	}
	defer parent.Dispose()
	if parent.Projections == nil {
		return nil, NewSubagentError(
			"listing subagents requires the registered subagentCatalog projection",
			CodeControlProjectionsUnavailable, nil)
	}
	entries, err := catalogEntriesOf(parent)
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// catalogEntriesOf reads one observation's subagentCatalog view.
func catalogEntriesOf(observation *sessionquery.SessionObservation) ([]CatalogEntry, error) {
	raw, ok := observation.Projections.Values[CatalogProjectionKey]
	if !ok {
		return nil, nil
	}
	entries, ok := raw.([]CatalogEntry)
	if !ok {
		return nil, NewSubagentError("subagent catalog projection has an unexpected value",
			CodeControlProjectionsUnavailable, nil)
	}
	return entries, nil
}

// ListDescendants walks reachable parent catalogs in stable pre-order without
// loading Agents.
//
// Each row carries its catalog parent and depth; external children are leaves;
// one-shot and unknown-mode children remain traversal nodes. Unreadable child
// catalogs produce corrupt or unavailable diagnostics and stop only that
// branch. Root read failures, missing services or projections, and
// cancellation fail the whole listing.
func ListDescendants(ctx cordis.Context, rootSessionID session.SessionID, signal context.Context) ([]ListEntry, error) {
	sessions, ok := cordis.Get(ctx, session.Key)
	if !ok || sessions == nil {
		return nil, NewSubagentError(
			"listing subagents requires the session store (load @deepseek-ai/dsh-session)",
			CodeControlSessionStoreUnavailable, nil)
	}
	readChildren := func(id session.SessionID) ([]CatalogEntry, error) {
		if err := assertListingNotCancelled(signal); err != nil {
			return nil, err
		}
		children, err := listChildren(ctx, id, signal)
		if err != nil {
			if cancelErr := assertListingNotCancelled(signal); cancelErr != nil {
				return nil, cancelErr
			}
			return nil, err
		}
		if cancelErr := assertListingNotCancelled(signal); cancelErr != nil {
			return nil, cancelErr
		}
		return children, nil
	}
	type position struct {
		entry      CatalogEntry
		parentID   session.SessionID
		depth      int
		parentPath *string
	}
	rootChildren, err := readChildren(rootSessionID)
	if err != nil {
		return nil, err
	}
	empty := ""
	stack := make([]position, 0, len(rootChildren))
	for i := len(rootChildren) - 1; i >= 0; i-- {
		stack = append(stack, position{entry: rootChildren[i], parentID: rootSessionID, depth: 1, parentPath: &empty})
	}
	visited := map[session.SessionID]struct{}{rootSessionID: {}}
	result := []ListEntry{}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if _, seen := visited[current.entry.ID]; seen {
			continue
		}
		visited[current.entry.ID] = struct{}{}
		path := JoinAgentPath(current.parentPath, current.entry.Name)
		var children []CatalogEntry
		var readErr error
		if current.entry.Mode != CatalogExternal {
			children, readErr = readChildren(current.entry.ID)
		}
		if readErr != nil {
			if _, isSubagent := SubagentErrorOf(readErr); isSubagent {
				return nil, readErr
			}
			reason := DiagnosticUnavailable
			switch errorCodeOf(readErr) {
			case "SESSION_QUERY_CORRUPT_SESSION", "SESSION_QUERY_SOURCE_CONFLICT":
				reason = DiagnosticCorrupt
			}
			result = append(result, ListEntry{
				Kind: ListKindDiagnostic, ID: current.entry.ID, Reason: reason,
				ParentID: current.parentID, Depth: current.depth, Path: path,
			})
			continue
		}
		if current.entry.Mode == CatalogUnknown {
			result = append(result, ListEntry{
				Kind: ListKindDiagnostic, ID: current.entry.ID, Reason: DiagnosticUnsupported,
				ParentID: current.parentID, Depth: current.depth, Path: path,
			})
		} else {
			activity := "inactive"
			if _, live := sessions.Get(current.entry.ID); live {
				activity = "running"
			}
			result = append(result, ListEntry{
				Kind: ListKindChild, ID: current.entry.ID, Mode: current.entry.Mode,
				Label: current.entry.Label, Name: current.entry.Name, Activity: activity,
				HasChildren: len(children) > 0,
				ParentID:    current.parentID, Depth: current.depth, Path: path,
			})
		}
		// Catalog event order defines siblings; the stack visits the first one
		// next.
		for i := len(children) - 1; i >= 0; i-- {
			stack = append(stack, position{entry: children[i], parentID: current.entry.ID, depth: current.depth + 1, parentPath: path})
		}
	}
	return result, nil
}

// ResolveAgentPath resolves a slash-separated name by reading only the
// catalogs along its path. It returns the named member's Session id, or
// ok=false when the text is not a name in this tree.
func ResolveAgentPath(ctx cordis.Context, rootSessionID session.SessionID, name string, signal context.Context) (session.SessionID, bool, error) {
	segments := splitPath(name)
	for _, segment := range segments {
		if !IsAgentName(segment) {
			return "", false, nil
		}
	}
	current := rootSessionID
	for index, segment := range segments {
		children, err := listChildren(ctx, current, signal)
		if err != nil {
			return "", false, err
		}
		var match *CatalogEntry
		for i := range children {
			if children[i].Name == segment {
				match = &children[i]
				break
			}
		}
		if match == nil {
			return "", false, nil
		}
		// External and unknown children own no local Session, so they are the
		// last segment too.
		if index < len(segments)-1 && match.Mode != CatalogContinuable && match.Mode != CatalogOneShot {
			return "", false, nil
		}
		current = match.ID
	}
	return current, true, nil
}

// splitPath splits on "/" the way JavaScript's String.prototype.split does.
func splitPath(name string) []string {
	segments := []string{}
	start := 0
	for i := 0; i < len(name); i++ {
		if name[i] == '/' {
			segments = append(segments, name[start:i])
			start = i + 1
		}
	}
	return append(segments, name[start:])
}

// assertListingNotCancelled stops the complete traversal when its caller
// cancels.
func assertListingNotCancelled(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return NewSubagentError("subagent listing was cancelled", CodeCancelled, nil)
	}
	return nil
}
