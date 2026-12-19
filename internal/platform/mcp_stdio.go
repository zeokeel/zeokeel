package platform

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 命令型（stdio）自定义连接的进程管理（第 23.5.6.2 节，ADR-414、ADR-415）。
//
//   - 每个员工最多一个 MCP 运行时（user_runtime.purpose = mcp，会话 ID 由员工 ID 派生）：与员工的对话运行时同一 uid、
//     同一工作区与 HOME、同一基础镜像，改动层独立。这个员工所有命令型连接的长驻进程都在这里并发运行：
//     长驻进程不取运行时执行锁（各用一套网络接入），只有安装、删除目录这类短命令才排队取锁。
//   - 安装：在该运行时里逐步执行安装命令（每步 10 分钟），日志留给员工本人看。
//   - 启动：第一次调用时用 ExecRuntime 的长驻模式拉起进程，stdin / stdout 接到平台（协议由 federation 处理）；
//     运行时已被回收时 EnsureRuntime 自动重建。进程最多活到运行时 TTL 到期。
//   - 回收：所有进程都没有在途调用且超过空闲时长时整个运行时回收，进程一起关闭；TTL 到期、停止、重置同理。
//     之后哪个连接先被调用，就先拉起哪个。一个进程崩溃只影响它自己的连接。
//   - 日志：stderr 与启动 / 结束记录按连接保留最近 64 KB（进程重启不清空），只给员工本人看。

const (
	// StdioMCPInstallStepTimeout 是一步安装命令的超时。
	StdioMCPInstallStepTimeout = 10 * time.Minute
	stdioMCPLogMax             = 64 << 10
	stdioMCPInstallLogStep     = 6 << 10
)

// stdioMCPSessionNS 是由员工 ID 派生 MCP 运行时会话 ID 的命名空间。
var stdioMCPSessionNS = uuid.MustParse("7f0e7c8e-3b8a-5c1e-9d2a-6b1f4c0a9e71")

// StdioMCPSessionID 返回员工 MCP 运行时的会话 ID（确定性派生：同一员工总是同一个运行时行，每个员工最多一个）。
// 这个员工所有命令型连接的长驻进程都在这个运行时里并发运行（ADR-414）。
func StdioMCPSessionID(userID uuid.UUID) uuid.UUID {
	return uuid.NewHash(sha1.New(), stdioMCPSessionNS, []byte("mcp-user:"+userID.String()), 5)
}

// StdioMCPStep 是一步安装命令。
type StdioMCPStep struct {
	Label string
	Argv  []string
	Env   []string
}

// StdioMCPInstallResult 是安装结果。OK=false 时 FailedStep / ExitCode / Missing / TimedOut 说明原因，Log 是全部日志。
type StdioMCPInstallResult struct {
	OK         bool
	Log        string
	FailedStep string
	ExitCode   int
	Missing    string // 沙箱里找不到的命令
	TimedOut   bool
}

// StdioMCPLaunch 是启动一个连接进程需要的信息。
type StdioMCPLaunch struct {
	ServerID uuid.UUID
	UserID   uuid.UUID
	Title    string
	Command  []string
	Env      []string
	WorkDir  string
	// Key 是启动定义（命令、环境变量）的指纹：与在运行的进程不同时先停掉旧进程再启动。
	Key string
}

// StdioMCPExit 是进程结束的情况。
type StdioMCPExit struct {
	At        time.Time
	ExitCode  int
	Stopped   bool   // 平台主动停止（重新安装、修改、删除）
	Reclaimed bool   // 随沙箱回收（空闲、TTL、停止 / 重置运行时）关闭
	TimedOut  bool   // 到了运行时 TTL
	Missing   string // 沙箱里找不到的命令
	Err       string // 其他启动失败的原因
}

// StdioMCPStatus 是连接进程的当前状态。
type StdioMCPStatus struct {
	Running   bool
	StartedAt time.Time
	Calls     int
}

// StdioMCPProc 是一个在员工沙箱里运行的连接进程。
type StdioMCPProc struct {
	svc       *Service
	ServerID  uuid.UUID
	RuntimeID uuid.UUID
	Gen       uint64
	key       string
	startedAt time.Time

	stdin  *os.File
	stdout *io.PipeReader
	done   chan struct{}
	cancel context.CancelFunc

	mu       sync.Mutex
	exit     StdioMCPExit
	stopping bool
	calls    int
}

// Stdin 是进程的标准输入（写一行 JSON-RPC）。
func (p *StdioMCPProc) Stdin() io.WriteCloser { return p.stdin }

