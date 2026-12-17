package platform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 连接器的命令行登录（设备码 / 扫码授权，第 23.5.7.3 节 B，ADR-402）：
// 平台在员工的"连接器授权"专用运行时里执行厂商工具的登录命令（与对话运行时分开，不占用对话的执行锁），
// 输出实时写到员工工作区的 .zeokeel/connectors/<名称>/login-<state>.log；平台读取其中的授权链接展示给员工，
// 之后轮询进程是否结束、按退出码与输出判定 完成 / 拒绝 / 过期 / 失败。登录得到的凭据由厂商工具保存在同一专用目录里。
//
// 进行中的登录只在本进程内存里（多实例部署时授权弹窗的轮询需要落到同一实例，见报告残留问题）。

// connectorAuthNS 用于由员工 ID 推出"连接器授权"会话 ID（每人固定一个）。
var connectorAuthNS = uuid.MustParse("6f1d7a8e-3c2b-5a40-9e51-0c0c0e0a7c01")

const (
	connectorLoginLogMax   = 64 << 10
	connectorLoginKeep     = 15 * time.Minute // 结束后保留多久（供最后一次轮询）
	connectorLoginPromptIn = 20 * time.Second // 等待登录命令给出授权链接的最长时间
)

type connectorLogins struct {
	mu sync.Mutex
	m  map[string]*connectorLoginJob
}

// connectorLoginJob 是一次进行中的登录。
type connectorLoginJob struct {
	User    uuid.UUID
	Name    string
	State   string
	Expires time.Time
	Data    map[string]string // 驱动自用（如飞书的 device_code）

	ws     string // 宿主上的工作区根
	logRel string
	cancel context.CancelFunc

	mu      sync.Mutex
	done    bool
	exit    int
	execErr error
	endedAt time.Time
}

// Finished 返回登录命令是否已结束、退出码与执行错误。
func (j *connectorLoginJob) Finished() (bool, int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.done, j.exit, j.execErr
}

// Output 读取登录命令到目前为止的输出（经 os.Root 读取，不跟随指出工作区的符号链接）。
func (j *connectorLoginJob) Output() string {
	root, err := openWorkspaceRoot(j.ws)
	if err != nil {
		return ""
	}
	defer root.Close()
	f, err := root.Open(j.logRel)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, connectorLoginLogMax))
	return string(b)
}

func (s *Service) connectorAuthSession(user uuid.UUID) uuid.UUID {
	return uuid.NewSHA1(connectorAuthNS, []byte(user.String()))
}

// connectorAuthEnv 计算登录时用的程序路径与状态目录（沙箱内路径）。
func (s *Service) connectorAuthPrep(ctx context.Context, in ConnectorAuthInput) (bin, stateDir string, err error) {
	if !s.connectorRuntimeReady() {
		return "", "", contract.Errorf(contract.CodeUnavailable, "助理电脑没有开启，暂时不能授权%s", in.Manifest.Title)
	}
	stateDir = s.connectorStateDir(ctx, in.UserID, in.Manifest.Name)
	if stateDir == "" {
		return "", "", contract.Errorf(contract.CodeUnavailable, "你的助理工作区暂时不可用，请稍后再试")
	}
	return ConnectorSandboxBin(in.Manifest), stateDir, nil
}

// runConnectorAuthSync 在授权专用运行时里执行一条短命令（如飞书的 auth login --no-wait），返回输出。
func (s *Service) runConnectorAuthSync(ctx context.Context, in ConnectorAuthInput, argv, env []string, timeout time.Duration) (*AgentShellResult, error) {
	bin, _, err := s.connectorAuthPrep(ctx, in)
	if err != nil {
		return nil, err
	}
	sid := s.connectorAuthSession(in.UserID)
	actor := in.UserID
	res, err := s.ExecRuntime(ctx, RuntimeExecInput{UserID: in.UserID, SessionID: &sid, Actor: &actor,
		Command: append([]string{bin}, argv...), Env: env, Timeout: timeout, Connectors: true})
	if res == nil {
		if err == nil {
			err = fmt.Errorf("沙箱没有返回执行结果")
		}
		return nil, err
	}
	return &AgentShellResult{ExitCode: res.ExitCode, TimedOut: res.TimedOut,
		Stdout: joinHeadTail(res.StdoutHead, res.StdoutTail), Stderr: joinHeadTail(res.StderrHead, res.StderrTail)}, nil
}

