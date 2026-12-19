package federation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 命令型（stdio）自定义连接（规格第 23.5.8 节，ADR-413～416）：员工给出启动命令，平台在员工自己的电脑环境（沙箱）里
// 安装一次、按需启动，经进程的标准输入输出说 MCP。进程管理（员工的 MCP 运行时、回收、日志）由 platform 实现，经 StdioHost 注入；
// 本文件负责协议会话、安装流程、崩溃重启、超时与业务化错误。

// TransportStdio 是命令型连接的传输方式。
const TransportStdio = "stdio"

// stdioSecond 是"一秒"（测试缩放等待时间用）。
var stdioSecond = time.Second

const (
	stdioDefaultTimeoutSec = 60  // 每次调用默认等待
	stdioMaxTimeoutSec     = 600 // 每次调用最长等待
	stdioStartTimeoutSec   = 90  // 启动 + 握手最长等待（第一次启动可能要解压缓存）
	stdioInstallTimeout    = 40 * time.Minute
	stdioRunLogKeep        = 16 << 10
)

// StdioHost 是员工电脑环境里的进程宿主（platform 实现，cmd/zeokeel 适配注入）。
type StdioHost interface {
	// Available 报告员工电脑环境是否可用（管理员是否启用沙箱）；不可用时给出原因。
	Available() (bool, string)
	// Install 在员工电脑环境里依次执行安装步骤（先停掉正在运行的进程）。
	Install(ctx context.Context, serverID, userID uuid.UUID, steps []StdioStep) (StdioInstallResult, error)
	// Open 返回连接正在运行的进程；没有在运行（或 Key 变了）时启动，started=true。
	Open(ctx context.Context, l StdioLaunch) (StdioProcess, bool, error)
	// Stop 停止连接进程。
	Stop(serverID uuid.UUID, why string)
	// Cleanup 停止进程、删除安装目录、丢掉日志（删除连接时）。
	Cleanup(ctx context.Context, serverID, userID uuid.UUID, dir string) error
	// State 返回进程当前状态。
	State(serverID uuid.UUID) StdioRunState
	// Log 返回最近的运行日志（stderr 与启动 / 结束记录）；没有时 ok=false。
	Log(serverID uuid.UUID) (string, bool)
}

// StdioInstallResult 是安装结果。
type StdioInstallResult struct {
	OK         bool
	Log        string
	FailedStep string
	ExitCode   int
	Missing    string // 电脑环境里找不到的命令
	TimedOut   bool
}

// StdioLaunch 是启动一个连接进程需要的信息。
type StdioLaunch struct {
	ServerID uuid.UUID
	UserID   uuid.UUID
	Title    string
	Command  []string
	Env      []string
	WorkDir  string
	Key      string // 启动定义的指纹
}

// StdioExit 是进程结束的情况。
type StdioExit struct {
	At        time.Time
	ExitCode  int
	Stopped   bool
	Reclaimed bool
	TimedOut  bool
	Missing   string
	Err       string
}

// StdioRunState 是进程当前状态。
type StdioRunState struct {
	Running   bool
	StartedAt time.Time
}

// StdioProcess 是一个在员工电脑环境里运行的连接进程。
type StdioProcess interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Done() <-chan struct{}
	StartedAt() time.Time
	Exit() StdioExit
	// Busy 登记一次在途调用（期间不做空闲回收），返回结束函数。
	Busy() func()
}

// stdioStored 是保存在 fed_personal_server.stdio 的定义（不含环境变量的值）。
type stdioStored struct {
	Spec       StdioSpec `json:"spec"`
	TimeoutSec int       `json:"timeoutSec,omitempty"`
}

func (st *stdioStored) timeoutSec() int {
	if st == nil || st.TimeoutSec <= 0 {
		return stdioDefaultTimeoutSec
	}
	return st.TimeoutSec
}

type stdioSession struct {
	proc StdioProcess
	cs   *mcp.ClientSession
	key  string
}

type stdioExitNote struct {
	at   time.Time
	text string
}

type stdioState struct {
	mu         sync.Mutex
	host       StdioHost
	sess       map[uuid.UUID]*stdioSession
	locks      map[uuid.UUID]*sync.Mutex
	exits      map[uuid.UUID]stdioExitNote
	installing map[uuid.UUID]bool
}

// SetStdioHost 注入员工电脑环境的进程宿主；不注入时不能添加命令型连接。
func (s *Service) SetStdioHost(h StdioHost) {
	s.stdio.mu.Lock()
	defer s.stdio.mu.Unlock()
	s.stdio.host = h
}

func (s *Service) stdioHostOrNil() StdioHost {
	s.stdio.mu.Lock()
	defer s.stdio.mu.Unlock()
	return s.stdio.host
}

// stdioHostReady 返回可用的宿主；不可用时返回业务化错误。
func (s *Service) stdioHostReady() (StdioHost, error) {
	h := s.stdioHostOrNil()
	if h == nil {
		e := contract.Errorf(contract.CodeUnavailable, "员工电脑环境没有启用，暂时不能使用在电脑环境里运行的连接")
		e.Hint = "请联系平台管理员启用员工电脑环境（沙箱）"
		return nil, e
	}
	if ok, why := h.Available(); !ok {
		e := contract.Errorf(contract.CodeUnavailable, "员工电脑环境暂时不可用：%s", why)
		e.Hint = "请联系平台管理员"
		return nil, e
	}
	return h, nil
}

func (s *Service) stdioLock(id uuid.UUID) func() {
	s.stdio.mu.Lock()
	if s.stdio.locks == nil {
		s.stdio.locks = map[uuid.UUID]*sync.Mutex{}
	}
	l := s.stdio.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		s.stdio.locks[id] = l
	}
	s.stdio.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func (s *Service) stdioSessionOf(id uuid.UUID) *stdioSession {
	s.stdio.mu.Lock()
	defer s.stdio.mu.Unlock()
	return s.stdio.sess[id]
}

