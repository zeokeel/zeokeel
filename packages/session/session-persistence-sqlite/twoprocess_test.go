// Port of DSH session-persistence-sqlite/tests/legacy-open.two-process.e2e.ts:
// built-package ownership during concurrent legacy import and SQLite handoff.
//
// The DSH spec spawns real Node processes running the built package, pauses
// one of them inside the legacy import through method spies, and observes the
// ownership handoff from the parent. The child here is a re-exec of this test
// binary (the pattern session-checkpoint-policy uses for crash children), and
// the pause comes from legacyImportSeams — the Go peer of those spies, which
// only the child installs. Nothing in the production path knows about tests.
//
// Covered:
//   - one database initialized while two processes first open different
//     Sessions (both must report `opened`, then a fresh mount lists/reads both);
//   - a competing reader reports contention and then opens once the import
//     commits, for a first opener holding either read or write access;
//   - a competing writer is refused while the first process holds the write
//     lease;
//   - SIGKILL during the import releases ownership, a retry completes the
//     import, and the legacy JSONL source is byte-identical throughout.

package sessionpersistencesqlite

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

const (
	sqRootEnv    = "ZEOKEEL_SQLITE_2PROC_ROOT"
	sqIDEnv      = "ZEOKEEL_SQLITE_2PROC_SESSION"
	sqAccessEnv  = "ZEOKEEL_SQLITE_2PROC_ACCESS"
	sqPauseEnv   = "ZEOKEEL_SQLITE_2PROC_PAUSE"
	sqParentEnv  = "ZEOKEEL_SQLITE_2PROC_CHILD"
	sqAccessRead = "read"
	sqAccessWrit = "write"
)

// writeLegacyLog lays a v4 JSONL log for id under root using the JSONL backend
// itself, and returns the artifact path and its bytes (the fixture DSH builds
// with the jsonl package's format helpers).
func writeLegacyLog(t *testing.T, root string, id session.SessionID) (string, []byte) {
	t.Helper()
	tracker := jsonl.NewJsonlBackendTracker(jsonl.Name)
	persistence, err := jsonl.NewJsonlSessionPersistence(
		jsonl.Config{Root: root, Compression: jsonl.CompressionNone}, tracker, func(string) {})
	must(t, err)
	handle, err := persistence.Create(bg, persistencetest.Meta(string(id), "/work"), nil)
	must(t, err)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))
	must(t, handle.Close())
	path, err := jsonl.LogPath(root, "/work", id, jsonl.CompressionNone)
	must(t, err)
	bytes, err := os.ReadFile(path)
	must(t, err)
	return path, bytes
}

// TestSqliteTwoProcessOpenerHelper is the re-exec'd child. Its stdio protocol
// mirrors the DSH opener: a status word per line, then a `continue` line from
// the parent to move past each barrier; `close` ends the process.
func TestSqliteTwoProcessOpenerHelper(t *testing.T) {
	if os.Getenv(sqParentEnv) != "1" {
		t.Skip("child helper: only runs as a re-exec'd second process")
	}
	root := os.Getenv(sqRootEnv)
	id := session.SessionID(os.Getenv(sqIDEnv))
	access := sessionpersistence.AccessRead
	if os.Getenv(sqAccessEnv) == sqAccessWrit {
		access = sessionpersistence.AccessWrite
	}
	pause := os.Getenv(sqPauseEnv)

	stdin := bufio.NewScanner(os.Stdin)
	// await blocks until the parent sends one command line.
	await := func() {
		if !stdin.Scan() {
			t.Fatalf("parent closed the command channel")
		}
	}
	say := func(word string) {
		if _, err := fmt.Fprintln(os.Stdout, word); err != nil {
			t.Fatalf("write %q: %v", word, err)
		}
	}

	if pause == "start" {
		say("ready")
		await()
	}
	defer func() {
		legacyImportSeams.beforePrepare = nil
		legacyImportSeams.contended = nil
	}()
	if pause == "pause" {
		legacyImportSeams.beforePrepare = func(session.SessionID) error {
			say("reading")
			await()
			return nil
		}
	}
	if pause == "wait" {
		reported := false
		legacyImportSeams.contended = func(session.SessionID, error) {
			if !reported {
				reported = true
				say("contended")
			}
		}
	}

	mounted := mount(t, root, map[string]any{"compression": "none"})
	handle, err := mounted.persistence.Open(bg, id, access)
	if err != nil {
		say(ownershipName(err))
	} else {
		say("opened")
		await()
		if err := handle.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
	}
	if err := mounted.root.DisposeAll(); err != nil {
		t.Fatalf("dispose: %v", err)
	}
}

