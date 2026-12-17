package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

// 企业机器人（第 23 章 6.2、5.7.5，ADR-391～396）集成测试。

// botSink 记录流式片段与最终回答。
type botSink struct {
	mu        sync.Mutex
	deltas    []string
	final     string
	citations []BotCitation
	done      int
	answerID  uuid.UUID
}

func (s *botSink) Delta(text string) { s.mu.Lock(); s.deltas = append(s.deltas, text); s.mu.Unlock() }
func (s *botSink) Done(final string, citations []BotCitation) {
	s.mu.Lock()
	s.final, s.citations = final, citations
	s.done++
	s.mu.Unlock()
}
func (s *botSink) Answered(id uuid.UUID) { s.answerID = id }

// botStreamModel 按脚本回复，并把文字回复分段推给 onText（模拟流式）。
type botStreamModel struct{ kbScriptModel }

func (m *botStreamModel) Stream(ctx context.Context, req AgentModelRequest, onText func(string)) (*AgentModelResponse, error) {
	resp, err := m.kbScriptModel.Stream(ctx, req, nil)
	if err != nil || onText == nil {
		return resp, err
	}
	for _, b := range resp.Content {
		if b.Type == AgentBlockText {
			rs := []rune(b.Text)
			for i := 0; i < len(rs); i += 4 {
				onText(string(rs[i:min(i+4, len(rs))]))
			}
		}
	}
	return resp, nil
}

func botText(text string) func(AgentModelRequest) *AgentModelResponse {
	return func(AgentModelRequest) *AgentModelResponse {
		return &AgentModelResponse{Content: []AgentContentBlock{{Type: AgentBlockText, Text: text}}, StopReason: "end_turn",
			Usage: AgentUsage{InputTokens: 300, OutputTokens: 40}}
	}
}

type botFixture struct {
	*kbFixture
	deptID uuid.UUID
	kb2    uuid.UUID // 没有绑定给机器人的库
}

func newBotFixture(t *testing.T) *botFixture {
	t.Helper()
	f := &botFixture{kbFixture: newKBFixture(t)}
	e := f.e
	f.deptID = f.kbFixture.deptID
	e.svc.d.EncryptSecret = func(_, p string) (string, error) { return "v1:k:n:" + p, nil }
	e.svc.d.DecryptSecret = func(c string) (string, error) { return strings.TrimPrefix(c, "v1:k:n:"), nil }
	adm := principal(f.kbAdmin)
	e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "假期/年假", "title": "年假规定", "content": "入职满 1 年享 5 天年假，满 10 年 10 天。"})
	e.mustInvoke(t, adm, "platform.kb.page.save", map[string]any{"kbId": f.kbID, "path": "考勤/打卡", "title": "打卡规则", "content": "工作日 9 点前打卡。"})
	got := e.mustInvoke(t, e.admin, "platform.kb.create", map[string]any{"name": uniq("机密库"), "description": "薪酬"})
	f.kb2 = uuid.MustParse(got["id"].(string))
	e.mustInvoke(t, e.admin, "platform.kb.page.save", map[string]any{"kbId": f.kb2, "path": "薪酬", "title": "薪酬表", "content": "总监月薪 8 万。"})
	// 共用数据库：用完删掉本用例建的库与机器人，免得影响按库数量截断的其他用例（如助理的知识库目录）
	t.Cleanup(func() {
		e.exec(t, `DELETE FROM platform.bot WHERE id IN (SELECT subject_id FROM platform.kb_grant WHERE subject_type = 'bot' AND kb_id IN ($1, $2))`, f.kbID, f.kb2)
		e.exec(t, `DELETE FROM platform.kb WHERE id IN ($1, $2)`, f.kbID, f.kb2)
	})
	return f
}

func (f *botFixture) createBot(t *testing.T, extra map[string]any) uuid.UUID {
	t.Helper()
	args := map[string]any{"name": uniq("人事小助手"), "intro": "回答考勤与假期问题", "kbIds": []string{f.kbID.String()},
		"departmentId": f.deptID.String(), "enabled": true}
	for k, v := range extra {
		args[k] = v
	}
	got := f.e.mustInvoke(t, f.e.admin, "platform.bot.create", args)
	return uuid.MustParse(got["id"].(string))
}

