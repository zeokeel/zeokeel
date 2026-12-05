//go:build !windows

// Port of DSH session-persistence-jsonl/tests/lease.two-process.e2e.ts, plus
// the reverse direction of tools/e2e's DSH interop check (PORTING.md §6: one
// directory serves both hosts).
//
// The DSH spec spawns a child Node process running the built package, lets it
// create a session and hold the kernel write lock, asserts this process is
// excluded while the child lives and acquires immediately after a SIGKILL.
// Go already excludes a second backend instance inside one process
// (lease_test.go); what that cannot show is a real second process whose
// descriptor (and therefore its flock) survives independent of this test's
// bookkeeping. So the child here is a re-exec of the test binary itself
// (`-test.run=^TestTwoProcessLeaseHolderHelper$`), i.e. a plain second OS
// process sharing nothing but the filesystem — the same shape as DSH's child,
// and the pattern packages/session/session-checkpoint-policy uses for its
// crash-child tests.
//
// Go → DSH: `TestDSHIsExcludedWhileGoHoldsTheLease` holds the lease in this
// process and asks the PUBLISHED DSH npm libs (tools/dshgolden, `contend`
// mode) to take the same lease — the reverse of lease_interop_test.go's
// DSH-holds/Go-is-refused check.

package sessionpersistencejsonl

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

const (
	twoProcessRootEnv = "ZEOKEEL_JSONL_2PROC_ROOT"
	twoProcessIDEnv   = "ZEOKEEL_JSONL_2PROC_SESSION"
	twoProcessZstdEnv = "ZEOKEEL_JSONL_2PROC_ZSTD"
)