// ownershipName is the error class name the DSH opener prints.
func ownershipName(err error) string {
	var owned *sessionpersistence.SessionAlreadyOwnedError
	if errors.As(err, &owned) {
		return "SessionAlreadyOwnedError"
	}
	return err.Error()
}

// opener is one running child process and its line protocol.
type opener struct {
	cmd   *exec.Cmd
	stdin *os.File
	lines chan string
	t     *testing.T
}

func launchOpener(t *testing.T, root string, id session.SessionID, access, pause string) *opener {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSqliteTwoProcessOpenerHelper$", "-test.timeout=120s")
	cmd.Env = append(os.Environ(),
		sqParentEnv+"=1",
		sqRootEnv+"="+root,
		sqIDEnv+"="+string(id),
		sqAccessEnv+"="+access,
		sqPauseEnv+"="+pause,
	)
	stdin, err := cmd.StdinPipe()
	must(t, err)
	stdout, err := cmd.StdoutPipe()
	must(t, err)
	cmd.Stderr = os.Stderr
	must(t, cmd.Start())
	o := &opener{cmd: cmd, stdin: stdin.(*os.File), lines: make(chan string, 8), t: t}
	go func() {
		defer close(o.lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			o.lines <- scanner.Text()
		}
	}()
	t.Cleanup(func() {
		if o.cmd.Process != nil {
			_ = o.cmd.Process.Kill()
			_, _ = o.cmd.Process.Wait()
		}
	})
	return o
}

// status waits for the child's next status word.
func (o *opener) status() string {
	o.t.Helper()
	select {
	case line, ok := <-o.lines:
		if !ok {
			o.t.Fatalf("opener exited before reporting status")
		}
		return line
	case <-time.After(60 * time.Second):
		o.t.Fatalf("opener did not report status")
	}
	return ""
}

// send releases one barrier in the child.
func (o *opener) send(command string) {
	o.t.Helper()
	if _, err := fmt.Fprintln(o.stdin, command); err != nil {
		o.t.Fatalf("write command %q: %v", command, err)
	}
}

// close tells the child to finish and requires a clean exit.
func (o *opener) close() {
	o.t.Helper()
	// A child that reported an ownership error exits without awaiting
	// "close"; its stdin may already be gone (EPIPE). The clean exit below is
	// what this asserts.
	if _, err := fmt.Fprintln(o.stdin, "close"); err != nil && !errors.Is(err, syscall.EPIPE) {
		o.t.Fatalf("write command %q: %v", "close", err)
	}
	if err := o.cmd.Wait(); err != nil {
		o.t.Fatalf("opener exit: %v", err)
	}
	o.cmd.Process = nil
}

// TestTwoProcessInitializesOneDatabaseWhileBothImport covers DSH's first
// case: two processes that open different legacy Sessions first must both
// succeed, and one database must hold both imports afterwards.
func TestTwoProcessInitializesOneDatabaseWhileBothImport(t *testing.T) {
	root := t.TempDir()
	const first = session.SessionID("legacy-process")
	const other = session.SessionID("other-legacy-process")
	_, _ = writeLegacyLog(t, root, first)
	_, _ = writeLegacyLog(t, root, other)

	a := launchOpener(t, root, first, sqAccessRead, "start")
	b := launchOpener(t, root, other, sqAccessRead, "start")
	if got := a.status(); got != "ready" {
		t.Fatalf("first ready: %s", got)
	}
	if got := b.status(); got != "ready" {
		t.Fatalf("second ready: %s", got)
	}
	// Both processes now race through plugin mount and first-open at once.
	a.send("continue")
	b.send("continue")
	if got := a.status(); got != "opened" {
		t.Fatalf("first opened: %s", got)
	}
	if got := b.status(); got != "opened" {
		t.Fatalf("second opened: %s", got)
	}
	a.close()
	b.close()

	mounted := mount(t, root, map[string]any{"compression": "none"})
	defer func() { must(t, mounted.root.DisposeAll()) }()
	listed, err := mounted.persistence.List(bg)
	must(t, err)
	ids := make([]string, 0, len(listed))
	for _, entry := range listed {
		ids = append(ids, string(entry.Header.ID))
	}
	if len(ids) != 2 {
		t.Fatalf("listed %v", ids)
	}
	for _, id := range []session.SessionID{first, other} {
		if got := readEvents(t, mounted.persistence, id); !persistencetest.EqualEvents(got, persistencetest.OneTurnLog(t)) {
			t.Fatalf("%s events %v", id, persistencetest.Seqs(got))
		}
	}
}

