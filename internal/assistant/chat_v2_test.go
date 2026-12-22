package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// fakeDSL 模拟 dsl.draft.validate / plan 的候选输入（第 5.17 节 v2）：after 为规范化文本（追加 "#n" 行，幂等）。
type fakeDSL struct {
	mu        sync.Mutex
	base      map[string]string   // "<Kind>/<name>" → 基线文本
	requires  map[string][]string // 候选中各项的 requires
	errsFor   func(n int) []any   // 第 n 次（0 起）候选校验的诊断
	validates []map[string]any
	plans     []map[string]any
}

func objYAML(name, extra string) string {
	return fmt.Sprintf("apiVersion: zeokeel.com/v1\nkind: Object\nmetadata:\n  name: %s\n  title: %s\n%s", name, name, extra)
}

func normalized(s string) string {
	s = strings.TrimRight(s, "\n") + "\n"
	if !strings.HasSuffix(s, "#n\n") {
		s += "#n\n"
	}
	return s
}

func shaHex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func keyOfYAML(t *testing.T, src string) string {
	r, err := ParseDSL(src)
	require.NoError(t, err)
	for k := range r {
		return k
	}
	t.Fatal("空资源")
	return ""
}

func (f *fakeDSL) candidate(t *testing.T, args map[string]any) map[string]any {
	changes := []any{}
	var keys []string
	if src, ok := args["sources"].([]any); ok {
		for _, s := range src {
			text := s.(string)
			k := keyOfYAML(t, text)
			keys = append(keys, k)
			kind, name, _ := strings.Cut(k, "/")
			after := normalized(text)
			ch := map[string]any{"change": "added", "kind": kind, "name": name, "id": "id_" + name, "title": "T-" + name,
				"after": after, "afterHash": shaHex(after), "requires": f.requires[k]}
			if b, ok := f.base[k]; ok {
				ch["change"], ch["before"] = "modified", b
			}
			if ch["requires"] == nil {
				ch["requires"] = []string{}
			}
			changes = append(changes, ch)
		}
	}
	if rm, ok := args["remove"].([]any); ok {
		for _, r := range rm {
			k := r.(string)
			keys = append(keys, k)
			kind, name, _ := strings.Cut(k, "/")
			changes = append(changes, map[string]any{"change": "removed", "kind": kind, "name": name, "id": "id_" + name,
				"before": f.base[k], "requires": f.requires[k]})
		}
	}
	// 按路径修改与改名（ADR-511）：被改的资源记为 modified，after 为 "patched:<资源>"。
	patched := map[string]bool{}
	for _, c := range changes {
		m := c.(map[string]any)
		patched[m["kind"].(string)+"/"+m["name"].(string)] = true
	}
	var touched []string
	if ps, ok := args["patches"].([]any); ok {
		for _, p := range ps {
			touched = append(touched, p.(map[string]any)["resource"].(string))
		}
	}
	if rs, ok := args["renames"].([]any); ok {
		for _, r := range rs {
			ref, _, _ := strings.Cut(r.(map[string]any)["target"].(string), "#")
			touched = append(touched, ref)
		}
	}
	for _, k := range touched {
		if patched[k] {
			continue
		}
		patched[k] = true
		keys = append(keys, k)
		kind, name, _ := strings.Cut(k, "/")
		after := patchedYAML(kind, name)
		changes = append(changes, map[string]any{"change": "modified", "kind": kind, "name": name, "id": "id_" + name, "title": "T-" + name,
			"before": f.base[k], "after": after, "afterHash": shaHex(after), "requires": []string{}})
	}
	return map[string]any{"baseContentHash": "base1", "contentHash": "cand:" + strings.Join(keys, ","), "changes": changes}
}

