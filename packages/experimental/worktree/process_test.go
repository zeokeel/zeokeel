// Port of DSH packages/experimental/worktree/tests/process.spec.ts: streamed
// commands.

package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// rejectDoneOnTerminate makes `done` fail once `terminate()` is called, as
// the SSH provider does when it cancels a launch whose start it has not yet
// acknowledged.
type rejectDoneOnTerminate struct {
	subprocess.Handle
	mu         sync.Mutex
	terminated bool
}

func (h *rejectDoneOnTerminate) Terminate() {
	h.mu.Lock()
	h.terminated = true
	h.mu.Unlock()
	h.Handle.Terminate()
}

func (h *rejectDoneOnTerminate) Done() (subprocess.Outcome, error) {
	h.mu.Lock()
	terminated := h.terminated
	h.mu.Unlock()
	if terminated {
		return subprocess.Outcome{}, errors.New("SSH process terminated before launch acknowledgement")
	}
	return h.Handle.Done()
}

func TestReturnsTheEarlyAnswerWhenStoppingRejectsTheOutcomeOfAnUnacknowledgedLaunch(t *testing.T) {
	root := repository(t, "")
	w := harness(t, root, nil, "")
	must(t, os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("dirty\n"), 0o644))
	w.subprocess.mu.Lock()
	w.subprocess.spawn = func(handle subprocess.Handle) subprocess.Handle { return &rejectDoneOnTerminate{Handle: handle} }
	w.subprocess.mu.Unlock()
	policy, err := w.policy.Resolve(sandboxpolicy.SandboxPolicyRequest{})
	must(t, err)
	var fields []string

	stopped, err := ScanCommand(w.root, ProcessConfig{TimeoutMs: 30_000, GraceMs: 1_000, MaxOutputBytes: 1_024}, policy, root,
		[]string{"git", "status", "--porcelain=v1", "-z", "--untracked-files=all"}, context.Background(),
		func(field string) bool {
			fields = append(fields, field)
			return false
		})

	must(t, err)
	eq(t, stopped, true)
	eq(t, fields, []string{"?? untracked.txt"})
}
