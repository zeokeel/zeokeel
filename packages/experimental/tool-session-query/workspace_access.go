// Port of DSH packages/experimental/tool-session-query/src/workspace-access.ts.
//
// Caller identity, workspace authorization, and visible lineage projection.

package toolsessionquery

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// caller is the calling agent's identity.
type caller struct {
	id     session.SessionID
	header session.SessionHeader
	// boundary is the caller's own-session boundary fold (the `turnBoundary`
	// projection).
	boundary *agent.TurnBoundaryProjection
}

// titleView is one rendered title, possibly annotated as unavailable.
type titleView struct {
	text            string
	unavailableCode string
}

// authorizedDescendant is one visible lineage node; nil entries in
// descendants mark a pruned subtree.
type authorizedDescendant struct {
	record      sq.SessionRecord
	descendants []*authorizedDescendant
}

// descendantVisit is one preorder visit with its depth (node nil = pruned).
type descendantVisit struct {
	node  *authorizedDescendant
	depth int
}

// callerOf reads the agent-bound caller.
func callerOf(exec *tools.ToolExecution, ctx cordis.Context) (caller, error) {
	if exec.Agent == nil {
		return caller{}, dsherror.New("session query tools require an agent-bound caller", codeToolMissingAgent, nil)
	}
	s := exec.Agent.Session()
	result := caller{id: s.ID(), header: s.Header()}
	if agents, ok := cordis.Get(ctx, agent.Key); ok && agents != nil {
		result.boundary = agents.TurnBoundaryOf(s)
	}
	return result, nil
}

// targetID is the requested session, or the caller's own.
func targetID(sessionID *string, c caller) session.SessionID {
	if sessionID == nil {
		return c.id
	}
	return session.SessionID(*sessionID)
}

// authorizeTarget requires a non-self target to be a same-workspace session.
func authorizeTarget(ctx cordis.Context, service queryService, c caller, target session.SessionID, signal context.Context) error {
	if target == c.id {
		return nil
	}
	cwd := c.header.Cwd
	if cwd == "" {
		return unauthorizedTarget()
	}
	targetValue, cwdValue := string(target), cwd
	records, err := call(ctx, signal, "target authorization", func() ([]sq.SessionRecord, error) {
		return service.FilterSessions(signal, []sq.SessionResultFilter{
			{Kind: sq.FilterID, Values: []*string{&targetValue}},
			{Kind: sq.FilterCwd, Values: []*string{&cwdValue}},
		})
	})
	if err != nil {
		return err
	}
	if len(records) != 1 {
		return unauthorizedTarget()
	}
	return nil
}

func recordAuthorized(record sq.SessionRecord, c caller) bool {
	return headerAuthorized(record.Header, c)
}

func headerAuthorized(header session.SessionHeader, c caller) bool {
	if header.ID == c.id {
		return header.Cwd == c.header.Cwd
	}
	return c.header.Cwd != "" && header.Cwd == c.header.Cwd
}

// assertObservedTargetAuthorized rejects a payload whose observed header moved
// after pre-authorization.
func assertObservedTargetAuthorized(c caller, target session.SessionID, observed session.SessionHeader) error {
	if observed.ID != target || !headerAuthorized(observed, c) {
		return unauthorizedTarget()
	}
	return nil
}

// authorizeSessionIDs returns the subset of ids visible to the caller.
func authorizeSessionIDs(ctx cordis.Context, service queryService, c caller, ids []session.SessionID, signal context.Context) (map[session.SessionID]bool, error) {
	unique := []session.SessionID{}
	seen := map[session.SessionID]bool{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	authorized := map[session.SessionID]bool{}
	if seen[c.id] {
		authorized[c.id] = true
	}
	other := []*string{}
	requested := map[session.SessionID]bool{}
	for _, id := range unique {
		if id != c.id {
			value := string(id)
			other = append(other, &value)
			requested[id] = true
		}
	}
	cwd := c.header.Cwd
	if cwd == "" || len(other) == 0 {
		return authorized, nil
	}
	records, err := call(ctx, signal, "session-id authorization", func() ([]sq.SessionRecord, error) {
		return service.FilterSessions(signal, []sq.SessionResultFilter{
			{Kind: sq.FilterID, Values: other},
			{Kind: sq.FilterCwd, Values: []*string{&cwd}},
		})
	})
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		if requested[record.Header.ID] && recordAuthorized(record, c) {
			authorized[record.Header.ID] = true
		}
	}
	return authorized, nil
}