func (s *Service) setStdioSession(id uuid.UUID, sess *stdioSession) {
	s.stdio.mu.Lock()
	defer s.stdio.mu.Unlock()
	if s.stdio.sess == nil {
		s.stdio.sess = map[uuid.UUID]*stdioSession{}
	}
	if sess == nil {
		delete(s.stdio.sess, id)
		return
	}
	s.stdio.sess[id] = sess
}

func (s *Service) noteStdioExit(id uuid.UUID, at time.Time, text string) {
	s.stdio.mu.Lock()
	defer s.stdio.mu.Unlock()
	if s.stdio.exits == nil {
		s.stdio.exits = map[uuid.UUID]stdioExitNote{}
	}
	s.stdio.exits[id] = stdioExitNote{at: at, text: text}
}

func (s *Service) stdioExitOf(id uuid.UUID) (stdioExitNote, bool) {
	s.stdio.mu.Lock()
	defer s.stdio.mu.Unlock()
	n, ok := s.stdio.exits[id]
	return n, ok
}

// stopStdio 停止进程并丢掉协议会话。
func (s *Service) stopStdio(id uuid.UUID, why string) {
	if sess := s.stdioSessionOf(id); sess != nil {
		_ = sess.cs.Close()
		s.setStdioSession(id, nil)
	}
	if h := s.stdioHostOrNil(); h != nil {
		h.Stop(id, why)
	}
}

// StdioRunning 报告连接进程是否在运行（助理据此显示"正在启动…"）。
func (s *Service) StdioRunning(serverID uuid.UUID) bool {
	h := s.stdioHostOrNil()
	return h != nil && h.State(serverID).Running
}

func procDone(p StdioProcess) bool {
	select {
	case <-p.Done():
		return true
	default:
		return false
	}
}

func waitProcDone(p StdioProcess, d time.Duration) bool {
	select {
	case <-p.Done():
		return true
	case <-time.After(d):
		return false
	}
}

// ---- 视图 ----

// stdioView 是命令型连接在界面上的状态（不含环境变量的值）；不是命令型连接时为 nil。
func stdioView(r personalRow) map[string]any {
	if r.Transport != TransportStdio || r.Stdio == nil {
		return nil
	}
	sp := r.Stdio.Spec
	offline := sp.Offline
	if offline == nil {
		offline = []string{}
	}
	var lastExit any
	if r.LastExit != "" {
		lastExit = r.LastExit
	}
	return map[string]any{
		"kind": sp.Kind, "commandLine": sp.CommandLine(), "package": sp.Package, "envNames": r.StdioEnvNames,
		"installState": r.InstallState, "installedAt": r.InstalledAt, "lastStartedAt": r.LastStartedAt, "running": false,
		"lastExit": lastExit, "lastExitAt": r.LastExitAt, "installDir": stdioDir(r.Slug), "offline": offline,
		"timeoutSec": r.Stdio.timeoutSec(), "needsInstall": stdioNeedsInstall(sp),
	}
}

// decorateStdio 用本实例的进程状态补全视图（是否在运行、最近启动 / 结束）。
func (s *Service) decorateStdio(v map[string]any, r personalRow) map[string]any {
	st, ok := v["stdio"].(map[string]any)
	if !ok || st == nil {
		return v
	}
	if h := s.stdioHostOrNil(); h != nil {
		if rs := h.State(r.ID); rs.Running {
			st["running"] = true
			st["lastStartedAt"] = rs.StartedAt
		}
	}
	if n, ok := s.stdioExitOf(r.ID); ok && (r.LastExitAt == nil || !n.at.Before(*r.LastExitAt)) {
		st["lastExit"], st["lastExitAt"] = n.text, n.at
	}
	return v
}

// ---- 启动与协议会话 ----

func (s *Service) decryptStdioEnv(cipher string) (map[string]string, error) {
	env := map[string]string{}
	if cipher == "" {
		return env, nil
	}
	b, err := s.d.Cipher.Decrypt(cipher)
	if err != nil {
		return nil, fmt.Errorf("解密连接环境变量: %w", err)
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("解析连接环境变量: %w", err)
	}
	return env, nil
}

// encryptStdioEnv 返回密文与名称（排序）。
func (s *Service) encryptStdioEnv(env map[string]string) (string, []string, error) {
	names := slices.Sorted(maps.Keys(env))
	if names == nil {
		names = []string{}
	}
	if len(env) == 0 {
		return "", names, nil
	}
	b, _ := json.Marshal(env)
	enc, err := s.d.Cipher.Encrypt(b)
	if err != nil {
		return "", nil, fmt.Errorf("加密连接环境变量: %w", err)
	}
	return enc, names, nil
}

func stdioLaunchFor(r personalRow, env map[string]string) (StdioLaunch, error) {
	if r.Stdio == nil {
		return StdioLaunch{}, contract.Errorf(contract.CodeInternal, "命令型连接缺少定义")
	}
	plan, err := PlanStdio(r.Stdio.Spec, r.Slug)
	if err != nil {
		return StdioLaunch{}, contract.Errorf(contract.CodeInvalidInput, "%s", err.Error())
	}
	envList := append([]string(nil), plan.Env...)
	for _, k := range slices.Sorted(maps.Keys(env)) {
		envList = append(envList, k+"="+env[k])
	}
	h := sha256.New()
	for _, a := range plan.Launch {
		h.Write([]byte(a))
		h.Write([]byte{0})
	}
	h.Write([]byte{1})
	for _, a := range envList {
		h.Write([]byte(a))
		h.Write([]byte{0})
	}
	return StdioLaunch{ServerID: r.ID, UserID: r.ownerID, Title: r.Title, Command: plan.Launch, Env: envList, WorkDir: plan.WorkDir,
		Key: hex.EncodeToString(h.Sum(nil))}, nil
}

