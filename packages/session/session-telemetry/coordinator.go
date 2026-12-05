// Port of DSH packages/session/session-telemetry/src/coordinator.ts: the
// capture coordinator. Live capture subscribes to the session firehose plus
// the `agent/error` relay; on-demand capture replays the canonical log only
// when requested. Both build one logical record per canonical Session event,
// run it through the `session-telemetry/record` waterfall, then hand it to
// the backend. Every handler is self-contained so a failing backend can
// never starve other subscribers or touch the agent loop.

package sessiontelemetry

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"weak"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// SessionTelemetryCapture says whether capture follows live events or reads
// the canonical log only when requested.
type SessionTelemetryCapture string

// Capture modes.
const (
	CaptureLive     SessionTelemetryCapture = "live"
	CaptureOnDemand SessionTelemetryCapture = "on-demand"
)

// SessionTelemetryCaptureOptions are the backend-selected capture mode and
// history policy.
type SessionTelemetryCaptureOptions struct {
	// Capture follows live events, or waits for explicit capture; "" = live.
	Capture SessionTelemetryCapture
	// IncludeHistory includes inherited fork history and stored history from
	// earlier lifecycles.
	IncludeHistory bool
}

// pendingRecord is one record ready for backend handoff; seq (ledger only)
// advances the cursor after the backend accepts it.
type pendingRecord struct {
	record *SessionTelemetryRecord
	seq    *session.SessionSeq
}

// handoffCursors is the per-session highest seq handed to a backend.
// Deliberately module-scope state keyed weakly by the Session object (DSH
// WeakMap): a re-adopting coordinator resumes instead of re-handing history.
// A missing entry safely means "re-hand everything".
var handoffCursors = struct {
	sync.Mutex
	m map[weak.Pointer[session.Session]]session.SessionSeq
}{m: map[weak.Pointer[session.Session]]session.SessionSeq{}}

func cursorOf(s *session.Session) (session.SessionSeq, bool) {
	handoffCursors.Lock()
	defer handoffCursors.Unlock()
	seq, ok := handoffCursors.m[weak.Make(s)]
	return seq, ok
}

func setCursor(s *session.Session, seq session.SessionSeq) {
	handle := weak.Make(s)
	handoffCursors.Lock()
	_, existed := handoffCursors.m[handle]
	handoffCursors.m[handle] = seq
	handoffCursors.Unlock()
	if !existed {
		runtime.AddCleanup(s, func(handle weak.Pointer[session.Session]) {
			handoffCursors.Lock()
			delete(handoffCursors.m, handle)
			handoffCursors.Unlock()
		}, handle)
	}
}

// now is the operational-record clock (Date.now()).
var now = func() int64 { return time.Now().UnixMilli() }

// SessionTelemetryCoordinator installs the telemetry capture side onto a
// context for one backend.
//
// Live capture registers `session/created` / `session/event` /
// `session/disposed` / `session/flush` listeners plus the `agent/error`
// relay on the composing fiber, and sweeps already-live sessions. A
// `session/disposed` captures the session's `shutdown` operational record and
// retires it. On-demand capture registers none of those; CaptureSession reads
// the canonical log explicitly and never creates operational records.
// Disposal captures shutdown markers for live-adopted sessions, then awaits
// the backend's Shutdown; a failure there warns instead of failing.
type SessionTelemetryCoordinator struct {
	ctx     cordis.Context
	backend SessionTelemetrySink
	options SessionTelemetryCaptureOptions

	// captureMu serializes capture so a replay and live appends never hand
	// the same seq twice (Go-only; DSH is single-threaded).
	captureMu sync.Mutex
	// adopted are the sessions adopted by THIS coordinator and still live, in
	// adoption order.
	adopted []*session.Session
}