func (f *fakeDSL) install(t *testing.T, h *harness) {
	h.inv.handlers["crm.dsl.draft.validate"] = func(raw json.RawMessage) (*contract.Result, error) {
		var args map[string]any
		require.NoError(t, json.Unmarshal(raw, &args))
		f.mu.Lock()
		n := len(f.validates)
		f.validates = append(f.validates, args)
		f.mu.Unlock()
		diags := []any{}
		if f.errsFor != nil {
			if d := f.errsFor(n); d != nil {
				diags = d
			}
		}
		valid := true
		for _, d := range diags {
			if d.(map[string]any)["severity"] == "error" {
				valid = false
			}
		}
		return &contract.Result{Value: map[string]any{"valid": valid, "diagnostics": diags, "candidate": f.candidate(t, args)}}, nil
	}
	h.inv.handlers["crm.dsl.draft.plan"] = func(raw json.RawMessage) (*contract.Result, error) {
		var args map[string]any
		require.NoError(t, json.Unmarshal(raw, &args))
		f.mu.Lock()
		f.plans = append(f.plans, args)
		f.mu.Unlock()
		c := f.candidate(t, args)
		return &contract.Result{Value: map[string]any{"risk": "low", "summary": "本次发布：新增 1 个对象，不影响已有数据。",
			"text": "迁移计划\n    #1 create_table\n      ALTER TABLE app_crm.contact ADD COLUMN industry_grade text", "executable": true,
			"contentHash": c["contentHash"], "changes": []any{}}}, nil
	}
}

func proposeArgs(summary string, changes ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"summary": summary, "changes": changes})
	return string(b)
}

func upsert(kind, name, yaml string) map[string]any {
	return map[string]any{"op": "upsert", "kind": kind, "name": name, "yaml": yaml}
}

func errDiag(kind, name, msg string) map[string]any {
	return map[string]any{"severity": "error", "kind": kind, "name": name, "line": 3, "column": 1, "message": msg}
}

