// Port of DSH packages/experimental/inspector/src/host/bridge/transport.ts and
// src/host/inspection/realm.ts.
//
// Host-realm observation publisher over a dedicated Worker channel: the Host
// source opens a generation, publishes its Cordis snapshot and fetch captures,
// and answers non-CDP queries.

package inspector

import (
	"fmt"
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// HostSourceOptions are the buffer limits of one Host source publisher.
type HostSourceOptions struct {
	// Label is the human-readable Host execution-context label.
	Label string
	// Topics are the topics the Host may publish.
	Topics []string
	// MaxQueuedRecords bounds the producer queue.
	MaxQueuedRecords int
	// MaxQueuedBytes bounds the producer queue in bytes.
	MaxQueuedBytes int
	// MaxRecordsPerFrame bounds one batch.
	MaxRecordsPerFrame int
	// MaxFrameBytes bounds one encoded frame.
	MaxFrameBytes int
	// QueryTimeoutMs bounds one non-CDP query.
	QueryTimeoutMs int
}

// HostInspectorSource is the non-blocking Host source; queue overflow is
// represented by `droppedBefore` on the next batch.
type HostInspectorSource struct {
	mutex     sync.Mutex
	port      *MessagePort
	source    SourceDescriptor
	publisher *HostBridgePublisher
	queries   *HostBridgeRPC
	closed    bool
}

// CreateHostRealmSource builds the descriptor for one Host-to-Worker generation.
func CreateHostRealmSource(label string) SourceDescriptor {
	return SourceDescriptor{
		SourceID:     mustInspectorIDString("host-"+RandomUUID(), "sourceId"),
		Generation:   mustInspectorIDString(RandomUUID(), "generation"),
		Kind:         SourceKindHost,
		Label:        label,
		TimeOriginMs: TimeOriginMs(),
		// The Host realm's V8 CDP domains are served by the Worker itself, so a
		// Host source declares no Client-bridge capability (DSH
		// `bridgeCapabilities('', false)`).
		Capabilities: []sessionformat.Value{},
	}
}

// NewHostInspectorSource opens the Host source on its channel.
func NewHostInspectorSource(port *MessagePort, options HostSourceOptions) (*HostInspectorSource, error) {
	source := CreateHostRealmSource(options.Label)
	buffer := SourceBufferOptions{
		Topics:             options.Topics,
		MaxQueuedRecords:   options.MaxQueuedRecords,
		MaxQueuedBytes:     options.MaxQueuedBytes,
		MaxRecordsPerFrame: options.MaxRecordsPerFrame,
		MaxFrameBytes:      options.MaxFrameBytes,
	}
	publisher := NewHostBridgePublisher(port, source, buffer)
	queries := NewHostBridgeRPC(port, QueryConnectionOptions{
		TimeoutMs:     options.QueryTimeoutMs,
		MaxFrameBytes: options.MaxFrameBytes,
	})
	// Validate the declared topics the way the first publish would.
	if options.MaxQueuedRecords < 1 || options.MaxQueuedBytes < 1 || options.MaxRecordsPerFrame < 1 || options.MaxFrameBytes < 1 {
		return nil, fmt.Errorf("inspector: Host source limits must be positive")
	}
	host := &HostInspectorSource{port: port, source: source, publisher: publisher, queries: queries}
	port.OnMessage(func(value sessionformat.Value) {
		if handled, err := queries.Receive(value); handled {
			if err != nil {
				host.Close()
			}
			return
		}
		frame, err := ParseWorkerSourceFrame(value)
		if err != nil {
			host.Close()
			return
		}
		if err := host.receive(frame); err != nil {
			host.Close()
		}
	})
	port.OnClose(func() { queries.Disconnect("Inspector Host source disconnected") })
	port.Start()
	port.Post(SourceOpenFrame{Source: source, Topics: append([]string{}, options.Topics...)}.Object())
	publisher.Replace()
	return host, nil
}

// Source is the Host source descriptor.
func (s *HostInspectorSource) Source() SourceDescriptor { return s.source }

// Publish publishes one observation.
func (s *HostInspectorSource) Publish(topic string, payload sessionformat.Value, monotonicMs float64) error {
	return s.publisher.Publish(topic, payload, monotonicMs)
}

// SetState replaces one retained state topic.
func (s *HostInspectorSource) SetState(topic string, payload sessionformat.Value, monotonicMs float64) error {
	return s.publisher.SetState(topic, payload, monotonicMs)
}

// Request executes one non-CDP query.
func (s *HostInspectorSource) Request(query InspectorQuery) (InspectorQueryResult, error) {
	return s.queries.Request(query)
}

// Connection is the source as the `inspector` service sees it.
func (s *HostInspectorSource) Connection() InspectorConnection {
	return InspectorSourceConnection{Publisher: s.publisher, Queries: s.queries}
}

// Close flushes pending observations and closes the source channel.
func (s *HostInspectorSource) Close() {
	s.mutex.Lock()
	if s.closed {
		s.mutex.Unlock()
		return
	}
	s.closed = true
	s.mutex.Unlock()
	s.publisher.Close()
	s.queries.Close("Inspector Host source closed")
	s.port.Post(SourceCloseFrame{SourceID: s.source.SourceID, Generation: s.source.Generation}.Object())
	s.port.Close()
}

func (s *HostInspectorSource) receive(frame WorkerToSourceFrame) error {
	if frame.Type != "source/rejected" &&
		(frame.SourceID != s.source.SourceID || frame.Generation != s.source.Generation) {
		return nil
	}
	return DispatchHostBridgeFrame(frame, HostBridgeFrameHandlers{
		Accepted: func(accepted SourceAcceptedFrame) {
			_ = s.queries.ConnectPort(s.source)
		},
		Acknowledged: func(acknowledged SourceAppendAcknowledgedFrame) {
			_ = s.publisher.Acknowledge(acknowledged.NextSequence)
		},
		Resnapshot: func(SourceResnapshotFrame) { s.publisher.Replace() },
		Rejected: func(rejected SourceRejectedFrame) {
			s.queries.Disconnect(fmt.Sprintf("Inspector Host source rejected: %s", rejected.Message))
		},
	})
}