func randomConnectorState() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// startConnectorLogin 在后台启动登录命令（最长 ttl），输出写入工作区日志；返回登录任务。
func (s *Service) startConnectorLogin(ctx context.Context, in ConnectorAuthInput, argv, env []string, ttl time.Duration) (*connectorLoginJob, error) {
	bin, stateDir, err := s.connectorAuthPrep(ctx, in)
	if err != nil {
		return nil, err
	}
	ws, ok, err := s.assistantWorkspaceFor(ctx, in.UserID, true)
	if err != nil || !ok {
		return nil, contract.Errorf(contract.CodeUnavailable, "你的助理工作区暂时不可用，请稍后再试")
	}
	state := randomConnectorState()
	logName := "login-" + state[:12] + ".log"
	job := &connectorLoginJob{User: in.UserID, Name: in.Manifest.Name, State: state, Expires: s.d.Now().Add(ttl),
		Data: map[string]string{}, ws: ws, logRel: agentConnectorStateRel + "/" + in.Manifest.Name + "/" + logName}
	// 输出重定向到工作区日志，平台边执行边读取授权链接。
	cmd := append([]string{"/bin/sh", "-c", `"$@" >"$ZEOKEEL_LOGIN_LOG" 2>&1`, "sh", bin}, argv...)
	env = append(append([]string{}, env...), "ZEOKEEL_LOGIN_LOG="+stateDir+"/"+logName)
	jobCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ttl+30*time.Second)
	job.cancel = cancel
	s.conn.logins.put(job)
	sid := s.connectorAuthSession(in.UserID)
	actor := in.UserID
	run.Go(jobCtx, "connector-login-"+in.Manifest.Name, func(ctx context.Context) error {
		defer cancel()
		res, err := s.ExecRuntime(ctx, RuntimeExecInput{UserID: in.UserID, SessionID: &sid, Actor: &actor,
			Command: cmd, Env: env, Timeout: ttl, Connectors: true})
		job.mu.Lock()
		defer job.mu.Unlock()
		job.done, job.endedAt, job.exit = true, time.Now(), -1
		if res != nil {
			job.exit = res.ExitCode
		}
		job.execErr = err
		return nil
	}, func(name string, err error) {
		if s.d.Logger != nil {
			s.d.Logger.Warn("连接器登录异常结束", "name", name, "err", err)
		}
	})
	return job, nil
}

// waitConnectorLoginPrompt 等登录命令输出授权链接：parse 返回非空即成功；命令提前结束或超时返回已有输出。
func waitConnectorLoginPrompt(ctx context.Context, job *connectorLoginJob, parse func(out string) bool) (string, bool) {
	deadline := time.Now().Add(connectorLoginPromptIn)
	for {
		out := job.Output()
		if parse(out) {
			return out, true
		}
		if done, _, _ := job.Finished(); done {
			return job.Output(), false
		}
		if time.Now().After(deadline) {
			return out, false
		}
		select {
		case <-ctx.Done():
			return out, false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (l *connectorLogins) put(j *connectorLoginJob) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*connectorLoginJob{}
	}
	// 顺带清理早已结束的登录
	for k, x := range l.m {
		x.mu.Lock()
		stale := x.done && time.Since(x.endedAt) > connectorLoginKeep
		x.mu.Unlock()
		if stale {
			delete(l.m, k)
		}
	}
	// 同一员工同一连接器只保留最新的一次登录
	for k, x := range l.m {
		if x.User == j.User && x.Name == j.Name {
			x.cancel()
			delete(l.m, k)
		}
	}
	l.m[j.State] = j
}

// get 返回本人的登录任务（state 不属于本人或连接器不符时视为不存在）。
func (l *connectorLogins) get(user uuid.UUID, name, state string) *connectorLoginJob {
	l.mu.Lock()
	defer l.mu.Unlock()
	j := l.m[state]
	if j == nil || j.User != user || j.Name != name {
		return nil
	}
	return j
}

func (l *connectorLogins) drop(user uuid.UUID, name, state string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if j := l.m[state]; j != nil && j.User == user && j.Name == name {
		j.cancel()
		delete(l.m, state)
	}
}

// containsAny 不区分大小写地判断输出是否含有任一关键词。
func containsAny(s string, words ...string) bool {
	ls := strings.ToLower(s)
	for _, w := range words {
		if strings.Contains(ls, strings.ToLower(w)) {
			return true
		}
	}
	return false
}