// 第 14.3 节：propose_changes 组装候选、校验、计划并输出按资源的提议；草稿不保存。
func TestProposeChangesProducesProposal(t *testing.T) {
	contact := objYAML("contact", "spec: {}\n")
	view := "apiVersion: zeokeel.com/v1\nkind: View\nmetadata:\n  name: contact_list\n  title: 联系人\nspec: {object: contact, type: table}\n"
	cust := objYAML("customer", "spec: {x: 1}\n")
	h := newHarness(t,
		toolReply("propose_changes", proposeArgs("新增联系人", upsert("Object", "contact", contact), upsert("View", "contact_list", view),
			upsert("Object", "customer", cust), map[string]any{"op": "delete", "kind": "Role", "name": "old"})),
		textReply("已生成提议，请逐项确认。"),
	)
	f := &fakeDSL{base: map[string]string{"Object/customer": "OLD_CUSTOMER", "Role/old": "OLD_ROLE"},
		requires: map[string][]string{"View/contact_list": {"Object/contact"}, "Object/contact": {"Object/customer"}}}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "加联系人"})
	require.NoError(t, err)

	assert.NotContains(t, h.inv.ids(), "crm.dsl.draft.save", "草稿只由用户接受提议时写入")
	require.Len(t, f.validates, 1)
	assert.Equal(t, []any{contact, view, cust}, f.validates[0]["sources"])
	assert.Equal(t, []any{"Role/old"}, f.validates[0]["remove"])
	require.Len(t, f.plans, 1)
	assert.Equal(t, []any{normalized(contact), normalized(view), normalized(cust)}, f.plans[0]["sources"], "计划使用规范化后的候选")

	p := out.Proposal
	require.NotNil(t, p)
	assert.Equal(t, out.Message.ID, p.ID)
	assert.Equal(t, "新增联系人", p.Summary)
	assert.Equal(t, "base1", p.BaseContentHash)
	assert.Equal(t, "cand:Object/contact,View/contact_list,Object/customer,Role/old", p.CandidateHash)
	assert.Equal(t, 0, p.FixRounds)
	assert.Equal(t, "crm.dsl.publish", p.PublishCapability)
	assert.Empty(t, p.Validation.Errors)
	assert.NotNil(t, p.Validation.Warnings)
	var plan map[string]any
	require.NoError(t, json.Unmarshal(p.Plan, &plan))
	assert.Equal(t, "low", plan["risk"])
	require.Len(t, p.Items, 4)
	byID := map[string]ProposalItem{}
	for _, it := range p.Items {
		byID[it.ID] = it
	}
	c := byID["Object/contact"]
	assert.Equal(t, ProposalItem{ID: "Object/contact", Kind: "Object", Name: "contact", ResourceID: "id_contact", Title: "T-contact",
		Group: GroupModel, Change: "added", After: ptr(normalized(contact)), AfterHash: shaHex(normalized(contact)), Requires: []string{"Object/customer"}}, c)
	assert.Equal(t, GroupUI, byID["View/contact_list"].Group)
	assert.Equal(t, []string{"Object/contact"}, byID["View/contact_list"].Requires)
	assert.Equal(t, "modified", byID["Object/customer"].Change)
	assert.Equal(t, "OLD_CUSTOMER", *byID["Object/customer"].Before)
	rm := byID["Role/old"]
	assert.Equal(t, "removed", rm.Change)
	assert.Equal(t, GroupPermission, rm.Group)
	assert.Nil(t, rm.After)
	assert.Equal(t, "OLD_ROLE", *rm.Before)

	// 工具结果交回模型：校验通过与计划摘要
	r := lastToolResults(h.model.request(1))
	require.Len(t, r, 1)
	assert.Contains(t, r[0]["content"], `"valid":true`)
	// 交给模型的是业务语言摘要，不含 SQL / DDL（ADR-040）；完整计划仍在提议中供界面的技术详情使用。
	assert.Contains(t, r[0]["content"], "本次发布：新增 1 个对象")
	assert.NotContains(t, r[0]["content"], "ALTER TABLE")
	assert.Equal(t, "本次发布：新增 1 个对象，不影响已有数据。", plan["summary"])
	// 片段与事件
	parts := out.Message.Parts
	assert.Equal(t, "propose_changes", parts[0].Tool)
	assert.Equal(t, PartProposal, parts[len(parts)-1].Type)
	assert.Equal(t, []string{EventConversation, EventToolCall, EventBatch, EventToolResult, EventTextDelta, EventProposal, EventDone}, h.sink.types())
}

// 自动修复：一次错误后修复成功；修复在同一候选上叠加（第 14.3.2 节）。
func TestProposeChangesFixesAfterOneError(t *testing.T) {
	a := objYAML("a", "spec: {}\n")
	b := objYAML("b", "spec: {bad: 1}\n")
	bFixed := objYAML("b", "spec: {}\n")
	h := newHarness(t,
		toolReply("propose_changes", proposeArgs("新增 a、b", upsert("Object", "a", a), upsert("Object", "b", b))),
		toolReply("propose_changes", proposeArgs("修复 b", upsert("Object", "b", bFixed))),
		textReply("好了"),
	)
	f := &fakeDSL{errsFor: func(n int) []any {
		if n == 0 {
			return []any{errDiag("Object", "b", "字段 bad 未知"), map[string]any{"severity": "warning", "message": "建议加表单"}}
		}
		return []any{map[string]any{"severity": "warning", "kind": "Object", "name": "a", "message": "建议加表单"}}
	}}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "加两个对象"})
	require.NoError(t, err)
	require.Len(t, f.validates, 2)
	assert.Equal(t, []any{normalized(a), bFixed}, f.validates[1]["sources"], "修复叠加在同一候选上（已规范化的项保持）")
	r := lastToolResults(h.model.request(1))
	assert.Contains(t, r[0]["content"], "字段 bad 未知")
	assert.Contains(t, r[0]["content"], "Object/b")
	fr := h.sink.byName(EventFixRound)
	require.Len(t, fr, 1)
	assert.Equal(t, map[string]any{"round": float64(1), "errors": float64(1)}, fr[0])
	require.NotNil(t, out.Proposal)
	assert.Equal(t, 1, out.Proposal.FixRounds)
	assert.Empty(t, out.Proposal.Validation.Errors)
	assert.Equal(t, []ValidationError{{Resource: "Object/a", Message: "建议加表单"}}, out.Proposal.Validation.Warnings)
	assert.Len(t, f.plans, 1)
}

