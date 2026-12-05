// Ports of DSH packages/credentials/credentials-local/tests/drain.spec.ts and
// tests/watcher.spec.ts. DSH gates the mocked dsh-atomic-write and fakes
// chokidar; here writeFileAtomicHook is gated and watcher events are driven
// through queueRefresh (the polling watcher's own event path).

package credentialslocal

import (
	"os"
	"reflect"
	"sync"
	"syscall"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

// gateWrites makes every atomic write wait for release.
func gateWrites(t *testing.T) (release func()) {
	t.Helper()
	gate := make(chan struct{})
	var once sync.Once
	writeFileAtomicHook = func(filename string, content []byte, mode, dirMode os.FileMode) error {
		<-gate
		return writeFileAtomic(filename, content, mode, dirMode)
	}
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(func() {
		release()
		writeFileAtomicHook = writeFileAtomic
	})
	return release
}

// describe('write-drain teardown')

func TestLetsTheInFlightWriteLandAndFailsTheQueuedOneAfterDisposal(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	service := b.service
	release := gateWrites(t)
	first := make(chan error, 1)
	go func() { first <- service.Set(mustRef("DSH_CRED_DRAIN_A"), "one") }()
	// Let the first task park on the gate, so it is genuinely in-flight.
	time.Sleep(20 * time.Millisecond)
	second := make(chan error, 1)
	go func() { second <- service.Set(mustRef("DSH_CRED_DRAIN_B"), "two") }()
	time.Sleep(20 * time.Millisecond)
	disposal := make(chan struct{})
	go func() { b.dispose(t); close(disposal) }()
	time.Sleep(20 * time.Millisecond)
	release()
	<-disposal
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	expectErr(t, <-second, `disposed before the queued`)
	expectResolved(t, service, mustRef("DSH_CRED_DRAIN_A"), "one", "file")
	expectUnresolved(t, service, mustRef("DSH_CRED_DRAIN_B"))
}

func TestFailsAQueuedRecordWriteAfterDisposalOnTheSameTerms(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	service := b.service
	record := credentials.MustCredentialKey("llm-drain", "alpha")
	otherRecord := credentials.MustCredentialKey("llm-drain", "beta")
	release := gateWrites(t)
	first := make(chan error, 1)
	go func() { _, err := put(service, record, grant(map[string]any{"v": 1})); first <- err }()
	time.Sleep(20 * time.Millisecond)
	queuedModify := make(chan error, 1)
	go func() {
		_, err := put(service, otherRecord, &credentials.CredentialRecord{Kind: credentials.KindAPIKey})
		queuedModify <- err
	}()
	queuedDelete := make(chan error, 1)
	go func() { queuedDelete <- service.DeleteRecord(otherRecord) }()
	time.Sleep(20 * time.Millisecond)
	disposal := make(chan struct{})
	go func() { b.dispose(t); close(disposal) }()
	time.Sleep(20 * time.Millisecond)
	release()
	<-disposal
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	expectErr(t, <-queuedModify, `disposed before the queued`)
	expectErr(t, <-queuedDelete, `disposed before the queued`)
	expectRecord(t, readRecord(t, service, record), grant(map[string]any{"v": 1}))
	if readRecord(t, service, otherRecord) != nil {
		t.Fatal("queued record should not be stored")
	}
}

// describe('watcher pipeline')

func TestWatchPollIntervalClampsAZeroDebounce(t *testing.T) {
	if got := watchPollInterval(0); got != 10*time.Millisecond {
		t.Fatal(got)
	}
	if got := watchPollInterval(100); got != 100*time.Millisecond {
		t.Fatal(got)
	}
}

func TestKeepsPublishingLaterEditsAfterAWatcherWarning(t *testing.T) {
	path := tempPath(t)
	b := boot(t, Config{Path: path, DebounceMs: floatp(5)})
	expectUnresolved(t, b.service, mustRef("DSH_CRED_PIPE"))
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: arrived\n")
	b.local.queueRefresh()
	waitFor(t, func() bool {
		r := resolved(t, b.service, mustRef("DSH_CRED_PIPE"))
		return r != nil && r.Value == "arrived"
	})
}

func TestKeepsTheLastGoodSnapshotWhenTheFileTurnsUnreadableAtRuntime(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: good\n")
	b := boot(t, Config{Path: path, DebounceMs: floatp(5)})
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	b.local.queueRefresh()
	time.Sleep(50 * time.Millisecond)
	expectResolved(t, b.service, mustRef("DSH_CRED_PIPE"), "good", "file")
}

func TestKeepsTheLastGoodSnapshotWhenTheReadFailsAfterItsPermissionCheck(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: good\n")
	// The seam is a package variable and the polling watcher reads it from its
	// own goroutine, so it may only be swapped where no reader can run: the
	// hook goes in before the provider (and its watcher) exists, and comes out
	// after the provider is disposed (Cleanups run LIFO: this one, registered
	// first, runs last). The one-shot failure is armed afterwards, under the
	// same lock the hook takes.
	var mu sync.Mutex
	armed, injected := false, false
	readFileHook = func(name string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if armed && !injected {
			injected = true
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.EACCES}
		}
		return os.ReadFile(name)
	}
	t.Cleanup(func() { readFileHook = os.ReadFile })
	b := boot(t, Config{Path: path, DebounceMs: floatp(5)})
	mu.Lock()
	armed = true
	mu.Unlock()
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: good\n  DSH_CRED_OTHER: x\n")
	b.local.queueRefresh()
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return injected })
	expectResolved(t, b.service, mustRef("DSH_CRED_PIPE"), "good", "file")
	waitFor(t, func() bool { return len(b.logs.warnings("reload failed at")) > 0 })
}