// openStdio 返回连接的协议会话；进程没有在运行时在员工电脑环境里启动并握手。
func (s *Service) openStdio(ctx context.Context, r personalRow, env map[string]string) (*stdioSession, error) {
	h, err := s.stdioHostReady()
	if err != nil {
		return nil, err
	}
	l, err := stdioLaunchFor(r, env)
	if err != nil {
		return nil, err
	}
	unlock := s.stdioLock(r.ID)
	defer unlock()
	if cur := s.stdioSessionOf(r.ID); cur != nil {
		if !procDone(cur.proc) && cur.key == l.Key {
			return cur, nil
		}
		_ = cur.cs.Close()
		s.setStdioSession(r.ID, nil)
	}
	proc, started, err := h.Open(ctx, l)
	if err == nil && !started {
		// 进程在跑但本实例没有它的协议会话（例如连接刚被修改过）：停掉重新启动，保证握手从头开始
		h.Stop(r.ID, "重新连接")
		proc, _, err = h.Open(ctx, l)
	}
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) {
			return nil, ce
		}
		s.d.Logger.WarnContext(ctx, "启动命令型连接失败", "server", r.ID, "err", err)
		e := contract.Errorf(contract.CodeUnavailable, "员工电脑环境暂时启动不了，「%s」没能运行：请稍后再试", r.Title)
		e.Retryable = true
		return nil, e
	}
	now := s.d.Now()
	s.stdioDB(ctx, r.ownerID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, pq("personal_stdio_started"), r.ID, now)
		return err
	})
	sctx, cancel := context.WithTimeout(ctx, stdioStartTimeoutSec*stdioSecond)
	defer cancel()
	cs, err := mcp.NewClient(clientInfo, nil).Connect(sctx, &mcp.IOTransport{Reader: proc.Stdout(), Writer: proc.Stdin()}, nil)
	if err != nil {
		e := s.stdioStartError(r, proc, sctx.Err() != nil && !procDone(proc))
		h.Stop(r.ID, "启动失败")
		s.watchStdio(r, proc, nil)
		return nil, e
	}
	sess := &stdioSession{proc: proc, cs: cs, key: l.Key}
	s.setStdioSession(r.ID, sess)
	s.watchStdio(r, proc, cs)
	return sess, nil
}

// watchStdio 在进程结束时记录原因与日志尾部（本实例内存 + 数据库）。
func (s *Service) watchStdio(r personalRow, proc StdioProcess, cs *mcp.ClientSession) {
	id, owner, title := r.ID, r.ownerID, r.Title
	run.Go(context.Background(), "mcp-stdio-watch-"+id.String(), func(ctx context.Context) error {
		<-proc.Done()
		if cs != nil {
			_ = cs.Close()
		}
		ex := proc.Exit()
		at := ex.At
		if at.IsZero() {
			at = s.d.Now()
		}
		text := stdioExitText(ex)
		s.noteStdioExit(id, at, text)
		logTail := ""
		if h := s.stdioHostOrNil(); h != nil {
			if l, ok := h.Log(id); ok {
				logTail = stdioTailBytes(l, stdioRunLogKeep)
			}
		}
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		s.stdioDB(dctx, owner, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, pq("personal_stdio_exit"), id, at, text, logTail)
			return err
		})
		_ = title
		return nil
	}, run.LogError)
}

// stdioDB 以连接主人身份执行一次后台写（best effort，失败只记日志）。
func (s *Service) stdioDB(ctx context.Context, owner uuid.UUID, fn func(ctx context.Context, tx pgx.Tx) error) {
	err := store.InTx(context.WithoutCancel(ctx), s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{UserID: owner.String()}}, fn)
	if err != nil {
		s.d.Logger.Warn("记录命令型连接状态失败", "err", err)
	}
}

func stdioExitText(ex StdioExit) string {
	switch {
	case ex.Stopped:
		return "已停止"
	case ex.Reclaimed:
		return "电脑环境空闲回收时关闭（下次使用时自动启动）"
	case ex.TimedOut:
		return "电脑环境到了使用时限，已关闭（下次使用时自动启动）"
	case ex.Missing != "":
		return fmt.Sprintf("电脑环境里找不到命令「%s」", ex.Missing)
	case ex.Err != "":
		return "启动失败：" + ex.Err
	case ex.ExitCode == 0:
		return "进程已退出"
	}
	return fmt.Sprintf("意外退出（退出码 %d）", ex.ExitCode)
}

// stdioStartError 把启动失败转成业务化错误：找不到命令、启动后马上退出（附 stderr 最后一行）、迟迟没有响应。
func (s *Service) stdioStartError(r personalRow, proc StdioProcess, slow bool) *contract.Error {
	var e *contract.Error
	switch {
	case slow:
		e = contract.Errorf(contract.CodeUnavailable, "「%s」启动后 %d 秒内没有响应：请确认这个命令启动的是 MCP 服务，并查看最近日志", r.Title, stdioStartTimeoutSec)
	case !waitProcDone(proc, 3*time.Second):
		e = contract.Errorf(contract.CodeUnavailable, "「%s」启动了，但没有按 MCP 协议回应：请确认这个命令启动的是 MCP 服务，并查看最近日志", r.Title)
	default:
		ex := proc.Exit()
		switch {
		case ex.Missing != "":
			e = contract.Errorf(contract.CodeUnavailable, "电脑环境里找不到命令「%s」：请检查命令是否写对；如果它需要预装，请联系管理员在员工电脑环境里预装", ex.Missing)
		case ex.Err != "":
			e = contract.Errorf(contract.CodeUnavailable, "「%s」没能启动：%s", r.Title, ex.Err)
		default:
			why := ""
			if h := s.stdioHostOrNil(); h != nil {
				if l, ok := h.Log(r.ID); ok {
					why = stdioLastLine(l)
				}
			}
			if why == "" {
				why = "请查看最近日志"
			}
			e = contract.Errorf(contract.CodeUnavailable, "「%s」启动后马上退出了：%s", r.Title, why)
		}
	}
	e.Retryable = true
	return e
}

