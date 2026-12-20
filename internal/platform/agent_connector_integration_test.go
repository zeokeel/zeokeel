package platform

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 助理调用命令行连接器（第 23.5.3 节，ADR-401～404）：用假 CLI（testdata/fakecli，模拟三家的输出、退出码、错误格式）
// 走 connector_run 的全部分支与平台内授权流程。不联网、不运行任何第三方程序。

type cliConnFixture struct {
	e      *testEnv
	eng    *fakeRuntimeEngine
	dir    string
	users  string
	hostEx []string // 实际在宿主上执行的命令（已映射路径）
	mu     sync.Mutex
}

// cliConnectorFiles 用 deploy/connectors 下的真实定义 + 假 CLI 组成连接器包。
func cliConnectorFiles(t *testing.T, name, bin string) map[string]string {
	t.Helper()
	src := filepath.Join("..", "..", "deploy", "connectors", name)
	out := map[string]string{}
	for _, f := range []string{"connector.yaml", "commands.yaml", "guide.md", "icon.svg"} {
		b, err := os.ReadFile(filepath.Join(src, f))
		require.NoError(t, err)
		s := string(b)
		if f == "connector.yaml" {
			s = strings.Replace(s, "version: 0.0.0-placeholder", "version: 1.0.0", 1)
		}
		out[name+"/"+f] = s
	}
	b, err := os.ReadFile(filepath.Join("testdata", "fakecli", bin))
	require.NoError(t, err)
	out[name+"/bin/"+hostArch()+"/"+bin] = string(b)
	out[name+"/LICENSE"] = "License text\n"
	out[name+"/NOTICE"] = "Notice\n"
	return out
}

func newCLIConnFixture(t *testing.T) *cliConnFixture {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("需要 /bin/sh")
	}
	e := newTestEnv(t, func(d *Deps) {
		d.EncryptSecret = func(_, p string) (string, error) { return "v1:k:n:" + p, nil }
		d.DecryptSecret = func(c string) (string, error) { return strings.TrimPrefix(c, "v1:k:n:"), nil }
	})
	return attachCLIConnectors(t, e)
}

// attachCLIConnectors 在已有测试环境上装好三个命令行连接器与假沙箱（微信确认测试复用；环境需能加解密）。
func attachCLIConnectors(t *testing.T, e *testEnv) *cliConnFixture {
	t.Helper()
	isolateConnectorTables(t, e)
	f := &cliConnFixture{e: e, eng: newRuntimeFakeEngine(), dir: filepath.Join(t.TempDir(), "connectors"), users: t.TempDir()}
	f.eng.withSettings(func(s *RuntimeSettings) { s.UsersDir = f.users })
	files := map[string]string{}
	for name, bin := range map[string]string{"lark": "lark-cli", "dingtalk": "dws", "wecom": "wecom-cli", "tencent-meeting": "tmeet"} {
		for k, v := range cliConnectorFiles(t, name, bin) {
			files[k] = v
		}
	}
	_, err := ImportConnectors(context.Background(), ConnectorImportOptions{Dir: f.dir, TarPath: writeConnectorTar(t, files)})
	require.NoError(t, err)
	e.svc.SetConnectorsDir(f.dir)
	e.svc.SetRuntimeEngine(f.eng)
	e.svc.RegisterConnectorDriver("lark", NewLarkConnectorDriver(e.svc))
	e.svc.RegisterConnectorDriver("dingtalk", NewDingTalkConnectorDriver(e.svc))
	e.svc.RegisterConnectorDriver("wecom", NewWeComConnectorDriver(e.svc))
	e.svc.RegisterConnectorDriver("tencent-meeting", NewTencentMeetingConnectorDriver(e.svc))
	// 假沙箱：在宿主上执行，把沙箱内路径（连接器挂载、员工工作区）映射回宿主路径。
	f.eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		paths, err := sandbox.Layout{RootfsDir: "/rootfs", UsersDir: f.users}.SessionPaths(req.Session)
		if err != nil {
			return nil, err
		}
		mapPath := func(s string) string {
			for _, m := range req.ReadOnlyMounts {
				s = strings.ReplaceAll(s, m.Target, m.Source)
			}
			return strings.ReplaceAll(s, agentSandboxWorkspace, paths.WorkspaceDir)
		}
		argv := make([]string, len(req.Command))
		for i, a := range req.Command {
			argv[i] = mapPath(a)
		}
		f.mu.Lock()
		f.hostEx = append(f.hostEx, strings.Join(argv, " "))
		f.mu.Unlock()
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		for _, kv := range req.Env {
			cmd.Env = append(cmd.Env, mapPath(kv))
		}
		if req.WorkDir != "" {
			cmd.Dir = mapPath(req.WorkDir)
		}
		var so, se strings.Builder
		cmd.Stdout, cmd.Stderr = &so, &se
		start := time.Now()
		rerr := cmd.Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(rerr, &ee) {
			code = ee.ExitCode()
		} else if rerr != nil {
			return nil, rerr
		}
		return &sandbox.ExecResult{ExitCode: code, StartedAt: start, EndedAt: time.Now(), Duration: time.Since(start),
			StdoutHead: []byte(so.String()), StdoutTail: []byte(so.String()), StdoutBytes: int64(so.Len()),
			StderrHead: []byte(se.String()), StderrTail: []byte(se.String()), StderrBytes: int64(se.Len())}, nil
	})
	// 默认对全员开放（ADR-493），不需要任何企业应用凭据。
	return f
}

