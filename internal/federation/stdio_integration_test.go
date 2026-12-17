package federation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func newStdioFixture(t *testing.T) (*fixture, *fakeStdioHost) {
	t.Helper()
	f := newFixture(t)
	h := newFakeStdioHost(t)
	f.svc.SetStdioHost(h)
	return f, h
}

// waitInstalled 轮询列表直到连接不再是"安装中"，返回该连接的视图。
func waitInstalled(t *testing.T, f *fixture, p *contract.Principal, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		l := f.mustCall(p, "platform.federation.mine.list", `{}`)
		for _, s := range l["servers"].([]any) {
			m := s.(map[string]any)
			if m["id"] != id {
				continue
			}
			st := m["stdio"].(map[string]any)
			if st["installState"] != "installing" {
				return m
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("30 秒内没有安装完")
	return nil
}

func callStdio(t *testing.T, f *fixture, user uuid.UUID, id, tool, args string) (*PersonalCallOutput, error) {
	t.Helper()
	return f.svc.CallPersonal(context.Background(), PersonalCallMeta{UserID: user, ClientID: "agent:t", RequestID: "r"},
		uuid.MustParse(id), tool, json.RawMessage(args))
}

// 识别：命令行与配置片段；片段里的环境变量回给界面；网络地址的片段提示改用网络地址方式。
func TestStdioParseCapability(t *testing.T) {
	f, _ := newStdioFixture(t)
	alice := f.user()
	r := f.mustCall(alice, "platform.federation.mine.stdio.parse", `{"input":"npx -y @modelcontextprotocol/server-filesystem /mnt/workspace"}`)
	if r["kind"] != StdioKindNPM || r["package"] != "@modelcontextprotocol/server-filesystem" || r["needsInstall"] != true ||
		r["installDir"] != "/mnt/workspace/.zeokeel/mcp/<短名>" {
		t.Fatalf("npx 识别：%v", r)
	}
	r = f.mustCall(alice, "platform.federation.mine.stdio.parse",
		`{"input":"{\"mcpServers\":{\"gh\":{\"command\":\"npx\",\"args\":[\"-y\",\"@acme/gh\"],\"env\":{\"GH_TOKEN\":\"x\"}},\"t\":{\"command\":\"uvx\",\"args\":[\"mcp-server-time\"]}}}"}`)
	if r["title"] != "gh" || r["env"].(map[string]any)["GH_TOKEN"] != "x" || len(r["choices"].([]any)) != 2 {
		t.Fatalf("片段识别：%v", r)
	}
	r = f.mustCall(alice, "platform.federation.mine.stdio.parse", `{"input":"my-mcp --stdio"}`)
	if r["kind"] != StdioKindCommand || r["needsInstall"] != false {
		t.Fatalf("普通命令：%v", r)
	}
	if _, err := f.call(alice, "platform.federation.mine.stdio.parse", `{"input":"npx -y"}`); codeOf(err) != contract.CodeInvalidInput {
		t.Fatalf("没有包名应 invalid_input：%v", err)
	}
}

// 安装一次 → 读工具 → 调用（员工自己的环境变量）→ 沙箱回收 → 再调用自动重启（登录状态还在）→ 崩溃重启 → 超时。
func TestStdioMCPEndToEnd(t *testing.T) {
	f, h := newStdioFixture(t)
	old := stdioSecond
	stdioSecond = 200 * time.Millisecond
	t.Cleanup(func() { stdioSecond = old })
	alice, bob := f.user(), f.user()

	added := f.mustCall(alice, "platform.federation.mine.stdio.add",
		`{"title":"演示","input":"npx -y @acme/demo --root /mnt/workspace","env":{"DEMO_TOKEN":"secret-123"},"timeoutSec":5}`)
	id := added["id"].(string)
	st := added["stdio"].(map[string]any)
	if added["transport"] != "stdio" || st["installState"] != "installing" || st["kind"] != StdioKindNPM ||
		st["commandLine"] != "npx -y @acme/demo --root /mnt/workspace" {
		t.Fatalf("添加结果：%v", added)
	}
	if names := st["envNames"].([]any); len(names) != 1 || names[0] != "DEMO_TOKEN" {
		t.Fatalf("只回环境变量名称：%v", st["envNames"])
	}
	raw, _ := json.Marshal(added)
	if strings.Contains(string(raw), "secret-123") {
		t.Fatalf("输出不得回显环境变量的值：%s", raw)
	}
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		var cipher string
		if err := tx.QueryRow(ctx, `SELECT stdio_env FROM platform.fed_personal_server WHERE id = $1`, id).Scan(&cipher); err != nil {
			return err
		}
		if strings.Contains(cipher, "secret-123") || !strings.HasPrefix(cipher, "enc:") {
			t.Fatalf("环境变量应加密保存：%q", cipher)
		}
		return nil
	})

	v := waitInstalled(t, f, alice, id)
	st = v["stdio"].(map[string]any)
	if st["installState"] != "ready" || v["toolCount"].(float64) != 9 || v["lastError"] != nil || st["installedAt"] == nil {
		t.Fatalf("安装后应读到 9 个工具：%v", v)
	}
	if st["running"] != true || st["lastStartedAt"] == nil {
		t.Fatalf("读工具时已启动过一次：%v", st)
	}
	if h.startCount() != 1 {
		t.Fatalf("安装后启动一次读工具，得到 %d", h.startCount())
	}

	// 运行时工具
	tools, err := f.svc.PersonalToolsFor(context.Background(), alice.UserID, uuid.Must(uuid.NewV7()))
	if err != nil || len(tools) != 9 || !tools[0].Stdio {
		t.Fatalf("运行时工具：%v %v", tools, err)
	}

	// 调用：同一个进程（不重复启动），用员工自己的环境变量
	out, err := callStdio(t, f, alice.UserID, id, "env", `{"name":"DEMO_TOKEN"}`)
	if err != nil || out.Content != "secret-123" {
		t.Fatalf("环境变量：%+v %v", out, err)
	}
	pid1, _ := callStdio(t, f, alice.UserID, id, "pid", `{}`)
	if h.startCount() != 1 {
		t.Fatalf("进程在运行时应复用，得到 %d 次启动", h.startCount())
	}
	if _, err := callStdio(t, f, bob.UserID, id, "echo", `{"text":"x"}`); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("别人不能调用：%v", err)
	}

	// 登录状态写在工作区（HOME）
	if out, err := callStdio(t, f, alice.UserID, id, "login", `{"user":"alice@corp"}`); err != nil || out.IsError {
		t.Fatalf("登录：%+v %v", out, err)
	}
	// 沙箱回收：进程关闭；下次调用自动重启，登录状态还在
	h.reclaim(uuid.MustParse(id))
	time.Sleep(100 * time.Millisecond)
	l := f.mustCall(alice, "platform.federation.mine.list", `{}`)
	st = l["servers"].([]any)[0].(map[string]any)["stdio"].(map[string]any)
	if st["running"] != false || !strings.Contains(fmt.Sprint(st["lastExit"]), "回收") {
		t.Fatalf("回收后状态：%v", st)
	}
	out, err = callStdio(t, f, alice.UserID, id, "whoami", `{}`)
	if err != nil || out.Content != "alice@corp" {
		t.Fatalf("重启后登录状态应还在：%+v %v", out, err)
	}
	pid2, _ := callStdio(t, f, alice.UserID, id, "pid", `{}`)
	if pid1.Content == pid2.Content || h.startCount() != 2 {
		t.Fatalf("应重新启动过：%s %s starts=%d", pid1.Content, pid2.Content, h.startCount())
	}

	// 只读工具崩溃：自动重启一次并重试，成功
	out, err = callStdio(t, f, alice.UserID, id, "crash_once", `{}`)
	if err != nil || out.Content != "recovered" {
		t.Fatalf("只读工具崩溃后应自动重启并重试：%+v %v", out, err)
	}
	// 有副作用的工具崩溃：自动重启，但不重试（可能已经做了一半）
	_, err = callStdio(t, f, alice.UserID, id, "crash_write", `{}`)
	if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeUnavailable || !strings.Contains(ce.Message, "可能没有完成") {
		t.Fatalf("有副作用的工具崩溃：%v", err)
	}
	// 一直崩溃：重启一次仍失败 → 业务化错误
	_, err = callStdio(t, f, alice.UserID, id, "always_crash", `{}`)
	if ce := contract.AsError(err); ce == nil || !strings.Contains(ce.Message, "重启") || strings.Contains(ce.Message, "EOF") {
		t.Fatalf("一直崩溃：%v", err)
	}
	// 超时：每次调用单独计时（连接设置 5 秒 × 测试缩放 = 1 秒），进程保留，下次调用照常
	start := time.Now()
	_, err = callStdio(t, f, alice.UserID, id, "sleep", `{"seconds":"1.4"}`)
	if ce := contract.AsError(err); ce == nil || !strings.Contains(ce.Message, "没有响应") {
		t.Fatalf("超时：%v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("超时应按连接设置的时限结束，用了 %s", d)
	}
	if out, err := callStdio(t, f, alice.UserID, id, "echo", `{"text":"still"}`); err != nil || out.Content != "still" {
		t.Fatalf("超时后照常可用：%+v %v", out, err)
	}

	// 最近日志：只给本人看
	logs := f.mustCall(alice, "platform.federation.mine.stdio.logs", fmt.Sprintf(`{"id":%q}`, id))
	if !strings.Contains(fmt.Sprint(logs["installLog"]), "$ npm install") || !strings.Contains(fmt.Sprint(logs["runLog"]), "fake mcp started") {
		t.Fatalf("日志：%v", logs)
	}
	if _, err := f.call(bob, "platform.federation.mine.stdio.logs", fmt.Sprintf(`{"id":%q}`, id)); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("别人看不到日志：%v", err)
	}
	if _, err := f.call(bob, "platform.federation.mine.stdio.reinstall", fmt.Sprintf(`{"id":%q}`, id)); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("别人不能重新安装：%v", err)
	}

	// 修改环境变量：不重装，只重启进程；新值生效
	f.mustCall(alice, "platform.federation.mine.stdio.update", fmt.Sprintf(`{"id":%q,"env":{"DEMO_TOKEN":"secret-456"}}`, id))
	if out, _ := callStdio(t, f, alice.UserID, id, "env", `{"name":"DEMO_TOKEN"}`); out == nil || out.Content != "secret-456" {
		t.Fatalf("改环境变量后应生效：%+v", out)
	}
	// 停用：进程停掉
	f.mustCall(alice, "platform.federation.mine.update", fmt.Sprintf(`{"id":%q,"enabled":false}`, id))
	if h.State(uuid.MustParse(id)).Running {
		t.Fatal("停用后进程应停止")
	}
	// 删除：清理安装目录
	f.mustCall(alice, "platform.federation.mine.delete", fmt.Sprintf(`{"id":%q}`, id))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		n := len(h.cleanups)
		h.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.mu.Lock()
	cleanups := append([]string(nil), h.cleanups...)
	h.mu.Unlock()
	if len(cleanups) != 1 || cleanups[0] != "/mnt/workspace/.zeokeel/mcp/"+fmt.Sprint(v["toolPrefix"])[5:len(fmt.Sprint(v["toolPrefix"]))-2] {
		t.Fatalf("删除应清理安装目录：%v", cleanups)
	}
}