// stdioLastLine 返回日志里最后一行程序输出（跳过平台记录的 [时间] 行），截到 200 字。
func stdioLastLine(log string) string {
	lines := strings.Split(log, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" || (strings.HasPrefix(l, "[") && len(l) > 2 && l[1] >= '0' && l[1] <= '9') {
			continue
		}
		out, _ := truncateRunes(l, 200)
		return out
	}
	return ""
}

func stdioTailBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	if i := strings.IndexByte(s, '\n'); i >= 0 && i < 1024 {
		s = s[i+1:]
	}
	return strings.ToValidUTF8(s, "")
}

// ---- 调用 ----

// callStdio 调用命令型连接的工具：按需启动；崩溃时自动重启一次（只读工具重试，其他工具提示可能没完成）；每次调用单独计时。
func (s *Service) callStdio(ctx context.Context, r personalRow, tool string, args json.RawMessage) (*PersonalCallOutput, error) {
	switch r.InstallState {
	case "installing":
		e := contract.Errorf(contract.CodeUnavailable, "「%s」正在安装，请稍候再试", r.Title)
		e.Retryable = true
		return nil, e
	case "failed":
		if stdioStartFailed(r) {
			// 上次只是没能启动（不是没装好）：这次调用先重新尝试启动
			nr, err := s.restartStdioNow(ctx, r)
			if err != nil {
				return nil, err
			}
			if nr.InstallState != "ready" {
				e := contract.Errorf(contract.CodeUnavailable, "「%s」没能启动，暂时用不了：%s", r.Title, stdioWhy(nr, "请到「连接器」页查看日志"))
				e.Hint = "修好后在「连接器」页点「重新启动」"
				return nil, e
			}
			r = nr
			break
		}
		e := contract.Errorf(contract.CodeUnavailable, "「%s」安装没有成功，暂时用不了：%s", r.Title, stdioWhy(r, "请到「连接」页查看安装日志"))
		e.Hint = "修好后在「连接」页点「重新安装」"
		return nil, e
	}
	env, err := s.decryptStdioEnv(r.StdioEnv)
	if err != nil {
		return nil, err
	}
	readOnly := false
	for _, t := range r.Tools {
		if t.Name == tool {
			readOnly = t.ReadOnly
		}
	}
	timeoutSec := r.Stdio.timeoutSec()
	for attempt := 0; ; attempt++ {
		sess, err := s.openStdio(ctx, r, env)
		if err != nil {
			return nil, err
		}
		done := sess.proc.Busy()
		cctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*stdioSecond)
		out, err := callOnSession(cctx, sess.cs, tool, args)
		timedOut := cctx.Err() != nil
		cancel()
		done()
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if timedOut && !procDone(sess.proc) {
			e := contract.Errorf(contract.CodeUnavailable, "「%s」在 %d 秒内没有响应，这次调用已放弃：如果它经常需要更久，可以在连接设置里调长等待时间", r.Title, timeoutSec)
			e.Retryable = true
			return nil, e
		}
		if !waitProcDone(sess.proc, 2*time.Second) {
			s.d.Logger.WarnContext(ctx, "命令型连接回应异常", "server", r.ID, "err", err)
			e := contract.Errorf(contract.CodeUnavailable, "「%s」的回应无法识别：请查看最近日志", r.Title)
			e.Retryable = true
			return nil, e
		}
		if attempt == 0 && readOnly {
			continue // 只读工具：自动重启一次并重试
		}
		why := ""
		if h := s.stdioHostOrNil(); h != nil {
			if l, ok := h.Log(r.ID); ok {
				why = stdioLastLine(l)
			}
		}
		if why != "" {
			why = "（" + why + "）"
		}
		var e *contract.Error
		if attempt == 0 {
			e = contract.Errorf(contract.CodeUnavailable, "「%s」处理时意外退出%s，下次使用会自动重启。这次操作可能没有完成，请先确认结果再决定是否重试", r.Title, why)
		} else {
			e = contract.Errorf(contract.CodeUnavailable, "「%s」意外退出，自动重启后仍然失败%s：请查看最近日志", r.Title, why)
		}
		e.Retryable = attempt == 0
		return nil, e
	}
}

// stdioListTools 启动（或复用）进程并读取工具列表；失败时返回业务化原因。
func (s *Service) stdioListTools(ctx context.Context, r personalRow) ([]PersonalTool, string) {
	env, err := s.decryptStdioEnv(r.StdioEnv)
	if err != nil {
		return nil, "读取连接设置失败，请重新填写环境变量"
	}
	sess, err := s.openStdio(ctx, r, env)
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) {
			return nil, ce.Message
		}
		return nil, "启动失败：请查看最近日志"
	}
	lctx, cancel := context.WithTimeout(ctx, stdioStartTimeoutSec*stdioSecond)
	defer cancel()
	done := sess.proc.Busy()
	defer done()
	tools, err := listOnSession(lctx, sess.cs)
	if err != nil {
		return nil, fmt.Sprintf("「%s」启动了，但读取工具列表失败：请查看最近日志", r.Title)
	}
	return tools, ""
}

// ---- 安装 ----