// authorize 让员工已用自己的账号授权这些连接器（相当于在 "我的连接器" 里授权过）；企业微信同时写入假 CLI 读取的令牌。
func (f *cliConnFixture) authorize(t *testing.T, user uuid.UUID, names ...string) {
	t.Helper()
	for _, n := range names {
		require.NoError(t, f.e.svc.ConnectorAccountEvent(context.Background(), user, n, ConnectorEvent{Kind: ConnectorAuthorized, Mode: ConnectorModePersonal, Token: connectorWorkspaceMarker}))
		if ws, ok, err := f.e.svc.assistantWorkspaceDir(user); n == "wecom" && err == nil && ok {
			dir := filepath.Join(ws, ".zeokeel", "connectors", n)
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "token"), []byte("wtok-mine\n"), 0o644))
		}
	}
}

// stateHost 返回员工工作区里某连接器专用目录的宿主路径。
func (f *cliConnFixture) stateHost(t *testing.T, user uuid.UUID, name string) string {
	t.Helper()
	ws, ok, err := f.e.svc.assistantWorkspaceDir(user)
	require.NoError(t, err)
	require.True(t, ok)
	return filepath.Join(ws, ".zeokeel", "connectors", name)
}

func (f *cliConnFixture) execCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.hostEx)
}

// toolResults 返回任务的 tool_result 事件负载（按调用 ID）。
func connToolResults(t *testing.T, e *testEnv, taskID uuid.UUID) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, ev := range mustEvents(t, e, taskID) {
		if ev.Type == TaskEventToolResult {
			p := mustEventPayload(t, ev)
			out[p["callId"].(string)] = p
		}
	}
	return out
}

func connToolStarted(t *testing.T, e *testEnv, taskID uuid.UUID) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, ev := range mustEvents(t, e, taskID) {
		if ev.Type == TaskEventToolStarted {
			p := mustEventPayload(t, ev)
			out[p["callId"].(string)], _ = p["title"].(string)
		}
	}
	return out
}

// lastToolResultText 返回第 i 次模型请求里调用 ID 的 tool_result 内容。
func connToolResultText(t *testing.T, req AgentModelRequest, callID string) (string, bool) {
	t.Helper()
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Type == AgentBlockToolResult && b.ToolUseID == callID {
				return b.Content, b.IsError
			}
		}
	}
	t.Fatalf("模型请求里没有 %s 的结果", callID)
	return "", false
}

func connTask(t *testing.T, f *cliConnFixture, model *agentFakeModel) *Task {
	t.Helper()
	task, _ := agentRuntimeSetup(t, f.e, nil, model, &agentFakeInvoker{})
	f.authorize(t, task.UserID, "lark", "wecom")
	return task
}

