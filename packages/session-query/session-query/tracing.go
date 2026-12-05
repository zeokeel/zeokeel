// Port of DSH packages/session-query/session-query/src/tracing.ts: one-shot
// session-lineage and event-relationship tracing helpers.

package sessionquery

import (
	"fmt"
	"slices"
	"sync"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

type eventLogAnalysis struct {
	records           []SessionEventRecord
	replacedBy        map[session.SessionSeq]session.SessionSeq
	replacedEventSeqs map[session.SessionSeq][]session.SessionSeq
	currentSeqs       []session.SessionSeq
}

// eventRecords classifies a raw event log with one canonical surface fold.
func eventRecords(sessionID session.SessionID, events []session.SessionEvent) ([]SessionEventRecord, error) {
	analysis, err := analyzeEventLog(sessionID, events)
	if err != nil {
		return nil, err
	}
	return analysis.records, nil
}

// currentSurfaceEvents folds and returns the current model surface after
// validating the whole log.
func currentSurfaceEvents(sessionID session.SessionID, events []session.SessionEvent) ([]session.SessionEvent, error) {
	analysis, err := analyzeEventLog(sessionID, events)
	if err != nil {
		return nil, err
	}
	out := make([]session.SessionEvent, 0, len(analysis.currentSeqs))
	for _, seq := range analysis.currentSeqs {
		if int(seq) >= len(events) || events[seq].Seq != seq || !session.IsSurfaceEvent(events[seq]) {
			return nil, NewSessionQueryError(fmt.Sprintf("invalid session surface: current node %d is not a surface event", seq), CodeInvalidSurface, nil)
		}
		snapshot, err := session.SnapshotSessionEvent(events[seq])
		if err != nil {
			return nil, err
		}
		out = append(out, snapshot)
	}
	return out, nil
}

func eventNotFound(sessionID session.SessionID, seq session.SessionSeq) error {
	return NewSessionQueryError(fmt.Sprintf("session \"%s\" has no event at seq %d", sessionID, seq), CodeEventNotFound, nil)
}

// traceEvent traces one target after one canonical surface fold and
// whole-log validation.
func traceEvent(sessionID session.SessionID, events []session.SessionEvent, seq session.SessionSeq) (SessionEventTrace, error) {
	if seq < 0 || int(seq) >= len(events) || events[seq].Seq != seq {
		return SessionEventTrace{}, eventNotFound(sessionID, seq)
	}
	target := events[seq]
	analysis, err := analyzeEventLog(sessionID, events)
	if err != nil {
		return SessionEventTrace{}, err
	}
	chain := []session.SessionSeq{}
	replacement, ok := analysis.replacedBy[seq]
	for ok {
		chain = append(chain, replacement)
		replacement, ok = analysis.replacedBy[replacement]
	}
	derived := []session.SessionSeq{}
	for _, event := range events {
		if event.Seq <= seq {
			continue
		}
		if slices.Contains(event.SourceEventSeqs, seq) {
			derived = append(derived, event.Seq)
		}
	}
	trace := SessionEventTrace{
		Target:            analysis.records[seq],
		ReplacementChain:  chain,
		ReplacedEventSeqs: append([]session.SessionSeq{}, analysis.replacedEventSeqs[seq]...),
		SourceEventSeqs:   append([]session.SessionSeq{}, target.SourceEventSeqs...),
		DerivedEventSeqs:  derived,
	}
	if by, ok := analysis.replacedBy[seq]; ok {
		trace.ReplacedBy = &by
	}
	return trace, nil
}

// traceSession traces one target's known ancestry and recursively known
// descendants.
func traceSession(records []SessionRecord, sessionID session.SessionID) (SessionLineageTrace, error) {
	byID := make(map[session.SessionID]SessionRecord, len(records))
	for _, record := range records {
		byID[record.Header.ID] = record
	}
	target, ok := byID[sessionID]
	if !ok {
		return SessionLineageTrace{}, notFound(sessionID, nil)
	}
	ancestors := []SessionRecord{}
	seen := map[session.SessionID]bool{sessionID: true}
	var unresolved session.SessionID
	parentID := target.Header.ParentSession
	for parentID != "" {
		if seen[parentID] {
			return SessionLineageTrace{}, NewSessionQueryError(fmt.Sprintf("session lineage contains a cycle at \"%s\"", parentID), CodeInvalidLineage, nil)
		}
		seen[parentID] = true
		parent, ok := byID[parentID]
		if !ok {
			unresolved = parentID
			break
		}
		ancestors = append(ancestors, parent)
		parentID = parent.Header.ParentSession
	}
	childrenByParent := map[session.SessionID][]SessionRecord{}
	for _, record := range records {
		if parent := record.Header.ParentSession; parent != "" {
			childrenByParent[parent] = append(childrenByParent[parent], record)
		}
	}
	for _, children := range childrenByParent {
		slices.SortStableFunc(children, func(a, b SessionRecord) int {
			if a.Header.CreatedAt != b.Header.CreatedAt {
				if a.Header.CreatedAt < b.Header.CreatedAt {
					return -1
				}
				return 1
			}
			return localeCompare(string(a.Header.ID), string(b.Header.ID))
		})
	}
	trace := SessionLineageTrace{
		Target:      cloneRecord(target),
		Ancestors:   make([]SessionRecord, len(ancestors)),
		Descendants: buildDescendants(childrenByParent, sessionID),
	}
	for i, ancestor := range ancestors {
		trace.Ancestors[i] = cloneRecord(ancestor)
	}
	if unresolved != "" {
		trace.UnresolvedParentID = unresolved
		return trace, nil
	}
	trace.Complete = true
	root := target
	if len(ancestors) > 0 {
		root = ancestors[len(ancestors)-1]
	}
	cloned := cloneRecord(root)
	trace.Root = &cloned
	return trace, nil
}

func analyzeEventLog(sessionID session.SessionID, events []session.SessionEvent) (eventLogAnalysis, error) {
	folded, err := foldSurface(events)
	if err != nil {
		return eventLogAnalysis{}, err
	}
	current := map[session.SessionSeq]bool{}
	for _, seq := range folded.Nodes {
		current[seq] = true
	}
	analysis := eventLogAnalysis{
		replacedBy:        map[session.SessionSeq]session.SessionSeq{},
		replacedEventSeqs: map[session.SessionSeq][]session.SessionSeq{},
		currentSeqs:       slices.Clone(folded.Nodes),
	}
	for _, replacement := range folded.Replacements {
		analysis.replacedEventSeqs[replacement.Seq] = replacement.ShadowedSeqs
		for _, removed := range replacement.ShadowedSeqs {
			analysis.replacedBy[removed] = replacement.Seq
		}
	}
	analysis.records = make([]SessionEventRecord, len(events))
	for i, event := range events {
		surface := SurfaceLogOnly
		if current[event.Seq] {
			surface = SurfaceCurrent
		} else if _, ok := analysis.replacedBy[event.Seq]; ok {
			surface = SurfaceShadowed
		}
		analysis.records[i] = SessionEventRecord{SessionID: sessionID, Seq: event.Seq, Type: event.Type, Time: event.Time, Surface: surface}
	}
	return analysis, nil
}

// buildDescendants builds the descendant forest iteratively (no recursion
// depth limit).
func buildDescendants(childrenByParent map[session.SessionID][]SessionRecord, sessionID session.SessionID) []*SessionLineageNode {
	type frame struct {
		sessionID   session.SessionID
		descendants *[]*SessionLineageNode
	}
	descendants := []*SessionLineageNode{}
	stack := []frame{{sessionID, &descendants}}
	for len(stack) > 0 {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		nodes := []*SessionLineageNode{}
		for _, child := range childrenByParent[top.sessionID] {
			node := &SessionLineageNode{Session: cloneRecord(child), Descendants: []*SessionLineageNode{}}
			nodes = append(nodes, node)
			*top.descendants = append(*top.descendants, node)
		}
		for i := len(nodes) - 1; i >= 0; i-- {
			stack = append(stack, frame{nodes[i].Session.Header.ID, &nodes[i].Descendants})
		}
	}
	return descendants
}

func cloneRecord(record SessionRecord) SessionRecord {
	record.Header = cloneHeader(record.Header)
	return record
}

var (
	collatorMu sync.Mutex
	collator   = collate.New(language.Und)
)

// localeCompare is `String.prototype.localeCompare` (ICU root collation).
func localeCompare(a, b string) int {
	collatorMu.Lock()
	defer collatorMu.Unlock()
	return collator.CompareString(a, b)
}