// readTitles observes every id's title, annotating per-item failures.
func readTitles(ctx cordis.Context, service queryService, c caller, ids []session.SessionID, signal context.Context) (map[session.SessionID]titleView, error) {
	result := map[session.SessionID]titleView{}
	observations, err := call(ctx, signal, "title observation", func() ([]sq.SessionTitleObservationResult, error) {
		return service.ReadTitleSnapshots(signal, ids)
	})
	if err != nil {
		return nil, err
	}
	for _, observation := range observations {
		if observation.Status == sq.StatusRejected {
			view, err := unavailableTitle(ctx, observation.Reason)
			if err != nil {
				return nil, err
			}
			result[observation.SessionID] = view
			continue
		}
		if observation.Value == nil {
			return nil, genericFailure()
		}
		if err := assertObservedTargetAuthorized(c, observation.SessionID, observation.Value.Session); err != nil {
			return nil, err
		}
		text := "untitled"
		if observation.Value.Title != nil {
			text = observation.Value.Title.Title
		}
		result[observation.SessionID] = titleView{text: text}
	}
	return result, nil
}

// readTitle observes one id's title.
func readTitle(ctx cordis.Context, service queryService, c caller, id session.SessionID, signal context.Context) (titleView, error) {
	titles, err := readTitles(ctx, service, c, []session.SessionID{id}, signal)
	if err != nil {
		return titleView{}, err
	}
	return titleOf(titles, id), nil
}

// titleOf reads one entry of a complete title map.
func titleOf(titles map[session.SessionID]titleView, id session.SessionID) titleView {
	return titles[id]
}

// unavailableTitle sanitizes a per-item title failure; an authorization
// failure is never downgraded.
func unavailableTitle(ctx cordis.Context, failure error) (titleView, error) {
	sanitized := sanitizeError(ctx, "title observation item", failure)
	code := errorCode(sanitized)
	if code == codeToolUnauthorized {
		return titleView{}, sanitized
	}
	return titleView{text: "untitled", unavailableCode: code}, nil
}

// authorizeDescendants projects the visible lineage, replacing each
// unauthorized subtree with one nil marker, without recursion.
func authorizeDescendants(nodes []*sq.SessionLineageNode, c caller) []*authorizedDescendant {
	type frame struct {
		node   *sq.SessionLineageNode
		target *[]*authorizedDescendant
	}
	result := []*authorizedDescendant{}
	pending := []frame{}
	for index := len(nodes) - 1; index >= 0; index-- {
		pending = append(pending, frame{node: nodes[index], target: &result})
	}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if !recordAuthorized(current.node.Session, c) {
			*current.target = append(*current.target, nil)
			continue
		}
		projected := &authorizedDescendant{record: current.node.Session, descendants: []*authorizedDescendant{}}
		*current.target = append(*current.target, projected)
		for index := len(current.node.Descendants) - 1; index >= 0; index-- {
			pending = append(pending, frame{node: current.node.Descendants[index], target: &projected.descendants})
		}
	}
	return result
}

// visitDescendants is the source-preorder walk with depths, without
// recursion.
func visitDescendants(nodes []*authorizedDescendant) []descendantVisit {
	visits := []descendantVisit{}
	pending := []descendantVisit{}
	for index := len(nodes) - 1; index >= 0; index-- {
		pending = append(pending, descendantVisit{node: nodes[index]})
	}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		visits = append(visits, current)
		if current.node == nil {
			continue
		}
		for index := len(current.node.descendants) - 1; index >= 0; index-- {
			pending = append(pending, descendantVisit{node: current.node.descendants[index], depth: current.depth + 1})
		}
	}
	return visits
}

// descendantIDs lists every visible descendant id in preorder.
func descendantIDs(nodes []*authorizedDescendant) []session.SessionID {
	ids := []session.SessionID{}
	for _, visit := range visitDescendants(nodes) {
		if visit.node != nil {
			ids = append(ids, visit.node.record.Header.ID)
		}
	}
	return ids
}

// titleText renders a title view with its unavailable annotation.
func titleText(view titleView) string {
	if view.unavailableCode == "" {
		return view.text
	}
	return view.text + " (title unavailable: " + view.unavailableCode + ")"
}