// 管理：只有平台管理员能管理机器人；绑定知识库写 kb_grant(bot)；知识库侧授权整体替换不影响机器人绑定。
func TestBotAdminAndKBBinding(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	reader := principal(f.reader)
	if _, err := e.invoke(t, reader, "platform.bot.list", map[string]any{}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("普通员工看机器人列表应 forbidden: %v", err)
	}
	if _, err := e.invoke(t, principal(f.kbAdmin), "platform.bot.create", map[string]any{"name": "x"}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("知识库管理员建机器人应 forbidden: %v", err)
	}
	if _, err := e.invoke(t, e.admin, "platform.bot.create", map[string]any{"name": "x", "kbIds": []string{uuid.NewString()}}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("绑定不存在的知识库应校验失败: %v", err)
	}
	if _, err := e.invoke(t, e.admin, "platform.bot.create", map[string]any{"name": "x", "departmentId": uuid.NewString()}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("不存在的部门应校验失败: %v", err)
	}
	id := f.createBot(t, nil)
	got := e.mustInvoke(t, e.admin, "platform.bot.get", map[string]any{"id": id})
	bot := got["bot"].(map[string]any)
	if bot["fallbackText"] != botDefaultFallback || bot["audience"] != "internal" || bot["departmentName"] == "" {
		t.Fatalf("机器人详情: %v", bot)
	}
	if kbs := got["kbs"].([]any); len(kbs) != 1 || kbs[0].(map[string]any)["pages"] != float64(2) {
		t.Fatalf("绑定的知识库: %v", got["kbs"])
	}
	if ks := got["channelKinds"].([]any); len(ks) != 5 {
		t.Fatalf("渠道定义: %v", got["channelKinds"])
	}
	// 同名不可重复（大小写不敏感）。
	if _, err := e.invoke(t, e.admin, "platform.bot.create", map[string]any{"name": bot["name"]}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("同名机器人应校验失败: %v", err)
	}
	// 知识库管理员整体替换员工授权：机器人绑定保留，并在知识库详情里看到绑定的机器人。
	e.mustInvoke(t, principal(f.kbAdmin), "platform.kb.grants.set", map[string]any{"id": f.kbID, "grants": []any{map[string]any{"type": "all"}}})
	if n := e.count(t, `SELECT count(*) FROM platform.kb_grant WHERE kb_id = $1 AND subject_type = 'bot' AND subject_id = $2`, f.kbID, id); n != 1 {
		t.Fatalf("员工授权替换后机器人绑定应保留: %d", n)
	}
	kbGot := e.mustInvoke(t, principal(f.kbAdmin), "platform.kb.get", map[string]any{"id": f.kbID})
	if gs := kbGot["grants"].([]any); len(gs) != 1 || gs[0].(map[string]any)["type"] != "all" {
		t.Fatalf("员工授权列表不含机器人: %v", kbGot["grants"])
	}
	if bs, _ := kbGot["bots"].([]any); len(bs) != 1 || bs[0].(map[string]any)["id"] != id.String() {
		t.Fatalf("知识库详情应列出绑定的机器人: %v", kbGot["bots"])
	}
	// 机器人绑定不让员工看到库：只有 bot 授权时员工不可见。
	e.mustInvoke(t, principal(f.kbAdmin), "platform.kb.grants.set", map[string]any{"id": f.kbID, "grants": []any{}})
	if lst := e.mustInvoke(t, principal(f.other), "platform.kb.list", map[string]any{}); len(lst["items"].([]any)) != 0 {
		t.Fatalf("机器人授权不应让员工看到库: %v", lst)
	}
	// 修改：换绑知识库、改面向。
	upd := e.mustInvoke(t, e.admin, "platform.bot.update", map[string]any{"id": id, "kbIds": []string{f.kb2.String()}, "audience": "external", "fallbackText": "请联系人事部"})
	if upd["audience"] != "external" || upd["fallbackText"] != "请联系人事部" {
		t.Fatalf("修改结果: %v", upd)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.kb_grant WHERE subject_type = 'bot' AND subject_id = $1 AND kb_id = $2`, id, f.kb2); n != 1 {
		t.Fatalf("换绑后: %d", n)
	}
	lst := e.mustInvoke(t, e.admin, "platform.bot.list", map[string]any{})
	found := false
	for _, it := range lst["items"].([]any) {
		m := it.(map[string]any)
		if m["id"] == id.String() {
			found = true
			if m["kbs"] != float64(1) {
				t.Fatalf("列表中的知识库数: %v", m)
			}
		}
	}
	if !found {
		t.Fatalf("列表中没有机器人: %v", lst)
	}
	// 删除：机器人绑定一并清除。
	e.mustInvoke(t, e.admin, "platform.bot.delete", map[string]any{"id": id})
	if n := e.count(t, `SELECT count(*) FROM platform.kb_grant WHERE subject_type = 'bot' AND subject_id = $1`, id); n != 0 {
		t.Fatalf("删除后绑定应清除: %d", n)
	}
	if _, err := e.invoke(t, e.admin, "platform.bot.get", map[string]any{"id": id}); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("删除后应 not_found: %v", err)
	}
}

// 问答：检索 → 阅读 → 带引用回答；流式；记对话与用量（计到机器人所属部门，不计到个人）。
func TestBotAnswerWithCitationsAndBilling(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	id := f.createBot(t, nil)
	m := &botStreamModel{}
	m.steps = []func(AgentModelRequest) *AgentModelResponse{
		kbToolUse(kbUse("s1", "kb_search", map[string]any{"query": "年假"})),
		kbToolUse(kbUse("r1", "kb_read_page", map[string]any{"kb": "销售", "path": "假期/年假"})),
		botText("入职满 1 年享 **5 天**年假，满 10 年 10 天。"),
	}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: m, Billing: &agentFakeBillingModel{model: "bot-model"}})
	sink := &botSink{}
	err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: "wecom", PeerKey: "user-1", Text: "年假有几天？", MessageID: "msg-1"}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if sink.done != 1 || !strings.Contains(sink.final, "5 天") || len(sink.deltas) < 2 {
		t.Fatalf("回答 = %q，片段 %d，Done %d", sink.final, len(sink.deltas), sink.done)
	}
	if strings.Join(sink.deltas, "") != sink.final {
		t.Fatalf("流式片段拼起来应等于最终回答: %q vs %q", strings.Join(sink.deltas, ""), sink.final)
	}
	if len(sink.citations) != 1 || sink.citations[0].Title != "年假规定" || !strings.HasPrefix(sink.citations[0].Link, "/assistant/knowledge/") {
		t.Fatalf("引用 = %+v", sink.citations)
	}
	if sink.answerID == uuid.Nil {
		t.Fatal("应回报回答的消息 ID（赞踩用）")
	}
	// 工具：只有知识库只读工具；系统提示里有绑定的库、没有未绑定的库。
	for _, req := range m.reqs {
		for _, tl := range req.Tools {
			if tl.Name != "kb_search" && tl.Name != "kb_read_page" {
				t.Fatalf("机器人不应拿到工具 %s", tl.Name)
			}
		}
	}
	if strings.Contains(m.reqs[0].System, "机密库") {
		t.Fatal("系统提示不应包含未绑定的知识库")
	}
	// 记录：一问一答；回答带引用、token。
	if n := e.count(t, `SELECT count(*) FROM platform.bot_message WHERE bot_id = $1`, id); n != 2 {
		t.Fatalf("应记录一问一答: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.bot_message WHERE bot_id = $1 AND role = 'assistant' AND answered AND model_calls = 3 AND input_tokens > 0 AND jsonb_array_length(citations) = 1`, id); n != 1 {
		t.Fatal("回答记录缺少引用或用量")
	}
	// 计费：用途 bot，部门为机器人所属部门，系统用户名下，不开个人账户。
	if n := e.count(t, `SELECT count(*) FROM platform.usage_record WHERE purpose = 'bot' AND department_id = $1 AND user_id = $2 AND settled`, f.deptID, contract.SystemUserID); n != 3 {
		t.Fatalf("用量记录应 3 条（每次模型调用一条）: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.billing_account WHERE owner_type = 'user' AND owner_id = $1`, contract.SystemUserID); n != 0 {
		t.Fatalf("机器人不应开个人账户: %d", n)
	}
	// 同一条外部消息重投：不再回答。
	sink2 := &botSink{}
	err = e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: "wecom", PeerKey: "user-1", Text: "年假有几天？", MessageID: "msg-1"}, sink2)
	if !errors.Is(err, ErrBotDuplicateMessage) || sink2.done != 0 {
		t.Fatalf("重投应返回 ErrBotDuplicateMessage 且不回答: %v %d", err, sink2.done)
	}
}

