package platform

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/sandbox"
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
		dir, err := os.MkdirTemp("", "zeokeel-fakemcp-")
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

// stdioHostExec 让 fake 引擎在宿主上直接执行命令（模拟沙箱）：/mnt/workspace 映射到 ws，
// npm / uv / python3 / rm / node / fakemcp 都是假程序；Stdin / StdoutTee / StderrTee 照常接通。
func stdioHostExec(t *testing.T, ws string) func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
	bin := fakeMCPBinary(t)
	binDir := filepath.Join(t.TempDir(), "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	for _, n := range []string{"npm", "uv", "python3", "python", "rm", "node", "fakemcp", "my-mcp"} {
		require.NoError(t, os.Symlink(bin, filepath.Join(binDir, n)))
	}
	mapPath := func(s string) string { return strings.ReplaceAll(s, "/mnt/workspace", ws) }
	return func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		argv := make([]string, len(req.Command))
		for i, a := range req.Command {
			argv[i] = mapPath(a)
		}
		path := binDir + ":/usr/bin:/bin"
		env := []string{"HOME=" + filepath.Join(ws, ".home")}
		for _, kv := range req.Env {
			if strings.HasPrefix(kv, "PATH=") {
				path = binDir + ":" + mapPath(strings.TrimPrefix(kv, "PATH="))
				continue
			}
			env = append(env, mapPath(kv))
		}
		env = append(env, "PATH="+path)
		name := argv[0]
		if !strings.Contains(name, "/") {
			p := filepath.Join(binDir, name)
			if _, err := os.Stat(p); err != nil {
				return nil, &sandbox.SetupError{Stage: "init", Err: fmt.Errorf("在 PATH 中找不到可执行命令 %q（PATH=%q）", name, path)}
			}
			name = p
		}
		cmd := exec.Command(name, argv[1:]...)
		cmd.Args[0] = argv[0]
		cmd.Env = env
		cmd.Dir = ws
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		var stdout, stderr strings.Builder
		var mu sync.Mutex
		cmd.Stdout = lockedW{&mu, &stdout, req.StdoutTee}
		cmd.Stderr = lockedW{&mu, &stderr, req.StderrTee}
		if req.Stdin != nil {
			cmd.Stdin = req.Stdin
		}
		start := time.Now()
		if err := cmd.Start(); err != nil {
			return nil, &sandbox.SetupError{Stage: "init", Err: err}
		}
		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()
		timeout := req.Timeout
		if timeout <= 0 {
			timeout = time.Minute
		}
		res := &sandbox.ExecResult{StartedAt: start}
		var runErr error
		select {
		case <-waitCh:
		case <-ctx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-waitCh
			res.Canceled = true
			runErr = fmt.Errorf("%w: %w", sandbox.ErrCanceled, ctx.Err())
		case <-time.After(timeout):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-waitCh
			res.TimedOut = true
			runErr = &sandbox.TimeoutError{Timeout: timeout, Phase: "run"}
		}
		res.EndedAt = time.Now()
		res.ExitCode = -1
		if cmd.ProcessState != nil {
			if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Exited() {
				res.ExitCode = ws.ExitStatus()
			} else if ok && ws.Signaled() {
				res.ExitCode = 128 + int(ws.Signal())
			}
		}
		mu.Lock()
		so, se := stdout.String(), stderr.String()
		mu.Unlock()
		res.StdoutHead, res.StdoutTail, res.StdoutBytes = []byte(so), []byte(so), int64(len(so))
		res.StderrHead, res.StderrTail, res.StderrBytes = []byte(se), []byte(se), int64(len(se))
		return res, runErr
	}
}

type lockedW struct {
	mu  *sync.Mutex
	b   *strings.Builder
	tee interface{ Write([]byte) (int, error) }
}

func (w lockedW) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.b.Len() < 1<<20 {
		w.b.Write(p)
	}
	w.mu.Unlock()
	if w.tee != nil {
		_, _ = w.tee.Write(p)
	}
	return len(p), nil
}

