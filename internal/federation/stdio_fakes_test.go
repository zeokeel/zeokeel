package federation

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	fakeMCPOnce sync.Once
	fakeMCPBin  string
	fakeMCPErr  error
)

// fakeMCPBinary 构建 test/fakemcp（本地假 MCP 服务器与假安装工具；不联网）。
func fakeMCPBinary(t *testing.T) string {
	t.Helper()
	fakeMCPOnce.Do(func() {
		dir, err := os.MkdirTemp("", "zeokeel-fed-fakemcp-")
		if err != nil {
			fakeMCPErr = err
			return
		}
		bin := filepath.Join(dir, "fakemcp")
		cmd := exec.Command("go", "build", "-trimpath", "-o", bin, "../../test/fakemcp")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeMCPErr = fmt.Errorf("构建 fakemcp: %w: %s", err, out)
			return
		}
		fakeMCPBin = bin
	})
	if fakeMCPErr != nil {
		t.Fatalf("%v", fakeMCPErr)
	}
	return fakeMCPBin
}

// fakeStdioHost 在宿主上直接运行命令（模拟员工沙箱）：/mnt/workspace 映射到每人一个临时目录，HOME 在工作区 .home；
// npm / uv / python3 / rm / node / fakemcp / my-mcp 都是假程序。reclaim 模拟沙箱空闲回收。
type fakeStdioHost struct {
	t      *testing.T
	binDir string
	root   string

	mu        sync.Mutex
	procs     map[uuid.UUID]*fakeProc
	logs      map[uuid.UUID]*strings.Builder
	installs  int
	starts    int
	stops     []string
	cleanups  []string
	available bool
	// openErr 非空时 Open 直接失败（模拟电脑环境一时起不来，如沙箱执行失败）
	openErr error
}

func newFakeStdioHost(t *testing.T) *fakeStdioHost {
	bin := fakeMCPBinary(t)
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"npm", "uv", "python3", "python", "rm", "node", "fakemcp", "my-mcp"} {
		if err := os.Symlink(bin, filepath.Join(binDir, n)); err != nil {
			t.Fatal(err)
		}
	}
	h := &fakeStdioHost{t: t, binDir: binDir, root: t.TempDir(), procs: map[uuid.UUID]*fakeProc{}, logs: map[uuid.UUID]*strings.Builder{}, available: true}
	t.Cleanup(func() {
		h.mu.Lock()
		ps := h.procs
		h.mu.Unlock()
		for _, p := range ps {
			p.kill(StdioExit{Stopped: true})
		}
	})
	return h
}

func (h *fakeStdioHost) ws(user uuid.UUID) string {
	d := filepath.Join(h.root, user.String())
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (h *fakeStdioHost) command(user uuid.UUID, argv, env []string) (*exec.Cmd, error) {
	ws := h.ws(user)
	mp := func(s string) string { return strings.ReplaceAll(s, "/mnt/workspace", ws) }
	path := h.binDir + ":/usr/bin:/bin"
	e := []string{"HOME=" + filepath.Join(ws, ".home")}
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			path = h.binDir + ":" + mp(strings.TrimPrefix(kv, "PATH="))
			continue
		}
		e = append(e, mp(kv))
	}
	e = append(e, "PATH="+path)
	name := mp(argv[0])
	if !strings.Contains(name, "/") {
		name = filepath.Join(h.binDir, name)
	}
	if _, err := os.Stat(name); err != nil {
		return nil, fmt.Errorf("missing:%s", argv[0])
	}
	args := make([]string, len(argv)-1)
	for i, a := range argv[1:] {
		args[i] = mp(a)
	}
	cmd := exec.Command(name, args...)
	cmd.Args[0] = mp(argv[0])
	cmd.Env = e
	cmd.Dir = ws
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd, nil
}

func (h *fakeStdioHost) Available() (bool, string) {
	if !h.available {
		return false, "员工沙箱没有启用"
	}
	return true, ""
}

func (h *fakeStdioHost) Install(ctx context.Context, serverID, userID uuid.UUID, steps []StdioStep) (StdioInstallResult, error) {
	h.mu.Lock()
	h.installs++
	h.mu.Unlock()
	h.Stop(serverID, "重新安装")
	var log strings.Builder
	for _, st := range steps {
		fmt.Fprintf(&log, "$ %s\n", strings.Join(st.Argv, " "))
		cmd, err := h.command(userID, st.Argv, st.Env)
		if err != nil {
			return StdioInstallResult{Log: log.String(), FailedStep: st.Label, ExitCode: -1, Missing: st.Argv[0]}, nil
		}
		out, err := cmd.CombinedOutput()
		log.Write(out)
		if err != nil {
			code := -1
			if cmd.ProcessState != nil {
				code = cmd.ProcessState.ExitCode()
			}
			return StdioInstallResult{Log: log.String(), FailedStep: st.Label, ExitCode: code}, nil
		}
	}
	return StdioInstallResult{OK: true, Log: log.String()}, nil
}