// 访问判定按机器人主体：模型去读未绑定的库，工具返回找不到。
func TestBotCannotReadUnboundKB(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	id := f.createBot(t, nil)
	var kb2Name string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name FROM platform.kb WHERE id = $1`, f.kb2).Scan(&kb2Name)
	})
	m := &botStreamModel{}
	m.steps = []func(AgentModelRequest) *AgentModelResponse{
		kbToolUse(kbUse("r1", "kb_read_page", map[string]any{"kb": kb2Name, "path": "薪酬"}), kbUse("s1", "kb_search", map[string]any{"query": "月薪"})),
		botText(botNoAnswerMarker),
	}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: m})
	sink := &botSink{}
	if err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: "web", PeerKey: "v1", Text: "总监月薪多少？"}, sink); err != nil {
		t.Fatal(err)
	}
	res := kbLastToolResults(m.reqs[1])
	if !res["r1"].IsError || strings.Contains(res["r1"].Content, "8 万") {
		t.Fatalf("读未绑定的库应失败: %+v", res["r1"])
	}
	if strings.Contains(res["s1"].Content, "8 万") || strings.Contains(res["s1"].Content, "薪酬表") {
		t.Fatalf("搜索不应搜到未绑定的库: %s", res["s1"].Content)
	}
	// 查不到：回复提示语，记为没答上来，进入待处理。
	if sink.final != botDefaultFallback || len(sink.deltas) != 0 && strings.Contains(strings.Join(sink.deltas, ""), "NO_ANSWER") {
		t.Fatalf("应回复提示语: %q %v", sink.final, sink.deltas)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.bot_message WHERE bot_id = $1 AND role = 'assistant' AND NOT answered AND gap_status = 'open' AND question = '总监月薪多少？'`, id); n != 1 {
		t.Fatal("没答上来的问题应进入待处理")
	}
	// 员工侧判定不受机器人授权影响：员工（无授权）仍看不到绑定给机器人的库。
	if lst := e.mustInvoke(t, principal(f.other), "platform.kb.list", map[string]any{}); len(lst["items"].([]any)) != 0 {
		t.Fatalf("员工不应看到: %v", lst)
	}
}