// 安装失败、启动失败：业务化原因 + 日志；修好后重新安装成功。管理员没开沙箱时不能添加。
func TestStdioMCPFailures(t *testing.T) {
	f, h := newStdioFixture(t)
	alice := f.user()

	a := f.mustCall(alice, "platform.federation.mine.stdio.add", `{"title":"坏包","input":"npx -y @acme/notfound"}`)
	id := a["id"].(string)
	v := waitInstalled(t, f, alice, id)
	if v["stdio"].(map[string]any)["installState"] != "failed" || !strings.Contains(fmt.Sprint(v["lastError"]), "找不到这个包") {
		t.Fatalf("包不存在：%v", v)
	}
	logs := f.mustCall(alice, "platform.federation.mine.stdio.logs", fmt.Sprintf(`{"id":%q}`, id))
	if !strings.Contains(fmt.Sprint(logs["installLog"]), "404 Not Found") {
		t.Fatalf("安装日志：%v", logs)
	}
	if _, err := callStdio(t, f, alice.UserID, id, "echo", `{}`); err == nil || !strings.Contains(contract.AsError(err).Message, "安装") {
		t.Fatalf("没装好时调用应提示安装问题：%v", err)
	}
	// 改成正确的包：重新安装
	f.mustCall(alice, "platform.federation.mine.stdio.update", fmt.Sprintf(`{"id":%q,"input":"npx -y @acme/good"}`, id))
	v = waitInstalled(t, f, alice, id)
	if v["stdio"].(map[string]any)["installState"] != "ready" || v["toolCount"].(float64) != 9 {
		t.Fatalf("修好后应安装成功：%v", v)
	}
	// 重新安装按钮
	r := f.mustCall(alice, "platform.federation.mine.stdio.reinstall", fmt.Sprintf(`{"id":%q}`, id))
	if r["stdio"].(map[string]any)["installState"] != "installing" {
		t.Fatalf("重新安装：%v", r)
	}
	waitInstalled(t, f, alice, id)

	// 启动失败（缺少环境变量）：给出 stderr 里的原因
	b := f.mustCall(alice, "platform.federation.mine.stdio.add", `{"title":"起不来","input":"my-mcp","env":{"FAKEMCP_FAIL_START":"1"}}`)
	v = waitInstalled(t, f, alice, b["id"].(string))
	if v["stdio"].(map[string]any)["installState"] != "failed" || !strings.Contains(fmt.Sprint(v["lastError"]), "缺少 FAKE_API_KEY") {
		t.Fatalf("启动失败：%v", v)
	}
	// 沙箱里没有这个命令
	c := f.mustCall(alice, "platform.federation.mine.stdio.add", `{"title":"没装","input":"pnpm-mcp serve"}`)
	v = waitInstalled(t, f, alice, c["id"].(string))
	if !strings.Contains(fmt.Sprint(v["lastError"]), "pnpm-mcp") {
		t.Fatalf("找不到命令：%v", v)
	}

	// 管理员没开沙箱：不能添加
	h.available = false
	if _, err := f.call(alice, "platform.federation.mine.stdio.add", `{"title":"x","input":"my-mcp"}`); codeOf(err) != contract.CodeUnavailable {
		t.Fatalf("没开沙箱时应 unavailable：%v", err)
	}
}