// stdioInstallErrText 把安装失败转成员工能看懂的原因。
func stdioInstallErrText(res StdioInstallResult) string {
	low := strings.ToLower(res.Log)
	has := func(subs ...string) bool {
		for _, x := range subs {
			if strings.Contains(low, x) {
				return true
			}
		}
		return false
	}
	switch {
	case res.Missing != "":
		return fmt.Sprintf("电脑环境里没有「%s」命令，装不了这个连接：请联系管理员在员工电脑环境里预装", res.Missing)
	case res.TimedOut:
		return "安装超过 10 分钟没有完成：可能是网络太慢，请稍后重新安装，或上传离线安装包"
	case has("e404", "404 not found", "no matching distribution", "no solution found", "not in this registry", "could not find a version", "was not found in the package registry"):
		return "找不到这个包：请检查包名是否写对；如果是公司内部的包，请联系管理员配置软件源"
	case has("enotfound", "eai_again", "econnrefused", "etimedout", "econnreset", "network", "could not connect", "failed to fetch",
		"name resolution", "temporary failure", "connection refused", "timed out"):
		return "连不上软件源，没法下载安装包：请联系管理员配置软件源，或把离线安装包上传到「我的文件」后填进来"
	case has("no space left"):
		return "工作区空间不够了：请清理「我的文件」后重新安装"
	case has("eacces", "permission denied"):
		return "安装时没有写入权限：请联系管理员"
	}
	return fmt.Sprintf("安装没有成功（「%s」这一步出错）：请查看安装日志", res.FailedStep)
}

// stdioNeedsInstall：npm / uv / python 包要先安装；node 脚本与直接运行已有程序的命令不需要。
func stdioNeedsInstall(sp StdioSpec) bool {
	return sp.Kind != StdioKindNode && sp.Kind != StdioKindCommand
}

// stdioStartFailed：不需要安装的连接处于 failed，只可能是没能启动（与界面 stdioFailKeys 口径一致）。
// 这类连接在重新打开开关、点"重新启动"、下一次调用时都重新尝试启动，不需要重新安装。
func stdioStartFailed(r personalRow) bool {
	return r.Transport == TransportStdio && r.Stdio != nil && r.InstallState == "failed" && !stdioNeedsInstall(r.Stdio.Spec)
}

// stdioWhy 是连接上次出错的原因；没有记录时用 fallback。
func stdioWhy(r personalRow, fallback string) string {
	if r.LastError != nil && *r.LastError != "" {
		return *r.LastError
	}
	return fallback
}

// loadStdioOwned 以连接所有人的身份读取连接（后台安装、调用时重新启动用）。
func (s *Service) loadStdioOwned(ctx context.Context, owner, id uuid.UUID) (personalRow, error) {
	var r personalRow
	err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{UserID: owner.String()}, ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			var err error
			r, err = loadPersonal(ctx, tx, id, owner, false)
			return err
		})
	if err != nil {
		return personalRow{}, fmt.Errorf("读取命令型连接: %w", err)
	}
	r.ownerID = owner
	return r, nil
}

// restartStdioNow 同步重新尝试启动（不需要安装的连接，等同于停掉旧进程后重新读取工具），返回最新的连接。
// 已有安装或启动在进行时不重复启动，提示稍后再试。
func (s *Service) restartStdioNow(ctx context.Context, r personalRow) (personalRow, error) {
	owner, id := r.ownerID, r.ID
	s.stdio.mu.Lock()
	if s.stdio.installing == nil {
		s.stdio.installing = map[uuid.UUID]bool{}
	}
	if s.stdio.installing[id] {
		s.stdio.mu.Unlock()
		e := contract.Errorf(contract.CodeUnavailable, "「%s」正在启动，请稍候再试", r.Title)
		e.Retryable = true
		return personalRow{}, e
	}
	s.stdio.installing[id] = true
	s.stdio.mu.Unlock()
	defer func() {
		s.stdio.mu.Lock()
		delete(s.stdio.installing, id)
		s.stdio.mu.Unlock()
	}()
	s.runStdioInstall(ctx, owner, id)
	return s.loadStdioOwned(ctx, owner, id)
}

// kickStdioInstall 在后台安装并读取工具（安装可能要几分钟，界面轮询 install_state）。
func (s *Service) kickStdioInstall(owner, id uuid.UUID) {
	s.stdio.mu.Lock()
	if s.stdio.installing == nil {
		s.stdio.installing = map[uuid.UUID]bool{}
	}
	if s.stdio.installing[id] {
		s.stdio.mu.Unlock()
		return
	}
	s.stdio.installing[id] = true
	s.stdio.mu.Unlock()
	run.Go(context.Background(), "mcp-stdio-install-"+id.String(), func(ctx context.Context) error {
		defer func() {
			s.stdio.mu.Lock()
			delete(s.stdio.installing, id)
			s.stdio.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(ctx, stdioInstallTimeout)
		defer cancel()
		s.runStdioInstall(ctx, owner, id)
		return nil
	}, run.LogError)
}

func (s *Service) runStdioInstall(ctx context.Context, owner, id uuid.UUID) {
	r, err := s.loadStdioOwned(ctx, owner, id)
	if err != nil {
		s.d.Logger.Warn("读取待安装的连接失败", "server", id, "err", err)
		return
	}
	state, lastErr, log := "ready", "", ""
	var tools []PersonalTool
	h, herr := s.stdioHostReady()
	plan, perr := PlanStdio(r.Stdio.Spec, r.Slug)
	switch {
	case herr != nil:
		state, lastErr = "failed", contract.AsError(herr).Message
	case perr != nil:
		state, lastErr = "failed", perr.Error()
	default:
		s.stopStdio(id, "重新安装")
		if len(plan.Install) > 0 {
			res, err := h.Install(ctx, id, owner, plan.Install)
			switch {
			case err != nil:
				s.d.Logger.Warn("安装命令型连接失败", "server", id, "err", err)
				state, lastErr = "failed", "电脑环境暂时不可用，安装没有完成：请稍后重新安装"
				if ce := contract.AsError(err); ce.Code != contract.CodeInternal {
					lastErr = ce.Message
				}
			case !res.OK:
				state, lastErr = "failed", stdioInstallErrText(res)
			}
			log = res.Log
		} else {
			log = "这个命令不需要安装，直接启动。\n"
		}
		if state == "ready" {
			if tools, lastErr = s.stdioListTools(ctx, r); lastErr != "" {
				state = "failed"
			}
		}
	}
	var errp *string
	if lastErr != "" {
		errp = &lastErr
	}
	tj := mustJSON(nonNilTools(tools))
	s.stdioDB(ctx, owner, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, pq("personal_stdio_installed"), id, owner, state, log, tj, errp, s.d.Now())
		return err
	})
}