// 超过 max_fix_rounds 仍有错误：输出带错误的提议（第 14.3.2 节）。
func TestProposeChangesFixRoundsExhausted(t *testing.T) {
	for _, rounds := range []int{0, 2} {
		t.Run(fmt.Sprint(rounds), func(t *testing.T) {
			h := newHarness(t)
			h.model.fallback = toolReply("propose_changes", proposeArgs("x", upsert("Object", "a", objYAML("a", "spec: {bad: 1}\n"))))
			h.model.script = nil
			for i := 0; i <= rounds; i++ {
				h.model.script = append(h.model.script, toolReply("propose_changes", proposeArgs("x", upsert("Object", "a", objYAML("a", "spec: {bad: 1}\n")))))
			}
			h.model.script = append(h.model.script, textReply("有问题未能修复"))
			h.model.fallback = nil
			h.svc.opts.Settings = fixedSettings{s: Settings{Provider: ProviderAnthropic, BaseURL: h.model.srv.URL, APIKey: "k", MaxFixRounds: ptr(rounds)}}
			f := &fakeDSL{errsFor: func(int) []any { return []any{errDiag("Object", "a", "字段 bad 未知")} }}
			f.install(t, h)
			out, err := h.chat(t, ChatInput{Message: "加对象"})
			require.NoError(t, err)
			assert.Len(t, h.sink.byName(EventFixRound), rounds)
			assert.Len(t, f.validates, rounds+1)
			assert.Empty(t, f.plans, "有错误时不生成计划")
			require.NotNil(t, out.Proposal)
			assert.Equal(t, rounds, out.Proposal.FixRounds)
			assert.Equal(t, []ValidationError{{Resource: "Object/a", Line: 3, Column: 1, Message: "字段 bad 未知"}}, out.Proposal.Validation.Errors)
			assert.Equal(t, "null", string(out.Proposal.Plan))
			r := lastToolResults(h.model.request(rounds + 1))
			assert.Contains(t, r[0]["content"], "自动修复上限")
		})
	}
}

// 已达上限后再次调用 propose_changes：拒绝，提议保持。
func TestProposeChangesAfterExhaustedIsRejected(t *testing.T) {
	bad := proposeArgs("x", upsert("Object", "a", objYAML("a", "spec: {bad: 1}\n")))
	h := newHarness(t, toolReply("propose_changes", bad), toolReply("propose_changes", bad), textReply("好"))
	h.svc.opts.Settings = fixedSettings{s: Settings{Provider: ProviderAnthropic, BaseURL: h.model.srv.URL, APIKey: "k", MaxFixRounds: ptr(0)}}
	f := &fakeDSL{errsFor: func(int) []any { return []any{errDiag("Object", "a", "错")} }}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "x"})
	require.NoError(t, err)
	assert.Len(t, f.validates, 1)
	r := lastToolResults(h.model.request(2))
	assert.Equal(t, true, r[0]["is_error"])
	require.NotNil(t, out.Proposal)
}

func TestProposeChangesRejectsBadInput(t *testing.T) {
	h := newHarness(t,
		toolReply("propose_changes", `{"summary":"x","changes":[{"op":"rename","kind":"Object","name":"a"}]}`,
			"propose_changes", `{"summary":"x","changes":[{"op":"upsert","kind":"Object","name":"a"}]}`,
			"propose_changes", `{"summary":"x","changes":[]}`),
		textReply("好"))
	f := &fakeDSL{}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "x"})
	require.NoError(t, err)
	for _, r := range lastToolResults(h.model.request(1)) {
		assert.Equal(t, true, r["is_error"])
		assert.Contains(t, r["content"], "invalid_input")
	}
	assert.Empty(t, f.validates)
	assert.Nil(t, out.Proposal)
}

