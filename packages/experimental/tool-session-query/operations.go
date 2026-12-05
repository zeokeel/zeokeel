// Port of DSH packages/experimental/tool-session-query/src/operations.ts.
//
// Tool operation orchestration over session-query service capabilities.

package toolsessionquery

import (
	"context"
	"math"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	sq "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// EventSearchArgs is one `session_event_search` call.
type EventSearchArgs struct {
	SessionID  *string   `json:"session_id"`
	Query      string    `json:"query"`
	SeqFrom    *float64  `json:"seq_from"`
	SeqTo      *float64  `json:"seq_to"`
	TimeFrom   *string   `json:"time_from"`
	TimeTo     *string   `json:"time_to"`
	EventTypes *[]string `json:"event_types"`
	Surfaces   *[]string `json:"surfaces"`
}

// SessionTargetArgs is one `session_trace` call.
type SessionTargetArgs struct {
	SessionID *string `json:"session_id"`
}

// EventTargetArgs is one `session_event_trace` call.
type EventTargetArgs struct {
	SessionID *string `json:"session_id"`
	Seq       float64 `json:"seq"`
}

// EventReadArgs is one `session_event_read` call.
type EventReadArgs struct {
	SessionID *string  `json:"session_id"`
	Seq       float64  `json:"seq"`
	Before    *float64 `json:"before"`
	After     *float64 `json:"after"`
}

// operations binds the five tool bodies to their context and service lookup.
type operations struct {
	ctx     cordis.Context
	service func() (queryService, error)
}

func (o *operations) executeSessionSearch(args SessionSearchArgs, exec *tools.ToolExecution, maxResults int) (string, error) {
	signal := exec.Signal
	c, err := callerOf(exec, o.ctx)
	if err != nil {
		return "", err
	}
	cwd := c.header.Cwd
	if cwd == "" {
		return "", dsherror.New("cross-session search is unavailable because the caller session has no workspace", codeToolUnauthorized, nil)
	}
	query, err := normalizeQuery(args.Query)
	if err != nil {
		return "", err
	}
	sessionFilters, err := buildSessionFilters(args)
	if err != nil {
		return "", err
	}
	eventFilters, err := buildEventFilters(eventFilterInput{
		seqFrom: args.EventSeqFrom, seqTo: args.EventSeqTo,
		timeFrom: args.EventTimeFrom, timeTo: args.EventTimeTo,
		eventTypes: args.EventTypes, surfaces: args.EventSurfaces,
	})
	if err != nil {
		return "", err
	}
	requestedParentIDs, err := materializeParentSessionIDs(args.ParentSessionIDs)
	if err != nil {
		return "", err
	}
	service, err := o.service()
	if err != nil {
		return "", err
	}
	includeRoots := args.IncludeRootSessions != nil && *args.IncludeRootSessions
	if requestedParentIDs != nil || includeRoots {
		authorizedParentIDs := map[session.SessionID]bool{}
		if requestedParentIDs != nil {
			authorizedParentIDs, err = authorizeSessionIDs(o.ctx, service, c, requestedParentIDs, signal)
			if err != nil {
				return "", err
			}
		}
		parentValues := []*string{}
		for _, id := range requestedParentIDs {
			if authorizedParentIDs[id] {
				value := string(id)
				parentValues = append(parentValues, &value)
			}
		}
		if includeRoots {
			parentValues = append(parentValues, nil)
		}
		if len(parentValues) == 0 {
			return formatEmptySessionSearch(), nil
		}
		sessionFilters = append(sessionFilters, sq.SessionResultFilter{Kind: sq.FilterParent, Values: parentValues})
	}
	sessionFilters = append(sessionFilters, sq.SessionResultFilter{Kind: sq.FilterCwd, Values: []*string{&cwd}})
	collected, err := collectPages(maxResults, signal,
		func(cursor sq.SessionSearchCursor) ([]sq.SessionSearchHit, sq.SessionSearchCursor, error) {
			page, err := call(o.ctx, signal, "session search", func() (sq.SessionSearchPage[sq.SessionSearchHit], error) {
				return service.SearchSessions(signal, sq.SessionSearchRequest{
					Query: query, SessionFilters: sessionFilters, EventFilters: eventFilters, Cursor: cursor,
				})
			})
			return page.Items, page.NextCursor, err
		},
		func(hit sq.SessionSearchHit) bool {
			return hit.Header.ID != c.id && recordAuthorized(hit.SessionRecord, c)
		},
	)
	if err != nil {
		return "", err
	}
	parentIDs := []session.SessionID{}
	hitIDs := []session.SessionID{}
	for _, hit := range collected.items {
		if hit.Header.ParentSession != "" {
			parentIDs = append(parentIDs, hit.Header.ParentSession)
		}
		hitIDs = append(hitIDs, hit.Header.ID)
	}
	authorizedParents, err := authorizeSessionIDs(o.ctx, service, c, parentIDs, signal)
	if err != nil {
		return "", err
	}
	titles, err := readTitles(o.ctx, service, c, hitIDs, signal)
	if err != nil {
		return "", err
	}
	return formatSessionSearch(collected, titles, authorizedParents), nil
}

func (o *operations) executeEventSearch(args EventSearchArgs, exec *tools.ToolExecution, maxResults int) (string, error) {
	signal := exec.Signal
	c, err := callerOf(exec, o.ctx)
	if err != nil {
		return "", err
	}
	service, err := o.service()
	if err != nil {
		return "", err
	}
	sessionID := targetID(args.SessionID, c)
	if err := authorizeTarget(o.ctx, service, c, sessionID, signal); err != nil {
		return "", err
	}
	query, err := normalizeQuery(args.Query)
	if err != nil {
		return "", err
	}
	seqRange, err := sequenceRange(args.SeqFrom, args.SeqTo)
	if err != nil {
		return "", err
	}
	if sessionID == c.id {
		// A nil step start (no step started yet) caps the range to a
		// degenerate `to` the filter validation rejects — the loop never runs
		// tools outside a step.
		stepStart := 0.0
		if c.boundary != nil && c.boundary.LastStepStartSeq != nil {
			stepStart = float64(*c.boundary.LastStepStartSeq)
		}
		to := float64(maxSafeInteger)
		if seqRange.To != nil {
			to = *seqRange.To
		}
		capped := math.Min(to, stepStart-1)
		seqRange.To = &capped
	}
	title, err := readTitle(o.ctx, service, c, sessionID, signal)
	if err != nil {
		return "", err
	}
	if seqRange.From != nil && seqRange.To != nil && *seqRange.From > *seqRange.To {
		return formatEventSearch(sessionID, title, searchCollection[sq.SessionEventSearchHit]{}), nil
	}
	filters, err := buildEventFilters(eventFilterInput{
		seqFrom: seqRange.From, seqTo: seqRange.To,
		timeFrom: args.TimeFrom, timeTo: args.TimeTo,
		eventTypes: args.EventTypes, surfaces: args.Surfaces,
	})
	if err != nil {
		return "", err
	}
	collected, err := collectPages(maxResults, signal,
		func(cursor sq.SessionSearchCursor) ([]sq.SessionEventSearchHit, sq.SessionSearchCursor, error) {
			page, err := call(o.ctx, signal, "event search", func() (sq.SessionEventSearchPage, error) {
				return service.SearchEvents(signal, sq.SessionEventSearchRequest{
					SessionID: sessionID, Query: query, Filters: filters, Cursor: cursor,
				})
			})
			if err != nil {
				return nil, "", err
			}
			if err := assertObservedTargetAuthorized(c, sessionID, page.Session); err != nil {
				return nil, "", err
			}
			return page.Items, page.NextCursor, nil
		},
		func(sq.SessionEventSearchHit) bool { return true },
	)
	if err != nil {
		return "", err
	}
	return formatEventSearch(sessionID, title, collected), nil
}

func (o *operations) executeSessionTrace(args SessionTargetArgs, exec *tools.ToolExecution) (string, error) {
	signal := exec.Signal
	c, err := callerOf(exec, o.ctx)
	if err != nil {
		return "", err
	}
	service, err := o.service()
	if err != nil {
		return "", err
	}
	sessionID := targetID(args.SessionID, c)
	if err := authorizeTarget(o.ctx, service, c, sessionID, signal); err != nil {
		return "", err
	}
	trace, err := call(o.ctx, signal, "session lineage trace", func() (*sq.SessionLineageTrace, error) {
		return service.TraceSession(signal, sessionID)
	})
	if err != nil {
		return "", err
	}
	if err := assertObservedTargetAuthorized(c, sessionID, trace.Target.Header); err != nil {
		return "", err
	}
	ancestors := []sq.SessionRecord{}
	ancestorBoundary := false
	for _, ancestor := range trace.Ancestors {
		if !recordAuthorized(ancestor, c) {
			ancestorBoundary = true
			break
		}
		ancestors = append(ancestors, ancestor)
	}
	if len(ancestors) == len(trace.Ancestors) && !trace.Complete {
		ancestorBoundary = true
	}
	descendants := authorizeDescendants(trace.Descendants, c)
	visibleIDs := []session.SessionID{trace.Target.Header.ID}
	for _, record := range ancestors {
		visibleIDs = append(visibleIDs, record.Header.ID)
	}
	visibleIDs = append(visibleIDs, descendantIDs(descendants)...)
	titles, err := readTitles(o.ctx, service, c, visibleIDs, signal)
	if err != nil {
		return "", err
	}
	return formatSessionTrace(trace, ancestors, ancestorBoundary, descendants, titles), nil
}

func (o *operations) executeEventTrace(args EventTargetArgs, exec *tools.ToolExecution) (string, error) {
	signal := exec.Signal
	if err := assertNonNegativeSafeInteger("seq", args.Seq); err != nil {
		return "", err
	}
	seq := session.SessionSeq(args.Seq)
	c, err := callerOf(exec, o.ctx)
	if err != nil {
		return "", err
	}
	service, err := o.service()
	if err != nil {
		return "", err
	}
	sessionID := targetID(args.SessionID, c)
	if err := authorizeTarget(o.ctx, service, c, sessionID, signal); err != nil {
		return "", err
	}
	trace, err := call(o.ctx, signal, "event trace", func() (*sq.SessionEventTraceObservation, error) {
		return service.TraceEvent(signal, sq.SessionEventTraceRequest{SessionID: sessionID, Seq: seq})
	})
	if err != nil {
		return "", err
	}
	if err := assertObservedTargetAuthorized(c, sessionID, trace.Session); err != nil {
		return "", err
	}
	title, err := readTitle(o.ctx, service, c, sessionID, signal)
	if err != nil {
		return "", err
	}
	return formatEventTrace(sessionID, title, trace), nil
}

func (o *operations) executeEventRead(args EventReadArgs, exec *tools.ToolExecution) (string, error) {
	signal := exec.Signal
	if err := assertNonNegativeSafeInteger("seq", args.Seq); err != nil {
		return "", err
	}
	seq := session.SessionSeq(args.Seq)
	if args.Before != nil {
		if err := assertNonNegativeSafeInteger("before", *args.Before); err != nil {
			return "", err
		}
	}
	if args.After != nil {
		if err := assertNonNegativeSafeInteger("after", *args.After); err != nil {
			return "", err
		}
	}
	c, err := callerOf(exec, o.ctx)
	if err != nil {
		return "", err
	}
	service, err := o.service()
	if err != nil {
		return "", err
	}
	sessionID := targetID(args.SessionID, c)
	if err := authorizeTarget(o.ctx, service, c, sessionID, signal); err != nil {
		return "", err
	}
	request := sq.SessionEventReadRequest{SessionID: sessionID, Seq: seq}
	if args.Before != nil {
		before := int(*args.Before)
		request.Before = &before
	}
	if args.After != nil {
		after := int(*args.After)
		request.After = &after
	}
	window, err := call(o.ctx, signal, "event read", func() (*sq.SessionEventWindow, error) {
		return service.ReadEvent(signal, request)
	})
	if err != nil {
		return "", err
	}
	if err := assertObservedTargetAuthorized(c, sessionID, window.Session); err != nil {
		return "", err
	}
	title, err := readTitle(o.ctx, service, c, sessionID, signal)
	if err != nil {
		return "", err
	}
	return formatEventRead(sessionID, title, window), nil
}

// collectPages drains internal cursor pages up to the authorized result cap,
// rejecting a repeated cursor instead of looping.
func collectPages[T any](
	maxResults int,
	signal context.Context,
	request func(cursor sq.SessionSearchCursor) ([]T, sq.SessionSearchCursor, error),
	accept func(item T) bool,
) (searchCollection[T], error) {
	items := []T{}
	seen := map[sq.SessionSearchCursor]bool{}
	var cursor sq.SessionSearchCursor
	for {
		if err := throwIfAborted(signal); err != nil {
			return searchCollection[T]{}, err
		}
		page, next, err := request(cursor)
		if err != nil {
			return searchCollection[T]{}, err
		}
		if err := throwIfAborted(signal); err != nil {
			return searchCollection[T]{}, err
		}
		for _, item := range page {
			if !accept(item) {
				continue
			}
			if len(items) == maxResults {
				return searchCollection[T]{items: items, capped: true}, nil
			}
			items = append(items, item)
		}
		if next == "" {
			return searchCollection[T]{items: items}, nil
		}
		if seen[next] {
			return searchCollection[T]{}, sq.NewSessionQueryError("session-search provider repeated a continuation cursor", sq.CodeInvalidCursor, nil)
		}
		seen[next] = true
		cursor = next
	}
}