// Stdout 是进程的标准输出；进程结束后读到 EOF。
func (p *StdioMCPProc) Stdout() io.ReadCloser { return p.stdout }

// Done 在进程结束后关闭。
func (p *StdioMCPProc) Done() <-chan struct{} { return p.done }

// StartedAt 是启动时间。
func (p *StdioMCPProc) StartedAt() time.Time { return p.startedAt }

// Exit 返回结束情况（Done 关闭之后才有意义）。
func (p *StdioMCPProc) Exit() StdioMCPExit {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exit
}

func (p *StdioMCPProc) alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// Busy 登记一次在途调用：期间该运行时不做空闲回收；结束时刷新运行时的最近使用时间（空闲从最后一次调用算起）。
func (p *StdioMCPProc) Busy() func() {
	end := beginRuntimeMCPCall(p.RuntimeID)
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			p.calls--
			p.mu.Unlock()
			p.svc.touchRuntime(p.RuntimeID)
			end()
		})
	}
}

// stdioMCPState 是一个平台服务的进程与日志表（按 *Service 索引，不改 Service 结构体）。
type stdioMCPState struct {
	mu    sync.Mutex
	procs map[uuid.UUID]*StdioMCPProc
	logs  map[uuid.UUID]*stdioMCPLog
	locks map[uuid.UUID]*sync.Mutex // 同一连接的启动 / 安装 / 停止串行
	gen   uint64
}

var (
	stdioMCPRegistryMu sync.Mutex
	// bounded: 按 *Service 实例一项（进程内只有一个 Service）。
	stdioMCPRegistry = map[*Service]*stdioMCPState{}
)

func (s *Service) stdioMCP() *stdioMCPState {
	stdioMCPRegistryMu.Lock()
	defer stdioMCPRegistryMu.Unlock()
	st := stdioMCPRegistry[s]
	if st == nil {
		st = &stdioMCPState{procs: map[uuid.UUID]*StdioMCPProc{}, logs: map[uuid.UUID]*stdioMCPLog{}, locks: map[uuid.UUID]*sync.Mutex{}}
		stdioMCPRegistry[s] = st
	}
	return st
}

func (st *stdioMCPState) lock(id uuid.UUID) func() {
	st.mu.Lock()
	l := st.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		st.locks[id] = l
	}
	st.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func (st *stdioMCPState) log(id uuid.UUID) *stdioMCPLog {
	st.mu.Lock()
	defer st.mu.Unlock()
	l := st.logs[id]
	if l == nil {
		l = &stdioMCPLog{}
		st.logs[id] = l
	}
	return l
}

// stdioMCPLog 保留最近 64 KB 日志（按行截断开头）。
type stdioMCPLog struct {
	mu  sync.Mutex
	buf []byte
}

func (l *stdioMCPLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if over := len(l.buf) - stdioMCPLogMax; over > 0 {
		cut := over
		if i := bytes.IndexByte(l.buf[over:], '\n'); i >= 0 && i < 4096 {
			cut = over + i + 1
		}
		l.buf = append([]byte(nil), l.buf[cut:]...)
	}
	return len(p), nil
}

func (l *stdioMCPLog) note(now time.Time, format string, a ...any) {
	line := "[" + now.Format("01-02 15:04:05") + "] " + fmt.Sprintf(format, a...)
	l.mu.Lock()
	needNL := len(l.buf) > 0 && l.buf[len(l.buf)-1] != '\n'
	l.mu.Unlock()
	if needNL {
		line = "\n" + line
	}
	_, _ = l.Write([]byte(line + "\n"))
}

func (l *stdioMCPLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.buf)
}

// lossyWriter 吞掉写入错误：读端关闭后沙箱仍要继续采集输出，不能让复制中断（否则进程写满管道后卡住）。
type lossyWriter struct{ w io.Writer }

func (l lossyWriter) Write(p []byte) (int, error) {
	_, _ = l.w.Write(p)
	return len(p), nil
}

// touchRuntime 刷新运行时最近使用时间（best effort）。
func (s *Service) touchRuntime(id uuid.UUID) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.user_runtime SET last_active_at = GREATEST(last_active_at, $2), updated_at = $2 WHERE id = $1 AND state = 'running'`, id, s.d.Now())
		return err
	})
	if err != nil && s.d.Logger != nil {
		s.d.Logger.Warn("刷新连接运行时的使用时间失败", "runtime", id, "err", err)
	}
}

// ensureStdioMCPRuntime 确保员工的 MCP 运行时在运行（已回收则重建），并标记用途为 mcp。
func (s *Service) ensureStdioMCPRuntime(ctx context.Context, userID uuid.UUID) (*UserRuntime, error) {
	rt, err := s.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: userID, SessionID: StdioMCPSessionID(userID), Actor: &userID})
	if err != nil {
		return nil, err
	}
	if err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.user_runtime SET purpose = 'mcp' WHERE id = $1 AND purpose <> 'mcp'`, rt.ID)
		return err
	}); err != nil {
		return nil, fmt.Errorf("标记连接运行时: %w", err)
	}
	return rt, nil
}

