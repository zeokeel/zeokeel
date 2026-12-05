// Go tests modeled on DSH tests/controller.spec.ts, tests/stream.spec.ts,
// tests/retention.spec.ts and tests/screen.spec.ts (selected cases), with the
// `terminal` Remote methods driven end to end through the real Gateway
// against a real PTY.

package terminalcontroller

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
)

func TestShells(t *testing.T) {
	if p := profile("/usr/bin/pwsh.exe"); p.Name != "pwsh.exe" || strings.Join(p.Args, " ") != "-NoLogo" {
		t.Fatal(p)
	}
	if p := profile(`C:\Windows\cmd.exe`); p.Name != "cmd.exe" || len(p.Args) != 0 {
		t.Fatal(p)
	}
	shells := []TerminalShell{{Path: "/bin/bash"}, {Path: "/usr/bin/zsh"}}
	if found := findShell(shells, "ZSH.EXE"); found == nil || found.Path != "/usr/bin/zsh" {
		t.Fatal(found)
	}
	configured := &TerminalShell{Path: "sh", Name: "sh", Args: []string{}}
	discovered, err := discoverShells(context.Background(), lookPathRuntime{}, configured, []string{"sh", "definitely-missing-shell"})
	if err != nil || len(discovered) != 1 || !strings.HasSuffix(discovered[0].Path, "/sh") {
		t.Fatal(discovered, err)
	}
}

func TestFollowerOverflowFails(t *testing.T) {
	follower := newTerminalFollower(64)
	follower.Push(OutputFrame{Type: "output", Sequence: 1, Data: "ok"})
	follower.Push(OutputFrame{Type: "output", Sequence: 2, Data: strings.Repeat("x", 100)})
	var frames int
	err := follower.Read(context.Background(), func(TerminalFrame) error { frames++; return nil })
	if err == nil || !strings.Contains(err.Error(), "exceeded its buffer") || frames != 0 || follower.Active() {
		t.Fatal(frames, err)
	}
	finished := newTerminalFollower(1024)
	finished.Push(AckFrame{Type: "ack", Sequence: 1})
	finished.Finish()
	frames = 0
	if err := finished.Read(context.Background(), func(TerminalFrame) error { frames++; return nil }); err != nil || frames != 1 {
		t.Fatal(frames, err)
	}
}

func TestRetentionReclaimsConfirmedIdle(t *testing.T) {
	var closed atomic.Int32
	retention := newTerminalRetention(TerminalRetentionPolicy{UnattendedTimeoutMs: 20, ActivityPollIntervalMs: 5, CleanupRetryMs: 5},
		func() (TerminalActivity, error) { return TerminalActivity{State: "idle", Revision: 1}, nil },
		func() error { closed.Add(1); return nil }, func(error) {})
	deadline := time.Now().Add(5 * time.Second)
	for closed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if closed.Load() != 1 {
		t.Fatal("idle terminal was not reclaimed")
	}
	if err := retention.Retain(context.Background(), func(TerminalRetentionFrame) error { return nil }); gateway.RemoteErrorOf(err) == nil {
		t.Fatal(err)
	}
	// A failed cleanup is retried.
	var attempts atomic.Int32
	failing := newTerminalRetention(TerminalRetentionPolicy{UnattendedTimeoutMs: 0, ActivityPollIntervalMs: 5, CleanupRetryMs: 5},
		func() (TerminalActivity, error) { return TerminalActivity{State: "unknown"}, nil },
		func() error {
			if attempts.Add(1) == 1 {
				return errors.New("busy")
			}
			return nil
		}, func(error) {})
	if err := failing.Close(); err == nil {
		t.Fatal("first close should fail")
	}
	for attempts.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if attempts.Load() < 2 {
		t.Fatal("cleanup was not retried")
	}
	_ = failing.Dispose()
}

// lookPathRuntime resolves executables on PATH; other methods are unused.
type lookPathRuntime struct{ subprocess.Runtime }

func (lookPathRuntime) ResolveExecutable(_ context.Context, command string, _ map[string]string) (string, error) {
	path, err := exec.LookPath(command)
	if err != nil {
		return "", subprocess.NewExecutableNotFoundError("not found: "+command, err)
	}
	return path, nil
}

// agentsPlugin mounts the real execution providers (fs-local, system prompt,
// working-directory defaulting to dir, sandbox-policy) and registers the
// live Agent `session-1` with the real `agents` registry (which owns the
// `agent` lookup).
type agentsPlugin struct{ dir string }

func (agentsPlugin) Name() string     { return "fake-agents" }
func (agentsPlugin) Inject() []string { return []string{coreagent.ServiceName} }
func (p agentsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{&systemprompt.Plugin{}, nil},
		{fslocal.Plugin{}, map[string]any{"cwd": p.dir}},
		{&workingdirectory.Plugin{}, map[string]any{"defaultDirectory": p.dir}},
		{&sandboxpolicy.Plugin{}, map[string]any{"workspaceRoot": p.dir}},
	} {
		fiber, err := ctx.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			return err
		}
	}
	agents, _ := cordis.Get(ctx, coreagent.Key)
	_, err := agents.Register(ctx, agenttest.New(ctx, "session-1", ""))
	return err
}

