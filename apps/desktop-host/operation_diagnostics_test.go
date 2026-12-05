// Port of DSH apps/desktop-host/tests/operation-diagnostics.spec.ts.
//
// One bounded-delivery case per behaviour: the budget counts and omits excess
// events, disposal drains in-flight deliveries and stops accepting, and a
// transport rejection never fails teardown.

package desktophost

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
)

// sampleOperation is one well-formed management operation.
func sampleOperation() pluginmanager.PluginOperation {
	target := "managed"
	return pluginmanager.PluginOperation{
		ID: "c254ab28-97c9-4382-95e6-2db9c66f98c9", Time: "2026-10-19T00:00:00.000Z",
		Reason: "plugin", Phase: "started", Target: &target, Stage: "enable",
	}
}

// sampleRunID is one well-formed Host lifetime identity.
const sampleRunID = "c254ab28-97c9-4382-95e6-2db9c66f98c8"

func TestOperationDiagnosticsBoundsOutstandingDeliveriesAndDrains(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	var (
		mu      sync.Mutex
		calls   []PluginOperationRecord
		entered = make(chan struct{}, 8)
		release = make(chan struct{})
	)
	once := sync.Once{}
	send := func(record PluginOperationRecord) error {
		mu.Lock()
		calls = append(calls, record)
		mu.Unlock()
		once.Do(func() { close(entered) })
		<-release
		return nil
	}
	if err := InstallOperationDiagnostics(ctx, send, 1, sampleRunID); err != nil {
		t.Fatal(err)
	}
	ctx.ParallelAsync(eventOperation, sampleOperation())
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first delivery never started")
	}
	for index := 0; index < 1000; index++ {
		ctx.ParallelAsync(eventOperation, sampleOperation())
	}
	mu.Lock()
	started := len(calls)
	mu.Unlock()
	if started != 1 {
		t.Fatalf("deliveries = %d; want the budget of 1", started)
	}
	mu.Lock()
	if calls[0].RunID != sampleRunID {
		t.Fatalf("record run id = %q; want %q", calls[0].RunID, sampleRunID)
	}
	mu.Unlock()

	disposed := make(chan struct{})
	go func() {
		_ = ctx.DisposeAll()
		close(disposed)
	}()
	select {
	case <-disposed:
		t.Fatal("disposal returned while a delivery was in flight")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-disposed:
	case <-time.After(5 * time.Second):
		t.Fatal("disposal did not drain the in-flight delivery")
	}
	// After disposal an operation is counted as dropped, never delivered.
	ctx.ParallelAsync(eventOperation, sampleOperation())
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("deliveries after disposal = %d; want 1", len(calls))
	}
}

func TestOperationDiagnosticsContainsTransportRejections(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	var delivered atomic.Int32
	if err := InstallOperationDiagnostics(ctx, func(PluginOperationRecord) error {
		delivered.Add(1)
		return errors.New("disconnected")
	}, 1, sampleRunID); err != nil {
		t.Fatal(err)
	}
	ctx.ParallelAsync(eventOperation, sampleOperation())
	deadline := time.Now().Add(5 * time.Second)
	for delivered.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if err := ctx.DisposeAll(); err != nil {
		t.Fatalf("dispose returned %v; a transport rejection must not fail teardown", err)
	}
}

func TestOperationDiagnosticsRejectsAnInvalidBudget(t *testing.T) {
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	err := InstallOperationDiagnostics(ctx, func(PluginOperationRecord) error { return nil }, 0, sampleRunID)
	if err == nil || err.Error() != "Invalid diagnostic delivery budget" {
		t.Fatalf("error = %v; want the budget failure", err)
	}
}

func TestParsePluginOperationRecordDiscardsOutOfWhitelistFields(t *testing.T) {
	changed := true
	settled := sampleOperation()
	settled.Phase, settled.Application, settled.Changed = "settled", "applied", &changed
	record, ok := ParsePluginOperationRecord(sampleRunID, settled, 0)
	if !ok || record.Operation.Application != "applied" {
		t.Fatalf("settled record rejected: %+v", record)
	}

	started := sampleOperation()
	started.Application, started.Changed = "applied", &changed
	record, ok = ParsePluginOperationRecord(sampleRunID, started, 0)
	if !ok {
		t.Fatal("started record rejected")
	}
	if record.Operation.Application != "" || record.Operation.Changed != nil {
		t.Fatalf("started record kept settled-only fields: %+v", record.Operation)
	}

	for _, mutate := range []func(*pluginmanager.PluginOperation){
		func(op *pluginmanager.PluginOperation) { op.ID = "not-a-uuid" },
		func(op *pluginmanager.PluginOperation) { op.Time = "yesterday" },
		func(op *pluginmanager.PluginOperation) { op.Reason = "other" },
		func(op *pluginmanager.PluginOperation) { op.Stage = "disable" },
		func(op *pluginmanager.PluginOperation) { op.Phase = "settled" },
		func(op *pluginmanager.PluginOperation) { op.Version = string(make([]byte, 129)) },
	} {
		operation := sampleOperation()
		mutate(&operation)
		if _, ok := ParsePluginOperationRecord(sampleRunID, operation, 0); ok {
			t.Fatalf("accepted an out-of-whitelist operation: %+v", operation)
		}
	}
	if _, ok := ParsePluginOperationRecord("not-a-run-id", sampleOperation(), 0); ok {
		t.Fatal("accepted an invalid run id")
	}
}