// rpcLine 向进程写一行 JSON-RPC 并读回一行（10 秒内）。
func rpcLine(t *testing.T, p *StdioMCPProc, rd *bufio.Reader, line string) string {
	t.Helper()
	_, err := p.Stdin().Write([]byte(line + "\n"))
	require.NoError(t, err)
	got := make(chan string, 1)
	go func() {
		l, _ := rd.ReadString('\n')
		got <- l
	}()
	select {
	case l := <-got:
		return l
	case <-time.After(10 * time.Second):
		t.Fatalf("10 秒内没有读到进程的回应：%s", line)
		return ""
	}
}

func waitDone(t *testing.T, p *StdioMCPProc) StdioMCPExit {
	t.Helper()
	select {
	case <-p.Done():
		return p.Exit()
	case <-time.After(15 * time.Second):
		t.Fatal("进程没有结束")
		return StdioMCPExit{}
	}
}

const initLine = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`

// ADR-414/415：安装 → 启动（员工的 MCP 运行时 purpose=mcp）→ 复用 → 在途调用期间不回收 → 回收后进程关闭 → 再打开自动重建。
func TestStdioMCPLifecycle(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	ws := runtimeTraversableDir(t)
	eng.execFn = stdioHostExec(t, ws)
	user := e.seedUser(t, uniq("stdio"))
	server := uuid.Must(uuid.NewV7())

	// 安装：两步（清理 + npm install），日志里有命令与输出
	res, err := e.svc.StdioMCPInstall(ctx, server, user, []StdioMCPStep{
		{Label: "清理旧的安装", Argv: []string{"rm", "-rf", "/mnt/workspace/.zeokeel/mcp/demo/npm"}},
		{Label: "安装 @acme/demo", Argv: []string{"npm", "install", "--no-audit", "--prefix", "/mnt/workspace/.zeokeel/mcp/demo/npm", "@acme/demo"}},
	})
	require.NoError(t, err)
	require.True(t, res.OK, res.Log)
	assert.Contains(t, res.Log, "$ npm install")
	assert.Contains(t, res.Log, "added 1 packages")
	_, err = os.Stat(filepath.Join(ws, ".zeokeel/mcp/demo/npm/node_modules/@acme/demo"))
	require.NoError(t, err, "装到工作区固定目录")

	launch := StdioMCPLaunch{ServerID: server, UserID: user, Title: "演示",
		Command: []string{"npm", "exec", "--prefix", "/mnt/workspace/.zeokeel/mcp/demo/npm", "--offline", "--yes", "--", "@acme/demo"},
		Env:     []string{"DEMO_TOKEN=t-1"}, Key: "k1"}
	p, started, err := e.svc.StdioMCPOpen(ctx, launch)
	require.NoError(t, err)
	require.True(t, started)
	rd := bufio.NewReader(p.Stdout())
	assert.Contains(t, rpcLine(t, p, rd, initLine), `"serverInfo"`)
	assert.Contains(t, rpcLine(t, p, rd, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"env","arguments":{"name":"DEMO_TOKEN"}}}`), `"t-1"`,
		"用员工自己的环境变量")

	var purpose, state string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT purpose, state FROM platform.user_runtime WHERE id = $1`, p.RuntimeID).Scan(&purpose, &state)
	})
	assert.Equal(t, RuntimePurposeMCP, purpose)
	assert.Equal(t, "running", state)
	var sess uuid.UUID
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT session_id FROM platform.user_runtime WHERE id = $1`, p.RuntimeID).Scan(&sess)
	})
	assert.Equal(t, StdioMCPSessionID(user), sess, "会话 ID 由员工派生")
	assert.True(t, e.svc.StdioMCPState(server).Running)

	// 同一启动定义：复用
	p2, started, err := e.svc.StdioMCPOpen(ctx, launch)
	require.NoError(t, err)
	assert.False(t, started)
	assert.Same(t, p, p2)

	// 在途调用：空闲超时也不回收
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '2 hours' WHERE id = $1`, p.RuntimeID)
	release := p.Busy()
	n, err := e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)
	assert.Equal(t, 0, n, "进程里有调用在途：不回收")
	assert.Equal(t, "running", e.runtimeState(t, p.RuntimeID))
	release()

	// 调用结束刷新了使用时间：刚用过，不回收
	n, err = e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)
	assert.Equal(t, 0, n, "空闲从最后一次调用算起")

	// 空闲超时：回收，进程随之关闭
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '2 hours' WHERE id = $1`, p.RuntimeID)
	n, err = e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	ex := waitDone(t, p)
	assert.True(t, ex.Reclaimed, "%+v", ex)
	assert.Equal(t, "stopped", e.runtimeState(t, p.RuntimeID))
	assert.False(t, e.svc.StdioMCPState(server).Running)

	// 再打开：运行时自动重建，进程重新启动
	p3, started, err := e.svc.StdioMCPOpen(ctx, launch)
	require.NoError(t, err)
	assert.True(t, started)
	assert.Equal(t, p.RuntimeID, p3.RuntimeID, "同一员工总是同一个 MCP 运行时行（会话 ID 由员工派生）")
	assert.Equal(t, "running", e.runtimeState(t, p3.RuntimeID))
	rd3 := bufio.NewReader(p3.Stdout())
	assert.Contains(t, rpcLine(t, p3, rd3, initLine), `"serverInfo"`)

	// 启动定义变了：旧进程停掉，新进程起来
	launch2 := launch
	launch2.Key = "k2"
	p4, started, err := e.svc.StdioMCPOpen(ctx, launch2)
	require.NoError(t, err)
	assert.True(t, started)
	assert.True(t, waitDone(t, p3).Stopped)

	// 日志：启动、回收、停止都有记录；stderr 也在
	log, ok := e.svc.StdioMCPLog(server)
	require.True(t, ok)
	for _, want := range []string{"启动：npm exec", "fake mcp started", "随沙箱回收关闭", "停止进程（设置有变化）"} {
		assert.Contains(t, log, want)
	}
	e.svc.StdioMCPStop(server, "测试结束")
	assert.True(t, waitDone(t, p4).Stopped)
}