// 工具循环最多 4 轮检索；之后不再给工具，要求直接回答。
func TestBotToolRoundLimit(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	id := f.createBot(t, nil)
	m := &botStreamModel{}
	for i := range 6 {
		m.steps = append(m.steps, kbToolUse(kbUse("s"+string(rune('a'+i)), "kb_search", map[string]any{"query": "年假"})))
	}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: m})
	sink := &botSink{}
	if err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: botChannelTrial, PeerKey: "trial:x", Text: "年假"}, sink); err != nil {
		t.Fatal(err)
	}
	if len(m.reqs) != 5 {
		t.Fatalf("应调用模型 5 次（4 轮检索 + 1 次收尾），实际 %d", len(m.reqs))
	}
	if len(m.reqs[4].Tools) != 0 {
		t.Fatal("收尾调用不应再给工具")
	}
	// 收尾时模型仍在调工具（没有文字）：按没答上来处理。
	if sink.final != botDefaultFallback {
		t.Fatalf("收尾没有回答时应回复提示语: %q", sink.final)
	}
}

// 上下文：同一对方的最近几轮带给模型；不同对方互不影响。
func TestBotConversationContext(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	id := f.createBot(t, nil)
	m := &botStreamModel{}
	m.steps = []func(AgentModelRequest) *AgentModelResponse{botText("你好！"), botText("满 1 年 5 天。"), botText("你好")}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: m})
	ask := func(peer, text string) {
		if err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: "feishu", PeerKey: peer, IsGroup: true, Text: text}, &botSink{}); err != nil {
			t.Fatal(err)
		}
	}
	ask("g1", "你好")
	ask("g1", "年假几天")
	ask("g2", "在吗")
	if msgs := m.reqs[1].Messages; len(msgs) != 3 || msgs[0].Content[0].Text != "你好" || msgs[1].Content[0].Text != "你好！" {
		t.Fatalf("第二问应带上一轮: %+v", msgs)
	}
	if msgs := m.reqs[2].Messages; len(msgs) != 1 {
		t.Fatalf("另一个群不应带别人的上下文: %+v", msgs)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.bot_conversation WHERE bot_id = $1 AND is_group`, id); n != 2 {
		t.Fatalf("应有两个群对话: %d", n)
	}
}

// 停用的机器人：渠道提问返回 unavailable（不调用 Done）；网页试用仍可用。没有绑定知识库：直接回复提示语，不调用模型。
func TestBotDisabledAndNoKB(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	id := f.createBot(t, map[string]any{"enabled": false, "kbIds": []string{}})
	m := &botStreamModel{}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: m})
	sink := &botSink{}
	err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: "wecom", PeerKey: "u", Text: "在吗"}, sink)
	if kbErrCode(err) != contract.CodeUnavailable || sink.done != 0 {
		t.Fatalf("停用的机器人: %v %d", err, sink.done)
	}
	if err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: uuid.New(), Channel: "wecom", PeerKey: "u", Text: "在吗"}, sink); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("不存在的机器人: %v", err)
	}
	if err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: botChannelTrial, PeerKey: "trial:a", Text: "年假"}, sink); err != nil {
		t.Fatal(err)
	}
	if sink.final != botDefaultFallback || len(m.reqs) != 0 {
		t.Fatalf("没有知识库时应直接回复提示语且不调用模型: %q %d", sink.final, len(m.reqs))
	}
	if err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: "wecom", PeerKey: "u", Text: "  "}, sink); kbErrCode(err) != contract.CodeInvalidInput {
		t.Fatalf("空提问: %v", err)
	}
}

// 模型出错：回复业务化提示（Done 已调用），记为没答上来，返回错误供渠道记日志。
func TestBotModelError(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	id := f.createBot(t, nil)
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: botFailModel{}})
	sink := &botSink{}
	err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: "wecom", PeerKey: "u", Text: "年假"}, sink)
	if err == nil || sink.done != 1 || sink.final != botBusyText {
		t.Fatalf("模型出错: %v %d %q", err, sink.done, sink.final)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.bot_message WHERE bot_id = $1 AND role = 'assistant' AND NOT answered AND error <> ''`, id); n != 1 {
		t.Fatal("出错应记录")
	}
	// 未配置模型：同样回复提示。
	e.svc.SetAgentRuntime(AgentRuntimeOptions{})
	sink = &botSink{}
	if err := e.svc.BotAnswer(t.Context(), BotQuestion{BotID: id, Channel: "wecom", PeerKey: "u", Text: "年假"}, sink); err == nil || sink.final != botBusyText {
		t.Fatalf("未配置模型: %v %q", err, sink.final)
	}
}