// stdioMissingCommand 从沙箱启动错误里取出"找不到的命令"。
func stdioMissingCommand(err error) string {
	for e := err; e != nil; e = errors.Unwrap(e) {
		var se *sandbox.SetupError
		if errors.As(e, &se) && se.Err != nil {
			msg := se.Err.Error()
			if i := strings.Index(msg, "找不到可执行命令 "); i >= 0 {
				rest := msg[i+len("找不到可执行命令 "):]
				if strings.HasPrefix(rest, `"`) {
					if j := strings.Index(rest[1:], `"`); j >= 0 {
						return rest[1 : j+1]
					}
				}
			}
			if strings.Contains(msg, "no such file or directory") {
				return "?"
			}
		}
	}
	return ""
}

// StdioMCPInstall 在员工沙箱（员工的 MCP 运行时）里依次执行安装步骤（短命令，排队取执行锁）；该连接正在运行的进程先停掉，别的连接不受影响。
// 某一步失败即停止，返回该步的退出码与全部日志。
func (s *Service) StdioMCPInstall(ctx context.Context, serverID, userID uuid.UUID, steps []StdioMCPStep) (StdioMCPInstallResult, error) {
	st := s.stdioMCP()
	unlock := st.lock(serverID)
	defer unlock()
	s.stopStdioMCPLocked(serverID, "重新安装")
	rt, err := s.ensureStdioMCPRuntime(ctx, userID)
	if err != nil {
		return StdioMCPInstallResult{}, err
	}
	var log strings.Builder
	res := StdioMCPInstallResult{OK: true}
	for _, step := range steps {
		fmt.Fprintf(&log, "$ %s\n", strings.Join(step.Argv, " "))
		out, xerr := s.ExecRuntime(ctx, RuntimeExecInput{UserID: userID, RuntimeID: &rt.ID, Actor: &userID, Command: step.Argv,
			Env: step.Env, WorkDir: "/mnt/workspace", Timeout: StdioMCPInstallStepTimeout})
		if out != nil {
			for _, part := range []string{out.StdoutHead, stdioTail(out.StdoutHead, out.StdoutTail, out.StdoutBytes),
				out.StderrHead, stdioTail(out.StderrHead, out.StderrTail, out.StderrBytes)} {
				if part = strings.TrimRight(part, "\n"); part != "" {
					log.WriteString(stdioClip(part, stdioMCPInstallLogStep))
					log.WriteByte('\n')
				}
			}
		}
		switch {
		case xerr != nil && out == nil:
			res.OK, res.FailedStep, res.ExitCode = false, step.Label, -1
			if m := stdioMissingCommand(xerr); m != "" {
				res.Missing = m
				if m == "?" {
					res.Missing = step.Argv[0]
				}
				fmt.Fprintf(&log, "沙箱里找不到命令 %s\n", res.Missing)
			} else {
				if errors.Is(xerr, context.Canceled) || errors.Is(xerr, context.DeadlineExceeded) {
					return StdioMCPInstallResult{}, xerr
				}
				fmt.Fprintf(&log, "执行失败：%s\n", stdioErrText(xerr))
			}
		case out.TimedOut:
			res.OK, res.FailedStep, res.ExitCode, res.TimedOut = false, step.Label, -1, true
			fmt.Fprintf(&log, "超过 %d 分钟没有完成，已停止\n", int(StdioMCPInstallStepTimeout/time.Minute))
		case out.ExitCode != 0:
			res.OK, res.FailedStep, res.ExitCode = false, step.Label, out.ExitCode
			fmt.Fprintf(&log, "（退出码 %d）\n", out.ExitCode)
		case xerr != nil:
			return StdioMCPInstallResult{}, xerr
		}
		if !res.OK {
			break
		}
	}
	res.Log = log.String()
	return res, nil
}

// stdioErrText 把启动失败的原因转成员工能看懂的话：业务化错误（非 internal）照原文；内部错误不外露错误码与系统细节，
// 原始错误由调用方记日志供管理员排查。
func stdioErrText(err error) string {
	if ce := contract.AsError(err); ce != nil && ce.Code != contract.CodeInternal {
		return ce.Message
	}
	return "电脑环境启动这个命令时出错了，请稍后重试；一直不行请联系管理员查看平台日志"
}