func pollConnectorAuth(t *testing.T, e *testEnv, user uuid.UUID, name, state string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		p := e.mustInvoke(t, principal(user), "platform.connector.auth.poll", map[string]any{"name": name, "state": state})
		if p["status"] != ConnectorAuthPending || time.Now().After(deadline) {
			return p
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ---- 飞书（员工已授权）：提示与工具、读、对外、未知、屏蔽、使用说明 ----

func TestAgentConnectorRunBranches(t *testing.T) {
	f := newCLIConnFixture(t)
	e := f.e
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("g1", AgentToolConnectorGuide, `{"connector":"lark"}`),
				agentToolUseBlock("r1", AgentToolConnectorRun, `{"connector":"lark","argv":["calendar","+agenda"],"description":"查看明天的日程"}`),
				agentToolUseBlock("o1", AgentToolConnectorRun, `{"connector":"lark","argv":["im","+messages-send","--chat-id","oc_1","--text","你好"]}`),
				agentToolUseBlock("u1", AgentToolConnectorRun, `{"connector":"lark","argv":["foo","bar"]}`),
				agentToolUseBlock("b1", AgentToolConnectorRun, `{"connector":"lark","argv":["auth","logout"]}`),
				agentToolUseBlock("e1", AgentToolConnectorRun, `{"connector":"lark","argv":["im","+messages-search","--query","badarg"]}`),
				agentToolUseBlock("n1", AgentToolConnectorRun, `{"connector":"lark","argv":["im","+messages-search","--query","offline"]}`),
				agentToolUseBlock("x1", AgentToolConnectorRun, `{"connector":"nope","argv":["x"]}`),
				agentToolUseBlock("v1", AgentToolConnectorRun, `{"connector":"lark","argv":[""]}`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("明天 10 点有周会"), nil
		},
	}}
	task := connTask(t, f, model)
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskDone, res.Task.State)

	// 系统提示只有一行简介；工具：connector_run（connector_guide 已并入 load_skill，ADR-420），没有发送闸门时不下发 connector_send。
	req0 := model.request(t, 0)
	assert.Contains(t, req0.System, "【连接器】")
	assert.Contains(t, req0.System, "lark")
	assert.Contains(t, req0.System, "飞书")
	assert.NotContains(t, req0.System, "常用场景", "使用说明按需读取，不进系统提示")
	assert.Contains(t, req0.System, "交给员工自己发")
	names := map[string]bool{}
	for _, d := range req0.Tools {
		names[d.Name] = true
	}
	assert.True(t, names[AgentToolConnectorRun])
	assert.False(t, names[AgentToolConnectorGuide], "connector_guide 并入 load_skill，旧名只作兼容别名")
	assert.False(t, names[AgentToolConnectorSend])

	req1 := model.request(t, 1)
	// 使用说明（旧名 connector_guide 仍可执行，返回总览）
	txt, isErr := connToolResultText(t, req1, "g1")
	assert.False(t, isErr)
	assert.Contains(t, txt, "connector_send")
	// 读：沙箱里执行，返回 JSON；以员工本人身份，不注入任何公司凭据（ADR-493）
	txt, isErr = connToolResultText(t, req1, "r1")
	require.False(t, isErr, txt)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(txt), &out))
	data := out["data"].(map[string]any)
	assert.Equal(t, "user", data["as"])
	assert.Equal(t, false, data["has_secret"])
	assert.Contains(t, data["home"], filepath.Join(".zeokeel", "connectors", "lark"))
	// 对外：不执行，提示改用 connector_send（没有闸门时请员工自己发）
	txt, isErr = connToolResultText(t, req1, "o1")
	assert.True(t, isErr)
	assert.Contains(t, txt, "use_connector_send")
	assert.Contains(t, txt, "对外动作")
	// 表里没有 → 按对外处理（D3）
	txt, _ = connToolResultText(t, req1, "u1")
	assert.Contains(t, txt, "不在飞书的分类表里")
	assert.Contains(t, txt, "use_connector_send")
	// 屏蔽：说明原因
	txt, isErr = connToolResultText(t, req1, "b1")
	assert.True(t, isErr)
	assert.Contains(t, txt, "connector_blocked")
	assert.Contains(t, txt, "登录授权由平台统一管理")
	// 业务错误：带厂商说明，不改变连接状态
	txt, isErr = connToolResultText(t, req1, "e1")
	assert.True(t, isErr)
	assert.Contains(t, txt, "--page-size 必须是数字")
	// 连不上：对方服务连不上
	txt, isErr = connToolResultText(t, req1, "n1")
	assert.True(t, isErr)
	assert.Contains(t, txt, "暂时连不上飞书")
	// 没有这个连接器 / 参数不合法
	txt, _ = connToolResultText(t, req1, "x1")
	assert.Contains(t, txt, "connector_not_found")
	txt, _ = connToolResultText(t, req1, "v1")
	assert.Contains(t, txt, "invalid_input")

	// 只执行了 3 条命令（读、业务错误、连不上）；对外 / 未知 / 屏蔽都没有执行。
	assert.Equal(t, 3, f.execCount())
	// 连接器执行带凭据与挂载；同一工作区里普通 bash 的执行请求里没有（ADR-403）。
	var connReq *sandbox.ExecRequest
	for i := range f.eng.execs {
		if strings.HasSuffix(f.eng.execs[i].Command[0], "/lark-cli") {
			connReq = &f.eng.execs[i]
			break
		}
	}
	require.NotNil(t, connReq)
	assert.Contains(t, connReq.Env, "LARKSUITE_CLI_DEFAULT_AS=user")
	for _, kv := range connReq.Env {
		assert.NotContains(t, kv, "LARKSUITE_CLI_APP_SECRET", "不注入公司凭据（ADR-493）")
	}
	var targets []string
	for _, m := range connReq.ReadOnlyMounts {
		targets = append(targets, m.Target)
	}
	assert.Contains(t, targets, "/opt/zeokeel/connectors/lark")
	assert.Equal(t, "/opt/zeokeel/connectors/lark/bin/"+hostArch()+"/lark-cli", connReq.Command[0])

	// 时间线：业务化标题、连接器卡片信息
	titles := connToolStarted(t, e, task.ID)
	assert.Equal(t, "在飞书查看明天的日程", titles["r1"])
	assert.Equal(t, "了解飞书的用法", titles["g1"])
	assert.Equal(t, "在飞书搜索消息", titles["e1"])
	results := connToolResults(t, e, task.ID)
	c := results["o1"]["connector"].(map[string]any)
	assert.Equal(t, "outbound", c["kind"])
	assert.Equal(t, "飞书", c["title"])

	// 读到外部内容 → 任务来源追加 external_tool；使用记录写入"最近使用"。
	cur, err := e.svc.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Contains(t, cur.Source, SourceExternalTool)
	d := e.mustInvoke(t, principal(task.UserID), "platform.connector.get", map[string]any{"name": "lark"})
	var sums []string
	for _, r := range d["recent"].([]any) {
		sums = append(sums, r.(map[string]any)["summary"].(string))
	}
	assert.Contains(t, sums, "在飞书查看日程")
	assert.Contains(t, sums, "在飞书搜索消息")
}