func TestE2ETerminalNamespace(t *testing.T) {
	dir := t.TempDir()
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: subprocesslocal.Plugin{}},
		gatewaytest.Step{Plugin: sessionprojection.Plugin{}},
		gatewaytest.Step{Plugin: &coreagent.Plugin{}},
		gatewaytest.Step{Plugin: agentsPlugin{dir}},
		gatewaytest.Step{Plugin: &Plugin{}, Config: map[string]any{"shell": map[string]any{"path": "sh", "name": "sh"}, "shellCandidates": []any{"sh"}}},
	)
	if _, body := h.Call(t, "terminal/list", `{"sessionId":"session-1"}`); body != gatewaytest.Value(`[]`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "terminal/environment", `{"agentId":"session-1"}`); body != gatewaytest.Value(`{"cwd":"`+dir+`","maxInputBytes":65536,"maxBufferedBytes":2097152,"maxCols":500,"maxRows":200,"scrollback":1000}`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "terminal/shells", `{"agentId":"session-1"}`); !regexp.MustCompile(`^.*"value":\[\{"path":"[^"]*/sh","args":\[\],"name":"sh"\}\]\}\}$`).MatchString(body) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "terminal/create", `{"agentId":"session-1","request":{"id":"t1","cols":1,"rows":24}}`); !strings.Contains(body, "Terminal dimensions exceed the configured limits") {
		t.Fatal(body)
	}
	mux := h.Dial(t)
	mux.Open("watch", "terminal/watch", `{"sessionId":"session-1"}`)
	if got := mux.Read(); got != `{"type":"item","streamId":"watch","value":[]}` {
		t.Fatal(got)
	}
	_, body := h.Call(t, "terminal/create", `{"agentId":"session-1","request":{"id":"t1","cols":80,"rows":24}}`)
	info := regexp.MustCompile(`^\{"type":"server-response","rpcId":"rpc-e2e","result":\{"ok":true,"value":(\{"id":"t1","title":"sh","shell":\{"path":"[^"]*/sh","args":\[\],"name":"sh"\},"cwd":"` + regexp.QuoteMeta(dir) + `","cols":80,"rows":24,"state":"running","exitCode":null,"origin":"user","control":"user"\})\}\}$`).FindStringSubmatch(body)
	if info == nil {
		t.Fatal(body)
	}
	if _, again := h.Call(t, "terminal/create", `{"agentId":"session-1","request":{"id":"t1","cols":80,"rows":24}}`); again != body {
		t.Fatal(again)
	}
	if got := mux.Read(); got != `{"type":"item","streamId":"watch","value":[`+info[1]+`]}` {
		t.Fatal(got)
	}

	mux.Open("retain", "terminal/retain", `{"sessionId":"session-1","id":"t1"}`)
	mux.Open("attach", "terminal/attach", `{"agentId":"session-1","id":"t1"}`)
	mux.Send(`{"type":"item","streamId":"attach","value":{"type":"write","sequence":1,"data":"echo hi-$((1+2))\n","typed":true}}`)
	var sawSnapshot, sawRetained, sawAck, sawOutput bool
	var output strings.Builder
	deadline := time.Now().Add(10 * time.Second)
	for !(sawSnapshot && sawRetained && sawAck && sawOutput) && time.Now().Before(deadline) {
		got := mux.Read()
		switch {
		case got == `{"type":"item","streamId":"retain","value":{"type":"retained"}}`:
			sawRetained = true
		case strings.HasPrefix(got, `{"type":"item","streamId":"attach","value":{"type":"snapshot","sequence":`):
			if !strings.Contains(got, `"writable":true,"inputWindow":{"maxBytes":`) {
				t.Fatal(got)
			}
			sawSnapshot = true
		case got == `{"type":"item","streamId":"attach","value":{"type":"ack","sequence":1}}`:
			sawAck = true
		case strings.HasPrefix(got, `{"type":"item","streamId":"attach","value":{"type":"output"`):
			output.WriteString(got)
			sawOutput = strings.Contains(output.String(), "hi-3")
		}
	}
	if !(sawSnapshot && sawRetained && sawAck && sawOutput) {
		t.Fatalf("snapshot %v retained %v ack %v output %q", sawSnapshot, sawRetained, sawAck, output.String())
	}
	if _, body := h.Call(t, "terminal/rename", `{"agentId":"session-1","id":"t1","title":"  build  "}`); body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true}}` {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "terminal/rename", `{"agentId":"session-1","id":"t1","title":"   "}`); !strings.Contains(body, "Terminal title must contain 1–120 characters") {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "terminal/close", `{"agentId":"session-1","id":"t1"}`); body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":true}}` {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "terminal/list", `{"sessionId":"session-1"}`); body != gatewaytest.Value(`[]`) {
		t.Fatal(body)
	}
	if _, body := h.Call(t, "terminal/create", `{"agentId":"session-1","request":{"id":"t1","cols":80,"rows":24}}`); body != `{"type":"server-response","rpcId":"rpc-e2e","result":{"ok":false,"error":{"code":"terminal/unavailable","message":"Terminal was closed in this Session","details":{}}}}` {
		t.Fatal(body)
	}
	// The closed attachment and hold end; the roster reports the empty set.
	ended := map[string]bool{}
	for !(ended["attach"] && ended["retain"]) && time.Now().Before(deadline) {
		got := mux.Read()
		for _, stream := range []string{"attach", "retain"} {
			if got == `{"type":"end","streamId":"`+stream+`"}` {
				ended[stream] = true
			}
		}
	}
	if !ended["attach"] || !ended["retain"] {
		t.Fatal(ended)
	}
}