// stdioTail 返回 head 之外的尾部（总长不超过 head 时为空，避免重复）。
func stdioTail(head, tail string, total int64) string {
	if total <= int64(len(head)) {
		return ""
	}
	if total > int64(len(head)+len(tail)) {
		return "…\n" + tail
	}
	return tail[len(head)+len(tail)-int(total):]
}

func stdioClip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// StdioMCPOpen 返回连接正在运行的进程；没有在运行（或启动定义变了）时在员工沙箱里拉起，started=true。
// 运行时已被回收时自动重建。进程的结束情况见 Proc.Exit。
func (s *Service) StdioMCPOpen(ctx context.Context, l StdioMCPLaunch) (*StdioMCPProc, bool, error) {
	if l.ServerID == uuid.Nil || l.UserID == uuid.Nil || len(l.Command) == 0 {
		return nil, false, contract.Errorf(contract.CodeInvalidInput, "启动命令不完整")
	}
	st := s.stdioMCP()
	unlock := st.lock(l.ServerID)
	defer unlock()
	st.mu.Lock()
	cur := st.procs[l.ServerID]
	st.mu.Unlock()
	if cur != nil && cur.alive() && cur.key == l.Key {
		return cur, false, nil
	}
	if cur != nil && cur.alive() {
		s.stopStdioMCPLocked(l.ServerID, "设置有变化")
	}
	rt, err := s.ensureStdioMCPRuntime(ctx, l.UserID)
	if err != nil {
		return nil, false, err
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, false, fmt.Errorf("创建进程输入管道: %w", err)
	}
	outR, outW := io.Pipe()
	logw := st.log(l.ServerID)
	st.mu.Lock()
	st.gen++
	gen := st.gen
	st.mu.Unlock()
	pctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	now := s.d.Now()
	p := &StdioMCPProc{svc: s, ServerID: l.ServerID, RuntimeID: rt.ID, Gen: gen, key: l.Key, startedAt: now,
		stdin: inW, stdout: outR, done: make(chan struct{}), cancel: cancel}
	timeout := rt.ExpiresAt.Sub(now)
	if timeout < time.Minute {
		timeout = time.Minute
	}
	logw.note(now, "启动：%s", strings.Join(l.Command, " "))
	workDir := l.WorkDir
	if workDir == "" {
		workDir = "/mnt/workspace"
	}
	in := RuntimeExecInput{UserID: l.UserID, RuntimeID: &rt.ID, Actor: &l.UserID, Command: l.Command, Env: l.Env, WorkDir: workDir,
		Timeout: timeout, Process: &RuntimeProcessIO{Stdin: inR, Stdout: lossyWriter{outW}, Stderr: logw}}
	run.Go(pctx, "mcp-stdio-"+l.ServerID.String(), func(ctx context.Context) error {
		out, xerr := s.ExecRuntime(ctx, in)
		exit := StdioMCPExit{At: s.d.Now(), ExitCode: -1}
		if out != nil {
			exit.ExitCode = out.ExitCode
			exit.TimedOut = out.TimedOut
		}
		p.mu.Lock()
		stopping := p.stopping
		p.mu.Unlock()
		switch {
		case stopping:
			exit.Stopped = true
		case errors.Is(xerr, context.Canceled) || (out != nil && out.Canceled):
			exit.Reclaimed = true
		case xerr != nil && out == nil:
			if m := stdioMissingCommand(xerr); m != "" {
				exit.Missing = m
				if m == "?" {
					exit.Missing = l.Command[0]
				}
			} else {
				exit.Err = stdioErrText(xerr)
				if s.d.Logger != nil {
					s.d.Logger.Warn("命令型连接进程启动失败", "server", l.ServerID, "user", l.UserID, "err", xerr, "cause", errors.Unwrap(xerr))
				}
			}
		}
		switch {
		case exit.Stopped:
			logw.note(exit.At, "已停止")
		case exit.Reclaimed:
			logw.note(exit.At, "随沙箱回收关闭")
		case exit.TimedOut:
			logw.note(exit.At, "沙箱到了使用时限，已关闭")
		case exit.Missing != "":
			logw.note(exit.At, "启动失败：沙箱里找不到命令 %s", exit.Missing)
		case exit.Err != "":
			logw.note(exit.At, "启动失败：%s", exit.Err)
		default:
			logw.note(exit.At, "进程结束（退出码 %d）", exit.ExitCode)
		}
		p.mu.Lock()
		p.exit = exit
		p.mu.Unlock()
		_ = outW.Close()
		_ = inR.Close()
		close(p.done)
		return nil
	}, run.LogError)
	st.mu.Lock()
	st.procs[l.ServerID] = p
	st.mu.Unlock()
	return p, true, nil
}