// ---- 钉钉（个人授权）：需要连接 → 授权 → 自动继续 → 对内写自动带 --yes → 授权过期 → 重新授权卡片 ----

func TestAgentConnectorDingTalkAuthAndResume(t *testing.T) {
	f := newCLIConnFixture(t)
	e := f.e
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("c1", AgentToolConnectorRun, `{"connector":"dingtalk","argv":["todo","task","list"]}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("c2", AgentToolConnectorRun, `{"connector":"dingtalk","argv":["todo","task","done","--task-id","t1"]}`),
				agentToolUseBlock("c3", AgentToolConnectorRun, `{"connector":"dingtalk","argv":["todo","task","list","--status","__expired"]}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("做不了"), nil
		},
	}}
	task := connTask(t, f, model)
	user := task.UserID
	staff := principal(user)

	// 1. 没有连接 → 任务等员工授权（卡片：需要连接钉钉），没有执行任何命令。
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskWaitingUser, res.Task.State)
	assert.Equal(t, "connect_dingtalk", res.Task.WaitingFor.ID)
	assert.Zero(t, f.execCount())
	r := connToolResults(t, e, task.ID)["c1"]
	assert.Equal(t, "waiting_user", r["status"])
	q := r["questions"].([]any)[0].(map[string]any)
	assert.Equal(t, "connector_connect", q["kind"])
	assert.Equal(t, "dingtalk", q["connector"])
	assert.Equal(t, "钉钉", q["connectorTitle"])
	assert.Equal(t, []any{"已连接，继续", "这次不用"}, q["options"])
	assert.Equal(t, "not_connected", r["connector"].(map[string]any)["status"])
	ns := e.taskNotifications(t, user, NotifyKindAgentWaiting)
	require.Len(t, ns, 1)
	assert.Equal(t, "助理需要你授权钉钉", ns[0].Title)

	// 2. 员工授权：平台在沙箱里执行登录命令，拿到链接与用户码；员工同意后完成，任务自动继续。
	st := e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "dingtalk", "mode": "personal"})
	assert.Equal(t, "pending", st["status"])
	assert.Equal(t, "https://login.dingtalk.com/oauth2/device/verify?user_code=DTAB-5678", st["url"])
	assert.Equal(t, "DTAB-5678", st["userCode"])
	assert.NotEmpty(t, st["expiresAt"])
	p := e.mustInvoke(t, staff, "platform.connector.auth.poll", map[string]any{"name": "dingtalk", "state": st["state"]})
	assert.Equal(t, "pending", p["status"])
	stateDir := f.stateHost(t, user, "dingtalk")
	require.NoError(t, os.WriteFile(filepath.Join(stateDir, "fake-approve"), []byte("ok"), 0o644))
	p = pollConnectorAuth(t, e, user, "dingtalk", st["state"].(string))
	require.Equal(t, "done", p["status"], p)
	assert.Equal(t, "已连接", p["card"].(map[string]any)["statusText"])
	_, err = os.Stat(filepath.Join(stateDir, "keychain", "token"))
	require.NoError(t, err, "登录状态由钉钉命令行保存在员工工作区的专用目录")
	var cipher string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT token_cipher FROM platform.connector_account WHERE user_id = $1 AND connector = 'dingtalk'`, user).Scan(&cipher)
	})
	assert.Equal(t, "v1:k:n:"+connectorWorkspaceMarker, cipher, "平台只记标记，不保存令牌")
	cur, err := e.svc.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskRunning, cur.State, "授权完成后任务自动继续")

	// 3. 继续：对内写自动带上钉钉的确认参数 --yes；凭据目录指向工作区专用目录。授权过期 → 重新授权卡片。
	lease := e.svc.d.Now().Add(2 * time.Minute)
	_, _ = e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease})
	res, err = e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	req := model.request(t, 1)
	answered := false
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if strings.Contains(b.Text, `"connect_dingtalk":"已连接，继续"`) {
				answered = true
			}
		}
	}
	assert.True(t, answered, "平台以「已连接，继续」回答了等待")
	req2 := model.request(t, len(model.requests)-1)
	_ = req2
	require.Equal(t, TaskWaitingUser, res.Task.State)
	assert.Equal(t, "connect_dingtalk", res.Task.WaitingFor.ID)
	rs := connToolResults(t, e, task.ID)
	c2 := rs["c2"]
	assert.Equal(t, true, c2["ok"], c2)
	f.mu.Lock()
	var doneCmd string
	for _, c := range f.hostEx {
		if strings.Contains(c, "todo task done") {
			doneCmd = c
		}
	}
	f.mu.Unlock()
	assert.True(t, strings.HasSuffix(doneCmd, "todo task done --task-id t1 --yes"), doneCmd)
	q = rs["c3"]["questions"].([]any)[0].(map[string]any)
	assert.Equal(t, "connector_reauth", q["kind"])
	assert.Contains(t, q["text"], "钉钉的授权已过期")
	assert.Equal(t, "expired", e.mustInvoke(t, staff, "platform.connector.get", map[string]any{"name": "dingtalk"})["status"])

	// 4. 员工选「这次不用」：任务继续，助理说明做不了。
	_, err = e.svc.AnswerAgentUserQuestion(ctx, task.ID, json.RawMessage(`{"connect_dingtalk":"这次不用"}`), &user)
	require.NoError(t, err)
	_, _ = e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease})
	res, err = e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskDone, res.Task.State)
}

func TestAgentConnectorDingTalkAuthOutcomes(t *testing.T) {
	f := newCLIConnFixture(t)
	e := f.e
	user := e.seedUser(t, uniq("dws_u"))
	staff := principal(user)
	stateDir := f.stateHost(t, user, "dingtalk")

	// 拒绝
	st := e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "dingtalk"})
	require.NoError(t, os.WriteFile(filepath.Join(stateDir, "fake-approve"), []byte("deny"), 0o644))
	p := pollConnectorAuth(t, e, user, "dingtalk", st["state"].(string))
	assert.Equal(t, "denied", p["status"])
	assert.Contains(t, p["message"], "拒绝")
	require.NoError(t, os.Remove(filepath.Join(stateDir, "fake-approve")))
	// 过期
	st = e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "dingtalk"})
	require.NoError(t, os.WriteFile(filepath.Join(stateDir, "fake-approve"), []byte("expire"), 0o644))
	p = pollConnectorAuth(t, e, user, "dingtalk", st["state"].(string))
	assert.Equal(t, "expired", p["status"])
	// 取消后再查：已结束
	require.NoError(t, os.Remove(filepath.Join(stateDir, "fake-approve")))
	st = e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "dingtalk"})
	e.mustInvoke(t, staff, "platform.connector.auth.cancel", map[string]any{"name": "dingtalk", "state": st["state"]})
	p = e.mustInvoke(t, staff, "platform.connector.auth.poll", map[string]any{"name": "dingtalk", "state": st["state"]})
	assert.Equal(t, "expired", p["status"])
	// 别人的 state 查不到
	other := e.seedUser(t, uniq("dws_o"))
	st = e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "dingtalk"})
	p = e.mustInvoke(t, principal(other), "platform.connector.auth.poll", map[string]any{"name": "dingtalk", "state": st["state"]})
	assert.Equal(t, "expired", p["status"])
	e.mustInvoke(t, staff, "platform.connector.auth.cancel", map[string]any{"name": "dingtalk", "state": st["state"]})

	// 组织没有开通命令行访问 → 业务化说明 + 员工可以一键通知管理员（站内通知，链接到连接器目录）。
	require.NoError(t, os.WriteFile(filepath.Join(stateDir, "fake-org"), []byte("disabled"), 0o644))
	_, err := e.invoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "dingtalk"})
	require.Error(t, err)
	ce := contract.AsError(err)
	assert.Equal(t, ConnectorReasonOrgDisabled, ce.Details["reason"])
	assert.Contains(t, ce.Message, "需要钉钉管理员开通")
	assert.NotContains(t, ce.Message, "CLI", "员工侧不出现技术词")
	out := e.mustInvoke(t, staff, "platform.connector.auth.notify_admin", map[string]any{"name": "dingtalk"})
	assert.Equal(t, true, out["sent"])
	var title, link string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT title, link::text FROM platform.notification WHERE user_id = $1 ORDER BY created_at DESC LIMIT 1`, e.admin.UserID).Scan(&title, &link)
	})
	assert.Contains(t, title, "钉钉")
	assert.Contains(t, title, "开通")
	var body string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT body FROM platform.notification WHERE user_id = $1 ORDER BY created_at DESC LIMIT 1`, e.admin.UserID).Scan(&body)
	})
	assert.Contains(t, body, "CLI 访问管理", "管理员通知里给出开关位置")
	assert.JSONEq(t, `{"page":"admin_connectors"}`, link)
	// 同一员工短时间内重复通知不重复发
	out = e.mustInvoke(t, staff, "platform.connector.auth.notify_admin", map[string]any{"name": "dingtalk"})
	assert.Equal(t, false, out["sent"])
}

// ---- 飞书个人授权：设备码（--no-wait 拿链接，后台 --device-code 等结果），HOME 指向工作区专用目录 ----

func TestAgentConnectorLarkPersonalAuth(t *testing.T) {
	f := newCLIConnFixture(t)
	e := f.e
	ctx := context.Background()
	user := e.seedUser(t, uniq("lark_u"))
	staff := principal(user)
	assert.Equal(t, "not_connected", e.mustInvoke(t, staff, "platform.connector.get", map[string]any{"name": "lark"})["status"], "不需要管理员配置，员工直接授权")

	// 第一步：还没关联应用 → 打开飞书的应用设置页面（员工新建或选择自己的应用）
	st := e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "lark"})
	assert.Equal(t, "link_app", st["step"])
	assert.Equal(t, "link", st["kind"])
	assert.Equal(t, "https://open.feishu.cn/page/cli?code=CFG-1", st["url"])
	assert.Equal(t, "pending", e.mustInvoke(t, staff, "platform.connector.auth.poll", map[string]any{"name": "lark", "state": st["state"]})["status"])
	require.NoError(t, os.WriteFile(filepath.Join(f.stateHost(t, user, "lark"), "fake-config"), []byte("ok"), 0o644))
	p := pollConnectorAuthStep(t, e, user, "lark", st["state"].(string))
	require.Equal(t, "pending", p["status"], p)
	next := p["next"].(map[string]any)
	assert.Equal(t, "sign_in", next["step"])
	assert.Equal(t, "https://accounts.feishu.cn/oauth/v1/device/verify?user_code=LKAB-1234", next["url"])

	// 第二步：登录授权
	require.NoError(t, os.WriteFile(filepath.Join(f.stateHost(t, user, "lark"), "fake-approve"), []byte("ok"), 0o644))
	p = pollConnectorAuth(t, e, user, "lark", next["state"].(string))
	require.Equal(t, "done", p["status"], p)
	assert.Equal(t, "personal", p["card"].(map[string]any)["mode"])
	ex, err := e.svc.ConnectorExec(ctx, user, uuid.Nil, "lark")
	require.NoError(t, err)
	assert.Contains(t, ex.Env, "LARKSUITE_CLI_DEFAULT_AS=user")
	assert.Contains(t, ex.Env, "HOME="+agentSandboxWorkspace+"/.zeokeel/connectors/lark")
	for _, kv := range ex.Env {
		assert.NotContains(t, kv, "APP_SECRET", "不注入公司凭据")
	}
	// 执行时飞书报授权失效（退出码 3）→ 账号转"需要重新授权"
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("k1", AgentToolConnectorRun, `{"connector":"lark","argv":["im","+messages-search","--query","expired"]}`)), nil
		},
	}}
	f.e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{}})
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	lease := e.svc.d.Now().Add(2 * time.Minute)
	_, err = e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease})
	require.NoError(t, err)
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskWaitingUser, res.Task.State)
	assert.Equal(t, "expired", e.mustInvoke(t, staff, "platform.connector.get", map[string]any{"name": "lark"})["status"])
	// 再授权：应用已关联，直接登录（过期场景：员工没处理，链接过期）
	require.NoError(t, os.Remove(filepath.Join(f.stateHost(t, user, "lark"), "fake-approve")))
	st = e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "lark"})
	assert.Equal(t, "sign_in", st["step"])
	require.NoError(t, os.WriteFile(filepath.Join(f.stateHost(t, user, "lark"), "fake-approve"), []byte("expire"), 0o644))
	assert.Equal(t, "expired", pollConnectorAuth(t, e, user, "lark", st["state"].(string))["status"])
}

// pollConnectorAuthStep 轮询到授权结束或进入下一步（返回带 next 的 pending）。
func pollConnectorAuthStep(t *testing.T, e *testEnv, user uuid.UUID, name, state string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		p := e.mustInvoke(t, principal(user), "platform.connector.auth.poll", map[string]any{"name": name, "state": state})
		if p["status"] != ConnectorAuthPending || p["next"] != nil || time.Now().After(deadline) {
			return p
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ---- 企业微信：员工自己扫码授权（ADR-493）；授权失效（853004）→ 需要重新授权 ----

func TestAgentConnectorWeCom(t *testing.T) {
	f := newCLIConnFixture(t)
	e := f.e
	ctx := context.Background()
	user := e.seedUser(t, uniq("wecom_u"))
	staff := principal(user)
	assert.Equal(t, "not_connected", e.mustInvoke(t, staff, "platform.connector.get", map[string]any{"name": "wecom"})["status"])
	_, err := e.svc.ConnectorExec(ctx, user, uuid.Nil, "wecom")
	assert.Equal(t, ConnectorReasonNotConnected, connReason(err))

	st := e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "wecom"})
	assert.Equal(t, "qrcode", st["kind"])
	assert.Equal(t, "https://work.weixin.qq.com/ai/qc/scan?code=WC-1", st["url"])
	require.NoError(t, os.WriteFile(filepath.Join(f.stateHost(t, user, "wecom"), "fake-approve"), []byte("ok"), 0o644))
	p := pollConnectorAuth(t, e, user, "wecom", st["state"].(string))
	require.Equal(t, "done", p["status"], p)
	ex, err := e.svc.ConnectorExec(ctx, user, uuid.Nil, "wecom")
	require.NoError(t, err)
	assert.Contains(t, ex.Env, "WECOM_CLI_CONFIG_DIR="+agentSandboxWorkspace+"/.zeokeel/connectors/wecom")
	for _, kv := range ex.Env {
		assert.NotContains(t, kv, "ACCESS_TOKEN", "不注入公司凭据")
	}

	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("w1", AgentToolConnectorRun, `{"connector":"wecom","argv":["message","aibot","sessions","list"]}`),
				agentToolUseBlock("w4", AgentToolConnectorRun, `{"connector":"wecom","argv":["mail","search","--query","__offline"]}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好了"), nil
		},
	}}
	f.e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{}})
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	lease := e.svc.d.Now().Add(2 * time.Minute)
	_, err = e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease})
	require.NoError(t, err)
	_, err = e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	txt, isErr := connToolResultText(t, model.request(t, 1), "w1")
	require.False(t, isErr, txt)
	assert.Contains(t, txt, `"token":"wtok-mine"`, "用员工自己扫码得到的授权")
	txt, isErr = connToolResultText(t, model.request(t, 1), "w4")
	assert.True(t, isErr)
	assert.Contains(t, txt, "暂时连不上企业微信")
	// 授权失效（853004）→ 需要重新授权
	v := NewWeComConnectorDriver(e.svc).ClassifyResult(ConnectorModePersonal, 1, `{"error":{"type":"AuthError","code":853004,"message":"token expired"}}`, "")
	assert.Equal(t, ConnectorRunExpired, v.Status)
}