// 进程崩溃与启动失败：结束情况可区分（退出码、找不到命令），日志里有 stderr。
func TestStdioMCPCrashAndMissing(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	ws := runtimeTraversableDir(t)
	eng.execFn = stdioHostExec(t, ws)
	user := e.seedUser(t, uniq("stdio-crash"))
	server := uuid.Must(uuid.NewV7())

	p, _, err := e.svc.StdioMCPOpen(ctx, StdioMCPLaunch{ServerID: server, UserID: user, Command: []string{"fakemcp"}, Key: "a"})
	require.NoError(t, err)
	rd := bufio.NewReader(p.Stdout())
	rpcLine(t, p, rd, initLine)
	_, _ = p.Stdin().Write([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"always_crash"}}` + "\n"))
	ex := waitDone(t, p)
	assert.Equal(t, 3, ex.ExitCode)
	assert.False(t, ex.Reclaimed || ex.Stopped)
	log, _ := e.svc.StdioMCPLog(server)
	assert.Contains(t, log, "panic: 模拟崩溃")
	assert.Contains(t, log, "进程结束（退出码 3）")

	// 找不到命令
	p, _, err = e.svc.StdioMCPOpen(ctx, StdioMCPLaunch{ServerID: server, UserID: user, Command: []string{"no-such-mcp"}, Key: "b"})
	require.NoError(t, err)
	ex = waitDone(t, p)
	assert.Equal(t, "no-such-mcp", ex.Missing)

	// 安装失败：包不存在 → 第二步失败，退出码与日志
	res, err := e.svc.StdioMCPInstall(ctx, server, user, []StdioMCPStep{
		{Label: "安装 x", Argv: []string{"npm", "install", "--prefix", "/mnt/workspace/.zeokeel/mcp/x/npm", "@acme/notfound"}},
	})
	require.NoError(t, err)
	assert.False(t, res.OK)
	assert.Equal(t, 1, res.ExitCode)
	assert.Contains(t, res.Log, "404 Not Found")
	// 安装工具不存在
	res, err = e.svc.StdioMCPInstall(ctx, server, user, []StdioMCPStep{{Label: "安装", Argv: []string{"pnpm", "add", "x"}}})
	require.NoError(t, err)
	assert.False(t, res.OK)
	assert.Equal(t, "pnpm", res.Missing)

	// 删除：停进程、在沙箱里删安装目录、丢掉日志；员工已没有在运行的连接进程 → 运行时一并停掉
	require.NoError(t, os.MkdirAll(filepath.Join(ws, ".zeokeel/mcp/x/npm"), 0o755))
	require.NoError(t, e.svc.StdioMCPCleanup(ctx, server, user, "/mnt/workspace/.zeokeel/mcp/x"))
	_, err = os.Stat(filepath.Join(ws, ".zeokeel/mcp/x"))
	assert.True(t, errors.Is(err, os.ErrNotExist))
	_, ok := e.svc.StdioMCPLog(server)
	assert.False(t, ok)
	assert.Equal(t, "stopped", e.runtimeState(t, p.RuntimeID))
}

// "我的电脑环境"只列对话的运行时；员工的 MCP 运行时不出现（它不对应任何对话）。
func TestStdioMCPRuntimeHiddenFromMine(t *testing.T) {
	ctx := context.Background()
	e, _ := newRuntimeTestEnv(t, nil)
	user := e.seedUser(t, uniq("stdio-mine"))
	rt, err := e.svc.ensureStdioMCPRuntime(ctx, user)
	require.NoError(t, err)
	res, err := e.invokeSpec(t, e.svc.runtimeSpecs(), principal(user), "platform.runtime.mine", map[string]any{})
	require.NoError(t, err)
	out := res.Value.(map[string]any)
	for _, it := range out["runtimes"].([]any) {
		assert.NotEqual(t, rt.ID.String(), it.(map[string]any)["id"], "命令型连接的运行时不应出现在员工的运行环境列表")
	}
}

// recordConcurrent 包一层 execFn：记录带标准输入的执行（长驻进程）是否走了不占锁的通道。
func recordConcurrent(fn func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error)) (func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error), func() []bool) {
	var mu sync.Mutex
	var flags []bool
	return func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
			if req.Stdin != nil {
				mu.Lock()
				flags = append(flags, req.Concurrent)
				mu.Unlock()
			}
			return fn(ctx, req)
		}, func() []bool {
			mu.Lock()
			defer mu.Unlock()
			return append([]bool(nil), flags...)
		}
}

// ADR-414：同一员工的两个命令型连接跑在同一个 MCP 运行时里、同时运行；运行期间安装别的连接不被挡住；
// 空闲回收时一起关闭；之后哪个连接先被调用就先拉起哪个。
func TestStdioMCPTwoConnectionsConcurrent(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	ws := runtimeTraversableDir(t)
	var flags func() []bool
	eng.execFn, flags = recordConcurrent(stdioHostExec(t, ws))
	user := e.seedUser(t, uniq("stdio-two"))
	a, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	open := func(id uuid.UUID, key string) (*StdioMCPProc, *bufio.Reader) {
		p, started, err := e.svc.StdioMCPOpen(ctx, StdioMCPLaunch{ServerID: id, UserID: user, Command: []string{"fakemcp"}, Key: key})
		require.NoError(t, err)
		require.True(t, started)
		return p, bufio.NewReader(p.Stdout())
	}
	pa, ra := open(a, "a")
	pb, rb := open(b, "b")
	assert.Equal(t, pa.RuntimeID, pb.RuntimeID, "同一员工的命令型连接共用一个 MCP 运行时")
	// 两个进程都在运行：交替调用都能应答（任何一个被执行锁挡住都会超时）。
	assert.Contains(t, rpcLine(t, pa, ra, initLine), `"serverInfo"`)
	assert.Contains(t, rpcLine(t, pb, rb, initLine), `"serverInfo"`)
	assert.Contains(t, rpcLine(t, pa, ra, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`), `"tools"`)
	assert.True(t, e.svc.StdioMCPState(a).Running)
	assert.True(t, e.svc.StdioMCPState(b).Running)
	assert.Equal(t, []bool{true, true}, flags(), "长驻进程走不占执行锁的通道")
	var n int
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.user_runtime WHERE user_id = $1 AND purpose = 'mcp'`, user).Scan(&n)
	})
	assert.Equal(t, 1, n, "每个员工最多一个 MCP 运行时")

	// 进程运行期间，安装（短命令，取执行锁）照常完成。
	done := make(chan StdioMCPInstallResult, 1)
	go func() {
		res, _ := e.svc.StdioMCPInstall(ctx, uuid.Must(uuid.NewV7()), user, []StdioMCPStep{
			{Label: "安装 c", Argv: []string{"npm", "install", "--prefix", "/mnt/workspace/.zeokeel/mcp/c/npm", "@acme/c"}},
		})
		done <- res
	}()
	select {
	case res := <-done:
		assert.True(t, res.OK, res.Log)
	case <-time.After(20 * time.Second):
		t.Fatal("长驻进程运行期间安装被挡住了")
	}
	assert.True(t, e.svc.StdioMCPState(a).Running && e.svc.StdioMCPState(b).Running, "安装别的连接不影响在运行的进程")

	// 任一进程有在途调用：不回收。
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '2 hours' WHERE id = $1`, pa.RuntimeID)
	release := pb.Busy()
	n, err := e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)
	assert.Equal(t, 0, n, "有一个进程在处理调用就不回收")
	release()

	// 都空闲且超时：整个运行时回收，两个进程一起关闭。
	e.exec(t, `UPDATE platform.user_runtime SET last_active_at = now() - interval '2 hours' WHERE id = $1`, pa.RuntimeID)
	n, err = e.svc.reclaimRuntimes(ctx, &user)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.True(t, waitDone(t, pa).Reclaimed)
	assert.True(t, waitDone(t, pb).Reclaimed)
	assert.Equal(t, "stopped", e.runtimeState(t, pa.RuntimeID))

	// 先被调用的先拉起：只打开 b，a 不跟着启动。
	pb2, rb2 := open(b, "b")
	assert.Equal(t, pa.RuntimeID, pb2.RuntimeID)
	assert.Equal(t, "running", e.runtimeState(t, pb2.RuntimeID))
	assert.Contains(t, rpcLine(t, pb2, rb2, initLine), `"serverInfo"`)
	assert.False(t, e.svc.StdioMCPState(a).Running, "没被调用的连接不启动")
	e.svc.StdioMCPStop(b, "测试结束")
	waitDone(t, pb2)
}

