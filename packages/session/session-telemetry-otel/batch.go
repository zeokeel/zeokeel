// Port of DSH packages/session/session-telemetry-otel/src/batch.ts:
// session-log batch assembly — one contiguous per-Session delivery batch per
// flush. Batches never span Sessions.

package sessiontelemetryotel

import (
	"crypto/rand"
	"fmt"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/telemetry/otel"
)

// SessionLogBatchItem is one captured ledger event handed to the assembler.
type SessionLogBatchItem struct {
	// SessionID is the Session the event belongs to.
	SessionID session.SessionID
	// FormatVersion is the Session format generation of the event sequence.
	FormatVersion int
	// Event is the complete event envelope with its already-redacted payload
	// (its `seq` member orders the batch).
	Event *sf.Object
	// SeverityNumber is the pre-mapped OTel severity; a batch reports the
	// highest in its range.
	SeverityNumber otel.SeverityNumber
	// Cwd is the Session working directory ("" = absent); the batch reports
	// the first record's value.
	Cwd string
	// ParentSessionID is the parent of a seeded Session ("" = absent).
	ParentSessionID string
	// SeedLength is the inherited prefix length of a seeded Session (nil = absent).
	SeedLength *int
}

// SessionLogBatchOptions are the batch assembly limits.
type SessionLogBatchOptions struct {
	// MaxBatchEvents is the maximum events per batch.
	MaxBatchEvents int
	// MaxBatchBytes is the maximum batch body JSON bytes, measured as the
	// OTLP body `{"events":[...]}`.
	MaxBatchBytes int
	// BatchDelayMillis is the maximum age in milliseconds of a batch's
	// oldest buffered event.
	BatchDelayMillis int
}

// Batch defaults.
const (
	DefaultMaxBatchEvents   = 128
	DefaultMaxBatchBytes    = 1_048_576
	DefaultBatchDelayMillis = 1_000
)

// batchPurpose: every batch this backend assembles is authorized
// conversation context.
const batchPurpose = "conversation"

// emptyBodyBytes is the UTF-8 bytes of the empty body wrapper `{"events":[]}`.
var emptyBodyBytes = len(`{"events":[]}`)

// sessionBatchState is the assembler state for one Session.
type sessionBatchState struct {
	formatVersion   int
	cwd             string
	parentSessionID string
	seedLength      *int
	// afterSeq is the first buffered event's seq minus one.
	afterSeq int
	// lastSeq is the highest sequence appended, flushed or still buffered.
	lastSeq        int
	events         []otel.SessionLogBatchEvent
	bodyBytes      int
	severityNumber otel.SeverityNumber
	timer          *time.Timer
	// generation invalidates a timer that fired after its batch was flushed.
	generation      int
	duplicateWarned bool
}

// SessionLogBatcher assembles captured Session events into contiguous
// delivery batches. Flush triggers, first one wins: the event-count ceiling,
// the body byte ceiling, the oldest buffered event's age, and an explicit
// per-Session flush. A Session's highest appended sequence is its watermark,
// so one sequence never enters two batches while its state is retained.
// Safe for concurrent use; report and warn run under the batcher lock, in
// order.
type SessionLogBatcher struct {
	options SessionLogBatchOptions
	report  func(batch otel.SessionLogBatch)
	warn    func(message string)

	mu       sync.Mutex
	sessions map[session.SessionID]*sessionBatchState
	stopped  bool
}

// NewSessionLogBatcher builds a batcher; report runs synchronously for each
// formed batch, warn receives diagnostics.
func NewSessionLogBatcher(options SessionLogBatchOptions, report func(batch otel.SessionLogBatch), warn func(message string)) *SessionLogBatcher {
	return &SessionLogBatcher{options: options, report: report, warn: warn, sessions: map[session.SessionID]*sessionBatchState{}}
}

