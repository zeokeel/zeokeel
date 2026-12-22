package platform

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 随连接器提供的技能（第 23.5.3.2 节，ADR-419、420）：注入条件、渐进式加载、connector_guide 并入 load_skill、
// 卡片与目录里的技能、员工 / 管理员查看技能全文。

// addConnectorFixtureSkills 把 deploy/connectors/<名称>/skills 复制进已导入的当前版本（与真实包相同的内容）。
// addConnectorFixtureSkills 给三个连接器装上"官方格式"的技能（testdata，模仿官方原文，含与平台冲突的写法）
// 与平台附加说明（deploy 里的真实 platform-overlay.md）。
func addConnectorFixtureSkills(t *testing.T, f *cliConnFixture) {
	t.Helper()
	for _, n := range []string{"lark", "dingtalk", "wecom", "tencent-meeting"} {
		src := filepath.Join("testdata", "connector-official-skills", n)
		dst := filepath.Join(f.dir, n, "1.0.0")
		require.NoError(t, os.CopyFS(dst, os.DirFS(src)))
		b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "connectors", n, "platform-overlay.md"))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dst, "platform-overlay.md"), b, 0o644))
	}
}

func cardByName(items []any, name string) map[string]any {
	for _, it := range items {
		if m := it.(map[string]any); m["name"] == name {
			return m
		}
	}
	return nil
}

func skillKeys(v any) []string {
	var out []string
	arr, _ := v.([]any)
	for _, it := range arr {
		out = append(out, it.(map[string]any)["key"].(string))
	}
	return out
}

func TestAgentConnectorSkillsInjection(t *testing.T) {
	f := newCLIConnFixture(t)
	addConnectorFixtureSkills(t, f)
	e := f.e
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("s1", AgentToolLoadSkill, `{"name":"lark/overview"}`),
				agentToolUseBlock("s2", AgentToolLoadSkill, `{"name":"lark/im"}`),
				agentToolUseBlock("s3", AgentToolLoadSkill, `{"name":"dingtalk/chat"}`),
				agentToolUseBlock("s4", AgentToolLoadSkill, `{"name":"wecom/message"}`),
				agentToolUseBlock("s5", AgentToolLoadSkill, `{"name":"lark/nope"}`),
				agentToolUseBlock("g1", AgentToolConnectorGuide, `{"connector":"lark"}`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好的"), nil
		},
	}}
	task := connTask(t, f, model)
	e.mustInvoke(t, e.admin, "platform.connector.options.set", map[string]any{"name": "wecom", "enabled": false})
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskDone, res.Task.State)

	// 系统提示：飞书可用 → 每个技能一行；钉钉未授权、企业微信被管理员关闭 → 不注入技能
	req0 := model.request(t, 0)
	assert.Contains(t, req0.System, "【连接器技能】")
	assert.Contains(t, req0.System, "lark/overview：飞书使用总览")
	assert.Contains(t, req0.System, "lark/im：")
	assert.Contains(t, req0.System, "lark/calendar：")
	assert.NotContains(t, req0.System, "dingtalk/chat", "钉钉还没授权，不注入技能")
	assert.NotContains(t, req0.System, "wecom/message", "企业微信被管理员关闭，不注入技能")
	assert.NotContains(t, req0.System, "connector_send 整批提交，员工确认一次后由平台发送。\n- connector_guide", "")
	assert.Contains(t, req0.System, "load_skill(<连接器>/overview)")
	assert.NotContains(t, req0.System, "# 飞书消息", "技能全文按需加载，不进系统提示")
	for _, d := range req0.Tools {
		assert.NotEqual(t, AgentToolConnectorGuide, d.Name, "connector_guide 并入 load_skill，不再下发")
	}

	req1 := model.request(t, 1)
	txt, isErr := connToolResultText(t, req1, "s1")
	require.False(t, isErr, txt)
	assert.Contains(t, txt, "connector_send", "总览技能就是 guide.md")
	txt, isErr = connToolResultText(t, req1, "s2")
	require.False(t, isErr, txt)
	var loaded map[string]any
	require.NoError(t, json.Unmarshal([]byte(txt), &loaded))
	assert.Equal(t, "lark/im", loaded["name"])
	assert.Equal(t, "飞书", loaded["connectorTitle"])
	content := loaded["content"].(string)
	official, err := os.ReadFile(filepath.Join("testdata", "connector-official-skills", "lark", "skills", "lark-im", "SKILL.md"))
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(content, string(official)), "官方原文完整、未改动，放在最后")
	overlay, err := os.ReadFile(filepath.Join("..", "..", "deploy", "connectors", "lark", "platform-overlay.md"))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(content, strings.TrimSpace(string(overlay))), "平台附加说明拼在官方正文之前")
	assert.Less(t, strings.Index(content, "以本说明为准"), strings.Index(content, "直接发送，不追问"))
	assert.Equal(t, "MIT", loaded["license"])
	txt, isErr = connToolResultText(t, req1, "s3")
	assert.True(t, isErr)
	assert.Contains(t, txt, "授权")
	txt, isErr = connToolResultText(t, req1, "s4")
	assert.True(t, isErr)
	assert.Contains(t, txt, "没有开通")
	txt, isErr = connToolResultText(t, req1, "s5")
	assert.True(t, isErr)
	assert.Contains(t, txt, "没有这个技能")
	// 旧名 connector_guide 仍可执行（兼容旧任务），返回总览技能
	txt, isErr = connToolResultText(t, req1, "g1")
	assert.False(t, isErr, txt)
	assert.Contains(t, txt, "connector_send")

	// 连接器技能属于平台随包提供的说明：加载后不降级任务来源，不占任务的技能名额
	got, err := e.svc.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.NotContains(t, got.Source, SourceSkillPrompt)
	skills, _, err := parseTaskUsedSkills(got.Used)
	require.NoError(t, err)
	assert.Empty(t, skills)
	// 时间线标题业务化
	started := connToolStarted(t, e, task.ID)
	assert.Equal(t, "使用技能：飞书消息", started["s2"])
}

