// Port of DSH packages/api/session-controller/src/history/controller.ts.
//
// Independent Session snapshots and passive event subscriptions: exact reads
// at a cut (events/page), the projection baseline read, the two passive
// streams, and the bounded assistant-output read the wait path reuses.

package sessioncontroller

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
)

// HistoryController reads Snapshot pages and owns the passive streams; the
// snapshots do not share lifetime with the subscriptions.
type HistoryController struct {
	ctx cordis.Context

	// StreamsListener is the reconnect state for this controller's assistant
	// subscriptions.
	StreamsListener *SessionAssistantStreamsListener

	// observeSession observes one Session through the session-query service;
	// nil = the composed service. Tests substitute it to hold the opening
	// observation open while Assistant frames arrive (PARITY: the Go seam for
	// DSH's `vi.spyOn(ctx.sessionQuery, 'observeSession')`).
	observeSession func(
		sessionID session.SessionID,
		options sessionquery.SessionObservationOptions,
	) (*sessionquery.SessionObservation, error)
}

// observe is usingObservation's one read: the substituted seam or the
// composed session-query service.
func (h *HistoryController) observe(
	sessionID session.SessionID,
	options sessionquery.SessionObservationOptions,
) (*sessionquery.SessionObservation, error) {
	if h.observeSession != nil {
		return h.observeSession(sessionID, options)
	}
	query, ok := cordis.Get(h.ctx, sessionquery.Key)
	if !ok || query == nil {
		return nil, gateway.NewRemoteError("gateway/internal", "sessionQuery is unavailable", map[string]any{})
	}
	return query.ObserveSession(sessionID, options)
}

// NewHistoryController builds the controller and its assistant-stream
// observation.
func NewHistoryController(ctx cordis.Context) (*HistoryController, error) {
	streams, err := newSessionAssistantStreamsListener(ctx)
	if err != nil {
		return nil, err
	}
	return &HistoryController{ctx: ctx, StreamsListener: streams}, nil
}

// Events reads a passive page of Session events at an exact cut.
func (h *HistoryController) Events(request SessionPageRequest, signal context.Context) (SessionEventsPage, error) {
	spec, maxMessages, err := resolveHistoryRequest(request)
	if err != nil {
		return SessionEventsPage{}, err
	}
	var page SessionEventsPage
	err = h.usingObservation(AddressID(request.Address), request.Address.Kind == AddressSubagent, signal,
		func(observation *sessionquery.SessionObservation) error {
			if err := validateObservationAddress(request.Address, observation); err != nil {
				return err
			}
			computed, err := historyOf(observation, spec, maxMessages)
			if err != nil {
				return err
			}
			page = computed
			return nil
		})
	if err != nil {
		if remote := gateway.RemoteErrorOf(err); remote != nil && remote.Code == "session/not-found" {
			return SessionEventsPage{}, rejectNotFound(request.Address)
		}
		return SessionEventsPage{}, err
	}
	return page, nil
}

// ObserveEvent streams subscription readiness followed by event frames; the
// readiness does not establish existence.
func (h *HistoryController) ObserveEvent(
	request SessionObserveEventRequest,
	signal context.Context,
	yield func(SessionEventFrame) error,
) error {
	listener, err := newEventListener(h.ctx, AddressID(request.Address), signal, nil)
	if err != nil {
		return err
	}
	defer listener.dispose()
	if err := yield(SessionEventFrame{Type: "ready"}); err != nil {
		return err
	}
	for {
		value, ok, err := listener.buffer.next(signal)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		entry, ok := value.(SessionEventEntry)
		if !ok {
			continue
		}
		if err := yield(SessionEventFrame{Type: "event", Entry: &entry}); err != nil {
			return err
		}
	}
}

// liveProjectionSnapshot contains a projection unit that throws, so one
// failing unit fails the read instead of unwinding the caller (DSH: the
// `snapshot()` rejection, not a process-level throw).
func liveProjectionSnapshot(
	registry *sp.SessionProjectionRegistry, live *session.Session,
) (snapshot sp.ProjectionSnapshot, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if failure, ok := recovered.(error); ok {
				err = failure
				return
			}
			err = fmt.Errorf("%v", recovered)
		}
	}()
	return registry.Snapshot(live, nil)
}