// stopStdioMCPLocked 停止连接进程（调用方持有该连接的锁）。
func (s *Service) stopStdioMCPLocked(serverID uuid.UUID, why string) {
	st := s.stdioMCP()
	st.mu.Lock()
	p := st.procs[serverID]
	delete(st.procs, serverID)
	st.mu.Unlock()
	if p == nil || !p.alive() {
		return
	}
	p.mu.Lock()
	p.stopping = true
	p.mu.Unlock()
	st.log(serverID).note(s.d.Now(), "停止进程（%s）", why)
	_ = p.stdin.Close()
	p.cancel()
	select {
	case <-p.done:
	case <-time.After(15 * time.Second):
		if s.d.Logger != nil {
			s.d.Logger.Warn("停止连接进程超时", "server", serverID)
		}
	}
}

// StdioMCPStop 停止连接进程（修改、停用连接时）。日志保留。
func (s *Service) StdioMCPStop(serverID uuid.UUID, why string) {
	st := s.stdioMCP()
	unlock := st.lock(serverID)
	defer unlock()
	s.stopStdioMCPLocked(serverID, why)
}

// StdioMCPForget 停止进程并丢掉日志（删除连接时）。
func (s *Service) StdioMCPForget(serverID uuid.UUID) {
	s.StdioMCPStop(serverID, "连接已删除")
	st := s.stdioMCP()
	st.mu.Lock()
	delete(st.logs, serverID)
	delete(st.locks, serverID)
	st.mu.Unlock()
}

// StdioMCPState 返回连接进程的当前状态。
func (s *Service) StdioMCPState(serverID uuid.UUID) StdioMCPStatus {
	st := s.stdioMCP()
	st.mu.Lock()
	p := st.procs[serverID]
	st.mu.Unlock()
	if p == nil || !p.alive() {
		return StdioMCPStatus{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return StdioMCPStatus{Running: true, StartedAt: p.startedAt, Calls: p.calls}
}

// StdioMCPLog 返回本实例保留的运行日志；没有时 ok=false（例如平台重启过）。
func (s *Service) StdioMCPLog(serverID uuid.UUID) (string, bool) {
	st := s.stdioMCP()
	st.mu.Lock()
	l := st.logs[serverID]
	st.mu.Unlock()
	if l == nil {
		return "", false
	}
	return l.String(), true
}

// StdioMCPCleanup 删除连接的安装目录（删除连接时；在员工沙箱里以员工身份执行 rm -rf，best effort）。
// 员工已没有在运行的连接进程时顺手停掉 MCP 运行时（只在真正使用时才占资源）；还有别的连接在运行则保留。
func (s *Service) StdioMCPCleanup(ctx context.Context, serverID, userID uuid.UUID, dir string) error {
	s.StdioMCPForget(serverID)
	if !strings.HasPrefix(dir, "/mnt/workspace/.zeokeel/mcp/") || strings.Contains(dir, "..") {
		return contract.Errorf(contract.CodeInvalidInput, "安装目录不合法")
	}
	rt, err := s.ensureStdioMCPRuntime(ctx, userID)
	if err != nil {
		return err
	}
	_, xerr := s.ExecRuntime(ctx, RuntimeExecInput{UserID: userID, RuntimeID: &rt.ID, Actor: &userID, Command: []string{"rm", "-rf", dir},
		WorkDir: "/mnt/workspace", Timeout: 2 * time.Minute})
	var serr error
	if !s.stdioMCPRunningOn(rt.ID) {
		_, serr = s.StopRuntime(ctx, rt.ID, &userID)
	}
	if xerr != nil {
		return xerr
	}
	return serr
}

// stdioMCPRunningOn 报告该运行时上是否还有在运行的连接进程。
func (s *Service) stdioMCPRunningOn(runtimeID uuid.UUID) bool {
	st := s.stdioMCP()
	st.mu.Lock()
	procs := make([]*StdioMCPProc, 0, len(st.procs))
	for _, p := range st.procs {
		procs = append(procs, p)
	}
	st.mu.Unlock()
	for _, p := range procs {
		if p.RuntimeID == runtimeID && p.alive() {
			return true
		}
	}
	return false
}
