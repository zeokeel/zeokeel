// Port of DSH packages/compaction/compaction/src/index.ts.
//
// Compaction Service Definition (`ctx.compaction`): providers decide when to
// compact and replace a history range with one summary node by implementing
// CompactionEngine.

package compaction

import (
	"context"
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
)

// ServiceName is the DSH Context property (`ctx.compaction`).
const ServiceName = "compaction"

// Key resolves `ctx.compaction`.
var Key = cordis.NewServiceKey[CompactionEngine](ServiceName)

// CompactionTrigger is why automatic policy asks a backend to consider
// compaction.
type CompactionTrigger string

// The compaction triggers.
const (
	TriggerPressure        CompactionTrigger = "pressure"
	TriggerContextOverflow CompactionTrigger = "context-overflow"
)

// ManualCompactionErrorCode is an expected failure class of an explicit
// idle-session compaction request.
type ManualCompactionErrorCode string

// The manual compaction failure classes.
const (
	ErrBusy        ManualCompactionErrorCode = "busy"
	ErrCancelled   ManualCompactionErrorCode = "cancelled"
	ErrChanged     ManualCompactionErrorCode = "changed"
	ErrSummary     ManualCompactionErrorCode = "summary"
	ErrCommit      ManualCompactionErrorCode = "commit"
	ErrPersistence ManualCompactionErrorCode = "persistence"
)

// ManualCompactionError is an expected manual-compaction failure suitable
// for a direct human-command result. Shared durable-lock entry assertions
// may also return the `busy` subtype from automatic compaction paths.
type ManualCompactionError struct {
	// Code is the stable failure class.
	Code ManualCompactionErrorCode
	// Message is the backend diagnostic.
	Message string
	// Cause is the optional original failure.
	Cause error
}

// NewManualCompactionError creates one classified compaction failure.
func NewManualCompactionError(code ManualCompactionErrorCode, message string, cause error) *ManualCompactionError {
	return &ManualCompactionError{Code: code, Message: message, Cause: cause}
}

// Error implements error.
func (e *ManualCompactionError) Error() string { return e.Message }

// Unwrap returns the original failure.
func (e *ManualCompactionError) Unwrap() error { return e.Cause }

// Name is DSH `error.name`.
func (*ManualCompactionError) Name() string { return "ManualCompactionError" }

// AsManualCompactionError finds a ManualCompactionError in err's chain.
func AsManualCompactionError(err error) (*ManualCompactionError, bool) {
	var target *ManualCompactionError
	ok := errors.As(err, &target)
	return target, ok
}

// CompactionAgentOptions are the routing options compaction reads.
type CompactionAgentOptions struct {
	Provider string
	Model    string
}

// CompactionAgentContext is the minimal agent context compaction needs
// without depending on the agent package.
type CompactionAgentContext struct {
	Session *session.Session
	Options CompactionAgentOptions
}

// ManualCompactAgentContext is the agent capability required to serialize an
// explicit idle-session compaction against driver turns.
type ManualCompactAgentContext struct {
	CompactionAgentContext
	// RunMaintenance runs a non-turn maintenance operation only while the
	// agent is idle, withholding later waking input until it settles; it
	// fails synchronously when the agent is already active.
	RunMaintenance func(task func(signal context.Context) (any, error)) (any, error)
}

// EventSummaryError is the `compaction/summary-error` waterfall: recover a
// failed summary request by synchronously recording a durable change to its
// selected input. A listener returns true only after making progress, or
// calls next when it cannot recover.
const EventSummaryError = "compaction/summary-error"

// SummaryErrorPayload is the `compaction/summary-error` payload.
type SummaryErrorPayload struct {
	// Session contains the selected input.
	Session *session.Session
	// SourceEventSeqs are the selected message events in request order.
	SourceEventSeqs []session.SessionSeq
	// Error is the failure returned by the summarizer.
	Error error
	// Signal is the optional compaction cancellation signal.
	Signal context.Context
}

// summaryErrorFailure carries a listener's error (DSH: a throwing listener)
// through the waterfall to RecoverSummaryError.
type summaryErrorFailure struct{ err error }

// OnSummaryError registers one `compaction/summary-error` recovery listener
// owned by ctx's fiber. A returned error rejects the dispatch (DSH: the
// listener throws), and next reports a downstream listener's error.
func OnSummaryError(ctx cordis.Context, listener func(payload SummaryErrorPayload, next func() (bool, error)) (bool, error)) (*cordis.Disposer, error) {
	return ctx.OnWaterfall(EventSummaryError, func(args []cordis.Value, next *cordis.WaterfallNext) cordis.Value {
		var payload SummaryErrorPayload
		if len(args) > 0 {
			payload, _ = args[0].(SummaryErrorPayload)
		}
		recovered, err := listener(payload, func() (bool, error) {
			return summaryErrorResult(next.Next())
		})
		if err != nil {
			return summaryErrorFailure{err}
		}
		return recovered
	})
}

func summaryErrorResult(value cordis.Value) (bool, error) {
	if failure, ok := value.(summaryErrorFailure); ok {
		return false, failure.err
	}
	recovered, _ := value.(bool)
	return recovered, nil
}

// RecoverSummaryError dispatches `compaction/summary-error`; false when no
// listener made progress, an error when a listener failed.
func RecoverSummaryError(ctx cordis.Context, payload SummaryErrorPayload) (bool, error) {
	return summaryErrorResult(ctx.Waterfall(EventSummaryError, []cordis.Value{payload}, func([]cordis.Value) cordis.Value { return false }))
}

// CompactionEngine is the abstract compaction service. Implementations own
// trigger policy, retention, and summarization. A successful run replaces
// the selected surface span with one summary node (a `user/message` whose
// source is CompactCheckpointSource) and prevents concurrent compaction of
// the same session. Load one implementation per context as
// `ctx.compaction`.
type CompactionEngine interface {
	// CompactIfNeeded considers automatic compaction for one explicit
	// trigger; nil when no safe range can be compacted.
	CompactIfNeeded(agent CompactionAgentContext, trigger CompactionTrigger, signal context.Context) (*CompactionResult, error)
	// CompactNow explicitly compacts useful history even below automatic
	// pressure thresholds; nil when no safe useful range exists. Expected
	// failures are *ManualCompactionError; an aborted request preserves its
	// exact abort reason. sourceCommandID "" means none.
	CompactNow(agent ManualCompactAgentContext, signal context.Context, sourceCommandID commands.CommandId) (*CompactionResult, error)
	// CompactRegion compacts the inclusive surface-position span
	// [start, end] of agent.Session into one summary node. Both edges must be
	// balanced (ToolPairingBalancedBefore/After).
	CompactRegion(start, end session.SessionSeq, agent CompactionAgentContext, signal context.Context) (CompactionResult, error)
}