// 启动失败（不是安装失败）的连接：关掉再打开开关、点"重新启动"、助理下次调用时都要重新尝试启动，不需要重新安装（r7 复查 N1）。
func TestStdioStartFailureRetries(t *testing.T) {
	f, h := newStdioFixture(t)
	alice := f.user()
	state := func(v map[string]any) string { return fmt.Sprint(v["stdio"].(map[string]any)["installState"]) }

	h.setOpenErr(contract.Errorf(contract.CodeInternal, "沙箱执行失败"))
	a := f.mustCall(alice, "platform.federation.mine.stdio.add", `{"title":"小贴士","input":"my-mcp"}`)
	id := a["id"].(string)
	if v := waitInstalled(t, f, alice, id); state(v) != "failed" {
		t.Fatalf("电脑环境起不来时应启动失败：%v", v)
	}
	installs := h.installs

	// 1. 关掉再打开开关：重新尝试启动
	h.setOpenErr(nil)
	f.mustCall(alice, "platform.federation.mine.update", fmt.Sprintf(`{"id":%q,"enabled":false}`, id))
	r := f.mustCall(alice, "platform.federation.mine.update", fmt.Sprintf(`{"id":%q,"enabled":true}`, id))
	if state(r) != "installing" {
		t.Fatalf("重新打开开关应开始重新启动：%v", r)
	}
	if v := waitInstalled(t, f, alice, id); state(v) != "ready" || v["toolCount"].(float64) != 9 || v["lastError"] != nil {
		t.Fatalf("重新打开开关后应启动成功：%v", v)
	}

	// 2. "重新启动"按钮
	h.setOpenErr(contract.Errorf(contract.CodeInternal, "沙箱执行失败"))
	f.mustCall(alice, "platform.federation.mine.stdio.restart", fmt.Sprintf(`{"id":%q}`, id))
	if v := waitInstalled(t, f, alice, id); state(v) != "failed" {
		t.Fatalf("起不来时重新启动仍失败：%v", v)
	}
	h.setOpenErr(nil)
	r = f.mustCall(alice, "platform.federation.mine.stdio.restart", fmt.Sprintf(`{"id":%q}`, id))
	if state(r) != "installing" {
		t.Fatalf("重新启动：%v", r)
	}
	if v := waitInstalled(t, f, alice, id); state(v) != "ready" {
		t.Fatalf("重新启动后应可用：%v", v)
	}

	// 3. 助理下次调用：先重新启动，再调用
	h.setOpenErr(contract.Errorf(contract.CodeInternal, "沙箱执行失败"))
	f.mustCall(alice, "platform.federation.mine.stdio.restart", fmt.Sprintf(`{"id":%q}`, id))
	waitInstalled(t, f, alice, id)
	h.setOpenErr(nil)
	out, err := callStdio(t, f, alice.UserID, id, "echo", `{"text":"hi"}`)
	if err != nil || out == nil {
		t.Fatalf("启动失败后的下一次调用应重新启动并成功：%v", err)
	}
	if v := waitInstalled(t, f, alice, id); state(v) != "ready" {
		t.Fatalf("调用成功后状态应恢复为可用：%v", v)
	}
	if h.installs != installs {
		t.Fatalf("重新启动不应重新安装：%d → %d", installs, h.installs)
	}

	// 安装失败的连接：重新启动不适用，提示去重新安装
	b := f.mustCall(alice, "platform.federation.mine.stdio.add", `{"title":"坏包","input":"npx -y @acme/notfound"}`)
	waitInstalled(t, f, alice, b["id"].(string))
	_, err = f.call(alice, "platform.federation.mine.stdio.restart", fmt.Sprintf(`{"id":%q}`, b["id"]))
	if err == nil || !strings.Contains(contract.AsError(err).Message, "重新安装") {
		t.Fatalf("安装失败的连接应提示重新安装：%v", err)
	}
}