type botFailModel struct{}

func (botFailModel) Stream(context.Context, AgentModelRequest, func(string)) (*AgentModelResponse, error) {
	return nil, errors.New("上游超时")
}

// 网页试用（流式能力）、对话记录、赞踩、没答上来的问题（转为知识库资料 / 忽略）、按天用量。
func TestBotTrialAndOperations(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	id := f.createBot(t, nil)
	m := &botStreamModel{}
	m.steps = []func(AgentModelRequest) *AgentModelResponse{
		kbToolUse(kbUse("r1", "kb_read_page", map[string]any{"path": "假期/年假"})),
		botText("满 1 年 5 天。"),
		botText(botNoAnswerMarker),
	}
	e.svc.SetAgentRuntime(AgentRuntimeOptions{Model: m})
	sink := &botEventSink{}
	ctx := contract.WithStreamSink(t.Context(), sink)
	res, err := e.invokeCtx(t, ctx, e.admin, "platform.bot.trial", map[string]any{"botId": id, "sessionId": "s1", "text": "年假几天"})
	if err != nil {
		t.Fatal(err)
	}
	out := mustJSON(t, res.Value)
	if out["text"] != "满 1 年 5 天。" || out["answered"] != true || len(out["citations"].([]any)) != 1 || out["messageId"] == "" {
		t.Fatalf("试用结果: %v", out)
	}
	if len(sink.events) == 0 || sink.events[0].name != "delta" {
		t.Fatalf("试用应流式输出 delta 事件: %+v", sink.events)
	}
	ansID := out["messageId"].(string)
	out2 := e.mustInvoke(t, e.admin, "platform.bot.trial", map[string]any{"botId": id, "sessionId": "s1", "text": "加班费怎么算"})
	if out2["answered"] != false || out2["text"] != botDefaultFallback {
		t.Fatalf("查不到: %v", out2)
	}
	if _, err := e.invoke(t, principal(f.reader), "platform.bot.trial", map[string]any{"botId": id, "sessionId": "s1", "text": "x"}); kbErrCode(err) != contract.CodeForbidden {
		t.Fatalf("员工试用应 forbidden: %v", err)
	}
	// 对话记录：一个试用对话，两问。
	convs := e.mustInvoke(t, e.admin, "platform.bot.conversation.list", map[string]any{"botId": id})
	items := convs["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("对话记录: %v", convs)
	}
	c0 := items[0].(map[string]any)
	if c0["channel"] != "trial" || c0["questions"] != float64(2) || c0["unanswered"] != float64(1) || c0["lastQuestion"] != "加班费怎么算" {
		t.Fatalf("对话摘要: %v", c0)
	}
	if got := e.mustInvoke(t, e.admin, "platform.bot.conversation.list", map[string]any{"botId": id, "q": "加班"}); len(got["items"].([]any)) != 1 {
		t.Fatalf("关键词搜索: %v", got)
	}
	if got := e.mustInvoke(t, e.admin, "platform.bot.conversation.list", map[string]any{"botId": id, "channel": "wecom"}); len(got["items"].([]any)) != 0 {
		t.Fatalf("按渠道筛选: %v", got)
	}
	conv := e.mustInvoke(t, e.admin, "platform.bot.conversation.get", map[string]any{"id": c0["id"]})
	if msgs := conv["messages"].([]any); len(msgs) != 4 {
		t.Fatalf("对话详情: %v", conv)
	}
	// 赞踩：踩一条答上来的回答 → 进入待处理；取消 → 撤回。
	e.mustInvoke(t, e.admin, "platform.bot.feedback", map[string]any{"botId": id, "messageId": ansID, "value": -1})
	gaps := e.mustInvoke(t, e.admin, "platform.bot.gap.list", map[string]any{"botId": id})
	if gs := gaps["items"].([]any); len(gs) != 2 {
		t.Fatalf("待处理应有 2 条（查不到 1 + 被踩 1）: %v", gaps)
	}
	e.mustInvoke(t, e.admin, "platform.bot.feedback", map[string]any{"botId": id, "messageId": ansID, "value": 0})
	gaps = e.mustInvoke(t, e.admin, "platform.bot.gap.list", map[string]any{"botId": id})
	gs := gaps["items"].([]any)
	if len(gs) != 1 || gs[0].(map[string]any)["question"] != "加班费怎么算" || gs[0].(map[string]any)["reason"] != "unanswered" {
		t.Fatalf("取消踩后: %v", gaps)
	}
	if _, err := e.invoke(t, e.admin, "platform.bot.feedback", map[string]any{"botId": id, "messageId": uuid.NewString(), "value": 1}); kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("不存在的回答: %v", err)
	}
	gapID := gs[0].(map[string]any)["id"].(string)
	// 知识库管理员在自己的库里看到绑定机器人没答上来的问题，并转为资料草稿（导入后自动整理）。
	kbAdm := principal(f.kbAdmin)
	kgaps := e.mustInvoke(t, kbAdm, "platform.bot.gap.list", map[string]any{"kbId": f.kbID})
	if len(kgaps["items"].([]any)) != 1 {
		t.Fatalf("知识库管理员看到的待补充: %v", kgaps)
	}
	if _, err := e.invoke(t, principal(f.reader), "platform.bot.gap.list", map[string]any{"kbId": f.kbID}); kbErrCode(err) != contract.CodeForbidden && kbErrCode(err) != contract.CodeNotFound {
		t.Fatalf("只读员工不能看待补充: %v", err)
	}
	if _, err := e.invoke(t, kbAdm, "platform.bot.gap.convert", map[string]any{"id": gapID, "kbId": f.kb2, "title": "加班费", "text": "x"}); kbErrCode(err) == "" {
		t.Fatal("知识库管理员不能转到自己不管理的库")
	}
	conv1 := e.mustInvoke(t, kbAdm, "platform.bot.gap.convert", map[string]any{"id": gapID, "kbId": f.kbID, "title": "加班费计算", "text": "问：加班费怎么算\n答：工作日 1.5 倍。"})
	if conv1["sourceId"] == "" {
		t.Fatalf("转换结果: %v", conv1)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.kb_source WHERE kb_id = $1 AND title = '加班费计算' AND status = 'pending'`, f.kbID); n != 1 {
		t.Fatal("应导入一条文本资料")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.bot_message WHERE id = $1 AND gap_status = 'converted' AND gap_kb_id = $2`, gapID, f.kbID); n != 1 {
		t.Fatal("问题应标为已转换")
	}
	if _, err := e.invoke(t, e.admin, "platform.bot.gap.ignore", map[string]any{"id": gapID}); kbErrCode(err) != contract.CodeConflict {
		t.Fatalf("已处理的问题再忽略应 conflict: %v", err)
	}
	done := e.mustInvoke(t, e.admin, "platform.bot.gap.list", map[string]any{"botId": id, "status": "converted"})
	if d := done["items"].([]any); len(d) != 1 || d[0].(map[string]any)["kbName"] == "" {
		t.Fatalf("已处理列表: %v", done)
	}
	// 按天用量。
	st := e.mustInvoke(t, e.admin, "platform.bot.stats", map[string]any{"botId": id, "days": 7})
	days := st["days"].([]any)
	if len(days) != 7 {
		t.Fatalf("应返回 7 天（含无数据的天）: %v", st)
	}
	today := days[6].(map[string]any)
	if today["questions"] != float64(2) || today["answered"] != float64(1) || st["totals"].(map[string]any)["questions"] != float64(2) {
		t.Fatalf("今天: %v / %v", today, st["totals"])
	}
}