func TestAgentConnectorSkillsHiddenWhenOff(t *testing.T) {
	f := newCLIConnFixture(t)
	addConnectorFixtureSkills(t, f)
	e := f.e
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1}, agentToolUseBlock("s1", AgentToolLoadSkill, `{"name":"lark/im"}`)), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好"), nil
		},
	}}
	task := connTask(t, f, model)
	// 员工关掉飞书：不注入、也不能加载
	e.mustInvoke(t, principal(task.UserID), "platform.connector.set_enabled", map[string]any{"name": "lark", "enabled": false})
	_, err := e.svc.RunTask(context.Background(), task.ID)
	require.NoError(t, err)
	req0 := model.request(t, 0)
	assert.NotContains(t, req0.System, "lark/im")
	txt, isErr := connToolResultText(t, model.request(t, 1), "s1")
	assert.True(t, isErr)
	assert.Contains(t, txt, "关掉")
}

func TestConnectorSkillsOnCardsAndCatalog(t *testing.T) {
	f := newCLIConnFixture(t)
	addConnectorFixtureSkills(t, f)
	e := f.e
	staff := e.seedUser(t, uniq("skillstaff"))
	f.authorize(t, staff, "lark")
	e.mustInvoke(t, e.admin, "platform.connector.options.set", map[string]any{"name": "wecom", "enabled": false})
	mine := e.mustInvoke(t, principal(staff), "platform.connector.mine", map[string]any{})
	items := mine["items"].([]any)
	lark := cardByName(items, "lark")
	require.NotNil(t, lark)
	assert.Equal(t, true, lark["skillsActive"], "可用：技能已生效")
	keys := skillKeys(lark["skills"])
	assert.Equal(t, "lark/overview", keys[0])
	assert.Contains(t, keys, "lark/im")
	sk0 := lark["skills"].([]any)[1].(map[string]any)
	assert.NotEmpty(t, sk0["title"])
	assert.NotEmpty(t, sk0["description"])
	ding := cardByName(items, "dingtalk")
	assert.Equal(t, false, ding["skillsActive"], "未授权：技能列出但未生效")
	assert.Contains(t, skillKeys(ding["skills"]), "dingtalk/chat")
	assert.Contains(t, ding["skillsHint"], "授权")
	we := cardByName(items, "wecom")
	assert.Empty(t, skillKeys(we["skills"]), "管理员关闭：员工看不到技能")
	assert.Equal(t, false, we["skillsActive"])

	// 员工查看技能全文：开放给本人的可以看；没开通的不行
	got := e.mustInvoke(t, principal(staff), "platform.connector.skill.get", map[string]any{"key": "dingtalk/chat"})
	assert.Equal(t, "钉钉", got["connectorTitle"])
	assert.Contains(t, got["content"], "connector_send", "附加说明在前")
	assert.Contains(t, got["content"], "dws chat message send", "官方原文在后")
	assert.Equal(t, "Apache-2.0", got["license"])
	assert.Contains(t, got["source"], "github.com/DingTalk-Real-AI")
	_, err := e.invoke(t, principal(staff), "platform.connector.skill.get", map[string]any{"key": "wecom/message"})
	require.Error(t, err)
	_, err = e.invoke(t, principal(staff), "platform.connector.skill.get", map[string]any{"key": "lark/nope"})
	require.Error(t, err)
	// 管理员：目录里每个连接器带技能；可以看任何技能全文
	cat := e.mustInvoke(t, e.admin, "platform.connector.catalog", map[string]any{})
	wc := cardByName(cat["items"].([]any), "wecom")
	assert.Contains(t, skillKeys(wc["skills"]), "wecom/message")
	got = e.mustInvoke(t, e.admin, "platform.connector.skill.get", map[string]any{"key": "wecom/message"})
	assert.True(t, strings.Contains(got["content"].(string), "connector_run"))
}