type fakeProc struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	done    chan struct{}
	started time.Time
	key     string
	mu      sync.Mutex
	exit    StdioExit
	set     bool
	calls   int
}

func (p *fakeProc) Stdin() io.WriteCloser { return p.stdin }
func (p *fakeProc) Stdout() io.ReadCloser { return p.stdout }
func (p *fakeProc) Done() <-chan struct{} { return p.done }
func (p *fakeProc) StartedAt() time.Time  { return p.started }
func (p *fakeProc) Exit() StdioExit {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exit
}
func (p *fakeProc) Busy() func() {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		p.calls--
		p.mu.Unlock()
	}
}

func (p *fakeProc) alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// kill 以给定原因结束进程（模拟停止 / 回收）。
func (p *fakeProc) kill(why StdioExit) {
	p.mu.Lock()
	if !p.set {
		p.exit, p.set = why, true
	}
	p.mu.Unlock()
	if p.cmd != nil && p.cmd.Process != nil {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	}
	<-p.done
}

func (h *fakeStdioHost) Open(ctx context.Context, l StdioLaunch) (StdioProcess, bool, error) {
	h.mu.Lock()
	cur, openErr := h.procs[l.ServerID], h.openErr
	h.mu.Unlock()
	if openErr != nil {
		return nil, false, openErr
	}
	if cur != nil && cur.alive() && cur.key == l.Key {
		return cur, false, nil
	}
	if cur != nil && cur.alive() {
		cur.kill(StdioExit{Stopped: true})
	}
	h.mu.Lock()
	lg := h.logs[l.ServerID]
	if lg == nil {
		lg = &strings.Builder{}
		h.logs[l.ServerID] = lg
	}
	h.starts++
	h.mu.Unlock()
	p := &fakeProc{done: make(chan struct{}), started: time.Now(), key: l.Key}
	cmd, err := h.command(l.UserID, l.Command, l.Env)
	if err != nil {
		p.exit = StdioExit{At: time.Now(), ExitCode: -1, Missing: l.Command[0]}
		p.stdin, p.stdout = nopWC{}, io.NopCloser(strings.NewReader(""))
		close(p.done)
		h.mu.Lock()
		h.procs[l.ServerID] = p
		h.mu.Unlock()
		return p, true, nil
	}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = &syncWriter{mu: &h.mu, b: lg}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	p.cmd, p.stdin, p.stdout = cmd, in, out
	go func() {
		_ = cmd.Wait()
		p.mu.Lock()
		if !p.set {
			p.exit, p.set = StdioExit{At: time.Now(), ExitCode: cmd.ProcessState.ExitCode()}, true
		}
		p.exit.At = time.Now()
		p.mu.Unlock()
		close(p.done)
	}()
	h.mu.Lock()
	h.procs[l.ServerID] = p
	h.mu.Unlock()
	return p, true, nil
}

type nopWC struct{}

func (nopWC) Write(p []byte) (int, error) { return 0, io.ErrClosedPipe }
func (nopWC) Close() error                { return nil }

type syncWriter struct {
	mu *sync.Mutex
	b  *strings.Builder
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (h *fakeStdioHost) Stop(serverID uuid.UUID, why string) {
	h.mu.Lock()
	p := h.procs[serverID]
	h.stops = append(h.stops, why)
	h.mu.Unlock()
	if p != nil && p.alive() {
		p.kill(StdioExit{Stopped: true})
	}
}

// reclaim 模拟沙箱空闲回收：进程随之关闭。
func (h *fakeStdioHost) reclaim(serverID uuid.UUID) {
	h.mu.Lock()
	p := h.procs[serverID]
	h.mu.Unlock()
	if p != nil && p.alive() {
		p.kill(StdioExit{Reclaimed: true})
	}
}

func (h *fakeStdioHost) Cleanup(ctx context.Context, serverID, userID uuid.UUID, dir string) error {
	h.Stop(serverID, "连接已删除")
	h.mu.Lock()
	h.cleanups = append(h.cleanups, dir)
	delete(h.logs, serverID)
	h.mu.Unlock()
	return os.RemoveAll(strings.ReplaceAll(dir, "/mnt/workspace", h.ws(userID)))
}

func (h *fakeStdioHost) State(serverID uuid.UUID) StdioRunState {
	h.mu.Lock()
	p := h.procs[serverID]
	h.mu.Unlock()
	if p == nil || !p.alive() {
		return StdioRunState{}
	}
	return StdioRunState{Running: true, StartedAt: p.started}
}

func (h *fakeStdioHost) Log(serverID uuid.UUID) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	lg := h.logs[serverID]
	if lg == nil {
		return "", false
	}
	return lg.String(), true
}

func (h *fakeStdioHost) setOpenErr(err error) {
	h.mu.Lock()
	h.openErr = err
	h.mu.Unlock()
}

func (h *fakeStdioHost) startCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.starts
}