// 渠道配置：机密只写不回显；企业应用须已配置且一个企业应用只接一个机器人；渠道适配器读到解密后的配置并回写连接状态。
func TestBotChannels(t *testing.T) {
	f := newBotFixture(t)
	e := f.e
	e.exec(t, `DELETE FROM platform.enterprise_app_credential WHERE item IN ('wecom_bot','wechat_mp')`)
	e.exec(t, `DELETE FROM platform.bot_channel`)
	id := f.createBot(t, nil)
	other := f.createBot(t, nil)
	// 企业微信：企业应用页还没填智能机器人凭据。
	if _, err := e.invoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "wecom", "enabled": true}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("未配置企业应用应校验失败: %v", err)
	}
	e.exec(t, `INSERT INTO platform.enterprise_app_credential (item, app_id, secret, updated_at) VALUES ('wecom_bot', 'aibot-1', 'v1:k:n:x', now()), ('wechat_mp', 'wx1', 'v1:k:n:y', now())`)
	ch := e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "wecom", "enabled": true})
	if ch["status"] != "pending" {
		t.Fatalf("启用企业微信: %v", ch)
	}
	if _, err := e.invoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": other, "kind": "wecom", "enabled": true}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("同一企业应用接第二个机器人应校验失败: %v", err)
	}
	// 服务号：令牌必填、机密只写不回显。
	if _, err := e.invoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "mp", "enabled": true, "config": map[string]any{}}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("缺少必填项应校验失败: %v", err)
	}
	if _, err := e.invoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "mp", "config": map[string]any{"bogus": "1"}}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("未知配置项应校验失败: %v", err)
	}
	ch = e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "mp", "enabled": true, "secrets": map[string]any{"token": "s3cr3t"}})
	if ch["status"] != "pending" || strings.Contains(mustJSONText(t, ch), "s3cr3t") {
		t.Fatalf("保存服务号: %v", ch)
	}
	if sk := ch["secretsSet"].([]any); len(sk) != 1 || sk[0] != "token" {
		t.Fatalf("已设置的机密项: %v", ch["secretsSet"])
	}
	cfgs, err := e.svc.BotChannelsForKind(t.Context(), "mp")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfgs) != 1 || cfgs[0].BotID != id || cfgs[0].Secrets["token"] != "s3cr3t" || cfgs[0].AppKind != "wechat_mp" {
		t.Fatalf("渠道适配器读到的配置: %+v", cfgs)
	}
	if err := e.svc.SetBotChannelStatus(t.Context(), cfgs[0].ID, "connected", ""); err != nil {
		t.Fatal(err)
	}
	// 只补一个机密项：原有机密保留；状态回到等待连接。
	ch = e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "mp", "secrets": map[string]any{"aesKey": testMPAESKey}})
	if ch["status"] != "pending" || len(ch["secretsSet"].([]any)) != 2 {
		t.Fatalf("补机密后: %v", ch)
	}
	cfgs, _ = e.svc.BotChannelsForKind(t.Context(), "mp")
	if cfgs[0].Secrets["token"] != "s3cr3t" || cfgs[0].Secrets["aesKey"] != testMPAESKey {
		t.Fatalf("机密应合并: %+v", cfgs[0].Secrets)
	}
	if err := e.svc.SetBotChannelStatus(t.Context(), cfgs[0].ID, "error", "令牌不正确"); err != nil {
		t.Fatal(err)
	}
	got := e.mustInvoke(t, e.admin, "platform.bot.get", map[string]any{"id": id})
	var mp map[string]any
	for _, c := range got["channels"].([]any) {
		if c.(map[string]any)["kind"] == "mp" {
			mp = c.(map[string]any)
		}
	}
	if mp == nil || mp["status"] != "error" || mp["lastError"] != "令牌不正确" {
		t.Fatalf("渠道状态: %v", got["channels"])
	}
	apps := got["enterpriseApps"].([]any)
	if len(apps) < 2 {
		t.Fatalf("企业应用: %v", apps)
	}
	// 停用：适配器不再读到；状态为 off；另一个机器人可以接这个企业应用。
	ch = e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "wecom", "enabled": false})
	if ch["status"] != "off" {
		t.Fatalf("停用后: %v", ch)
	}
	if cfgs, _ := e.svc.BotChannelsForKind(t.Context(), "wecom"); len(cfgs) != 0 {
		t.Fatalf("停用的渠道不应被适配器读到: %+v", cfgs)
	}
	e.mustInvoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": other, "kind": "wecom", "enabled": true})
	// 停用机器人：渠道不再被读到。
	e.mustInvoke(t, e.admin, "platform.bot.update", map[string]any{"id": other, "enabled": false})
	if cfgs, _ := e.svc.BotChannelsForKind(t.Context(), "wecom"); len(cfgs) != 0 {
		t.Fatalf("停用机器人的渠道不应被读到: %+v", cfgs)
	}
	// 用量：企业应用被几个启用渠道使用（含停用的机器人？只数启用渠道）。
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		u, err := BotEnterpriseAppUsageTx(ctx, tx)
		if err != nil {
			return err
		}
		if u["wechat_mp"] != 1 || u["wecom_bot"] != 1 {
			t.Errorf("企业应用使用数: %v", u)
		}
		return nil
	})
	// 飞书：企业应用必须是飞书类型的身份源。
	if _, err := e.invoke(t, e.admin, "platform.bot.channel.save", map[string]any{"botId": id, "kind": "feishu", "enabled": true}); kbErrCode(err) != contract.CodeValidationFailed {
		t.Fatalf("飞书缺少企业应用应校验失败: %v", err)
	}
}