// gatedTerminal is a terminal handle whose provider has already received output
// the controller reader has not finished with: the queued chunk keeps being
// reported as pending until the reader comes back for the next one, that is
// until the chunk has been applied. It models the provider state Go can reach
// and DSH cannot (a chunk delivered outside the operation order).
type gatedTerminal struct {
	payload  string
	release  chan struct{} // the provider hands its chunk to the reader
	probed   chan struct{} // closed on the first pending-output probe
	closed   chan struct{} // terminal teardown wakes a parked reader
	finished chan struct{} // the process outcome is available

	closeOnce sync.Once
	probeOnce sync.Once
	mu        sync.Mutex
	handed    bool
	settled   bool
}

func newGatedTerminal(payload string) *gatedTerminal {
	return &gatedTerminal{payload: payload, release: make(chan struct{}), probed: make(chan struct{}),
		closed: make(chan struct{}), finished: make(chan struct{})}
}

func (h *gatedTerminal) Pid() int                 { return 1 }
func (h *gatedTerminal) Output() io.Reader        { return h }
func (h *gatedTerminal) Settled() <-chan struct{} { return h.finished }
func (h *gatedTerminal) Done() (subprocess.Outcome, error) {
	<-h.finished
	return subprocess.Outcome{}, nil
}
func (h *gatedTerminal) Write(string) error                                      { return nil }
func (h *gatedTerminal) Resize(int, int) error                                   { return nil }
func (h *gatedTerminal) SignalForeground(subprocess.TerminalSignal) (int, error) { return 1, nil }
func (h *gatedTerminal) InspectForeground() (*subprocess.TerminalForeground, error) {
	return nil, nil
}
func (h *gatedTerminal) InspectActivity() (subprocess.TerminalActivity, error) {
	return subprocess.TerminalActivity{State: "unknown"}, nil
}
func (h *gatedTerminal) Terminate() error {
	h.closeOnce.Do(func() {
		close(h.closed)
		close(h.finished)
	})
	return nil
}

// Read hands the queued chunk over once, then reports it applied when the
// reader returns for the next chunk.
func (h *gatedTerminal) Read(p []byte) (int, error) {
	select {
	case <-h.release:
	case <-h.closed:
		return 0, io.EOF
	}
	h.mu.Lock()
	if !h.handed {
		h.handed = true
		h.mu.Unlock()
		return copy(p, h.payload), nil
	}
	h.settled = true
	h.mu.Unlock()
	<-h.closed
	return 0, io.EOF
}

// OutputPending reports the queued chunk until the reader has applied it.
func (h *gatedTerminal) OutputPending() bool {
	h.probeOnce.Do(func() { close(h.probed) })
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.settled
}

// TestDrainWaitsForReceivedOutput is the Go-only drain contract (PARITY.md 4):
// output the provider already received is applied before Drain returns, so a
// screen read after Drain never misses output the process already wrote. With a
// plain operation-queue join the queued chunk is still unapplied and the screen
// read comes back empty.
func TestDrainWaitsForReceivedOutput(t *testing.T) {
	handle := newGatedTerminal("ready\r\n")
	terminal := newBrowserTerminal(handle,
		WebTerminalInfo{ID: "t1", Title: "sh", Cols: 80, Rows: 24, State: "running", Origin: "agent", Control: "agent"},
		100, 1<<20, nil)
	defer terminal.Dispose()

	drained := make(chan struct{})
	go func() {
		terminal.Drain()
		close(drained)
	}()
	select {
	case <-handle.probed:
	case <-drained:
		t.Fatal("Drain returned with output the provider had already received still unapplied")
	}
	close(handle.release)
	<-drained
	page, err := terminal.ReadScreen(TerminalScreenRequest{Offset: 0, Count: 10, MaxBytes: 1000})
	if err != nil || !strings.Contains(page.Text, "ready") {
		t.Fatalf("screen after Drain: %q %v", page.Text, err)
	}
}