// TestTwoProcessWaitsForAnotherImportAndHandsOffAccess covers DSH's it.each
// over read and write access: the paused importer holds ownership, a
// competing reader reports contention and then opens once the import commits,
// a fresh reader opens freely, and a competing writer is refused while the
// first process keeps the write lease.
func TestTwoProcessWaitsForAnotherImportAndHandsOffAccess(t *testing.T) {
	for _, access := range []string{sqAccessRead, sqAccessWrit} {
		t.Run("access="+access, func(t *testing.T) {
			root := t.TempDir()
			const id = session.SessionID("legacy-process")
			path, before := writeLegacyLog(t, root, id)

			first := launchOpener(t, root, id, access, "pause")
			if got := first.status(); got != "reading" {
				t.Fatalf("first reading: %s", got)
			}
			competing := launchOpener(t, root, id, sqAccessRead, "wait")
			if got := competing.status(); got != "contended" {
				t.Fatalf("competing contended: %s", got)
			}
			first.send("continue")
			if got := first.status(); got != "opened" {
				t.Fatalf("first opened: %s", got)
			}
			if got := competing.status(); got != "opened" {
				t.Fatalf("competing opened: %s", got)
			}
			competing.close()

			currentReader := launchOpener(t, root, id, sqAccessRead, "")
			if got := currentReader.status(); got != "opened" {
				t.Fatalf("current reader opened: %s", got)
			}
			currentReader.close()

			if access == sqAccessWrit {
				competingWriter := launchOpener(t, root, id, sqAccessWrit, "")
				if got := competingWriter.status(); got != "SessionAlreadyOwnedError" {
					t.Fatalf("competing writer: %s", got)
				}
				competingWriter.close()
			}
			first.close()

			// The import never rewrites the legacy source.
			after, err := os.ReadFile(path)
			must(t, err)
			if string(after) != string(before) {
				t.Fatalf("legacy source changed: %d bytes -> %d bytes", len(before), len(after))
			}
			mounted := mount(t, root, map[string]any{"compression": "none"})
			defer func() { must(t, mounted.root.DisposeAll()) }()
			if got := readEvents(t, mounted.persistence, id); !persistencetest.EqualEvents(got, persistencetest.OneTurnLog(t)) {
				t.Fatalf("events %v", persistencetest.Seqs(got))
			}
		})
	}
}

// TestTwoProcessRetriesImportAfterHolderDies covers DSH's crash case: SIGKILL
// mid-import leaves no ownership behind (the kernel drops the dead process's
// descriptors), and a retry imports the complete log.
func TestTwoProcessRetriesImportAfterHolderDies(t *testing.T) {
	root := t.TempDir()
	const id = session.SessionID("legacy-process")
	path, before := writeLegacyLog(t, root, id)

	first := launchOpener(t, root, id, sqAccessWrit, "pause")
	if got := first.status(); got != "reading" {
		t.Fatalf("first reading: %s", got)
	}
	if err := first.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_, _ = first.cmd.Process.Wait()
	first.cmd.Process = nil

	retry := launchOpener(t, root, id, sqAccessWrit, "")
	if got := retry.status(); got != "opened" {
		t.Fatalf("retry opened: %s", got)
	}
	retry.close()

	after, err := os.ReadFile(path)
	must(t, err)
	if string(after) != string(before) {
		t.Fatalf("legacy source changed")
	}
	mounted := mount(t, root, map[string]any{"compression": "none"})
	defer func() { must(t, mounted.root.DisposeAll()) }()
	if got := readEvents(t, mounted.persistence, id); !persistencetest.EqualEvents(got, persistencetest.OneTurnLog(t)) {
		t.Fatalf("events %v", persistencetest.Seqs(got))
	}
}

// readEvents opens id for read and returns its events.
func readEvents(t *testing.T, persistence sessionpersistence.SessionPersistence, id session.SessionID) []session.SessionEvent {
	t.Helper()
	handle, err := persistence.Open(bg, id, sessionpersistence.AccessRead)
	must(t, err)
	defer func() { must(t, handle.Close()) }()
	result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	return result.Events
}
