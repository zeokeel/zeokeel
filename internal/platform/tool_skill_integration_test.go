package platform

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func toolSkillEnv(t *testing.T) (*testEnv, uuid.UUID) {
	t.Helper()
	dir := t.TempDir()
	sha := strings.Repeat("c", 64)
	writeToolSkillRootfs(t, dir, sha)
	e, _ := newRuntimeTestEnv(t, func(s *RuntimeSettings) { s.RootfsDir = dir; s.BaseImage = sha })
	return e, e.seedUser(t, uniq("toolskill"))
}

func (e *testEnv) toolSkillCall(t *testing.T, p *contract.Principal, id string, args any) (map[string]any, error) {
	t.Helper()
	res, err := e.invokeSpec(t, e.svc.toolSkillSpecs(), p, id, args)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res.Value)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m, nil
}

// TestToolSkillPromptAndLoad（ADR-459）：能执行命令时系统提示带【工具技能】；load_skill 返回附加说明 + 官方原文；
// 员工关掉的技能不注入、不能加载；不能执行命令时整节不注入。
func TestToolSkillPromptAndLoad(t *testing.T) {
	e, user := toolSkillEnv(t)
	ctx := context.Background()
	task := &Task{ID: uuid.Must(uuid.NewV7()), UserID: user}

	prompt := e.svc.agentToolSkillPrompt(ctx, task, true)
	assert.Contains(t, prompt, "【工具技能】")
	assert.Contains(t, prompt, "officecli/word：Word 文档")
	assert.Contains(t, prompt, "officecli/pitch-deck")
	assert.Empty(t, e.svc.agentToolSkillPrompt(ctx, task, false), "不能执行命令时不注入")

	raw, isErr := e.svc.loadToolSkill(ctx, task, "officecli/excel", true)
	require.False(t, isErr, string(raw))
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	assert.Equal(t, "tool", out["source"])
	assert.Equal(t, "Excel 表格", out["title"])
	assert.Contains(t, out["content"], "official body of officecli-xlsx")
	assert.True(t, e.svc.isToolSkillKey("officecli/excel"))
	assert.False(t, e.svc.isToolSkillKey("lark/im"))

	_, isErr = e.svc.loadToolSkill(ctx, task, "officecli/excel", false)
	assert.True(t, isErr, "不能执行命令时不能加载")

	// 员工关掉 excel
	p := principal(user)
	_, err := e.toolSkillCall(t, p, "platform.toolskill.set", map[string]any{"key": "officecli/excel", "enabled": false})
	require.NoError(t, err)
	prompt = e.svc.agentToolSkillPrompt(ctx, task, true)
	assert.NotContains(t, prompt, "officecli/excel")
	assert.Contains(t, prompt, "officecli/word")
	raw, isErr = e.svc.loadToolSkill(ctx, task, "officecli/excel", true)
	assert.True(t, isErr)
	assert.Contains(t, string(raw), "关掉")

	list, err := e.toolSkillCall(t, p, "platform.toolskill.list", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, true, list["available"])
	tools := list["tools"].([]any)
	require.Len(t, tools, 1)
	tool := tools[0].(map[string]any)
	assert.Equal(t, "OfficeCLI", tool["title"])
	enabled := map[string]bool{}
	for _, it := range tool["skills"].([]any) {
		m := it.(map[string]any)
		enabled[m["key"].(string)] = m["enabled"].(bool)
	}
	assert.False(t, enabled["officecli/excel"])
	assert.True(t, enabled["officecli/word"])

	got, err := e.toolSkillCall(t, p, "platform.toolskill.get", map[string]any{"key": "officecli/word"})
	require.NoError(t, err)
	assert.Contains(t, got["content"], "official body of officecli-docx")
	assert.Equal(t, "Apache-2.0", got["license"])

	_, err = e.toolSkillCall(t, p, "platform.toolskill.get", map[string]any{"key": "officecli/morph-ppt"})
	require.Error(t, err)
	assert.Equal(t, contract.CodeNotFound, asErr(t, err).Code)
	_, err = e.toolSkillCall(t, p, "platform.toolskill.set", map[string]any{"key": "officecli/nope", "enabled": false})
	require.Error(t, err)

	_, err = e.toolSkillCall(t, p, "platform.toolskill.set", map[string]any{"key": "officecli/excel", "enabled": true})
	require.NoError(t, err)
	assert.Contains(t, e.svc.agentToolSkillPrompt(ctx, task, true), "officecli/excel")
}

// 运行时不可用时：列表 available=false 且为空；get 返回 unavailable。
func TestToolSkillUnavailableWithoutRuntime(t *testing.T) {
	e := newTestEnv(t)
	user := e.seedUser(t, uniq("toolskill-off"))
	list, err := e.toolSkillCall(t, principal(user), "platform.toolskill.list", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, false, list["available"])
	assert.Empty(t, list["tools"])
	_, err = e.toolSkillCall(t, principal(user), "platform.toolskill.get", map[string]any{"key": "officecli/word"})
	require.Error(t, err)
	assert.Equal(t, contract.CodeUnavailable, asErr(t, err).Code)
}

// TestAgentToolSkillRunTask：完整回合里系统提示带【工具技能】，load_skill("officecli/word") 返回全文，
// 时间线标题业务化，不降级任务来源、不占技能名额。
func TestAgentToolSkillRunTask(t *testing.T) {
	e, _ := toolSkillEnv(t)
	ctx := context.Background()
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentToolResponse(AgentUsage{InputTokens: 10, OutputTokens: 5},
				agentToolUseBlock("t1", AgentToolLoadSkill, `{"name":"officecli/word"}`),
				agentToolUseBlock("t2", AgentToolLoadSkill, `{"name":"officecli/nope"}`),
			), nil
		},
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好的"), nil
		},
	}}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat, Shell: &agentFakeShell{res: &AgentShellResult{}}})
	res, err := e.svc.RunTask(ctx, task.ID)
	require.NoError(t, err)
	require.Equal(t, TaskDone, res.Task.State)

	assert.Contains(t, model.request(t, 0).System, "【工具技能】")
	req1 := model.request(t, 1)
	txt, isErr := connToolResultText(t, req1, "t1")
	require.False(t, isErr, txt)
	assert.Contains(t, txt, "official body of officecli-docx")
	txt, isErr = connToolResultText(t, req1, "t2")
	assert.True(t, isErr)
	assert.Contains(t, txt, "没有这个技能")

	got, err := e.svc.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.NotContains(t, got.Source, SourceSkillPrompt)
	skills, _, err := parseTaskUsedSkills(got.Used)
	require.NoError(t, err)
	assert.Empty(t, skills)
	assert.Equal(t, "使用技能：Word 文档", connToolStarted(t, e, task.ID)["t1"])
}

// 没有 Shell（不能执行命令）时不注入【工具技能】。
func TestAgentToolSkillHiddenWithoutShell(t *testing.T) {
	e, _ := toolSkillEnv(t)
	model := &agentFakeModel{steps: []func(context.Context, AgentModelRequest) (*AgentModelResponse, error){
		func(context.Context, AgentModelRequest) (*AgentModelResponse, error) {
			return agentTextResponse("好的"), nil
		},
	}}
	task, cat := agentRuntimeSetup(t, e, []AgentToolInfo{}, model, &agentFakeInvoker{})
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: model, Invoker: &agentFakeInvoker{}, Tools: cat})
	_, err := e.svc.RunTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.NotContains(t, model.request(t, 0).System, "【工具技能】")
}
