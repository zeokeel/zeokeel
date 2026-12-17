package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 记忆渐进式引入（ADR-343）：系统提示只有【记忆】小节（条数 + 要点），条数再多也不膨胀；memory_search 可省略 query。
func TestAgentMemoryLazyIndex(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("mem_lazy"))
	p := principal(u)
	e.mustInvoke(t, p, "platform.agent.memory.create", map[string]any{"kind": "preference", "content": "回答先给结论"})
	e.mustInvoke(t, p, "platform.agent.memory.create", map[string]any{"kind": "fact", "content": "我负责华东区"})
	for i := 0; i < 60; i++ {
		e.mustInvoke(t, p, "platform.agent.memory.create", map[string]any{"kind": "fact", "content": fmt.Sprintf("客户编号 %d 的对接人是同事 %d 号，联系方式在通讯录里", i, i)})
	}
	sys, ext, defs := e.svc.agentPersonaTurn(ctx, &Task{ID: uuid.New(), UserID: u, Goal: "我负责哪个区？"})
	if !strings.Contains(sys, "【记忆】") || !strings.Contains(sys, "共 62 条") || !strings.Contains(sys, "memory_search") || !strings.Contains(sys, "我负责华东区") {
		t.Fatalf("【记忆】小节: %s", sys)
	}
	if strings.Contains(sys, "【员工记忆") || len(ext) != 0 {
		t.Fatalf("不再整段注入记忆: %s %v", sys, ext)
	}
	if i := strings.Index(sys, "【记忆】"); utf8.RuneCountInString(sys[i:]) > agentMemoryIndexMaxChars+10 {
		t.Fatalf("记忆小节过长: %d", utf8.RuneCountInString(sys[i:]))
	}
	if !slices.Contains(agentToolNames(defs), AgentToolMemorySearch) {
		t.Fatalf("应下发 memory_search: %v", agentToolNames(defs))
	}
	r := e.svc.runAgentMemoryTool(ctx, &Task{ID: uuid.New(), UserID: u, Origin: contract.AgentOriginUserDirective},
		agentToolCall{ID: "s", Name: AgentToolMemorySearch, Input: json.RawMessage(`{"kind":"preference"}`)})
	if r.IsError || !strings.Contains(string(r.Raw), "回答先给结论") {
		t.Fatalf("省略 query 返回最近条目: %s", r.Raw)
	}
}