// ---- 能力 ----

type stdioDraft struct {
	ID         *uuid.UUID         `json:"id"`
	Title      *string            `json:"title"`
	Input      *string            `json:"input"`
	Pick       string             `json:"pick"`
	Env        map[string]*string `json:"env"`
	Offline    *[]string          `json:"offline"`
	TimeoutSec *int               `json:"timeoutSec"`
}

func stdioInputErr(err error) error {
	if isStdioInputError(err) {
		return contract.Errorf(contract.CodeInvalidInput, "%s", err.Error())
	}
	return err
}

func checkStdioTimeout(p *int) (int, error) {
	if p == nil {
		return 0, nil
	}
	if *p < 5 || *p > stdioMaxTimeoutSec {
		return 0, contract.Errorf(contract.CodeInvalidInput, "等待时间需要在 5～%d 秒之间", stdioMaxTimeoutSec)
	}
	return *p, nil
}

func stdioDefaultTitle(sp StdioSpec, parsed string) string {
	if parsed != "" {
		return parsed
	}
	if sp.Package != "" {
		return stdioPkgBase(sp.Package)
	}
	return path.Base(sp.Command)
}

func (s *Service) mineStdioParse(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Input string `json:"input"`
		Pick  string `json:"pick"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	res, err := ParseStdioInput(in.Input, in.Pick)
	if err != nil {
		return nil, stdioInputErr(err)
	}
	env := res.Env
	if env == nil {
		env = map[string]string{}
	}
	choices := res.Choices
	if choices == nil {
		choices = []string{}
	}
	out := map[string]any{"env": env, "choices": choices, "title": res.Title, "remoteUrl": res.RemoteURL}
	if res.RemoteURL == "" {
		sp := res.Spec
		out["kind"], out["commandLine"], out["package"] = sp.Kind, sp.CommandLine(), sp.Package
		out["needsInstall"] = stdioNeedsInstall(sp)
		out["installDir"] = stdioDir("<短名>")
		out["title"] = stdioDefaultTitle(sp, res.Title)
	}
	return &contract.Result{Value: out}, nil
}

// stdioSpecFrom 解析输入并套上离线安装包，校验后返回定义与片段里带的环境变量。
func stdioSpecFrom(input, pick string, offline *[]string, keep []string) (StdioParseResult, error) {
	res, err := ParseStdioInput(input, pick)
	if err != nil {
		return res, stdioInputErr(err)
	}
	if res.RemoteURL != "" {
		return res, contract.Errorf(contract.CodeInvalidInput, "这是网络地址的连接（%s），请选择「网络地址」方式添加", res.RemoteURL)
	}
	switch {
	case offline != nil:
		res.Spec.Offline = *offline
	case keep != nil && res.Spec.Kind != StdioKindNode && res.Spec.Kind != StdioKindCommand:
		res.Spec.Offline = keep
	}
	if len(res.Spec.Offline) == 0 {
		res.Spec.Offline = nil
	}
	if err := res.Spec.Validate(); err != nil {
		return res, stdioInputErr(err)
	}
	return res, nil
}

func (s *Service) mineStdioAdd(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in stdioDraft
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Input == nil || strings.TrimSpace(*in.Input) == "" {
		return nil, validation("input", reasonRequired, "请填写启动命令")
	}
	res, err := stdioSpecFrom(*in.Input, in.Pick, in.Offline, nil)
	if err != nil {
		return nil, err
	}
	timeoutSec, err := checkStdioTimeout(in.TimeoutSec)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	maps.Copy(env, res.Env)
	for k, v := range in.Env {
		if v == nil {
			delete(env, k)
			continue
		}
		env[k] = *v
	}
	if err := checkStdioEnv(env); err != nil {
		return nil, stdioInputErr(err)
	}
	if err := s.requirePersonalAllowed(ctx, c); err != nil {
		return nil, err
	}
	if _, err := s.stdioHostReady(); err != nil {
		return nil, err
	}
	title := stdioDefaultTitle(res.Spec, res.Title)
	if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
		title = strings.TrimSpace(*in.Title)
	}
	if t, _ := truncateRunes(title, 100); t != title {
		title = t
	}
	cipher, names, err := s.encryptStdioEnv(env)
	if err != nil {
		return nil, err
	}
	stored := mustJSON(stdioStored{Spec: res.Spec, TimeoutSec: timeoutSec})
	id := s.d.NewID()
	owner := c.Principal.UserID
	var view personalRow
	out, err := s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		var n int
		if err := tx.QueryRow(ctx, pq("personal_count"), owner).Scan(&n); err != nil {
			return nil, err
		}
		if n >= MaxPersonalServers {
			return nil, validation("input", reasonInvalid, fmt.Sprintf("每人最多添加 %d 个连接", MaxPersonalServers))
		}
		slug, err := uniqueSlug(ctx, tx, owner, personalSlug(title, id))
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, pq("personal_stdio_insert"), id, owner, slug, title, stored, cipher, names, s.d.Now()); err != nil {
			return nil, fmt.Errorf("保存命令型连接: %w", err)
		}
		r, err := loadPersonal(ctx, tx, id, owner, false)
		if err != nil {
			return nil, err
		}
		view = r
		return personalView(r), nil
	})
	if err != nil {
		return nil, err
	}
	if view.ID == id {
		s.kickStdioInstall(owner, id)
	}
	return out, nil
}

func (s *Service) loadStdioRow(ctx context.Context, c *contract.Call, id uuid.UUID) (personalRow, error) {
	var r personalRow
	err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = loadPersonal(ctx, tx, id, c.Principal.UserID, false)
		return err
	})
	if err != nil {
		return r, err
	}
	if r.Transport != TransportStdio || r.Stdio == nil {
		return r, contract.Errorf(contract.CodeInvalidInput, "这个连接不是在电脑环境里运行的连接")
	}
	r.ownerID = c.Principal.UserID
	return r, nil
}

func (s *Service) mineStdioUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in stdioDraft
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.ID == nil {
		return nil, validation("id", reasonRequired, "缺少连接 ID")
	}
	cur, err := s.loadStdioRow(ctx, c, *in.ID)
	if err != nil {
		return nil, err
	}
	next := *cur.Stdio
	title := cur.Title
	if in.Title != nil {
		if strings.TrimSpace(*in.Title) == "" {
			return nil, validation("title", reasonRequired, "请填写连接名称")
		}
		title, _ = truncateRunes(strings.TrimSpace(*in.Title), 100)
	}
	oldEnv, err := s.decryptStdioEnv(cur.StdioEnv)
	if err != nil {
		return nil, err
	}
	env := maps.Clone(oldEnv)
	if in.Input != nil {
		res, err := stdioSpecFrom(*in.Input, in.Pick, in.Offline, cur.Stdio.Spec.Offline)
		if err != nil {
			return nil, err
		}
		next.Spec = res.Spec
		for k, v := range res.Env {
			if _, given := in.Env[k]; !given {
				env[k] = v
			}
		}
	} else if in.Offline != nil {
		sp := next.Spec
		sp.Offline = *in.Offline
		if len(sp.Offline) == 0 {
			sp.Offline = nil
		}
		if err := sp.Validate(); err != nil {
			return nil, stdioInputErr(err)
		}
		next.Spec = sp
	}
	if in.TimeoutSec != nil {
		if next.TimeoutSec, err = checkStdioTimeout(in.TimeoutSec); err != nil {
			return nil, err
		}
	}
	if in.Env != nil {
		env = map[string]string{}
		for k, v := range in.Env {
			switch {
			case v != nil:
				env[k] = *v
			default:
				if old, ok := oldEnv[k]; ok {
					env[k] = old // null：保留原值
				}
			}
		}
	}
	if err := checkStdioEnv(env); err != nil {
		return nil, stdioInputErr(err)
	}
	reinstall := string(mustJSON(next.Spec)) != string(mustJSON(cur.Stdio.Spec))
	envChanged := !maps.Equal(env, oldEnv)
	if reinstall {
		if err := s.requirePersonalAllowed(ctx, c); err != nil {
			return nil, err
		}
		if _, err := s.stdioHostReady(); err != nil {
			return nil, err
		}
	}
	cipher, names, err := s.encryptStdioEnv(env)
	if err != nil {
		return nil, err
	}
	owner := c.Principal.UserID
	out, err := s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		now := s.d.Now()
		if _, err := tx.Exec(ctx, pq("personal_stdio_set"), cur.ID, owner, title, mustJSON(next), cipher, names, now); err != nil {
			return nil, fmt.Errorf("修改命令型连接: %w", err)
		}
		if reinstall {
			if _, err := tx.Exec(ctx, pq("personal_stdio_installing"), cur.ID, owner, now); err != nil {
				return nil, err
			}
		}
		r, err := loadPersonal(ctx, tx, cur.ID, owner, false)
		if err != nil {
			return nil, err
		}
		return personalView(r), nil
	})
	if err != nil {
		return nil, err
	}
	switch {
	case reinstall:
		s.kickStdioInstall(owner, cur.ID)
	case envChanged:
		s.stopStdio(cur.ID, "环境变量有变化")
	}
	return out, nil
}

func (s *Service) mineStdioReinstall(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	cur, err := s.loadStdioRow(ctx, c, in.ID)
	if err != nil {
		return nil, err
	}
	if err := s.requirePersonalAllowed(ctx, c); err != nil {
		return nil, err
	}
	if _, err := s.stdioHostReady(); err != nil {
		return nil, err
	}
	owner := c.Principal.UserID
	out, err := s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		if _, err := tx.Exec(ctx, pq("personal_stdio_installing"), cur.ID, owner, s.d.Now()); err != nil {
			return nil, err
		}
		r, err := loadPersonal(ctx, tx, cur.ID, owner, false)
		if err != nil {
			return nil, err
		}
		return personalView(r), nil
	})
	if err != nil {
		return nil, err
	}
	s.kickStdioInstall(owner, cur.ID)
	return out, nil
}

// mineStdioRestart 重新启动没能启动的连接（不重新安装）；需要安装的连接请用"重新安装"。
func (s *Service) mineStdioRestart(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	cur, err := s.loadStdioRow(ctx, c, in.ID)
	if err != nil {
		return nil, err
	}
	if stdioNeedsInstall(cur.Stdio.Spec) {
		return nil, validation("id", reasonInvalid, "这个连接需要先安装，请点「重新安装」")
	}
	if err := s.requirePersonalAllowed(ctx, c); err != nil {
		return nil, err
	}
	if _, err := s.stdioHostReady(); err != nil {
		return nil, err
	}
	owner := c.Principal.UserID
	out, err := s.mutatePersonal(ctx, c, func(ctx context.Context, tx pgx.Tx) (any, error) {
		if _, err := tx.Exec(ctx, pq("personal_stdio_installing"), cur.ID, owner, s.d.Now()); err != nil {
			return nil, err
		}
		r, err := loadPersonal(ctx, tx, cur.ID, owner, false)
		if err != nil {
			return nil, err
		}
		return personalView(r), nil
	})
	if err != nil {
		return nil, err
	}
	s.kickStdioInstall(owner, cur.ID)
	return out, nil
}

func (s *Service) mineStdioLogs(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in idArgs
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var installLog, runLog string
	err := s.inTx(ctx, c, true, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx, pq("personal_stdio_logs"), in.ID, c.Principal.UserID).Scan(&installLog, &runLog)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("连接")
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	live := false
	if h := s.stdioHostOrNil(); h != nil {
		if l, ok := h.Log(in.ID); ok {
			runLog, live = stdioTailBytes(l, stdioRunLogKeep*4), true
		}
	}
	return &contract.Result{Value: map[string]any{"id": in.ID, "installLog": installLog, "runLog": runLog, "live": live}}, nil
}

// stdioSpecs 是命令型连接的能力（仅界面）。
func (s *Service) stdioSpecs(conn string) []contract.CapabilitySpec {
	idIn := prop("id", uuidType)
	input := prop("input", `{"type":"string","minLength":1,"maxLength":20000,"description":"启动命令（如 npx -y @scope/server）或配置片段（{\"command\",\"args\",\"env\"}，可带外层 mcpServers）"}`)
	pick := prop("pick", `{"type":"string","maxLength":200,"description":"片段里有多个服务时选哪一个"}`)
	env := prop("env", `{"type":"object","maxProperties":30,"additionalProperties":{"type":["string","null"],"maxLength":4096},"description":"环境变量（名称 → 值；修改时 null 表示保留原值）。加密保存、不回显"}`)
	offline := prop("offline", `{"type":"array","maxItems":20,"items":{"type":"string","maxLength":1000},"description":"离线安装包：工作区里的相对路径（npm 的 .tgz、Python 的 .whl）"}`)
	timeout := prop("timeoutSec", `{"type":"integer","minimum":5,"maximum":600,"description":"每次调用最长等待秒数，默认 60"}`)
	title := prop("title", `{"type":"string","minLength":1,"maxLength":100}`)
	parseOut := outSchema(prop("kind", `{"type":"string"}`)+","+prop("commandLine", `{"type":"string"}`)+","+prop("package", `{"type":"string"}`)+","+
		prop("needsInstall", `{"type":"boolean"}`)+","+prop("installDir", `{"type":"string"}`)+","+prop("title", `{"type":"string"}`)+","+
		prop("env", `{"type":"object","additionalProperties":{"type":"string"}}`)+","+prop("choices", `{"type":"array","items":{"type":"string"}}`)+","+
		prop("remoteUrl", `{"type":"string"}`), "env", "choices")
	add := selfSpec("platform.federation.mine.stdio.add", "添加在电脑环境里运行的连接",
		"添加一个在本人电脑环境（沙箱）里运行的 MCP 服务：给出启动命令或配置片段与环境变量（加密保存、不回显）。保存后在后台安装到工作区 .zeokeel/mcp/<短名>/ 并读取工具，界面轮询 stdio.installState。",
		title+","+input+","+pick+","+env+","+offline+","+timeout, conn, []string{"input"}, s.mineStdioAdd,
		ex("添加文件系统服务", `{"title":"文件系统","input":"npx -y @modelcontextprotocol/server-filesystem /mnt/workspace"}`))
	add.SecretInput = []string{"env", "input"}
	update := selfSpec("platform.federation.mine.stdio.update", "修改在电脑环境里运行的连接",
		"修改名称、启动命令、环境变量（整体替换，值为 null 表示保留原值）、离线安装包或等待时间。命令或安装包变化时重新安装；只改环境变量时下次使用重新启动。",
		idIn+","+title+","+input+","+pick+","+env+","+offline+","+timeout, conn, []string{"id"}, s.mineStdioUpdate,
		ex("修改环境变量", `{"id":"`+exID+`","env":{"API_KEY":"xxxx"}}`))
	update.SecretInput = []string{"env", "input"}
	return []contract.CapabilitySpec{
		querySpec("platform.federation.mine.stdio.parse", "识别启动命令",
			"识别员工粘贴的启动命令或配置片段：类型（npm / uv / python / node / 其他命令）、是否需要安装、片段里的环境变量。不保存。",
			input+","+pick, parseOut, s.mineStdioParse, ex("识别 npx 命令", `{"input":"npx -y @modelcontextprotocol/server-filesystem /mnt/workspace"}`)),
		add, update,
		selfSpec("platform.federation.mine.stdio.reinstall", "重新安装连接", "在本人电脑环境里重新安装这个连接并读取工具（先停掉正在运行的进程）。",
			idIn, conn, []string{"id"}, s.mineStdioReinstall, ex("重新安装", `{"id":"`+exID+`"}`)),
		selfSpec("platform.federation.mine.stdio.restart", "重新启动连接", "重新启动没能启动的连接（直接运行已有程序的命令或 node 脚本），不重新安装；需要安装的连接请用重新安装。",
			idIn, conn, []string{"id"}, s.mineStdioRestart, ex("重新启动", `{"id":"`+exID+`"}`)),
		querySpec("platform.federation.mine.stdio.logs", "查看连接的最近日志",
			"本人查看这个连接最近一次安装的日志与运行日志（程序输出的错误信息、启动与结束记录）。只有本人能看。",
			idIn, outSchema(prop("id", uuidType)+","+prop("installLog", `{"type":"string"}`)+","+prop("runLog", `{"type":"string"}`)+","+
				prop("live", `{"type":"boolean"}`), "id", "installLog", "runLog"), s.mineStdioLogs, ex("查看日志", `{"id":"`+exID+`"}`)),
	}
}

// ---- 删除 ----

// cleanupStdio 删除连接后在后台停进程、删安装目录。
func (s *Service) cleanupStdio(owner uuid.UUID, r personalRow) {
	if sess := s.stdioSessionOf(r.ID); sess != nil {
		_ = sess.cs.Close()
		s.setStdioSession(r.ID, nil)
	}
	h := s.stdioHostOrNil()
	if h == nil {
		return
	}
	dir := stdioDir(r.Slug)
	run.Go(context.Background(), "mcp-stdio-cleanup-"+r.ID.String(), func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		if err := h.Cleanup(ctx, r.ID, owner, dir); err != nil {
			s.d.Logger.Warn("清理命令型连接的安装目录失败", "server", r.ID, "dir", dir, "err", err)
		}
		return nil
	}, run.LogError)
}