// twoProcessHolder is the child side: it creates the session, materializes two
// events and keeps its write lease until the parent kills it.
func twoProcessHolder(t *testing.T) {
	root := os.Getenv(twoProcessRootEnv)
	if root == "" {
		t.Skip("child helper: " + twoProcessRootEnv + " not set")
	}
	id := session.SessionID(os.Getenv(twoProcessIDEnv))
	compression := CompressionNone
	if os.Getenv(twoProcessZstdEnv) == "1" {
		compression = CompressionZstd
	}
	tracker := NewJsonlBackendTracker(Name)
	persistence, err := NewJsonlSessionPersistence(Config{Root: root, Compression: compression}, tracker, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := persistence.Create(bg, persistencetest.Meta(string(id), "/work"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// DSH's holder appends turn/start + turn/end through create+append, which
	// materializes the log and with it the lease.
	if err := handle.Append(bg, []session.SessionEvent{
		{Type: "turn/start", Seq: 0, Time: 1, Data: map[string]any{"turn": 1}},
		{Type: "turn/end", Seq: 1, Time: 2, Data: map[string]any{"turn": 1, "reason": map[string]any{"kind": "completed"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stdout.WriteString("holding\n"); err != nil {
		t.Fatal(err)
	}
	// Never close: the descriptor is what holds the lock for the parent's
	// SIGKILL to drop. A sleep loop rather than an empty select, so the runtime
	// does not declare the child deadlocked.
	for {
		time.Sleep(time.Hour)
	}
}

// TestTwoProcessLeaseHolderHelper is the re-exec'd child entry point.
func TestTwoProcessLeaseHolderHelper(t *testing.T) { twoProcessHolder(t) }

// TestTwoProcessWriteLockExcludesAndTakesOverAfterCrash mirrors
// lease.two-process.e2e.ts: exclusion while the other process lives, reads
// unaffected across processes, and immediate takeover after SIGKILL (the
// kernel drops the dead process's flock; no expiry, no waiting period).
func TestTwoProcessWriteLockExcludesAndTakesOverAfterCrash(t *testing.T) {
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run("compression="+string(compression), func(t *testing.T) {
			root := t.TempDir()
			const id = session.SessionID("two-process-lease")
			child := startTwoProcessHolder(t, root, id, compression)
			defer func() {
				if child.Process != nil {
					_ = child.Process.Kill()
					_, _ = child.Process.Wait()
				}
			}()

			mine := newTestBackend(t, root, compression)
			defer mine.Dispose()

			// Excluded while the other process's descriptor holds the kernel lock.
			_, err := mine.Persistence.Open(bg, id, sessionpersistence.AccessWrite)
			var owned *sessionpersistence.SessionAlreadyOwnedError
			if !errors.As(err, &owned) {
				t.Fatalf("write open while the child holds the lease: %v", err)
			}

			// Reads are unaffected across processes.
			if seqs := readSeqs(t, mine.Persistence, id); len(seqs) != 2 || seqs[0] != 0 || seqs[1] != 1 {
				t.Fatalf("reader seqs %v", seqs)
			}

			// Crash the holder: no release runs, but the kernel drops the lock
			// with the process, so takeover succeeds without any waiting period.
			if err := child.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			if _, err := child.Process.Wait(); err != nil {
				t.Fatal(err)
			}

			taken, err := mine.Persistence.Open(bg, id, sessionpersistence.AccessWrite)
			must(t, err)
			must(t, taken.Append(bg, []session.SessionEvent{
				{Type: "turn/start", Seq: 2, Time: 3, Data: map[string]any{"turn": 2}},
			}))
			must(t, taken.Close())
			if seqs := readSeqs(t, mine.Persistence, id); len(seqs) != 3 || seqs[2] != 2 {
				t.Fatalf("seqs after takeover %v", seqs)
			}
		})
	}
}

// startTwoProcessHolder launches the child and returns its command once the
// child reports that it holds the lease.
func startTwoProcessHolder(t *testing.T, root string, id session.SessionID, compression JsonlCompression) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestTwoProcessLeaseHolderHelper$", "-test.timeout=120s")
	cmd.Env = append(os.Environ(),
		twoProcessRootEnv+"="+root,
		twoProcessIDEnv+"="+string(id),
		twoProcessZstdEnv+"="+flagValue(compression == CompressionZstd),
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reporting := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) == "holding" {
				reporting <- true
				return
			}
		}
		// EOF without the marker: the child died before taking the lease.
		reporting <- false
	}()
	select {
	case held := <-reporting:
		if !held {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			t.Fatal("child exited without reporting that it holds the lease")
		}
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		t.Fatal("child never reported holding the lease")
	}
	return cmd
}

func flagValue(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

// TestDSHIsExcludedWhileGoHoldsTheLease is the reverse of
// lease_interop_test.go: Go takes the lease and the PUBLISHED DSH package
// (`contend` mode of tools/dshgolden/session-persistence-jsonl.mjs) must fail
// its write open with SessionAlreadyOwnedError while succeeding on read and
// with a write open once Go releases. Skips when node or the published libs are
// absent; ZEOKEEL_REQUIRE_INTEROP=1 turns that skip into a failure.
func TestDSHIsExcludedWhileGoHoldsTheLease(t *testing.T) {
	node, ok := interopNode(t)
	if !ok {
		return
	}
	root := t.TempDir()
	const id = session.SessionID("dsh-contends-go")
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	handle, err := backend.Persistence.Create(bg, persistencetest.Meta(string(id), "/work"), nil)
	must(t, err)
	must(t, handle.Append(bg, persistencetest.OneTurnLog(t)))

	// Go holds the write lease right now.
	if got := runContend(t, node, root, id, "write"); got != "SessionAlreadyOwnedError" {
		t.Fatalf("DSH write open while Go holds the lease: %s", got)
	}
	// Reads never touch the lock, so the same root stays readable by DSH.
	if got := runContend(t, node, root, id, "read"); got != "opened" {
		t.Fatalf("DSH read open while Go holds the lease: %s", got)
	}
	must(t, handle.Close())
	// After Go releases, DSH's write open succeeds and appends at the tail —
	// proof the denial above was the lease and not, say, an unrelated open
	// failure, and that DSH can write onto a log Go wrote (PORTING.md §6).
	if got := runContend(t, node, root, id, "write"); got != "opened" {
		t.Fatalf("DSH write open after Go released: %s", got)
	}
	seqs := readSeqs(t, backend.Persistence, id)
	want := persistencetest.Seqs(persistencetest.OneTurnLog(t))
	want = append(want, len(want))
	if len(seqs) != len(want) {
		t.Fatalf("seqs after DSH append %v, want %v", seqs, want)
	}
	for i := range want {
		if seqs[i] != want[i] {
			t.Fatalf("seqs after DSH append %v, want %v", seqs, want)
		}
	}
}

// interopNode locates node and the published DSH libs, skipping (or failing
// under ZEOKEEL_REQUIRE_INTEROP) when either is missing.
func interopNode(t *testing.T) (string, bool) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		skipInterop(t, "node not found in PATH")
		return "", false
	}
	script := filepath.Join(repoRoot(t), "tools/dshgolden/session-persistence-jsonl.mjs")
	if _, err := os.Stat(script); err != nil {
		skipInterop(t, "golden script missing: "+err.Error())
		return "", false
	}
	modules := filepath.Join(repoRoot(t), "frontend/node_modules/@deepseek-ai")
	if _, err := os.Stat(filepath.Join(modules, "dsh-session-persistence-jsonl")); err != nil {
		skipInterop(t, "published DSH packages not installed")
		return "", false
	}
	return node, true
}

func skipInterop(t *testing.T, reason string) {
	t.Helper()
	if os.Getenv("ZEOKEEL_REQUIRE_INTEROP") == "1" {
		t.Fatalf("interop required: %s", reason)
	}
	t.Skipf("interop: %s", reason)
}

// repoRoot walks up from the test's working directory to the module root.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("module root not found")
		}
		dir = parent
	}
}

// runContend runs DSH's `contend` mode and returns its verdict: "opened" or the
// DSH error class name.
func runContend(t *testing.T, node, root string, id session.SessionID, access string) string {
	t.Helper()
	script := filepath.Join(repoRoot(t), "tools/dshgolden/session-persistence-jsonl.mjs")
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, script, "contend", root, string(CompressionNone), string(id), access)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dsh contend %s: %v\n%s", access, err, output)
	}
	// The verdict is the last non-empty line; anything else the plugin logged
	// precedes it.
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
