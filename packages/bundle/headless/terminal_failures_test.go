// Port of the terminal-failure report DSH covers in
// packages/bundle/headless/tests/terminal-failures.spec.ts: a run that cannot
// produce a durable answer reports the failure on stderr, and `--json` writes one
// bounded error line instead of a final line.

package headless

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

// safeBuffer is a writer/reader-safe capture buffer for the runner's streams.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write implements io.Writer.
func (b *safeBuffer) Write(chunk []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(chunk)
}

// String returns the captured text.
func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Len returns the captured length.
func (b *safeBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

// headlessBench builds the tree the one-shot runner needs and mounts the row.
func headlessBench(t *testing.T, entries ...agentlooptestkit.ScriptEntry) (cordis.Context, *safeBuffer, *safeBuffer) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		t.Fatal(err)
	}
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, agentlooptestkit.NewMockAdapter(entries...)); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&agentdefaultmodel.Plugin{}, map[string]any{"provider": "mock", "model": "mock"}); err != nil {
		t.Fatal(err)
	}
	stdout := &safeBuffer{}
	stderr := &safeBuffer{}
	return root, stdout, stderr
}

// mountRunner mounts the headless row with captured streams and one exit slot.
func mountRunner(t *testing.T, root cordis.Context, stdout, stderr *safeBuffer, jsonMode bool, task string) chan int {
	t.Helper()
	exited := make(chan int, 1)
	exit := func(code int) {
		select {
		case exited <- code:
		default:
		}
	}
	if _, err := root.Provide(cmdline.AppExitKey, cmdline.AppExit(exit)); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"task": task, "json": jsonMode}
	if _, err := root.Plugin(&Plugin{Hooks: &IO{
		Stdout: stdout,
		Stderr: stderr,
		ReadIn: func() (string, error) { return "", nil },
		Exit:   exit,
	}}, config); err != nil {
		t.Fatal(err)
	}
	return exited
}

// TestTerminalFailureReportsTheDurableErrorReason is DSH's terminal-failure
// contract for a failed turn: the projection still publishes its final line with
// the durable reason, stderr names the code and message, and the exit is failing.
func TestTerminalFailureReportsTheDurableErrorReason(t *testing.T) {
	root, stdout, stderr := headlessBench(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.ErrorResponse("PROVIDER_ERROR", "provider boom")))
	exited := mountRunner(t, root, stdout, stderr, true, "go")

	select {
	case code := <-exited:
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the runner never finished")
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	last := lines[len(lines)-1]
	var event struct {
		Type   string `json:"type"`
		Text   string `json:"text"`
		Reason struct {
			Kind  string `json:"kind"`
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"reason"`
	}
	if err := json.Unmarshal([]byte(last), &event); err != nil {
		t.Fatalf("last line = %q (%v)", last, err)
	}
	if event.Type != "final" || event.Text != "" || event.Reason.Kind != "error" ||
		event.Reason.Error.Code != "PROVIDER_ERROR" || event.Reason.Error.Message != "provider boom" {
		t.Fatalf("last line = %s", last)
	}
	if stderr.String() != "dsh: PROVIDER_ERROR: provider boom\n" {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

// TestTerminalFailureStaysOffStdoutInPlainMode is the non-JSON half: stdout
// carries only the (empty) answer line and stderr reports the failure.
func TestTerminalFailureStaysOffStdoutInPlainMode(t *testing.T) {
	root, stdout, stderr := headlessBench(t,
		agentlooptestkit.ChunksEntry(agentlooptestkit.ErrorResponse("PROVIDER_ERROR", "plain boom")))
	exited := mountRunner(t, root, stdout, stderr, false, "go")

	select {
	case code := <-exited:
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the runner never finished")
	}
	if stdout.String() != "\n" {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if stderr.String() != "dsh: PROVIDER_ERROR: plain boom\n" {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

// TestThrownFailureWritesOneErrorLine is `fail`: an unexpected driver failure
// writes one bounded error line and no final line.
func TestThrownFailureWritesOneErrorLine(t *testing.T) {
	root, stdout, stderr := headlessBench(t)
	exit := func(int) {}
	if _, err := root.Provide(cmdline.AppExitKey, cmdline.AppExit(exit)); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Plugin(&Plugin{Hooks: &IO{
		Stdout: stdout, Stderr: stderr, ReadIn: func() (string, error) { return "", nil }, Exit: exit,
	}}, map[string]any{"task": "go", "json": true, "sessionId": "   "}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for stderr.Len() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.HasPrefix(stderr.String(), "dsh: headless-runner: sessionId must not be blank") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `"type":"error"`) {
		t.Fatalf("stdout = %q", stdout.String())
	}
}