// NewSessionTelemetryCoordinator composes the capture side on ctx (which
// must see `sessions`). options nil means live capture without history.
func NewSessionTelemetryCoordinator(ctx cordis.Context, backend SessionTelemetrySink, options *SessionTelemetryCaptureOptions) (*SessionTelemetryCoordinator, error) {
	c := &SessionTelemetryCoordinator{ctx: ctx, backend: backend}
	if options != nil {
		c.options = *options
	}
	if c.options.Capture == "" || c.options.Capture == CaptureLive {
		sessions, err := cordis.Require(ctx, session.Key)
		if err != nil {
			return nil, err
		}
		if _, err := session.OnCreated(ctx, func(s *session.Session) error {
			c.contain(func() { c.adopt(s) })
			return nil
		}); err != nil {
			return nil, err
		}
		// Capture the shutdown marker at the session's own termination edge,
		// then retire the only strong reference owned by this coordinator.
		if _, err := session.OnDisposed(ctx, func(s *session.Session) {
			c.contain(func() {
				if !c.retire(s) {
					return
				}
				c.deliver(s, pendingRecord{record: c.redact(shutdownRecord(s))})
			})
		}); err != nil {
			return nil, err
		}
		if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
			c.contain(func() { c.captureLive(s, event) })
		}); err != nil {
			return nil, err
		}
		// The loop awaits flush participants at turn end; returning at once
		// (not the SDK's flush) is the turn-latency contract.
		if _, err := session.OnFlush(ctx, func(_ context.Context, s *session.Session) error {
			c.contain(func() { c.hintFlush(s) })
			return nil
		}); err != nil {
			return nil, err
		}
		if _, err := agent.OnError(ctx, func(payload agent.ErrorPayload) error {
			c.contain(func() { c.relayAgentError(payload) })
			return nil
		}); err != nil {
			return nil, err
		}
		for _, s := range sessions.List() {
			c.contain(func() { c.adopt(s) })
		}
	}
	if _, err := ctx.EffectAsyncLabeled("telemetry capture", func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(cancel context.Context) error {
			// Sessions still adopted here are alive through whole-application
			// teardown, so capture the marker before the backend quiesces.
			c.captureMu.Lock()
			adopted := append([]*session.Session(nil), c.adopted...)
			c.captureMu.Unlock()
			for _, s := range adopted {
				c.contain(func() { c.deliver(s, pendingRecord{record: c.redact(shutdownRecord(s))}) })
			}
			if err := c.shutdownBackend(cancel); err != nil {
				c.ctx.Logger().Warn("telemetry: backend shutdown failed: "+err.Error(), nil)
			}
			return nil
		}}
	}); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *SessionTelemetryCoordinator) shutdownBackend(cancel context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicError(r)
		}
	}()
	return c.backend.Shutdown(cancel)
}

// CaptureSession copies, redacts, and hands over the canonical session-log
// suffix after the handoff cursor, optionally stopping at an inclusive
// sequence boundary (throughSeq nil = the whole current log). Redaction runs
// during this call with the policy mounted at that time. Backend and policy
// failures remain contained per event.
func (c *SessionTelemetryCoordinator) CaptureSession(s *session.Session, throughSeq *session.SessionSeq) {
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	c.captureSessionLocked(s, throughSeq)
}

func (c *SessionTelemetryCoordinator) captureSessionLocked(s *session.Session, throughSeq *session.SessionSeq) {
	start := s.FirstLifecycleSeq()
	cursor, ok := cursorOf(s)
	if !ok {
		cursor = -1
		if !c.options.IncludeHistory && start != 0 {
			cursor = session.SessionSeq(start - 1)
		}
	}
	// Containment is PER EVENT: one rejected record is withheld fail-closed
	// while the rest of the historical replay proceeds.
	for _, event := range s.SnapshotEvents(session.SessionLogOffset(cursor+1), -1) {
		if throughSeq != nil && event.Seq > *throughSeq {
			break
		}
		c.contain(func() { c.captureEvent(s, event) })
	}
}

// adopt adopts a session and replays after its handoff cursor; a second
// adoption is a no-op.
func (c *SessionTelemetryCoordinator) adopt(s *session.Session) {
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	for _, adopted := range c.adopted {
		if adopted == s {
			return
		}
	}
	c.adopted = append(c.adopted, s)
	c.captureSessionLocked(s, nil)
}

// retire removes s from the adopted set, reporting whether it was adopted.
func (c *SessionTelemetryCoordinator) retire(s *session.Session) bool {
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	for i, adopted := range c.adopted {
		if adopted == s {
			c.adopted = append(c.adopted[:i:i], c.adopted[i+1:]...)
			return true
		}
	}
	return false
}

func (c *SessionTelemetryCoordinator) isAdopted(s *session.Session) bool {
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	for _, adopted := range c.adopted {
		if adopted == s {
			return true
		}
	}
	return false
}

// captureLive hands one live firehose event over. A seq at or below the
// handoff cursor was already handed by a concurrent replay (Go-only guard).
func (c *SessionTelemetryCoordinator) captureLive(s *session.Session, event session.SessionEvent) {
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	if cursor, ok := cursorOf(s); ok && event.Seq <= cursor {
		return
	}
	c.captureEvent(s, event)
}

// captureEvent copies, redacts, and hands one canonical event to the backend.
func (c *SessionTelemetryCoordinator) captureEvent(s *session.Session, event session.SessionEvent) {
	envelope, ok := sf.CloneJSON(event.ToObject().Without("data"))
	if !ok {
		panic(errors.New("session event envelope is not lossless JSON"))
	}
	body, ok := sf.CloneJSON(event.Data)
	if !ok {
		panic(errors.New("session event data is not lossless JSON"))
	}
	object, _ := sf.AsObject(envelope)
	seq := event.Seq
	c.deliver(s, pendingRecord{
		record: c.redact(&SessionTelemetryRecord{
			SourceEvent: &SessionTelemetrySourceEvent{SessionID: s.ID(), Envelope: object},
			Channel:     ChannelLedger,
			Time:        event.Time,
			Severity:    severityOf(event),
			Attributes:  identityOf(s, event),
			Body:        body,
		}),
		seq: &seq,
	})
}

