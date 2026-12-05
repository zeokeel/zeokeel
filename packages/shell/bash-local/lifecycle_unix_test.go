//go:build unix

// Lifecycle-ownership cases of DSH executor.spec.ts (POSIX liveness probe).

package bashlocal

import (
	"strconv"
	"strings"
	"syscall"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/shell/shell"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

// --- lifecycle ownership: the subprocess service, not the executor

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestABackgroundProcessSurvivesExecutorDisposalAndDiesWithTheSubprocessService(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { root.DisposeAll() })
	manager := mount(t, root, subprocesslocal.Plugin{}, nil)
	runtime, _ := cordis.Get(root, subprocess.Key)
	runtime.(*subprocesslocal.LocalSubprocessRuntime).Internals.SpillDir = t.TempDir()
	p := &Plugin{}
	executorFiber := mount(t, root, p, map[string]any{"graceMs": 200})
	proc := start(t, p.Executor, shell.ShellExecRequest{Command: "echo $$; sleep 60"})
	pid, err := strconv.Atoi(strings.TrimSpace(readUntil(t, proc, "\n")))
	if err != nil || pid <= 0 {
		t.Fatal(err)
	}
	if err := executorFiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if proc.Status() != shell.StatusRunning || !alive(pid) {
		t.Fatal("executor disposal must leave background work running")
	}
	if err := manager.Dispose(); err != nil {
		t.Fatal(err)
	}
	if alive(pid) {
		t.Fatal("service disposal must kill the group")
	}
	<-proc.Done()
	if proc.Status() != shell.StatusKilled {
		t.Fatal(proc.Status())
	}
}

func TestServiceDisposalEscalatesToSIGKILLAndSettlesHandles(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { root.DisposeAll() })
	manager := mount(t, root, subprocesslocal.Plugin{}, nil)
	runtime, _ := cordis.Get(root, subprocess.Key)
	runtime.(*subprocesslocal.LocalSubprocessRuntime).Internals.SpillDir = t.TempDir()
	p := &Plugin{}
	mount(t, root, p, map[string]any{"graceMs": 200})
	finished := start(t, p.Executor, shell.ShellExecRequest{Command: "echo done"})
	<-finished.Done()
	trapping := start(t, p.Executor, shell.ShellExecRequest{Command: "trap '' TERM; echo armed; sleep 60"})
	readUntil(t, trapping, "armed")
	if err := manager.Dispose(); err != nil {
		t.Fatal(err)
	}
	<-trapping.Done()
	if finished.Status() != shell.StatusCompleted || trapping.Status() != shell.StatusKilled || trapping.Signal() != "SIGKILL" {
		t.Fatal(finished.Status(), trapping.Status(), trapping.Signal())
	}
}