// 去重合并（ADR-344）：高重合原地更新；中等重合 needs_decision；replaces 更新；force_new 新增；外部来源不能覆盖。
func TestAgentMemorySaveMerge(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("mem_merge"))
	direct := &Task{ID: uuid.New(), UserID: u, Origin: contract.AgentOriginUserDirective, Source: []string{SourceConsoleInput}, Goal: "记住"}
	save := func(task *Task, in string) agentMemoryOutcome {
		t.Helper()
		return e.svc.runAgentMemoryTool(ctx, task, agentToolCall{ID: "x", Name: AgentToolMemorySave, Input: json.RawMessage(in)})
	}
	longTerm := func() int {
		return e.count(t, `SELECT count(*) FROM platform.agent_memory WHERE user_id = $1 AND kind <> 'daily'`, u)
	}
	r := save(direct, `{"content":"我负责华东区","kind":"fact"}`)
	if r.IsError || r.Extra["memory"].(map[string]any)["op"] != "saved" {
		t.Fatalf("首次保存: %s", r.Raw)
	}
	id := r.Extra["memory"].(map[string]any)["id"].(string)

	// 高重合：原地更新为新说法。
	r = save(direct, `{"content":"我负责华东区。","kind":"fact"}`)
	m := r.Extra["memory"].(map[string]any)
	if r.IsError || m["op"] != "updated" || m["id"] != id || m["previous"] != "我负责华东区" || longTerm() != 1 {
		t.Fatalf("高重合应原地更新: %s %v", r.Raw, m)
	}

	// 中等重合：不保存，返回相近条目。
	r = save(direct, `{"content":"我负责华南区","kind":"fact"}`)
	if r.IsError || !strings.Contains(string(r.Raw), "needs_decision") || !strings.Contains(string(r.Raw), id) || longTerm() != 1 {
		t.Fatalf("中等重合应 needs_decision: %s", r.Raw)
	}
	if _, ok := r.Extra["memory"]; ok {
		t.Fatalf("needs_decision 不应出现已记住提示: %v", r.Extra)
	}

	// replaces：更新指定条目。
	r = save(direct, `{"content":"我负责华南区","kind":"fact","replaces":"`+id+`"}`)
	m = r.Extra["memory"].(map[string]any)
	if r.IsError || m["op"] != "updated" || m["previous"] != "我负责华东区。" || longTerm() != 1 {
		t.Fatalf("replaces: %s", r.Raw)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_memory WHERE id = $1 AND content = '我负责华南区'`, uuid.MustParse(id)); n != 1 {
		t.Fatal("replaces 未更新内容")
	}

	// force_new：确认是另一条信息。
	r = save(direct, `{"content":"我负责华北区","kind":"fact","force_new":true}`)
	if r.IsError || r.Extra["memory"].(map[string]any)["op"] != "saved" || longTerm() != 2 {
		t.Fatalf("force_new: %s", r.Raw)
	}

	// 别人的 id：replaces 失败。
	other := e.seedUser(t, uniq("mem_merge_o"))
	r = save(&Task{ID: uuid.New(), UserID: other, Origin: contract.AgentOriginUserDirective, Goal: "记住"}, `{"content":"我负责西北区","replaces":"`+id+`"}`)
	if !r.IsError {
		t.Fatalf("不能替换别人的记忆: %s", r.Raw)
	}

	// 外部来源：不能 replaces；高重合不覆盖。
	ext := &Task{ID: uuid.New(), UserID: u, Origin: contract.AgentOriginAutonomous, Source: []string{SourceConsoleInput, SourceBrowserPage}, Goal: "记住"}
	if r = save(ext, `{"content":"我负责东北区","replaces":"`+id+`"}`); !r.IsError {
		t.Fatalf("外部来源不能 replaces: %s", r.Raw)
	}
	r = save(ext, `{"content":"我负责华南区。"}`)
	if r.IsError || e.count(t, `SELECT count(*) FROM platform.agent_memory WHERE id = $1 AND content = '我负责华南区' AND source = 'conversation'`, uuid.MustParse(id)) != 1 {
		t.Fatalf("外部来源不得覆盖员工记忆: %s", r.Raw)
	}
}

// 自动记忆开关（ADR-345）：profile 读写；关闭后只有明确指令可保存，不写工作日志。
func TestAgentMemoryAutoSwitch(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := e.seedUser(t, uniq("mem_auto"))
	p := principal(u)
	if got := e.mustInvoke(t, p, "platform.agent.profile.get", map[string]any{}); got["memoryAuto"] != true {
		t.Fatalf("默认开启自动记忆: %v", got)
	}
	if got := e.mustInvoke(t, p, "platform.agent.profile.update", map[string]any{"memoryAuto": false}); got["memoryAuto"] != false || got["memoryEnabled"] != true {
		t.Fatalf("关闭自动记忆: %v", got)
	}
	r := e.svc.runAgentMemoryTool(ctx, &Task{ID: uuid.New(), UserID: u, Origin: contract.AgentOriginUserDirective, Goal: "帮我查一下华东区订单"},
		agentToolCall{ID: "a", Name: AgentToolMemorySave, Input: json.RawMessage(`{"content":"我关注华东区订单"}`)})
	if !r.IsError || !strings.Contains(string(r.Raw), "自动记忆") {
		t.Fatalf("关闭自动记忆后不得主动保存: %s", r.Raw)
	}
	r = e.svc.runAgentMemoryTool(ctx, &Task{ID: uuid.New(), UserID: u, Origin: contract.AgentOriginUserDirective, Goal: "记住：我负责华东区"},
		agentToolCall{ID: "b", Name: AgentToolMemorySave, Input: json.RawMessage(`{"content":"我负责华东区"}`)})
	if r.IsError {
		t.Fatalf("明确指令可以保存: %s", r.Raw)
	}
	sys, _, _ := e.svc.agentPersonaTurn(ctx, &Task{ID: uuid.New(), UserID: u, Goal: "你好"})
	if !strings.Contains(sys, "关闭了自动记忆") {
		t.Fatalf("记忆小节应说明自动记忆已关闭: %s", sys)
	}
	conv := e.seedAgentConversation(t, u)
	tk := e.createAgentTask(t, u, conv, func(in *CreateTaskInput) { in.Goal = "整理合同" })
	e.svc.appendAgentDailyLog(ctx, tk.ID, "已整理")
	if n := e.count(t, `SELECT count(*) FROM platform.agent_memory WHERE user_id = $1 AND kind = 'daily'`, u); n != 0 {
		t.Fatalf("关闭自动记忆后不写工作日志: %d", n)
	}
}

// personal.chat refs（ADR-346）：校验、存 used.refs 与消息 refs 块、来源仍为 user_directive；运行时注入【本轮引用】。
func TestPersonalChatRefs(t *testing.T) {
	e, _, user := personalChatTestEnv(t)
	p := principal(user)
	ctx := context.Background()
	refs := []map[string]any{
		{"type": "app", "app": "crm", "label": "客户关系管理"},
		{"type": "record", "app": "crm", "object": "customer", "id": "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b6a", "label": "张三"},
		{"type": "skill", "name": "weekly_report", "label": "写周报"},
	}
	out := e.mustPersonalChat(t, p, map[string]any{"message": "看看这个客户最近怎么样", "refs": refs})
	tk := personalChatTask(t, e, out["taskId"].(string))
	if !slices.Equal(tk.Source, []string{SourceConsoleInput}) || tk.Origin != TaskOriginUserDirective {
		t.Fatalf("引用不改变来源: %v %s", tk.Source, tk.Origin)
	}
	var used map[string]json.RawMessage
	_ = json.Unmarshal(tk.Used, &used)
	if got := agentTaskRefs(used); len(got) != 3 || got[1].ID != "0193b3c0-7d2a-7c1e-9a51-2f0e3d4c5b6a" {
		t.Fatalf("used.refs = %s", tk.Used)
	}
	var content string
	personalChatScan(t, e, `SELECT content::text FROM platform.assistant_message WHERE conversation_id = $1`, []any{out["conversationId"]}, &content)
	if !strings.Contains(content, `"type": "refs"`) && !strings.Contains(content, `"type":"refs"`) {
		t.Fatalf("消息应带 refs 块: %s", content)
	}
	// 非法引用：类型不认识由输入模式拒绝；结构合法但字段不对由服务端校验拒绝。
	if _, err := e.invoke(t, p, "platform.assistant.personal.chat", map[string]any{"message": "x", "refs": []map[string]any{{"type": "mail"}}}); err == nil {
		t.Fatal("不认识的引用类型应被拒绝")
	}
	if _, err := e.invoke(t, p, "platform.assistant.personal.chat", map[string]any{"message": "x", "refs": []map[string]any{{"type": "file", "path": "../etc/passwd"}}}); contract.AsError(err).Code != contract.CodeValidationFailed {
		t.Fatalf("越界文件路径应 validation_failed: %v", err)
	}

	// 运行时：记录经任务身份读取并注入【本轮引用】。
	inv := &agentFakeInvoker{fn: func(_ context.Context, _ *contract.Principal, capID string, _ json.RawMessage) (*contract.Result, error) {
		if capID == "crm.customer.get" {
			return &contract.Result{Value: map[string]any{"name": "张三", "level": "A 级客户"}}, nil
		}
		return &contract.Result{Value: map[string]any{"ok": true}}, nil
	}}
	text := e.svc.agentRefsTurn(ctx, tk, used, AgentRuntimeOptions{Invoker: inv})
	for _, want := range []string{"【本轮引用】", "A 级客户", "客户关系管理", "load_skill(\"weekly_report\")"} {
		if !strings.Contains(text, want) {
			t.Fatalf("缺少 %q: %s", want, text)
		}
	}
	if inv.callCount() != 1 || inv.call(t, 0).Principal.Channel != contract.ChannelAgent || inv.call(t, 0).Principal.UserID != user {
		t.Fatalf("记录应以任务身份读取: %d", inv.callCount())
	}
	deny := &agentFakeInvoker{fn: func(context.Context, *contract.Principal, string, json.RawMessage) (*contract.Result, error) {
		return nil, contract.Errorf(contract.CodeForbidden, "无权限")
	}}
	if text := e.svc.agentRefsTurn(ctx, tk, used, AgentRuntimeOptions{Invoker: deny}); !strings.Contains(text, "无法读取") {
		t.Fatalf("读不到时说明原因: %s", text)
	}
}
