// Port of DSH packages/experimental/inspector/src/worker/bridge/hub.ts.
//
// Worker-owned source generations, observation dispatch, and extension
// transport. The typed Client Runtime/Console/Source extension frames are
// recognised and rejected on the Host carrier; the Client ingest transport that
// publishes them is not ported yet (PARITY 未移植 A 类).

package inspector

import (
	"fmt"
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// IngestedRecord is one validated record with its source-local sequence.
type IngestedRecord struct {
	RecordInput
	// Sequence is the assigned source sequence.
	Sequence int64
}

// SourceConnection is one connected source's reply and close operations.
type SourceConnection struct {
	// Kind is the carrier's source kind.
	Kind string
	// Send delivers one Worker-to-source frame.
	Send func(frame WorkerToSourceFrame)
	// Close closes the carrier with a WebSocket close code and reason.
	Close func(code int, reason string)
}

// RecordConsumer consumes source lifecycle and records.
type RecordConsumer interface {
	// Topics are the observation topics this consumer accepts.
	Topics() []string
	// Replace replaces all retained state for one generation.
	Replace(source SourceDescriptor, records []IngestedRecord)
	// Append applies later records.
	Append(source SourceDescriptor, records []IngestedRecord)
	// Close releases one closed generation.
	Close(source SourceDescriptor, reason string)
}

// SourceEventType enumerates the source lifecycle events a domain observes.
type SourceEventType string

// Source lifecycle event types.
const (
	// SourceEventOpened reports a newly admitted generation.
	SourceEventOpened SourceEventType = "opened"
	// SourceEventClosed reports a removed generation.
	SourceEventClosed SourceEventType = "closed"
	// SourceEventClientRuntimeResponse reports one Client Runtime response.
	SourceEventClientRuntimeResponse SourceEventType = "client-runtime-response"
	// SourceEventClientConsoleEvent reports one Client Console event.
	SourceEventClientConsoleEvent SourceEventType = "client-console-event"
	// SourceEventClientSourceResponse reports one Client source response.
	SourceEventClientSourceResponse SourceEventType = "client-source-response"
)

// SourceEvent is one source lifecycle event.
type SourceEvent struct {
	// Type is the event kind.
	Type SourceEventType
	// Source is the affected generation.
	Source SourceDescriptor
	// Reason explains a closure.
	Reason string
	// RuntimeResponse is set for client-runtime-response.
	RuntimeResponse *ClientRuntimeResponseFrame
	// ConsoleEvent is set for client-console-event.
	ConsoleEvent *ClientConsoleEventFrame
	// SourceResponse is set for client-source-response.
	SourceResponse *ClientSourceResponseFrame
}

// SourceView is the read-only diagnostic for `DSHInspector.getSources`.
type SourceView struct {
	// SourceID is the logical source identity.
	SourceID string
	// Generation is the admitted transport generation.
	Generation string
	// Kind is "host" or "client".
	Kind string
	// Label is the execution-context label.
	Label string
	// Capabilities are the declared capability type names.
	Capabilities []string
	// ExpectedSequence is the next sequence the Worker expects.
	ExpectedSequence int64
	// Dropped counts observations the source reported as dropped.
	Dropped int64
	// Topics counts accepted records per topic.
	Topics map[string]int64
}

// Object renders the view as `DSHInspector.getSources` answers it.
func (v SourceView) Object() *sessionformat.Object {
	topics := sessionformat.NewObject()
	for _, name := range sortedKeys(v.Topics) {
		topics.Set(name, float64(v.Topics[name]))
	}
	capabilities := make([]sessionformat.Value, len(v.Capabilities))
	for index, capability := range v.Capabilities {
		capabilities[index] = capability
	}
	return sessionformat.NewObject(
		"sourceId", v.SourceID,
		"generation", v.Generation,
		"kind", v.Kind,
		"label", v.Label,
		"capabilities", capabilities,
		"expectedSequence", v.ExpectedSequence,
		"dropped", v.Dropped,
		"topics", topics,
	)
}

type sourceState struct {
	source      SourceDescriptor
	topics      map[string]struct{}
	connection  *SourceConnection
	expected    int64
	dropped     int64
	topicCounts map[string]int64
}

// SourceRegistry is the serial Worker-side owner of every Host source
// generation.
type SourceRegistry struct {
	mutex         sync.Mutex
	sources       map[string]*sourceState
	consumers     []RecordConsumer
	maxFrameBytes int
	maxRecords    int
	status        []func()
	events        []func(SourceEvent)
}

// NewSourceRegistry creates the registry over the given record consumers.
func NewSourceRegistry(consumers []RecordConsumer, maxFrameBytes int, maxRecordsPerFrame int) *SourceRegistry {
	return &SourceRegistry{
		sources:       map[string]*sourceState{},
		consumers:     consumers,
		maxFrameBytes: maxFrameBytes,
		maxRecords:    maxRecordsPerFrame,
	}
}

// Receive parses and applies one frame; malformed input closes only its source
// transport.
func (r *SourceRegistry) Receive(connection *SourceConnection, value sessionformat.Value) {
	frame, err := ParseSourceFrame(value, r.maxRecords)
	if err == nil {
		if size := JSONByteLength(frameValue(frame)); size > r.maxFrameBytes {
			err = protocolError(fmt.Sprintf("inspector protocol: source frame exceeds %d bytes", r.maxFrameBytes))
		}
	}
	if err == nil {
		err = r.apply(connection, frame)
	}
	if err == nil {
		return
	}
	message := err.Error()
	connection.Send(WorkerToSourceFrame{
		Type:     "source/rejected",
		Rejected: &SourceRejectedFrame{Code: SourceRejectedInvalidFrame, Message: message},
	})
	connection.Close(1008, message)
}

// Disconnect removes every generation carried by a closed connection.
func (r *SourceRegistry) Disconnect(connection *SourceConnection, reason string) {
	r.mutex.Lock()
	var closed []SourceDescriptor
	for sourceID, state := range r.sources {
		if state.connection != connection {
			continue
		}
		delete(r.sources, sourceID)
		closed = append(closed, state.source)
	}
	consumers := r.consumers
	listeners := append([]func(SourceEvent){}, r.events...)
	r.mutex.Unlock()
	for _, source := range closed {
		for _, consumer := range consumers {
			consumer.Close(source, reason)
		}
		r.emit(listeners, SourceEvent{Type: SourceEventClosed, Source: source, Reason: reason})
	}
	r.notifyStatus()
}

// Describe reads current source status for the diagnostic CDP domain.
func (r *SourceRegistry) Describe() []SourceView {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	views := make([]SourceView, 0, len(r.sources))
	for _, state := range r.sortedStatesLocked() {
		capabilities := make([]string, 0, len(state.source.Capabilities))
		for _, capability := range state.source.Capabilities {
			if object, ok := capability.(*sessionformat.Object); ok {
				if name, ok := object.At("type").(string); ok {
					capabilities = append(capabilities, name)
				}
			}
		}
		topics := make(map[string]int64, len(state.topicCounts))
		for topic, count := range state.topicCounts {
			topics[topic] = count
		}
		views = append(views, SourceView{
			SourceID: state.source.SourceID, Generation: state.source.Generation, Kind: state.source.Kind,
			Label: state.source.Label, Capabilities: capabilities,
			ExpectedSequence: state.expected, Dropped: state.dropped, Topics: topics,
		})
	}
	return views
}

// SubscribeStatus subscribes to source status changes.
func (r *SourceRegistry) SubscribeStatus(listener func()) func() {
	r.mutex.Lock()
	r.status = append(r.status, listener)
	index := len(r.status) - 1
	r.mutex.Unlock()
	return func() {
		r.mutex.Lock()
		defer r.mutex.Unlock()
		if index < len(r.status) {
			r.status = append(r.status[:index], r.status[index+1:]...)
		}
	}
}

// SubscribeEvents subscribes to source admission and removal.
func (r *SourceRegistry) SubscribeEvents(listener func(SourceEvent)) func() {
	r.mutex.Lock()
	r.events = append(r.events, listener)
	index := len(r.events) - 1
	r.mutex.Unlock()
	return func() {
		r.mutex.Lock()
		defer r.mutex.Unlock()
		if index < len(r.events) {
			r.events = append(r.events[:index], r.events[index+1:]...)
		}
	}
}

// Send sends a typed control frame only to its still-active generation.
func (r *SourceRegistry) Send(source SourceDescriptor, frame WorkerToSourceFrame) (bool, error) {
	r.mutex.Lock()
	state := r.sources[source.SourceID]
	active := state != nil && state.source.Generation == source.Generation
	var connection *SourceConnection
	if active {
		connection = state.connection
	}
	r.mutex.Unlock()
	if !active {
		return false, nil
	}
	if size := JSONByteLength(workerFrameValue(frame)); size > r.maxFrameBytes {
		return false, protocolError(fmt.Sprintf("inspector protocol: Worker source frame exceeds %d bytes", r.maxFrameBytes))
	}
	connection.Send(frame)
	return true, nil
}

// Close closes every source and forgets all state.
func (r *SourceRegistry) Close() {
	r.mutex.Lock()
	states := r.sortedStatesLocked()
	r.sources = map[string]*sourceState{}
	consumers := r.consumers
	listeners := append([]func(SourceEvent){}, r.events...)
	r.mutex.Unlock()
	for _, state := range states {
		for _, consumer := range consumers {
			consumer.Close(state.source, "inspector worker stopped")
		}
		r.emit(listeners, SourceEvent{Type: SourceEventClosed, Source: state.source, Reason: "inspector worker stopped"})
	}
	r.notifyStatus()
}

func (r *SourceRegistry) apply(connection *SourceConnection, frame SourceToWorkerFrame) error {
	if frame.Open != nil {
		return r.open(connection, frame.Open.Source, frame.Open.Topics)
	}
	var sourceID, generation string
	var records []RecordInput
	switch {
	case frame.Replace != nil:
		sourceID, generation, records = frame.Replace.SourceID, frame.Replace.Generation, frame.Replace.Records
	case frame.Append != nil:
		sourceID, generation, records = frame.Append.SourceID, frame.Append.Generation, frame.Append.Records
	case frame.Close != nil:
		sourceID, generation = frame.Close.SourceID, frame.Close.Generation
	case frame.RuntimeResponse != nil:
		sourceID, generation = frame.RuntimeResponse.SourceID, frame.RuntimeResponse.Generation
	case frame.ConsoleEvent != nil:
		sourceID, generation = frame.ConsoleEvent.SourceID, frame.ConsoleEvent.Generation
	case frame.SourceResponse != nil:
		sourceID, generation = frame.SourceResponse.SourceID, frame.SourceResponse.Generation
	}
	r.mutex.Lock()
	state := r.sources[sourceID]
	active := state != nil && state.connection == connection && state.source.Generation == generation
	r.mutex.Unlock()
	if !active {
		return protocolError("frame does not belong to the active source generation")
	}
	if frame.Close != nil {
		r.mutex.Lock()
		delete(r.sources, sourceID)
		consumers := r.consumers
		listeners := append([]func(SourceEvent){}, r.events...)
		source := state.source
		r.mutex.Unlock()
		for _, consumer := range consumers {
			consumer.Close(source, "source closed")
		}
		r.emit(listeners, SourceEvent{Type: SourceEventClosed, Source: source, Reason: "source closed"})
		r.notifyStatus()
		return nil
	}
	if frame.RuntimeResponse != nil {
		if state.source.Kind != SourceKindClient || state.source.Parsed.Runtime == nil {
			return protocolError("inspector protocol: source did not declare Client Runtime")
		}
		r.emitEvent(SourceEvent{
			Type: SourceEventClientRuntimeResponse, Source: state.source, RuntimeResponse: frame.RuntimeResponse,
		})
		return nil
	}
	if frame.ConsoleEvent != nil {
		if state.source.Kind != SourceKindClient || !state.source.Parsed.Console {
			return protocolError("inspector protocol: source did not declare Client Console")
		}
		r.emitEvent(SourceEvent{Type: SourceEventClientConsoleEvent, Source: state.source, ConsoleEvent: frame.ConsoleEvent})
		return nil
	}
	if frame.SourceResponse != nil {
		if state.source.Kind != SourceKindClient || !state.source.Parsed.Sources {
			return protocolError("inspector protocol: source did not declare Client Sources")
		}
		r.emitEvent(SourceEvent{
			Type: SourceEventClientSourceResponse, Source: state.source, SourceResponse: frame.SourceResponse,
		})
		return nil
	}
	if err := assertTopics(state, records); err != nil {
		return err
	}
	if frame.Replace != nil {
		r.mutex.Lock()
		state.expected = frame.Replace.NextSequence
		consumers := r.consumers
		source := state.source
		r.mutex.Unlock()
		ingested := make([]IngestedRecord, len(records))
		for index, record := range records {
			ingested[index] = IngestedRecord{RecordInput: record, Sequence: frame.Replace.NextSequence + int64(index)}
		}
		for _, consumer := range consumers {
			consumer.Replace(source, ingested)
		}
		countRecords(state, records)
		r.notifyStatus()
		return nil
	}
	r.mutex.Lock()
	expected := state.expected
	dropped := state.dropped
	source := state.source
	r.mutex.Unlock()
	gap := frame.Append.FirstSequence - expected
	if gap < 0 || gap != frame.Append.DroppedBefore {
		connection.Send(WorkerToSourceFrame{
			Type: "source/resnapshot",
			Resnapshot: &SourceResnapshotFrame{
				SourceID: source.SourceID, Generation: source.Generation, ExpectedSequence: expected,
				Reason: fmt.Sprintf("expected sequence %d, received %d", expected, frame.Append.FirstSequence),
			},
			SourceID: source.SourceID, Generation: source.Generation,
		})
		return nil
	}
	r.mutex.Lock()
	state.dropped = dropped + frame.Append.DroppedBefore
	next := frame.Append.FirstSequence + int64(len(frame.Append.Records))
	state.expected = next
	consumers := r.consumers
	r.mutex.Unlock()
	ingested := make([]IngestedRecord, len(frame.Append.Records))
	for index, record := range frame.Append.Records {
		ingested[index] = IngestedRecord{RecordInput: record, Sequence: frame.Append.FirstSequence + int64(index)}
	}
	for _, consumer := range consumers {
		consumer.Append(source, ingested)
	}
	countRecords(state, frame.Append.Records)
	connection.Send(WorkerToSourceFrame{
		Type: "source/append-acknowledged",
		Acknowledged: &SourceAppendAcknowledgedFrame{
			SourceID: source.SourceID, Generation: source.Generation, NextSequence: next,
		},
		SourceID: source.SourceID, Generation: source.Generation,
	})
	r.notifyStatus()
	return nil
}

func (r *SourceRegistry) open(connection *SourceConnection, source SourceDescriptor, topics []string) error {
	if source.Kind != connection.Kind {
		return protocolError("source kind does not match its carrier")
	}
	accepted := make(map[string]struct{}, len(topics))
	for _, topic := range topics {
		accepted[topic] = struct{}{}
	}
	r.mutex.Lock()
	prior := r.sources[source.SourceID]
	consumers := r.consumers
	listeners := append([]func(SourceEvent){}, r.events...)
	r.sources[source.SourceID] = &sourceState{
		source: source, topics: accepted, connection: connection,
		expected: 1, dropped: 0, topicCounts: map[string]int64{},
	}
	r.mutex.Unlock()
	if prior != nil {
		for _, consumer := range consumers {
			consumer.Close(prior.source, "source generation replaced")
		}
		r.emit(listeners, SourceEvent{Type: SourceEventClosed, Source: prior.source, Reason: "source generation replaced"})
	}
	connection.Send(WorkerToSourceFrame{
		Type:       "source/accepted",
		Accepted:   &SourceAcceptedFrame{SourceID: source.SourceID, Generation: source.Generation},
		SourceID:   source.SourceID,
		Generation: source.Generation,
	})
	r.emit(listeners, SourceEvent{Type: SourceEventOpened, Source: source})
	r.notifyStatus()
	return nil
}

func (r *SourceRegistry) notifyStatus() {
	r.mutex.Lock()
	listeners := append([]func(){}, r.status...)
	r.mutex.Unlock()
	for _, listener := range listeners {
		func() {
			defer func() { _ = recover() }()
			listener()
		}()
	}
}

func (r *SourceRegistry) emit(listeners []func(SourceEvent), event SourceEvent) {
	for _, listener := range listeners {
		func() {
			defer func() { _ = recover() }()
			listener(event)
		}()
	}
}

func (r *SourceRegistry) emitEvent(event SourceEvent) {
	r.mutex.Lock()
	listeners := append([]func(SourceEvent){}, r.events...)
	r.mutex.Unlock()
	r.emit(listeners, event)
}

func (r *SourceRegistry) sortedStatesLocked() []*sourceState {
	sourceIDs := make([]string, 0, len(r.sources))
	for sourceID := range r.sources {
		sourceIDs = append(sourceIDs, sourceID)
	}
	sortStrings(sourceIDs)
	states := make([]*sourceState, len(sourceIDs))
	for index, sourceID := range sourceIDs {
		states[index] = r.sources[sourceID]
	}
	return states
}

func assertTopics(state *sourceState, records []RecordInput) error {
	if _, wildcard := state.topics["*"]; wildcard {
		return nil
	}
	for _, record := range records {
		if _, declared := state.topics[record.Topic]; !declared {
			return protocolError(fmt.Sprintf("source did not declare topic %s", quoteJSONString(record.Topic)))
		}
	}
	return nil
}

func countRecords(state *sourceState, records []RecordInput) {
	for _, record := range records {
		state.topicCounts[record.Topic]++
	}
}

func frameValue(frame SourceToWorkerFrame) sessionformat.Value {
	switch {
	case frame.Open != nil:
		return frame.Open.Object()
	case frame.Replace != nil:
		return frame.Replace.Object()
	case frame.Append != nil:
		return frame.Append.Object()
	case frame.Close != nil:
		return frame.Close.Object()
	case frame.RuntimeResponse != nil:
		return frame.RuntimeResponse.Object()
	case frame.ConsoleEvent != nil:
		return clientConsoleEventValue(frame.ConsoleEvent)
	case frame.SourceResponse != nil:
		return frame.SourceResponse.Object()
	}
	return nil
}

// workerFrameValue renders one Worker-to-source frame for the byte bound.
func workerFrameValue(frame WorkerToSourceFrame) sessionformat.Value {
	return frame.Object()
}