// Push buffers one captured event, flushing whatever batch reached a ceiling.
func (b *SessionLogBatcher) Push(item SessionLogBatchItem) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return
	}
	state := b.sessions[item.SessionID]
	if state != nil && state.formatVersion != item.FormatVersion {
		// A new format generation cannot share the previous generation's cursor.
		b.flushState(item.SessionID, state)
		delete(b.sessions, item.SessionID)
		state = nil
	}
	seqValue, _ := sf.AsNumber(item.Event.At("seq"))
	seq := int(seqValue)
	if state != nil && seq <= state.lastSeq {
		if !state.duplicateWarned {
			state.duplicateWarned = true
			b.warn(fmt.Sprintf("session telemetry ignored batch event %d for session %q; it is already covered", seq, string(item.SessionID)))
		}
		return
	}
	if state == nil {
		state = &sessionBatchState{
			formatVersion: item.FormatVersion, cwd: item.Cwd, parentSessionID: item.ParentSessionID, seedLength: item.SeedLength,
			afterSeq: -1, lastSeq: -1, events: []otel.SessionLogBatchEvent{}, bodyBytes: emptyBodyBytes, severityNumber: otel.SeverityInfo,
		}
		b.sessions[item.SessionID] = state
	} else if len(state.events) > 0 && seq != state.lastSeq+1 {
		// One batch cannot cover a hole; close the contiguous prefix first.
		b.flushState(item.SessionID, state)
	}
	// The batch body carries JSON.stringify(event) per event, so the same
	// serialization measures exactly what will be sent.
	encoded, err := sf.MarshalJS(item.Event)
	if err != nil {
		b.warn("session telemetry batch report failed: " + err.Error())
		return
	}
	eventBytes := len(encoded)
	if len(state.events) > 0 && state.bodyBytes+1+eventBytes > b.options.MaxBatchBytes {
		b.flushState(item.SessionID, state)
	}
	b.append(item.SessionID, state, item, seq, eventBytes)
	if len(state.events) >= b.options.MaxBatchEvents || state.bodyBytes >= b.options.MaxBatchBytes {
		b.flushState(item.SessionID, state)
	}
}

// append buffers one event and arms the batch-age timer on a new batch's
// first event.
func (b *SessionLogBatcher) append(sessionID session.SessionID, state *sessionBatchState, item SessionLogBatchItem, seq, eventBytes int) {
	if len(state.events) == 0 {
		state.afterSeq = seq - 1
		generation := state.generation
		state.timer = time.AfterFunc(time.Duration(b.options.BatchDelayMillis)*time.Millisecond, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.sessions[sessionID] != state || state.generation != generation {
				return
			}
			state.timer = nil
			b.flushState(sessionID, state)
		})
	}
	if len(state.events) > 0 {
		state.bodyBytes++
	}
	state.bodyBytes += eventBytes
	state.events = append(state.events, item.Event)
	state.lastSeq = seq
	if item.SeverityNumber > state.severityNumber {
		state.severityNumber = item.SeverityNumber
	}
}

// FlushSession flushes one Session's buffered batch without forgetting its
// watermark.
func (b *SessionLogBatcher) FlushSession(sessionID session.SessionID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if state := b.sessions[sessionID]; state != nil {
		b.flushState(sessionID, state)
	}
}

// CloseSession flushes one Session's buffered batch and drops its watermark.
func (b *SessionLogBatcher) CloseSession(sessionID session.SessionID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	state := b.sessions[sessionID]
	if state == nil {
		return
	}
	b.flushState(sessionID, state)
	delete(b.sessions, sessionID)
}

// Shutdown flushes every buffered batch, releases timers, and rejects later
// events.
func (b *SessionLogBatcher) Shutdown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopped = true
	for sessionID, state := range b.sessions {
		b.flushState(sessionID, state)
	}
	b.sessions = map[session.SessionID]*sessionBatchState{}
}

// flushState forms one batch from the buffered prefix, then resets the buffer.
func (b *SessionLogBatcher) flushState(sessionID session.SessionID, state *sessionBatchState) {
	if state.timer != nil {
		state.timer.Stop()
		state.timer = nil
	}
	state.generation++
	if len(state.events) == 0 {
		return
	}
	batch := otel.SessionLogBatch{
		SessionID:       string(sessionID),
		FormatVersion:   state.formatVersion,
		Cwd:             state.cwd,
		ParentSessionID: state.parentSessionID,
		SeedLength:      state.seedLength,
		AfterSeq:        state.afterSeq,
		ThroughSeq:      state.lastSeq,
		BatchID:         randomUUID(),
		Purpose:         batchPurpose,
		Events:          state.events,
		SeverityNumber:  state.severityNumber,
	}
	state.events = []otel.SessionLogBatchEvent{}
	state.bodyBytes = emptyBodyBytes
	state.severityNumber = otel.SeverityInfo
	func() {
		defer func() {
			if r := recover(); r != nil {
				b.warn("session telemetry batch report failed: " + jsErrorString(r))
			}
		}()
		b.report(batch)
	}()
}

// randomUUID is crypto.randomUUID (RFC 4122 version 4).
func randomUUID() string {
	var bytes [16]byte
	_, _ = rand.Read(bytes[:])
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16])
}

// jsErrorString is JS String(error) for a recovered failure.
func jsErrorString(value any) string {
	if err, ok := value.(error); ok {
		return "Error: " + err.Error()
	}
	return fmt.Sprint(value)
}