// 腾讯会议 tmeet（ADR-498）：员工在授权页登录确认；凭据保存在员工工作区的专用目录；身份过期转 "需要重新授权"。
func TestAgentConnectorTencentMeeting(t *testing.T) {
	f := newCLIConnFixture(t)
	e := f.e
	ctx := context.Background()
	user := e.seedUser(t, uniq("tmeet_u"))
	staff := principal(user)
	assert.Equal(t, "not_connected", e.mustInvoke(t, staff, "platform.connector.get", map[string]any{"name": "tencent-meeting"})["status"])

	st := e.mustInvoke(t, staff, "platform.connector.auth.start", map[string]any{"name": "tencent-meeting"})
	assert.Equal(t, "device", st["kind"])
	assert.Equal(t, "https://meeting.tencent.com/cli/authorize?code=TM-1", st["url"])
	require.NoError(t, os.WriteFile(filepath.Join(f.stateHost(t, user, "tencent-meeting"), "fake-approve"), []byte("ok"), 0o644))
	p := pollConnectorAuth(t, e, user, "tencent-meeting", st["state"].(string))
	require.Equal(t, "done", p["status"], p)

	ex, err := e.svc.ConnectorExec(ctx, user, uuid.Nil, "tencent-meeting")
	require.NoError(t, err)
	dir := agentSandboxWorkspace + "/.zeokeel/connectors/tencent-meeting"
	assert.Contains(t, ex.Env, "TMEET_CLI_CONFIG_DIR="+dir)
	assert.Contains(t, ex.Env, "HOME="+dir)

	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("m1", AgentToolConnectorRun, `{"connector":"tencent-meeting","argv":["meeting","list"]}`),
				agentToolUseBlock("m2", AgentToolConnectorRun, `{"connector":"tencent-meeting","argv":["auth","logout"]}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好了"), nil
		},
	}}
	f.e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: &agentFakeCatalog{}})
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)
	lease := e.svc.d.Now().Add(2 * time.Minute)
	_, err = e.svc.TransitionTask(ctx, TransitionTaskInput{TaskID: task.ID, To: TaskRunning, Trigger: TriggerClaim, LeaseUntil: &lease})
	require.NoError(t, err)
	_, err = e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	txt, isErr := connToolResultText(t, model.request(t, 1), "m1")
	require.False(t, isErr, txt)
	assert.Contains(t, txt, `"token":"tm-mine"`, "用员工自己登录得到的凭据")
	txt, isErr = connToolResultText(t, model.request(t, 1), "m2")
	assert.True(t, isErr, "登录授权由平台统一管理")
	assert.Contains(t, txt, "连接器")

	d := NewTencentMeetingConnectorDriver(e.svc)
	assert.Equal(t, ConnectorRunExpired, d.ClassifyResult(ConnectorModePersonal, 1, "", `{"error":{"message":"user identity expired, please login again"}}`).Status)
	assert.Equal(t, ConnectorRunExpired, d.ClassifyResult(ConnectorModePersonal, 1, "", `user config is empty`).Status)
	assert.Equal(t, ConnectorRunUnreachable, d.ClassifyResult(ConnectorModePersonal, 1, "", `dial tcp: network is unreachable`).Status)
	assert.Equal(t, ConnectorRunOK, d.ClassifyResult(ConnectorModePersonal, 0, `{"meetings":[]}`, "").Status)
}

// ---- 微信里的任务：不能完成第三方授权，不等待，只提示 ----

func TestAgentConnectorWechatTaskNoWait(t *testing.T) {
	f := newCLIConnFixture(t)
	e := f.e
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("m1", AgentToolConnectorRun, `{"connector":"dingtalk","argv":["todo","task","list"]}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("请先到平台授权钉钉"), nil
		},
	}}
	task := connTask(t, f, model)
	now := time.Now()
	e.exec(t, `INSERT INTO platform.agent_wechat_binding (id, user_id, status, conversation_id, created_at, updated_at) VALUES ($1, $2, 'active', $3, $4, $4)`,
		uuid.Must(uuid.NewV7()), task.UserID, task.ConversationID, now)
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskDone, res.Task.State)
	txt, isErr := connToolResultText(t, model.request(t, 1), "m1")
	assert.True(t, isErr)
	assert.Contains(t, txt, "微信里不能完成钉钉授权")
	r := connToolResults(t, e, task.ID)["m1"]
	assert.Equal(t, true, r["connector"].(map[string]any)["wechat"])
	assert.Nil(t, r["questions"])
}

// ---- 运行时未启用：不下发连接器工具 ----

func TestAgentConnectorToolsHiddenWithoutRuntime(t *testing.T) {
	f := newCLIConnFixture(t)
	f.eng.setEnabled(false, "未启用")
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好"), nil
		},
	}}
	task := connTask(t, f, model)
	_, err := f.e.svc.RunTask(context.Background(), task.ID)
	require.NoError(t, err)
	req := model.request(t, 0)
	assert.NotContains(t, req.System, "【连接器】")
	for _, d := range req.Tools {
		assert.NotEqual(t, AgentToolConnectorRun, d.Name)
	}
}