// ask_user：本轮以 question 片段结束，没有提议；回答经 answers 转为用户消息（第 14.5.1 节）。
func TestAskUserEndsTurnAndAnswersBecomeMessage(t *testing.T) {
	qs := `{"questions":[{"id":"q1","text":"报销需要几级审批？","options":["一级","两级"]},{"id":"q2","text":"需要哪些对象？","options":["报销单","明细","付款"],"multiple":true,"allowOther":true}]}`
	h := newHarness(t, toolReply("ask_user", qs), textReply("明白了"))
	out, err := h.chat(t, ChatInput{Message: "做一个报销系统"})
	require.NoError(t, err)
	assert.Equal(t, 1, h.model.calls(), "提问后本轮立即结束")
	assert.Nil(t, out.Proposal)
	last := out.Message.Parts[len(out.Message.Parts)-1]
	require.Equal(t, PartQuestion, last.Type)
	require.Len(t, last.Questions, 2)
	assert.Equal(t, Question{ID: "q2", Text: "需要哪些对象？", Options: []string{"报销单", "明细", "付款"}, Multiple: true, AllowOther: true}, last.Questions[1])
	assert.Equal(t, []string{EventConversation, EventToolCall, EventToolResult, EventQuestion, EventDone}, h.sink.types())
	assert.Empty(t, h.sink.byName(EventProposal))
	assert.Len(t, h.sink.byName(EventQuestion)[0]["questions"], 2)
	cid, _ := uuid.Parse(out.ConversationID)
	conv, _ := h.store.GetConversation(context.Background(), cid)
	assert.Equal(t, 1, conv.ClarifyRounds)

	// 回答：message 可为空
	_, err = h.chat(t, ChatInput{ConversationID: out.ConversationID, Answers: []Answer{
		{QuestionID: "q1", Choices: []string{"两级"}}, {QuestionID: "q2", Choices: []string{"报销单", "明细"}, Other: "费用类别"}}})
	require.NoError(t, err)
	msgs := h.model.request(1)["messages"].([]any)
	lastUser := msgs[len(msgs)-1].(map[string]any)
	text := fmt.Sprint(lastUser["content"])
	for _, s := range []string{"报销需要几级审批？", "两级", "需要哪些对象？", "报销单、明细", "费用类别"} {
		assert.Contains(t, text, s)
	}
	// 上一轮的 ask_user 有配对的工具结果
	prev := msgs[len(msgs)-2].(map[string]any)
	assert.Equal(t, "user", prev["role"])
	assert.Contains(t, fmt.Sprint(prev["content"]), "tool_result")

	_, err = h.chat(t, ChatInput{ConversationID: out.ConversationID})
	assert.Equal(t, contract.CodeInvalidInput, contract.AsError(err).Code, "message 与 answers 不能都为空")
}

func TestAskUserValidatesQuestions(t *testing.T) {
	four := `{"questions":[{"id":"a","text":"1"},{"id":"b","text":"2"},{"id":"c","text":"3"},{"id":"d","text":"4"}]}`
	nine := `{"questions":[{"id":"a","text":"1","options":["1","2","3","4","5","6","7","8","9"]}]}`
	h := newHarness(t, toolReply("ask_user", four, "ask_user", nine, "ask_user", `{"questions":[]}`), textReply("好"))
	out, err := h.chat(t, ChatInput{Message: "x"})
	require.NoError(t, err)
	assert.Equal(t, 2, h.model.calls())
	for _, r := range lastToolResults(h.model.request(1)) {
		assert.Equal(t, true, r["is_error"])
	}
	for _, p := range out.Message.Parts {
		assert.NotEqual(t, PartQuestion, p.Type)
	}
}