func TestQuiescesTheRefreshPipelineBeforeDisposeCompletes(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: initial\n")
	b := boot(t, Config{Path: path, DebounceMs: floatp(5)})
	var mu sync.Mutex
	disposed := false
	postDisposeCommits := 0
	if _, err := b.root.On(credentials.EventReferenceUpdated, func([]cordis.Value) cordis.EventResult {
		mu.Lock()
		defer mu.Unlock()
		if disposed {
			postDisposeCommits++
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: changed\n")
	b.local.queueRefresh()
	b.local.queueRefresh()
	b.dispose(t)
	mu.Lock()
	disposed = true
	mu.Unlock()
	b.local.queueRefresh()
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if postDisposeCommits != 0 {
		t.Fatal(postDisposeCommits)
	}
}

func TestEmptiesTheSnapshotWhenTheDocumentIsDeletedAndEmitsTheRemovals(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: doomed\n")
	b := boot(t, Config{Path: path, DebounceMs: floatp(5)})
	seen := updates(t, b)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	b.local.queueRefresh()
	waitFor(t, func() bool { return resolved(t, b.service, mustRef("DSH_CRED_PIPE")) == nil })
	if got := seen.list(); !reflect.DeepEqual(got, []string{"DSH_CRED_PIPE"}) {
		t.Fatal(got)
	}
}

func TestKeepsTheLastGoodSnapshotWhenAnExternalEditMakesTheDocumentInvalid(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: a\n")
	b := boot(t, Config{Path: path, DebounceMs: floatp(5)})
	seen := updates(t, b)
	writeCredentials(t, path, "version: 1\nrefs:\n  BAD-KEY: 2\n  DSH_CRED_PIPE: b\n")
	b.local.queueRefresh()
	time.Sleep(50 * time.Millisecond)
	expectResolved(t, b.service, mustRef("DSH_CRED_PIPE"), "a", "file")
	if len(seen.list()) != 0 {
		t.Fatal(seen.list())
	}
	// Repairing the document resumes publishing.
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: b\n")
	b.local.queueRefresh()
	waitFor(t, func() bool { r := resolved(t, b.service, mustRef("DSH_CRED_PIPE")); return r != nil && r.Value == "b" })
	if got := seen.list(); !reflect.DeepEqual(got, []string{"DSH_CRED_PIPE"}) {
		t.Fatal(got)
	}
}

func TestWarnsAboutAnUnknownTopLevelKeyALiveReloadBringsInOncePerChange(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: a\n")
	b := boot(t, Config{Path: path, DebounceMs: floatp(5)})
	if got := b.logs.warnings(""); len(got) != 0 {
		t.Fatal(got)
	}
	writeCredentials(t, path, "version: 1\nFOREIGN: x\nrefs:\n  DSH_CRED_PIPE: b\n")
	b.local.queueRefresh()
	waitFor(t, func() bool { r := resolved(t, b.service, mustRef("DSH_CRED_PIPE")); return r != nil && r.Value == "b" })
	time.Sleep(50 * time.Millisecond)
	warnings := b.logs.warnings("ignoring unknown top-level")
	if len(warnings) != 1 || warnings[0] != "credentials-local: ignoring unknown top-level keys \"FOREIGN\" in "+path+"; only `refs` and `records` entries resolve" {
		t.Fatal(warnings)
	}
	// An event that finds the same text publishes and reports nothing again.
	b.local.queueRefresh()
	time.Sleep(50 * time.Millisecond)
	if got := b.logs.warnings("ignoring unknown top-level"); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestTreatsAnEventForAStillAbsentFileAsANoOp(t *testing.T) {
	b := boot(t, Config{Path: tempPath(t), DebounceMs: floatp(5)})
	b.local.queueRefresh()
	time.Sleep(50 * time.Millisecond)
	expectUnresolved(t, b.service, mustRef("DSH_CRED_PIPE"))
}

func TestReconcilesAtWatcherReadySoAChangeDuringSetupIsNotMissed(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: a\n")
	b := boot(t, Config{Path: path, DebounceMs: floatp(5)})
	// Written right after the initial load: the polling watcher's first
	// settled observation reconciles it without any further event.
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: written-before-ready\n")
	waitFor(t, func() bool {
		r := resolved(t, b.service, mustRef("DSH_CRED_PIPE"))
		return r != nil && r.Value == "written-before-ready"
	})
}

func TestThePollingWatcherPublishesARealExternalEdit(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_PIPE: a\n")
	b := boot(t, Config{Path: path, DebounceMs: floatp(5)})
	seen := updates(t, b)
	time.Sleep(30 * time.Millisecond)
	if err := writeFileAtomic(path, []byte("version: 1\nrefs:\n  DSH_CRED_PIPE: b\n"), 0o600, 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(seen.list()) == 1 })
	expectResolved(t, b.service, mustRef("DSH_CRED_PIPE"), "b", "file")
}
