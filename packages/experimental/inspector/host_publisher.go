// Port of DSH packages/experimental/inspector/src/host/bridge/publisher.ts.
//
// Buffered Host observation publication over a dedicated Worker channel.

package inspector

import (
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// HostBridgePublisher is a non-blocking Host publisher with one in-flight batch
// (DSH coalesces writes on a microtask; Go posts immediately because PostMessage
// never blocks — PARITY 偏差: 交付时机).
type HostBridgePublisher struct {
	mutex    sync.Mutex
	port     *MessagePort
	source   SourceDescriptor
	records  *SourceBuffer
	inFlight *int64
	closed   bool
}

// NewHostBridgePublisher creates the publisher for one Host source generation.
func NewHostBridgePublisher(port *MessagePort, source SourceDescriptor, options SourceBufferOptions) *HostBridgePublisher {
	return &HostBridgePublisher{port: port, source: source, records: NewSourceBuffer(options)}
}

// Publish enqueues one observation.
func (p *HostBridgePublisher) Publish(topic string, payload sessionformat.Value, monotonicMs float64) error {
	p.mutex.Lock()
	if p.closed {
		p.mutex.Unlock()
		return nil
	}
	p.mutex.Unlock()
	if err := p.records.Publish(topic, payload, monotonicMs); err != nil {
		return err
	}
	p.Flush()
	return nil
}

// SetState replaces one retained topic and enqueues it for live delivery.
func (p *HostBridgePublisher) SetState(topic string, payload sessionformat.Value, monotonicMs float64) error {
	p.mutex.Lock()
	closed := p.closed
	p.mutex.Unlock()
	if closed {
		return errorString("inspector: Host source is closed")
	}
	if err := p.records.SetState(topic, payload, monotonicMs); err != nil {
		return err
	}
	p.Flush()
	return nil
}

// Replace sends the retained state as a complete source replacement.
func (p *HostBridgePublisher) Replace() {
	p.mutex.Lock()
	p.inFlight = nil
	p.mutex.Unlock()
	p.port.Post(p.records.Replacement(p.source.SourceID, p.source.Generation).Object())
	p.Flush()
}

// Flush sends one queued batch when no earlier batch awaits acknowledgement.
func (p *HostBridgePublisher) Flush() {
	p.mutex.Lock()
	if p.closed || p.inFlight != nil {
		p.mutex.Unlock()
		return
	}
	p.mutex.Unlock()
	frame, ok := p.records.TakeBatch(p.source.SourceID, p.source.Generation)
	if !ok {
		return
	}
	p.mutex.Lock()
	next := frame.FirstSequence + int64(len(frame.Records))
	p.inFlight = &next
	p.mutex.Unlock()
	p.port.Post(frame.Object())
}

// Acknowledge releases one in-flight batch and schedules the next bounded
// transfer.
func (p *HostBridgePublisher) Acknowledge(nextSequence int64) error {
	p.mutex.Lock()
	inFlight := p.inFlight
	closed := p.closed
	if closed || inFlight == nil {
		p.mutex.Unlock()
		return nil
	}
	if nextSequence != *inFlight {
		p.mutex.Unlock()
		return errorString("inspector: Host source acknowledgement does not match the in-flight batch")
	}
	p.inFlight = nil
	p.mutex.Unlock()
	p.Flush()
	return nil
}

// Close sends at most one final batch, discards later queued observations, and
// rejects publication.
func (p *HostBridgePublisher) Close() {
	p.mutex.Lock()
	if p.closed {
		p.mutex.Unlock()
		return
	}
	p.mutex.Unlock()
	p.Flush()
	p.mutex.Lock()
	p.closed = true
	p.mutex.Unlock()
	p.records.DiscardPending()
}

// errorString is a constant error without importing fmt into hot paths.
type errorString string

// Error implements error.
func (e errorString) Error() string { return string(e) }