// 连续澄清达到上限后 ask_user 不在工具集中；产出提议后计数归零。
func TestClarifyLimitRemovesAskUser(t *testing.T) {
	h := newHarness(t)
	h.model.fallback = toolReply("ask_user", `{"questions":[{"id":"q","text":"?"}]}`)
	out, err := h.chat(t, ChatInput{Message: "x"})
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		_, err = h.chat(t, ChatInput{Message: "嗯", ConversationID: out.ConversationID})
		require.NoError(t, err)
	}
	for i := 0; i < 3; i++ {
		assert.Contains(t, toolNames(h.model.request(i)), "ask_user")
	}
	h.model.fallback = nil
	h.model.script = append(h.model.script, nil, nil, nil, toolReply("propose_changes", proposeArgs("x", upsert("Object", "a", objYAML("a", "spec: {}\n")))), textReply("好"))
	f := &fakeDSL{}
	f.install(t, h)
	_, err = h.chat(t, ChatInput{Message: "直接做", ConversationID: out.ConversationID})
	require.NoError(t, err)
	req := h.model.request(3)
	assert.NotContains(t, toolNames(req), "ask_user")
	assert.Contains(t, req["system"], clarifyLimitNote)
	cid, _ := uuid.Parse(out.ConversationID)
	conv, _ := h.store.GetConversation(context.Background(), cid)
	assert.Equal(t, 0, conv.ClarifyRounds)
}

// allowTestWrites：工具集只含测试环境的 <obj>.create，以 Principal.Env = test 调用；不含正式版 query（第 14.9 节）。
func TestAllowTestWritesUsesTestEnv(t *testing.T) {
	h := newHarness(t, toolReply("customer_create", `{"name":"甲"}`), textReply("已写入"))
	h.inv.handlers["crm.customer.create"] = value(map[string]any{"id": "r1"})
	_, err := h.chat(t, ChatInput{Message: "生成示例数据", AllowTestWrites: true, AllowDataQuery: true})
	require.NoError(t, err)
	names := toolNames(h.model.request(0))
	assert.Contains(t, names, "customer_create")
	assert.NotContains(t, names, "customer_query")
	var created []invokedCall
	for _, c := range h.inv.calls {
		if c.ID == "crm.customer.create" {
			created = append(created, c)
		} else {
			assert.Equal(t, contract.EnvProd, c.P.Env, c.ID)
		}
	}
	require.Len(t, created, 1)
	assert.Equal(t, contract.EnvTest, created[0].P.Env)
	assert.Equal(t, contract.ChannelAssistant, created[0].P.Channel)
}

// 一轮最多写入 MaxTestWrites 条示例数据。
func TestAllowTestWritesLimit(t *testing.T) {
	h := newHarness(t, toolReply("customer_create", `{}`, "customer_create", `{}`, "customer_create", `{}`), textReply("好"))
	h.svc.opts.Limits.MaxTestWrites = 2
	h.inv.handlers["crm.customer.create"] = value(map[string]any{"id": "r"})
	_, err := h.chat(t, ChatInput{Message: "x", AllowTestWrites: true})
	require.NoError(t, err)
	n := 0
	for _, id := range h.inv.ids() {
		if id == "crm.customer.create" {
			n++
		}
	}
	assert.Equal(t, 2, n)
}

