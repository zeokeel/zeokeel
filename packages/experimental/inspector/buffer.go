// Port of DSH packages/experimental/inspector/src/shared/bridge/buffer.ts.
//
// Realm-neutral bounded buffering for Host and Client observation sources.
//
// DSH runs one event loop, so the buffer needs no locking. The Go publisher is
// reachable from any goroutine (a domain publishes from its own handler), so
// public methods take a mutex; sequencing and drop accounting are unchanged
// (HANDOFF deviation class 3).

package inspector

import (
	"fmt"
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Source frame accounting constants (DSH buffer.ts).
const (
	// SourceFrameOverheadBytes is the JSON envelope budget of one frame.
	SourceFrameOverheadBytes = 4_096
	// MaxTopicCodeUnits is the longest accepted topic.
	MaxTopicCodeUnits = 128
)

// StateRecordOverheadBytes bounds the JSON around one replacement state payload:
// 38 bytes of punctuation and keys, at most 24 for `monotonicMs`, and at most 6
// per escaped topic code unit plus quotes (770).
const StateRecordOverheadBytes = 1_024

// MaxStatePayloadBytes computes the payload budget of a source's single
// retained state topic.
func MaxStatePayloadBytes(maxFrameBytes int) int {
	return maxFrameBytes - SourceFrameOverheadBytes - StateRecordOverheadBytes
}

// SourceBufferOptions are the limits and declared topics shared by both source
// transports.
type SourceBufferOptions struct {
	// Topics are the declared domain topics; `*` admits every topic.
	Topics []string
	// MaxQueuedRecords is the producer queue depth bound.
	MaxQueuedRecords int
	// MaxQueuedBytes is the producer queue byte bound.
	MaxQueuedBytes int
	// MaxRecordsPerFrame is the batch size bound.
	MaxRecordsPerFrame int
	// MaxFrameBytes is the encoded frame bound.
	MaxFrameBytes int
}

type queuedRecord struct {
	sequence int64
	bytes    int
	record   RecordInput
}

// SourceBuffer owns retained state, queued events, and source-local sequencing
// independently of whether frames travel over an in-process port or WebSocket.
type SourceBuffer struct {
	mutex    sync.Mutex
	options  SourceBufferOptions
	declared map[string]struct{}
	queue    []queuedRecord
	state    map[string]RecordInput
	stateKey []string

	queuedBytes      int
	nextSequence     int64
	expectedSequence int64
}

// NewSourceBuffer creates an empty buffer with DSH's initial sequencing.
func NewSourceBuffer(options SourceBufferOptions) *SourceBuffer {
	declared := make(map[string]struct{}, len(options.Topics))
	for _, topic := range options.Topics {
		declared[topic] = struct{}{}
	}
	return &SourceBuffer{
		options:          options,
		declared:         declared,
		state:            map[string]RecordInput{},
		nextSequence:     1,
		expectedSequence: 1,
	}
}

// HasPending reports whether at least one observation is waiting for transport.
func (b *SourceBuffer) HasPending() bool {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return len(b.queue) > 0
}

// Publish validates and enqueues one observation, dropping the oldest prefix as
// needed. A record larger than one transport frame is dropped after consuming
// its sequence number.
func (b *SourceBuffer) Publish(topic string, payload sessionformat.Value, monotonicMs float64) error {
	record, err := b.record(topic, payload, monotonicMs)
	if err != nil {
		return err
	}
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.enqueue(record)
	return nil
}

// SetState replaces one retained topic and enqueues the same observation for
// live delivery.
func (b *SourceBuffer) SetState(topic string, payload sessionformat.Value, monotonicMs float64) error {
	record, err := b.record(topic, payload, monotonicMs)
	if err != nil {
		return err
	}
	b.mutex.Lock()
	defer b.mutex.Unlock()
	previous, hadPrevious := b.state[topic]
	b.state[topic] = record
	if !b.hasStateKey(topic) {
		b.stateKey = append(b.stateKey, topic)
	}
	if !b.stateFits() {
		if !hadPrevious {
			delete(b.state, topic)
			b.removeStateKey(topic)
		} else {
			b.state[topic] = previous
		}
		return fmt.Errorf("inspector: source state exceeds the source-frame byte limit")
	}
	b.enqueue(record)
	return nil
}

// Replacement builds a complete state replacement and absorbs every preceding
// queue drop.
func (b *SourceBuffer) Replacement(sourceID string, generation string) SourceReplaceFrame {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	nextSequence := b.nextSequence
	if len(b.queue) > 0 {
		nextSequence = b.queue[0].sequence
	}
	b.expectedSequence = nextSequence
	records := make([]RecordInput, 0, len(b.stateKey))
	for _, topic := range b.stateKey {
		records = append(records, b.state[topic])
	}
	return SourceReplaceFrame{
		SourceID: sourceID, Generation: generation, NextSequence: nextSequence, Records: records,
	}
}

// TakeBatch removes and sequences the next transport-sized observation batch.
func (b *SourceBuffer) TakeBatch(sourceID string, generation string) (SourceAppendFrame, bool) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	if len(b.queue) == 0 {
		return SourceAppendFrame{}, false
	}
	first := b.queue[0]
	batch := make([]queuedRecord, 0, b.options.MaxRecordsPerFrame)
	batchBytes := SourceFrameOverheadBytes
	for len(batch) < b.options.MaxRecordsPerFrame && len(b.queue) > 0 {
		candidate := b.queue[0]
		if candidate.sequence != first.sequence+int64(len(batch)) {
			break
		}
		if len(batch) > 0 && batchBytes+candidate.bytes > b.options.MaxFrameBytes {
			break
		}
		b.queue = b.queue[1:]
		batch = append(batch, candidate)
		batchBytes += candidate.bytes
	}
	droppedBytes := 0
	records := make([]RecordInput, len(batch))
	for index, item := range batch {
		droppedBytes += item.bytes
		records[index] = item.record
	}
	b.queuedBytes -= droppedBytes
	firstSequence := first.sequence
	frame := SourceAppendFrame{
		SourceID: sourceID, Generation: generation,
		FirstSequence: firstSequence,
		DroppedBefore: firstSequence - b.expectedSequence,
		Records:       records,
	}
	b.expectedSequence = firstSequence + int64(len(records))
	return frame, true
}