// ADR-414：一个连接的进程崩溃不影响同一运行时里的另一个；日志按连接分开；删除一个连接不停掉还在用的运行时。
func TestStdioMCPCrashIsolated(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	ws := runtimeTraversableDir(t)
	eng.execFn = stdioHostExec(t, ws)
	user := e.seedUser(t, uniq("stdio-iso"))
	a, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	pa, _, err := e.svc.StdioMCPOpen(ctx, StdioMCPLaunch{ServerID: a, UserID: user, Command: []string{"fakemcp"}, Key: "a"})
	require.NoError(t, err)
	pb, _, err := e.svc.StdioMCPOpen(ctx, StdioMCPLaunch{ServerID: b, UserID: user, Command: []string{"fakemcp"}, Key: "b"})
	require.NoError(t, err)
	ra, rb := bufio.NewReader(pa.Stdout()), bufio.NewReader(pb.Stdout())
	rpcLine(t, pa, ra, initLine)
	rpcLine(t, pb, rb, initLine)

	_, _ = pa.Stdin().Write([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"always_crash"}}` + "\n"))
	ex := waitDone(t, pa)
	assert.Equal(t, 3, ex.ExitCode)
	assert.False(t, e.svc.StdioMCPState(a).Running)

	// b 不受影响：仍在运行、能应答，运行时没停。
	assert.True(t, e.svc.StdioMCPState(b).Running)
	assert.Contains(t, rpcLine(t, pb, rb, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`), `"tools"`)
	assert.Equal(t, "running", e.runtimeState(t, pb.RuntimeID))
	logA, _ := e.svc.StdioMCPLog(a)
	logB, _ := e.svc.StdioMCPLog(b)
	assert.Contains(t, logA, "panic: 模拟崩溃")
	assert.NotContains(t, logB, "模拟崩溃", "日志按连接分开")

	// 删除 a：b 还在运行 → 运行时保留，b 照常应答。
	require.NoError(t, e.svc.StdioMCPCleanup(ctx, a, user, "/mnt/workspace/.zeokeel/mcp/a"))
	assert.Equal(t, "running", e.runtimeState(t, pb.RuntimeID))
	assert.Contains(t, rpcLine(t, pb, rb, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`), `"tools"`)
	e.svc.StdioMCPStop(b, "测试结束")
	waitDone(t, pb)
}

// ADR-414：同一运行时里的长驻进程各用一套独立的出网接入（veth/nft 按会话命名，共用会冲突）；
// 后台清理不收走正在运行的进程的网络；进程结束即释放。
func TestStdioMCPProcNetworks(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, nil)
	ws := runtimeTraversableDir(t)
	var mu sync.Mutex
	veths := map[string]bool{}
	inner := stdioHostExec(t, ws)
	eng.execFn = func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		if req.Stdin != nil && req.Network != nil {
			mu.Lock()
			veths[req.Network.HostVeth] = true
			mu.Unlock()
		}
		return inner(ctx, req)
	}
	fne := newFakeNetworkEngine(eng, true, "")
	e.svc.SetRuntimeEngine(fne)
	user := e.seedUser(t, uniq("stdio-net"))
	a, b := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	pa, _, err := e.svc.StdioMCPOpen(ctx, StdioMCPLaunch{ServerID: a, UserID: user, Command: []string{"fakemcp"}, Key: "a"})
	require.NoError(t, err)
	pb, _, err := e.svc.StdioMCPOpen(ctx, StdioMCPLaunch{ServerID: b, UserID: user, Command: []string{"fakemcp"}, Key: "b"})
	require.NoError(t, err)
	rpcLine(t, pa, bufio.NewReader(pa.Stdout()), initLine)
	rpcLine(t, pb, bufio.NewReader(pb.Stdout()), initLine)
	mu.Lock()
	assert.Len(t, veths, 2, "两个进程各有一套网络接入")
	mu.Unlock()
	_, _, ids, _ := fne.snapshot()
	assert.Len(t, ids, 2)
	assert.NotContains(t, ids, pa.RuntimeID, "长驻进程不占用运行时本身的网络接入（留给安装等短命令）")

	n, err := e.svc.ReapRuntimeNetworks(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, n, "进程还在运行：后台清理不收走它的网络")

	e.svc.StdioMCPStop(a, "测试")
	waitDone(t, pa)
	_, _, ids, _ = fne.snapshot()
	assert.Len(t, ids, 1, "进程结束即释放它的网络")
	e.svc.StdioMCPStop(b, "测试")
	waitDone(t, pb)
	_, _, ids, _ = fne.snapshot()
	assert.Empty(t, ids)
}
