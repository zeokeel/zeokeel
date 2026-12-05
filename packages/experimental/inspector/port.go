// In-process replacement for DSH's `MessageChannel`/`MessagePort` pair.
//
// DSH runs the Inspector Worker in a `node:worker_threads` thread and transfers
// one MessagePort to each side. ZeoKeel runs the Worker in the same process, so
// the same two message queues are served by bounded goroutine delivery: values
// are posted in order, delivery never blocks the poster, and a closed port
// delivers close once (PARITY 偏差: 线程模型).

package inspector

import (
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// MessagePort is one endpoint of a two-way Inspector channel.
type MessagePort struct {
	mutex          sync.Mutex
	wake           *sync.Cond
	queue          []sessionformat.Value
	handler        func(sessionformat.Value)
	closeListeners []func()
	closed         bool
	delivering     bool
	peer           *MessagePort
}

// NewMessageChannel creates the two connected ports of one Inspector Worker
// channel. The first port is the Host side (DSH `channel.port1`).
func NewMessageChannel() (*MessagePort, *MessagePort) {
	host := &MessagePort{}
	worker := &MessagePort{peer: host}
	host.peer = worker
	host.wake = sync.NewCond(&host.mutex)
	worker.wake = sync.NewCond(&worker.mutex)
	return host, worker
}

// Post enqueues one value for the peer without blocking the caller.
func (p *MessagePort) Post(value sessionformat.Value) {
	if p == nil || p.peer == nil {
		return
	}
	peer := p.peer
	peer.mutex.Lock()
	if peer.closed {
		peer.mutex.Unlock()
		return
	}
	peer.queue = append(peer.queue, value)
	peer.wake.Broadcast()
	shouldStart := peer.handler != nil && !peer.delivering
	if shouldStart {
		peer.delivering = true
	}
	peer.mutex.Unlock()
	if shouldStart {
		go peer.deliver()
	}
}

// OnMessage installs the delivery handler. The peer keeps queued values until a
// handler exists, as a Node MessagePort does before `port.start()`.
func (p *MessagePort) OnMessage(handler func(sessionformat.Value)) {
	p.mutex.Lock()
	p.handler = handler
	shouldStart := !p.delivering && len(p.queue) > 0
	if shouldStart {
		p.delivering = true
	}
	p.mutex.Unlock()
	if shouldStart {
		go p.deliver()
	}
}

// OnClose registers one close observer.
func (p *MessagePort) OnClose(listener func()) {
	p.mutex.Lock()
	closed := p.closed
	if !closed {
		p.closeListeners = append(p.closeListeners, listener)
	}
	p.mutex.Unlock()
	if closed {
		listener()
	}
}

// Start is DSH's `port.start()`: delivery begins as soon as a handler exists, so
// this is a no-op kept for source parity.
func (p *MessagePort) Start() {}

// Close stops delivery, releases queued values, and closes the peer.
func (p *MessagePort) Close() {
	p.mutex.Lock()
	if p.closed {
		p.mutex.Unlock()
		return
	}
	p.closed = true
	p.queue = nil
	listeners := p.closeListeners
	p.closeListeners = nil
	p.wake.Broadcast()
	peer := p.peer
	p.mutex.Unlock()
	for _, listener := range listeners {
		listener()
	}
	if peer != nil {
		peer.closeFromPeer()
	}
}

func (p *MessagePort) closeFromPeer() {
	p.mutex.Lock()
	if p.closed {
		p.mutex.Unlock()
		return
	}
	p.closed = true
	p.queue = nil
	listeners := p.closeListeners
	p.closeListeners = nil
	p.wake.Broadcast()
	p.mutex.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

func (p *MessagePort) deliver() {
	for {
		p.mutex.Lock()
		for len(p.queue) == 0 && !p.closed {
			p.wake.Wait()
		}
		if p.closed {
			p.delivering = false
			p.mutex.Unlock()
			return
		}
		value := p.queue[0]
		p.queue = p.queue[1:]
		handler := p.handler
		p.mutex.Unlock()
		if handler == nil {
			p.mutex.Lock()
			p.queue = append([]sessionformat.Value{value}, p.queue...)
			p.delivering = false
			p.mutex.Unlock()
			return
		}
		handler(value)
	}
}