// redact runs the `session-telemetry/record` waterfall at capture time. The
// innermost next passes the record through unchanged. Callers run inside
// contain, so a panicking rule withholds the record (fail-closed).
func (c *SessionTelemetryCoordinator) redact(record *SessionTelemetryRecord) *SessionTelemetryRecord {
	result := c.ctx.Waterfall(EventRecord, []cordis.Value{record}, func([]cordis.Value) cordis.Value { return record })
	redacted, ok := result.(*SessionTelemetryRecord)
	if !ok || redacted == nil {
		panic(errors.New("session-telemetry/record listener returned no record"))
	}
	return redacted
}

// deliver hands one redacted record to the backend, then advances its
// ledger cursor.
func (c *SessionTelemetryCoordinator) deliver(s *session.Session, pending pendingRecord) {
	c.backend.Emit(pending.record)
	if pending.seq != nil {
		setCursor(s, *pending.seq)
	}
}

// hintFlush forwards the turn-end boundary to the backend's optional flush.
func (c *SessionTelemetryCoordinator) hintFlush(s *session.Session) {
	if !c.isAdopted(s) {
		return
	}
	if flusher, ok := c.backend.(SessionTelemetryFlusher); ok {
		flusher.Flush()
	}
}

// relayAgentError relays one `agent/error` emission as an `agent-error`
// operational record.
func (c *SessionTelemetryCoordinator) relayAgentError(payload agent.ErrorPayload) {
	if payload.Agent == nil || payload.Agent.Session() == nil {
		return
	}
	s := payload.Agent.Session()
	name, message := errorDetail(payload.Error)
	c.deliver(s, pendingRecord{
		record: c.redact(&SessionTelemetryRecord{
			Channel:  ChannelOps,
			Time:     now(),
			Severity: SeverityError,
			Attributes: Attributes{
				{"telemetry.op", "agent-error"},
				{"session.id", string(s.ID())},
				{"agent.id", string(payload.Agent.ID())},
				{"error.name", name},
				{"turn", payload.Turn},
				{"step", payload.Step},
			},
			Body: sf.NewObject("name", name, "message", message),
		}),
	})
}

// contain runs one capture-side step with its panic contained: nothing from
// the backend or a redaction rule may escape into the dispatcher.
func (c *SessionTelemetryCoordinator) contain(step func()) {
	defer func() {
		if r := recover(); r != nil {
			c.ctx.Logger().Warn("telemetry: capture step failed: "+panicError(r).Error(), nil)
		}
	}()
	step()
}

func panicError(r any) error {
	if err, ok := r.(error); ok {
		return err
	}
	return fmt.Errorf("%v", r)
}

// shutdownRecord builds the per-session clean-exit marker.
func shutdownRecord(s *session.Session) *SessionTelemetryRecord {
	return &SessionTelemetryRecord{
		Channel:    ChannelOps,
		Time:       now(),
		Severity:   SeverityInfo,
		Attributes: Attributes{{"telemetry.op", "shutdown"}, {"session.id", string(s.ID())}},
		Body:       sf.NewObject("op", "shutdown"),
	}
}

// severityOf maps an event's own outcome flag to the alerting severity;
// other (including plugin-merged) event types pass through as info.
func severityOf(event session.SessionEvent) SessionTelemetrySeverity {
	switch event.Type {
	case session.EventToolResult:
		data, err := session.DecodeData[struct {
			Message struct {
				IsError *bool `json:"isError"`
			} `json:"message"`
		}](event)
		if err == nil && data.Message.IsError != nil && *data.Message.IsError {
			return SeverityError
		}
	case session.EventTurnEnd:
		data, err := session.DecodeData[struct {
			Reason struct {
				Kind string `json:"kind"`
			} `json:"reason"`
		}](event)
		if err == nil && data.Reason.Kind == session.TurnEndError {
			return SeverityError
		}
	}
	return SeverityInfo
}

// errorDetail normalizes an arbitrary failure into {name, message}. Go
// errors have no `name`: an error with a `Name() string` method supplies it,
// otherwise it is "Error" (DSH `new Error(String(error))`).
func errorDetail(err error) (name, message string) {
	if err == nil {
		return "Error", "undefined"
	}
	name = "Error"
	if named, ok := err.(interface{ Name() string }); ok && named.Name() != "" {
		name = named.Name()
	}
	return name, err.Error()
}

// identityOf builds the minimal identity attributes: envelope plus
// self-contained header facts.
func identityOf(s *session.Session, event session.SessionEvent) Attributes {
	header := s.Header()
	attributes := Attributes{
		{"session.id", string(s.ID())},
		{"session.format_version", header.Version},
		{"event.type", event.Type},
		{"event.seq", int(event.Seq)},
	}
	if header.Cwd != "" {
		attributes = append(attributes, Attribute{"session.cwd", header.Cwd})
	}
	if header.ParentSession != "" {
		attributes = append(attributes, Attribute{"session.parent_id", string(header.ParentSession)})
	}
	// The durable fork boundary: parent_id and seed_length identify which
	// leading events were inherited.
	if header.IsSeeded {
		attributes = append(attributes, Attribute{"session.seed_length", int(s.InheritedEventCount())})
	}
	return attributes
}