// invokeCtx 与 invoke 相同，但使用给定上下文（流式能力测试）。
func (e *testEnv) invokeCtx(t *testing.T, ctx context.Context, p *contract.Principal, id string, args any) (*contract.Result, error) {
	t.Helper()
	spec, ok := e.svc.Spec(id)
	if !ok {
		t.Fatalf("能力 %s 不存在", id)
	}
	raw := []byte(mustJSONText(t, args))
	c := contracttest.NormalizedCall(p, id, raw)
	if spec.Authorize != nil {
		if err := spec.Authorize(ctx, p, c.Args); err != nil {
			return nil, err
		}
	}
	return spec.Handler(ctx, c)
}

// botEventSink 记录流式能力写出的事件。
type botEventSink struct {
	mu     sync.Mutex
	events []struct {
		name string
		data string
	}
}

func (s *botEventSink) Emit(_ context.Context, event string, data json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, struct {
		name string
		data string
	}{event, string(data)})
	return nil
}

// seedBotExamples 准备契约示例用的企业机器人（第 23 章 6.2）：exBotID 绑定 exKBID、有一段对话（一条答上来的回答、两条待处理问题）；
// exBotDeleteID 供删除示例。在 seedKBExamples 之后调用。
func (e *testEnv) seedBotExamples(t *testing.T) {
	t.Helper()
	e.exec(t, `DELETE FROM platform.kb_grant WHERE subject_type = 'bot' AND subject_id IN ($1, $2)`, exBotID, exBotDeleteID)
	e.exec(t, `DELETE FROM platform.bot WHERE id IN ($1, $2) OR lower(name) = lower('示例：人事小助手')`, exBotID, exBotDeleteID)
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		now := time.Now()
		for _, s := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO platform.bot (id, name, intro, fallback_text, audience, enabled, created_by, created_at, updated_at) VALUES
 ($1, '示例：销售答疑', '回答报价问题', '没查到，请联系销售部', 'internal', true, $3, $4, $4),
 ($2, '示例：待删除机器人', '', '没查到', 'internal', false, $3, $4, $4)`, []any{exBotID, exBotDeleteID, exAdminUser, now}},
			{`INSERT INTO platform.kb_grant (kb_id, subject_type, subject_id, created_at) VALUES ($1, 'bot', $2, $3)`, []any{exKBID, exBotID, now}},
			{`INSERT INTO platform.bot_conversation (id, bot_id, channel, peer_key, is_group, created_at, last_at) VALUES ($1, $2, 'web', 'visitor-1', false, $3, $3)`,
				[]any{exBotConvID, exBotID, now}},
			{`INSERT INTO platform.bot_message (id, conversation_id, bot_id, channel, role, content, question, answered, gap_status, created_at) VALUES
 ($1, $4, $5, 'web', 'assistant', '标准版每年 2 万元。', '标准版多少钱？', true, '', $6),
 ($2, $4, $5, 'web', 'assistant', '没查到，请联系销售部', '加班费怎么算？', false, 'open', $6),
 ($3, $4, $5, 'web', 'assistant', '没查到，请联系销售部', '今天天气如何？', false, 'open', $6)`,
				[]any{exBotAnswerID, exBotGapID, exBotGap2ID, exBotConvID, exBotID, now}},
		} {
			if _, err := tx.Exec(ctx, s.sql, s.args...); err != nil {
				return err
			}
		}
		return nil
	})
}
