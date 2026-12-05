// Port of DSH packages/api/session-controller/src/web/controller.ts.
//
// Web opening aggregation over one observation and a shared transforming
// buffer: a complete snapshot followed by gap-free durable event frames and
// optional assistant-stream frames.

package sessioncontroller

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

// WebController combines opening data and consumes transformed listener output
// from one queue.
type WebController struct {
	ctx     cordis.Context
	history *HistoryController
	promote func(observation *sessionquery.SessionObservation)
}

// NewWebController builds the follow owner.
func NewWebController(
	ctx cordis.Context,
	history *HistoryController,
	promote func(observation *sessionquery.SessionObservation),
) *WebController {
	return &WebController{ctx: ctx, history: history, promote: promote}
}

// Follow opens a history snapshot and follows uncovered history and assistant
// notifications.
func (w *WebController) Follow(
	request SessionFollowRequest,
	signal context.Context,
	yield func(any) error,
) error {
	sessionID := AddressID(request.Address)
	pageRequest := SessionPageRequest{
		Address: request.Address, MaxMessages: request.MaxMessages, TurnWindow: request.TurnWindow,
	}
	spec, maxMessages, err := resolveHistoryRequest(pageRequest)
	if err != nil {
		return err
	}
	queue, err := newListenerBuffer(w.ctx, signal)
	if err != nil {
		return err
	}
	defer queue.close()
	listener, err := newEventListener(w.ctx, sessionID, signal, queue)
	if err != nil {
		return err
	}
	defer listener.dispose()
	var assistant *AssistantStreamListener
	if request.AssistantStream {
		streams := w.history.StreamsListener
		assistant, err = streams.bind(w.ctx, sessionID, signal, queue)
		if err != nil {
			return err
		}
		defer assistant.dispose()
	}
	observation, err := w.history.usingObservationLease(sessionID, true, signal)
	if err != nil {
		if remote := gateway.RemoteErrorOf(err); remote != nil && remote.Code == "session/not-found" {
			return rejectNotFound(request.Address)
		}
		return err
	}
	if err := validateObservationAddress(request.Address, observation); err != nil {
		observation.Dispose()
		return err
	}
	historyPage, err := historyOf(observation, spec, maxMessages)
	if err != nil {
		observation.Dispose()
		return err
	}
	projections, err := projectionsOf(observation)
	if err != nil {
		observation.Dispose()
		return err
	}
	opening := SessionFollowSnapshot{
		Type: "snapshot", Header: observation.Header, Cursor: historyPage.Cursor,
		Records: historyPage.Records, HasMore: historyPage.HasMore, Projections: projections,
	}
	listener.setCursor(opening.Cursor)
	if assistant != nil {
		baseline, ordinal := assistant.snapshotState(func() SessionAssistantStreamBaseline {
			streams := w.history.StreamsListener
			streams.mu.Lock()
			stream := streams.streams[sessionID]
			streams.mu.Unlock()
			if stream == nil {
				return SessionAssistantStreamBaseline{}
			}
			return stream.snapshot()
		})
		opening.AssistantStream = &baseline
		assistant.setOrdinalCut(ordinal)
	}
	// Increments come from the queue, so the opening ends this lease in every
	// branch; activation continues on its own retained lease.
	if request.Activate && aborted(signal) == nil &&
		observation.Header.Origin != session.OriginSubagent && observation.Source == sessionquery.ObservationPrepared {
		promotion, err := observation.Retain()
		if err != nil {
			observation.Dispose()
			return err
		}
		observation.Dispose()
		if w.promote == nil {
			promotion.Dispose()
			return gateway.NewRemoteError("gateway/internal", "background activation is unavailable", map[string]any{})
		}
		w.promote(promotion)
	} else {
		observation.Dispose()
	}
	if err := yield(opening); err != nil {
		return err
	}
	for {
		value, ok, err := queue.next(signal)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if err := yield(value); err != nil {
			return err
		}
	}
}

// usingObservationLease acquires a read the caller disposes.
func (h *HistoryController) usingObservationLease(
	sessionID session.SessionID,
	projection bool,
	signal context.Context,
) (*sessionquery.SessionObservation, error) {
	query, ok := cordis.Get(h.ctx, sessionquery.Key)
	if !ok || query == nil {
		return nil, gateway.NewRemoteError("gateway/internal", "sessionQuery is unavailable", map[string]any{})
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
				return nil, gateway.NewRemoteError("session/not-found",
					queryError.Message, map[string]any{"sessionId": string(sessionID)})
			case sessionquery.CodeAborted:
				return nil, gateway.NewRemoteError("gateway/cancelled", queryError.Message, map[string]any{})
			}
		}
		return nil, err
	}
	if err := aborted(signal); err != nil {
		observation.Dispose()
		return nil, err
	}
	return observation, nil
}