// DiscardPending throws away observations that have not entered a frame.
func (b *SourceBuffer) DiscardPending() {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.queue = nil
	b.queuedBytes = 0
}

func (b *SourceBuffer) record(topic string, payload sessionformat.Value, monotonicMs float64) (RecordInput, error) {
	if length := UTF16Length(topic); length == 0 || length > MaxTopicCodeUnits {
		return RecordInput{}, fmt.Errorf("inspector: topic must contain 1 to %d characters", MaxTopicCodeUnits)
	}
	if _, wildcard := b.declared["*"]; !wildcard {
		if _, declared := b.declared[topic]; !declared {
			return RecordInput{}, fmt.Errorf("inspector: source does not declare topic %s", quoteJSONString(topic))
		}
	}
	if !IsJSONValue(payload) {
		return RecordInput{}, fmt.Errorf("inspector: source payload must be lossless JSON data")
	}
	if isNotFinite(monotonicMs) {
		return RecordInput{}, fmt.Errorf("inspector: monotonicMs must be finite")
	}
	return RecordInput{MonotonicMs: monotonicMs, Topic: topic, Payload: payload}, nil
}

func (b *SourceBuffer) enqueue(record RecordInput) {
	size := JSONByteLength(record.Object())
	sequence := b.nextSequence
	b.nextSequence++
	if size+SourceFrameOverheadBytes > b.options.MaxFrameBytes {
		return
	}
	b.queue = append(b.queue, queuedRecord{sequence: sequence, bytes: size, record: record})
	b.queuedBytes += size
	for len(b.queue) > b.options.MaxQueuedRecords || b.queuedBytes > b.options.MaxQueuedBytes {
		dropped := b.queue[0]
		b.queue = b.queue[1:]
		b.queuedBytes -= dropped.bytes
	}
}

func (b *SourceBuffer) stateFits() bool {
	items := make([]sessionformat.Value, 0, len(b.stateKey))
	for _, topic := range b.stateKey {
		items = append(items, b.state[topic].Object())
	}
	return JSONByteLength(items)+SourceFrameOverheadBytes <= b.options.MaxFrameBytes
}

func (b *SourceBuffer) hasStateKey(topic string) bool {
	for _, existing := range b.stateKey {
		if existing == topic {
			return true
		}
	}
	return false
}

func (b *SourceBuffer) removeStateKey(topic string) {
	for index, existing := range b.stateKey {
		if existing == topic {
			b.stateKey = append(b.stateKey[:index], b.stateKey[index+1:]...)
			return
		}
	}
}