// 新应用（只有 Application）：系统提示词附模板目录摘要与完整应用要求（第 14.3.1 节）。
func TestSystemPromptForNewApp(t *testing.T) {
	h := newHarness(t, textReply("a"), textReply("b"))
	h.svc.opts.Knowledge.TemplateCatalog = "TEMPLATE_CATALOG_MARKER"
	h.inv.handlers["crm.dsl.draft.get"] = func(json.RawMessage) (*contract.Result, error) {
		return nil, contract.Errorf(contract.CodeNotFound, "草稿不存在")
	}
	h.inv.handlers["crm.dsl.get"] = value(map[string]any{"source": "apiVersion: zeokeel.com/v1\nkind: Application\nmetadata: {name: crm, title: 报销}\nspec: {timezone: Asia/Shanghai}\n"})
	h.inv.handlers["platform.app.get"] = value(map[string]any{"key": "crm", "description": "APP_DESCRIPTION_MARKER"})
	_, err := h.chat(t, ChatInput{Message: "做报销"})
	require.NoError(t, err)
	sys := h.model.request(0)["system"].(string)
	for _, s := range []string{"TEMPLATE_CATALOG_MARKER", "APP_DESCRIPTION_MARKER", "kind: Application", "导航", "branding"} {
		assert.Contains(t, sys, s)
	}
	// 已有对象的应用：不附模板目录
	h.inv.handlers["crm.dsl.draft.get"] = value(map[string]any{"source": draftYAML})
	_, err = h.chat(t, ChatInput{Message: "改字段"})
	require.NoError(t, err)
	sys = h.model.request(1)["system"].(string)
	assert.NotContains(t, sys, "TEMPLATE_CATALOG_MARKER")
	assert.Contains(t, sys, "name: customer")
}

func patchedYAML(kind, name string) string {
	return fmt.Sprintf("apiVersion: zeokeel.com/v1\nkind: %s\nmetadata:\n  name: %s\n  title: patched\nspec: {}\n", kind, name)
}

// 大应用（ADR-511）：propose_changes 可按路径修改（op=patch）与改名（renames），只把改动交给平台；
// 校验后被改的资源换成规范化全文叠加到候选上，之后的批次与计划不再重复执行这些操作。
func TestProposeChangesPatchesAndRenames(t *testing.T) {
	ops := []any{map[string]any{"op": "set", "path": "/metadata/title", "value": "客户"}}
	first, _ := json.Marshal(map[string]any{"summary": "改标题并改名",
		"changes": []any{map[string]any{"op": "patch", "kind": "Object", "name": "customer", "ifHash": "h1", "ops": ops}},
		"renames": []any{map[string]any{"target": "Object/deal#amout", "to": "amount"}}})
	second, _ := json.Marshal(map[string]any{"summary": "再改一处", "final": true,
		"changes": []any{map[string]any{"op": "patch", "kind": "Object", "name": "customer", "ifHash": "h1", "ops": ops}}})
	h := newHarness(t, toolReply("propose_changes", string(first)), toolReply("propose_changes", string(second)), textReply("好了"))
	f := &fakeDSL{base: map[string]string{"Object/customer": "OLD", "Object/deal": "OLD_DEAL"}}
	f.install(t, h)
	out, err := h.chat(t, ChatInput{Message: "改"})
	require.NoError(t, err)
	require.Len(t, f.validates, 2)
	v0 := f.validates[0]
	assert.Equal(t, []any{map[string]any{"resource": "Object/customer", "ifHash": "h1", "ops": ops}}, v0["patches"])
	assert.Equal(t, []any{map[string]any{"target": "Object/deal#amout", "to": "amount"}}, v0["renames"])
	assert.Empty(t, v0["sources"])
	// 第二批：上一批改过的资源已换成全文，按路径修改作用于全文（ifHash 是基线的，去掉）；改名不再重复。
	v1 := f.validates[1]
	assert.ElementsMatch(t, []any{patchedYAML("Object", "customer"), patchedYAML("Object", "deal")}, v1["sources"])
	assert.Equal(t, []any{map[string]any{"resource": "Object/customer", "ops": ops}}, v1["patches"])
	assert.Nil(t, v1["renames"])
	require.NotEmpty(t, f.plans)
	last := f.plans[len(f.plans)-1]
	assert.Nil(t, last["patches"], "计划用规范化全文，不重复按路径修改")
	require.NotNil(t, out.Proposal)
	assert.Len(t, out.Proposal.Items, 2)
}