// Projections reads exact projections, returning cache hints only when
// migration is required.
func (h *HistoryController) Projections(request SessionProjectionsRequest, signal context.Context) (any, error) {
	sessionID := request.SessionID
	if sessionID == "" {
		return nil, gateway.NewRemoteError("gateway/bad-request", "sessionId must not be empty", map[string]any{})
	}
	if aborted(signal) != nil {
		// DSH `signal.throwIfAborted()` inside the guarded block maps to the
		// Remote cancellation code, not to the bare context error.
		return nil, gateway.NewRemoteError("gateway/cancelled",
			"Session projection read was cancelled", map[string]any{})
	}
	if live, ok := sessionsOf(h.ctx).Get(sessionID); ok {
		projections, ok := cordis.Get(h.ctx, sp.Key)
		if !ok || projections == nil {
			return nil, gateway.NewRemoteError("gateway/internal", "Session projection read failed", map[string]any{})
		}
		snapshot, err := liveProjectionSnapshot(projections, live)
		if err != nil {
			// DSH's `await` rejects with whatever the projection registry
			// throws; the Gateway branch keeps that cause. A panicking unit
			// is the same failure (a thrown projection), never a crash.
			remote := gateway.NewRemoteError("gateway/internal", "Session projection read failed", map[string]any{})
			remote.Cause = err
			return nil, remote
		}
		return SessionProjectionsSequenced{
			Kind: "sequenced", AsOfSeq: snapshot.AsOfSeq,
			Values: mapSessionProjectionValues(snapshot.Values, projections.Keys()),
		}, nil
	}
	if persistence, ok := cordis.Get(h.ctx, sessionpersistence.Key); ok && persistence != nil {
		stored, err := persistence.Stat(signal, sessionID)
		if err == nil && stored != nil && stored.FormatStatus == sessionpersistence.FormatMigrationRequired {
			values := SessionProjectionValues{}
			if cache, ok := cordis.Get(h.ctx, sessionprojectioncache.Key); ok && cache != nil {
				if cached, found, err := cache.CachedSnapshot(stored.Header, nil); err == nil && found {
					order := []sp.ProjectionKey{}
					if projections, ok := cordis.Get(h.ctx, sp.Key); ok && projections != nil {
						order = projections.Keys()
					}
					values = mapSessionProjectionValues(cached.Values, order)
				}
			}
			return SessionProjectionsMigration{Kind: "migration-required", Values: values}, nil
		}
	}
	var result any
	err := h.usingObservation(sessionID, true, signal, func(observation *sessionquery.SessionObservation) error {
		baseline, err := projectionsOf(observation)
		if err != nil {
			return err
		}
		result = SessionProjectionsSequenced{
			Kind: "sequenced", AsOfSeq: baseline.AsOfSeq, Values: baseline.Values,
		}
		return nil
	})
	if err != nil {
		code := ""
		var queryError *sessionquery.SessionQueryError
		if errorsAs(err, &queryError) {
			code = queryError.Code
		}
		if code == sessionquery.CodeSessionNotFound {
			return nil, nil
		}
		if remote := gateway.RemoteErrorOf(err); remote != nil && remote.Code == "session/not-found" {
			return nil, nil
		}
		if aborted(signal) != nil || code == sessionquery.CodeAborted {
			return nil, gateway.NewRemoteError("gateway/cancelled",
				"Session projection read was cancelled", map[string]any{})
		}
		if remote := gateway.RemoteErrorOf(err); remote != nil {
			return nil, err
		}
		return nil, gateway.NewRemoteError("gateway/internal", "Session projection read failed", map[string]any{})
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ObserveProjections streams readiness followed by one change frame per
// committed event.
func (h *HistoryController) ObserveProjections(
	request SessionProjectionsRequest,
	signal context.Context,
	yield func(SessionProjectionFrame) error,
) error {
	listener, err := newProjectionListener(h.ctx, request.SessionID, signal)
	if err != nil {
		return err
	}
	defer listener.dispose()
	if err := yield(SessionProjectionFrame{Type: "ready"}); err != nil {
		return err
	}
	for {
		value, ok, err := listener.buffer.next(signal)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		change, ok := value.(SessionProjectionChangeFrame)
		if !ok {
			continue
		}
		if err := yield(SessionProjectionFrame{
			Type: "projection", Seq: change.Seq, Changes: change.Changes,
		}); err != nil {
			return err
		}
	}
}

// AssistantOutput reads bounded committed assistant messages through a
// stopping cursor.
func (h *HistoryController) AssistantOutput(
	sessionID session.SessionID,
	afterSeq int,
	throughSeq int,
	maxMessages int,
	signal context.Context,
) (SessionWaitOutput, error) {
	var output SessionWaitOutput
	err := h.usingObservation(sessionID, false, signal, func(observation *sessionquery.SessionObservation) error {
		if throughSeq > observation.Cursor {
			return gateway.NewRemoteError("gateway/internal", "Session history no longer covers the wait cursor", map[string]any{})
		}
		records := make([]SessionEventEntry, 0, maxMessages)
		events := observation.Events()
		for index := throughSeq; index > afterSeq; index-- {
			if index < 0 || index >= len(events) {
				continue
			}
			event := events[index]
			if event.Type != session.EventAssistantMessage || !session.IsAppendSurfaceEvent(event) {
				continue
			}
			if len(records) == maxMessages {
				output = SessionWaitOutput{Records: records, Truncated: true}
				return nil
			}
			records = append(records, entryFor(event))
		}
		output = SessionWaitOutput{Records: records, Truncated: false}
		return nil
	})
	if err != nil {
		return SessionWaitOutput{}, err
	}
	return output, nil
}

// usingObservation acquires a read without activating a Session; projections
// are opt-in.
func (h *HistoryController) usingObservation(
	sessionID session.SessionID,
	projection bool,
	signal context.Context,
	callback func(*sessionquery.SessionObservation) error,
) error {
	query, ok := cordis.Get(h.ctx, sessionquery.Key)
	if !ok || query == nil {
		return gateway.NewRemoteError("gateway/internal", "sessionQuery is unavailable", map[string]any{})
	}
	mode := sessionquery.ProjectionModeNone
	if projection {
		mode = sessionquery.ProjectionModeAll
	}
	observation, err := h.observe(sessionID, sessionquery.SessionObservationOptions{
		Signal: signal, ProjectionMode: mode,
	})
	if err != nil {
		var queryError *sessionquery.SessionQueryError
		if errorsAs(err, &queryError) {
			switch queryError.Code {
			case sessionquery.CodeSessionNotFound:
				return gateway.NewRemoteError("session/not-found",
					fmt.Sprintf("session %q not found", sessionID),
					map[string]any{"sessionId": string(sessionID)})
			case sessionquery.CodeAborted:
				return gateway.NewRemoteError("gateway/cancelled", queryError.Message, map[string]any{})
			}
		}
		return err
	}
	defer observation.Dispose()
	if err := aborted(signal); err != nil {
		return err
	}
	return callback(observation)
}

// validateObservationAddress validates an address against the exact read.
func validateObservationAddress(address SessionAddress, observation *sessionquery.SessionObservation) error {
	if observation.Header.Cwd == "" {
		return rejectNotFound(address)
	}
	return validateAddress(address, observation.Header, observation.InheritedEventCount, observation.Projections)
}

// historyOf converts a borrowed observation to one page without retaining it.
func historyOf(
	observation *sessionquery.SessionObservation,
	request SessionPageRequest,
	maxMessages int,
) (SessionEventsPage, error) {
	cursor := observation.Cursor
	if request.ThroughSeq != nil {
		cursor = *request.ThroughSeq
	}
	if cursor > observation.Cursor {
		return SessionEventsPage{}, gateway.NewRemoteError("gateway/bad-request",
			fmt.Sprintf("session history cut %d exceeds %d", cursor, observation.Cursor), map[string]any{})
	}
	var before *session.SessionLogOffset
	if request.BeforeSeq != nil {
		offset := session.SessionLogOffset(*request.BeforeSeq)
		before = &offset
	}
	events, hasMore := paginate(observation.Events(), before, maxMessages, cursor, request.TurnWindow)
	return SessionEventsPage{Cursor: cursor, Records: pageRecords(events), HasMore: hasMore}, nil
}

// projectionsOf converts the projection baseline of one observation.
func projectionsOf(observation *sessionquery.SessionObservation) (SessionProjectionBaseline, error) {
	if observation.Projections == nil {
		return SessionProjectionBaseline{}, gateway.NewRemoteError(
			"session/projections-unavailable", "Session projections are unavailable", map[string]any{})
	}
	return SessionProjectionBaseline{
		AsOfSeq: observation.Projections.AsOfSeq,
		Values:  rawProjectionValues(observation.Projections.Values),
	}, nil
}

// rawProjectionValues projects a snapshot's values in registration order.
func rawProjectionValues(values sp.SessionProjectionValues) SessionProjectionValues {
	return mapSessionProjectionValues(values, nil)
}