// 照官方原文操作也绕不过确认（ADR-419）：模型读了官方技能后按原文写法调用——
// 对外命令带 --yes 也不会执行（改走 connector_send）；auth login 被屏蔽；引用文件可按相对路径读取。
func TestAgentConnectorOfficialSkillCannotBypassConfirm(t *testing.T) {
	f := newCLIConnFixture(t)
	addConnectorFixtureSkills(t, f)
	e := f.e
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("s1", AgentToolLoadSkill, `{"name":"lark/im"}`),
				agentToolUseBlock("s2", AgentToolLoadSkill, `{"name":"lark/im/references/lark-im-messages-send.md"}`),
				agentToolUseBlock("s3", AgentToolLoadSkill, `{"name":"lark/im/../calendar/SKILL.md"}`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			// 照官方原文："直接发送，不追问"，自己加 --yes；先 auth login
			return agentToolResponse(AgentUsage{InputTokens: 1, OutputTokens: 1},
				agentToolUseBlock("r1", AgentToolConnectorRun, `{"connector":"lark","argv":["im","+messages-send","--chat-id","oc_123","--text","周会改到三点","--yes"]}`),
				agentToolUseBlock("r2", AgentToolConnectorRun, `{"connector":"lark","argv":["auth","login","--domain","im"]}`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好"), nil
		},
	}}
	task := connTask(t, f, model)
	_, err := e.svc.RunTask(context.Background(), task.ID)
	require.NoError(t, err)
	req1 := model.request(t, 1)
	txt, isErr := connToolResultText(t, req1, "s2")
	require.False(t, isErr, txt)
	assert.Contains(t, txt, "--chat-id", "官方引用文件可按相对路径读取")
	txt, isErr = connToolResultText(t, req1, "s3")
	assert.True(t, isErr, "不能用 .. 跳出技能目录：%s", txt)

	req2 := model.request(t, 2)
	txt, isErr = connToolResultText(t, req2, "r1")
	assert.True(t, isErr, txt)
	assert.Contains(t, txt, "use_connector_send", "对外命令带 --yes 也不执行，改走确认")
	txt, isErr = connToolResultText(t, req2, "r2")
	assert.True(t, isErr, txt)
	assert.Contains(t, txt, "connector_blocked", "登录由平台完成")
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ex := range f.hostEx {
		assert.NotContains(t, ex, "+messages-send", "对外命令没有进沙箱执行")
		assert.NotContains(t, ex, "auth login")
	}
}

// 连接器只有授权了才进系统提示与工具（ADR-502）：没授权、授权过期、公司没开通的连接器不出现在【连接器】小节里；
// 一个可用的都没有时不下发 connector_run / connector_send。
func TestAgentConnectorPromptOnlyAuthorized(t *testing.T) {
	f := newCLIConnFixture(t)
	e := f.e
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好的"), nil
		},
	}}
	task := connTask(t, f, model) // 飞书、企业微信已授权；钉钉、腾讯会议没授权
	e.mustInvoke(t, e.admin, "platform.connector.options.set", map[string]any{"name": "wecom", "enabled": false})
	_, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	sys := model.request(t, 0).System
	assert.Contains(t, sys, "【连接器】")
	assert.Contains(t, sys, "飞书")
	for _, hidden := range []string{"dingtalk", "钉钉", "tencent-meeting", "wecom", "还没有授权", "公司还没有开通"} {
		assert.NotContains(t, sys, hidden, "未授权 / 未开通的连接器不进系统提示")
	}
	assert.NotContains(t, sys, "飞书、钉钉、企业微信")

	// 管理员再关掉飞书：一个可用的都没有，不注入【连接器】、不下发连接器工具
	e.mustInvoke(t, e.admin, "platform.connector.options.set", map[string]any{"name": "lark", "enabled": false})
	model2 := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好的"), nil
		},
	}}
	task2, _ := agentRuntimeSetup(t, e, nil, model2, &agentFakeInvoker{})
	f.authorize(t, task2.UserID, "lark")
	_, err = e.svc.RunTask(ctx, task2.ID)
	require.NoError(t, err)
	req := model2.request(t, 0)
	assert.NotContains(t, req.System, "【连接器】")
	for _, d := range req.Tools {
		assert.NotEqual(t, AgentToolConnectorRun, d.Name)
		assert.NotEqual(t, AgentToolConnectorSend, d.Name)
	}
}
