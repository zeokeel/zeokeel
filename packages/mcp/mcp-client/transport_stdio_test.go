// Closure semantics under a concurrent Connect and Close.
//
// A supervisor closes a generation from its dispose path while the connect
// goroutine is still inside `client.connect`: the transport's closure observer
// is installed while another goroutine may already be emitting closure. These
// tests drive that interleaving from explicit sync points (no sleeps) and
// assert the DSH contract: closure is emitted once, after close nothing is
// emitted again, and an observer installed for it never misses it.

package mcpclient

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestStdioCloseIsDeliveredOnceWhenWiringRacesClose asserts the transport-level
// contract: the observer the connect path installs delivers the closure event
// exactly once when Close races that installation, whichever runs first.
func TestStdioCloseIsDeliveredOnceWhenWiringRacesClose(t *testing.T) {
	command, args, env := fakeCommand(fakeModeBasic)
	for iteration := 0; iteration < 200; iteration++ {
		transport := newStdioTransport(command, args, env, "")
		var delivered atomic.Int32
		start := make(chan struct{})
		var racing sync.WaitGroup
		racing.Add(2)
		go func() {
			defer racing.Done()
			<-start
			transport.OnMessage(func([]byte) {})
			transport.OnError(func(error) {})
			transport.OnClose(func() { delivered.Add(1) })
		}()
		go func() {
			defer racing.Done()
			<-start
			_ = transport.Close()
		}()
		close(start)
		racing.Wait()
		if count := delivered.Load(); count != 1 {
			t.Fatalf("iteration %d: closure events = %d, want exactly 1", iteration, count)
		}
		// After close nothing is emitted again: a second Close is a no-op, and a
		// newly installed observer learns about the closure once.
		_ = transport.Close()
		if count := delivered.Load(); count != 1 {
			t.Fatalf("iteration %d: a second Close emitted closure again: %d events", iteration, count)
		}
		transport.OnClose(func() { delivered.Add(1) })
		if count := delivered.Load(); count != 2 {
			t.Fatalf("iteration %d: closure events = %d after installing a second observer, want 2", iteration, count)
		}
	}
}

// TestGenerationConnectCloseRaceDeliversClosureOnce asserts the generation-level
// contract: with Close racing Connect, the client's closure observer fires
// exactly once and both calls settle.
func TestGenerationConnectCloseRaceDeliversClosureOnce(t *testing.T) {
	command, args, env := fakeCommand(fakeModeBasic)
	config := Config{Transport: TransportStdio, ServerName: "race", Command: command, Args: args, Env: env}
	for iteration := 0; iteration < 40; iteration++ {
		client := NewClient("race", "1")
		closures := make(chan struct{}, 4)
		client.AddOnClose(func() { closures <- struct{}{} })
		generation := NewMcpGeneration(client, context.Background(), 10000, nil)
		connected := make(chan struct{})
		go func() {
			_ = generation.Connect(config, nil)
			close(connected)
		}()
		// Sync point: the transport is published, so Close takes the same
		// interleaving the supervisor produces -- it closes while Connect is
		// still wiring the client's observers.
		for generation.Transport() == nil {
			if err := generation.Ctx.Err(); err != nil {
				t.Fatalf("iteration %d: generation cancelled before the transport was published: %v", iteration, err)
			}
		}
		result := generation.Close(nil)
		select {
		case <-connected:
		case <-time.After(20 * time.Second):
			t.Fatalf("iteration %d: connect did not settle after close", iteration)
		}
		// The connect path may have been abandoned mid-handshake, so the closure
		// event arrives after Connect returns; a receive with a timeout waits for
		// it without sleeping.
		select {
		case <-closures:
		case <-time.After(20 * time.Second):
			t.Fatalf("iteration %d: closure was never delivered (closeConfirmed=%v)", iteration, result.CloseConfirmed)
		}
		select {
		case <-closures:
			t.Fatalf("iteration %d: closure was delivered twice", iteration)
		default:
		}
		if !result.CloseConfirmed {
			t.Fatalf("iteration %d: close was not confirmed: %+v", iteration, result)
		}
	}
}
