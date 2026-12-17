package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/assistant"
)

func TestParseSSE(t *testing.T) {
	in := ": ping\n\nevent: conversation\ndata: {\"conversationId\":\"c1\"}\n\n" +
		"event: text_delta\ndata: {\"delta\":\"你\"}\n\n: ping\n\n" +
		"event: result\ndata: {\"a\":\ndata: 1}\n\n"
	evs, err := parseSSE(strings.NewReader(in))
	require.NoError(t, err)
	require.Len(t, evs, 3)
	assert.Equal(t, "conversation", evs[0].Name)
	assert.JSONEq(t, `{"conversationId":"c1"}`, string(evs[0].Data))
	assert.Equal(t, "result", evs[2].Name)
	assert.Equal(t, "{\"a\":\n1}", string(evs[2].Data), "多行 data 以换行连接")
}

func TestSummarizeTurn(t *testing.T) {
	evs := []Event{
		{Name: "conversation", Data: json.RawMessage(`{"conversationId":"c9","title":"x"}`)},
		{Name: "text_delta", Data: json.RawMessage(`{"delta":"好的，"}`)},
		{Name: "text_delta", Data: json.RawMessage(`{"delta":"开始。"}`)},
		{Name: "tool_call", Data: json.RawMessage(`{"id":"t1","tool":"propose_changes","args":{}}`)},
		{Name: "fix_round", Data: json.RawMessage(`{"round":1,"errors":2}`)},
		{Name: "fix_round", Data: json.RawMessage(`{"round":2,"errors":1}`)},
		{Name: "proposal", Data: json.RawMessage(`{"proposal":{"id":"c9:3","fixRounds":2,"items":[],"validation":{"errors":[],"warnings":[]}}}`)},
		{Name: "result", Data: json.RawMessage(`{"conversationId":"c9","stopReason":"end_turn","usage":{"inputTokens":100,"outputTokens":20}}`)},
	}
	tr := summarizeTurn(evs)
	assert.Equal(t, "c9", tr.ConversationID)
	assert.Equal(t, "好的，开始。", tr.Text)
	assert.Equal(t, 2, tr.FixRoundEvents)
	require.NotNil(t, tr.Proposal)
	assert.Equal(t, 2, tr.Proposal.FixRounds)
	assert.Equal(t, int64(100), tr.Usage.InputTokens)
	assert.Equal(t, int64(20), tr.Usage.OutputTokens)
	assert.Equal(t, []string{"propose_changes"}, tr.Tools)
	assert.Nil(t, tr.Err)

	q := summarizeTurn([]Event{
		{Name: "question", Data: json.RawMessage(`{"questions":[{"id":"scope","text":"需要审批吗？","options":["需要","不需要"]}]}`)},
		{Name: "error", Data: json.RawMessage(`{"code":"unavailable","message":"模型服务超时","retryable":true}`)},
	})
	require.Len(t, q.Questions, 1)
	assert.Equal(t, "scope", q.Questions[0].ID)
	require.NotNil(t, q.Err)
	assert.Equal(t, "unavailable", q.Err.Code)
	assert.True(t, q.Err.Retryable)
}

func TestMapAnswers(t *testing.T) {
	asked := []assistant.Question{
		{ID: "approval", Text: "需要审批吗？", Options: []string{"需要", "不需要"}},
		{ID: "notify", Text: "如何提醒？"},
		{ID: "q1", Text: "范围？", Options: []string{"按你的建议", "最小"}},
	}
	// 同 ID 直接使用；其余按顺序分配预置回答；预置回答不在选项中时作为 other；仍没有回答的问题用默认回答。
	preset := []assistant.Answer{{QuestionID: "q1", Choices: []string{"按你的建议"}}, {QuestionID: "x", Choices: []string{"需要"}}}
	got := mapAnswers(asked, preset)
	require.Len(t, got, 3)
	assert.Equal(t, assistant.Answer{QuestionID: "approval", Choices: []string{"需要"}}, got[0])
	assert.Equal(t, assistant.Answer{QuestionID: "notify", Choices: []string{}, Other: defaultAnswer}, got[1])
	assert.Equal(t, assistant.Answer{QuestionID: "q1", Choices: []string{"按你的建议"}}, got[2])

	got = mapAnswers(asked[1:2], []assistant.Answer{{QuestionID: "a", Choices: []string{"短信"}}})
	assert.Equal(t, []assistant.Answer{{QuestionID: "notify", Choices: []string{}, Other: "短信"}}, got)
}

const baseDSL = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: ev1, title: 新应用}
spec: {timezone: Asia/Shanghai}
`

func completeItems() []assistant.ProposalItem {
	s := func(v string) *string { return &v }
	return []assistant.ProposalItem{
		{ID: "i1", Kind: "Object", Name: "leave", Change: "added", After: s("apiVersion: paas.example.com/v1\nkind: Object\nmetadata: {name: leave}\nspec: {schema: {type: object, properties: {reason: {type: string}}}}\n")},
		{ID: "i2", Kind: "Form", Name: "leave_form", Change: "added", After: s("apiVersion: paas.example.com/v1\nkind: Form\nmetadata: {name: leave_form}\nspec: {object: leave}\n")},
		{ID: "i3", Kind: "View", Name: "leave_list", Change: "added", After: s("apiVersion: paas.example.com/v1\nkind: View\nmetadata: {name: leave_list}\nspec: {object: leave, type: table}\n")},
		{ID: "i4", Kind: "Role", Name: "employee", Change: "added", After: s("apiVersion: paas.example.com/v1\nkind: Role\nmetadata: {name: employee}\nspec: {}\n")},
		{ID: "i5", Kind: "Navigation", Name: "main", Change: "added", After: s("apiVersion: paas.example.com/v1\nkind: Navigation\nmetadata: {name: main}\nspec: {items: [{view: leave_list}]}\n")},
	}
}

func TestEvaluateProposal(t *testing.T) {
	c := &assistant.CreateCase{Name: "c"}
	c.Expect.Assertions = []assistant.Assertion{{Type: "resource", Kind: "Object", Name: "leave"}, {Type: "complete_app"}}

	p := &assistant.Proposal{Items: completeItems()}
	dsl, _, fails := evaluateProposal(baseDSL, p, c, nil)
	assert.Empty(t, fails)
	assert.Contains(t, dsl, "kind: Navigation")
	assert.Contains(t, dsl, "kind: Application", "保存的是完整候选 DSL")

	// 校验 error 与断言失败都计入原因。
	p.Validation.Errors = []assistant.ValidationError{{Resource: "Object/leave", Line: 3, Message: "未知类型"}}
	p.Items = p.Items[:4]
	_, _, fails = evaluateProposal(baseDSL, p, c, nil)
	require.Len(t, fails, 2)
	assert.Contains(t, fails[0], "Object/leave")
	assert.Contains(t, fails[0], "未知类型")
	assert.Contains(t, fails[1], "没有 Navigation")

	// 删除项从候选中去掉。
	p = &assistant.Proposal{Items: append(completeItems()[1:], assistant.ProposalItem{ID: "i6", Kind: "Object", Name: "leave", Change: "removed"})}
	dsl, _, fails = evaluateProposal(baseDSL+"---\n"+*completeItems()[0].After, p, c, nil)
	assert.NotContains(t, dsl, "kind: Object")
	assert.Contains(t, strings.Join(fails, ";"), "没有对象")
}

// fakePlatform 模拟试用实例的公开接口：登录、建应用（异步变 active）、助手对话（SSE）、草稿、丢弃（人工确认）。
type fakePlatform struct {
	mu        sync.Mutex
	apps      map[string]string // key → status
	calls     []string
	chatArgs  []map[string]any
	chatTurns [][]string // 每次对话返回的 SSE 文本（按顺序消费）
	saved     map[string]any
	pending   map[string]string // confirmationId → app key
	createErr map[string]any    // 非 nil 时 platform.app.create 返回 409 与该错误体
	confirm   map[string]bool   // 这些能力返回 confirmation_required（通用处理：只记录链接，不批准）
}

func newFakePlatform(turns ...[]string) *fakePlatform {
	return &fakePlatform{apps: map[string]string{}, chatTurns: turns, pending: map[string]string{}}
}

func (f *fakePlatform) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["username"] != "admin" || in["password"] != "pw" || r.Header.Get("Origin") == "" {
			writeJSON(w, 401, map[string]any{"code": "unauthenticated"})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "zeokeel_session", Value: "s1", Path: "/"})
		writeJSON(w, 200, map[string]any{})
	})
	mux.HandleFunc("POST /api/call/{cap}", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("zeokeel_session"); err != nil || c.Value != "s1" {
			writeJSON(w, 401, map[string]any{"code": "unauthenticated"})
			return
		}
		capID := r.PathValue("cap")
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, capID)
		key, _ := in["key"].(string)
		switch {
		case f.confirm[capID]:
			f.pending["cf1"] = key
			writeJSON(w, 428, map[string]any{"code": "confirmation_required", "confirmationId": "cf1",
				"confirmUrl": "https://x/confirm/cf1", "expiresAt": "2026-12-12T10:00:00Z"})
		case capID == "platform.app.create":
			assert.Equal(t, "draft", in["stage"])
			if f.createErr != nil {
				writeJSON(w, 409, f.createErr)
				return
			}
			f.apps[key] = "provisioning"
			writeJSON(w, 200, map[string]any{"key": key, "status": "provisioning"})
		case capID == "platform.app.get":
			st, ok := f.apps[key]
			if !ok {
				writeJSON(w, 404, map[string]any{"code": "not_found"})
				return
			}
			if st == "provisioning" {
				f.apps[key] = "active"
			}
			if st == "deleting" {
				f.apps[key] = "deleted" // 删除任务完成后 app.get 仍返回该应用，status = deleted
			}
			writeJSON(w, 200, map[string]any{"key": key, "status": st})
		case capID == "platform.app.discard":
			// ADR-029：丢弃构建中应用无需人工确认，直接进入删除。
			f.apps[key] = "deleting"
			writeJSON(w, 200, map[string]any{"key": key, "status": "deleting"})
		case capID == "platform.confirmation.decide":
			// 人工确认只能由用户本人在浏览器中完成：评测驱动绝不能调用它。
			t.Errorf("评测驱动不得调用 platform.confirmation.decide")
			writeJSON(w, 403, map[string]any{"code": "forbidden"})
		case strings.HasSuffix(capID, ".assistant.status"):
			writeJSON(w, 200, map[string]any{"configured": true, "model": "m"})
		case strings.HasSuffix(capID, ".dsl.draft.get"):
			// stage: draft 的空白应用没有草稿（只有发布版本），此时以发布版本为初始 DSL。
			writeJSON(w, 404, map[string]any{"code": "not_found", "message": "草稿不存在"})
		case strings.HasSuffix(capID, ".dsl.get"):
			writeJSON(w, 200, map[string]any{"source": baseDSL, "contentHash": "h0"})
		case strings.HasSuffix(capID, ".dsl.draft.save"):
			f.saved = in
			writeJSON(w, 200, map[string]any{"valid": true, "contentHash": "h1"})
		case strings.HasSuffix(capID, ".assistant.chat"):
			assert.Equal(t, "text/event-stream", r.Header.Get("Accept"))
			f.chatArgs = append(f.chatArgs, in)
			if len(f.chatTurns) == 0 {
				writeJSON(w, 500, map[string]any{"code": "internal"})
				return
			}
			body := f.chatTurns[0]
			f.chatTurns = f.chatTurns[1:]
			if len(body) == 1 && strings.HasPrefix(body[0], "{") {
				writeJSON(w, 503, json.RawMessage(body[0]))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for _, ev := range body {
				_, _ = io.WriteString(w, ev+"\n\n")
			}
		default:
			writeJSON(w, 404, map[string]any{"code": "not_found", "message": capID})
		}
	})
	return mux
}

func sse(name string, v any) string {
	b, _ := json.Marshal(v)
	return fmt.Sprintf("event: %s\ndata: %s", name, b)
}

func proposalTurn(items []assistant.ProposalItem, fixRounds int) []string {
	out := []string{sse("conversation", map[string]any{"conversationId": "c1"})}
	for i := 1; i <= fixRounds; i++ {
		out = append(out, sse("fix_round", map[string]any{"round": i, "errors": 1}))
	}
	return append(out,
		sse("proposal", map[string]any{"proposal": map[string]any{"id": "c1:4", "baseContentHash": "h0", "items": items, "fixRounds": fixRounds,
			"validation": map[string]any{"errors": []any{}, "warnings": []any{}}}}),
		sse("done", map[string]any{"messageId": "c1:4"}),
		sse("result", map[string]any{"conversationId": "c1", "usage": map[string]any{"inputTokens": 1000, "outputTokens": 300}}))
}

func newTestRunner(t *testing.T, f *fakePlatform) (*Runner, string) {
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	cl, err := NewClient(srv.URL, "", false)
	require.NoError(t, err)
	cl.minGap = time.Millisecond
	require.NoError(t, cl.Login(context.Background(), "admin", "pw"))
	out := t.TempDir()
	return &Runner{Client: cl, OutDir: out, Poll: time.Millisecond, RetryWait: time.Millisecond, Suffix: func() string { return "zz" }}, out
}

func vehicleCase() *assistant.CreateCase {
	c := &assistant.CreateCase{Name: "create_vehicle", Request: "公司车辆管理", Initial: "base/blank.yaml", InitialSource: baseDSL,
		Answers: []assistant.Answer{{QuestionID: "q1", Choices: []string{"按你的建议"}}}}
	c.Expect.Assertions = []assistant.Assertion{{Type: "complete_app"}}
	return c
}

func TestRunCaseQuestionThenProposal(t *testing.T) {
	f := newFakePlatform(
		[]string{sse("conversation", map[string]any{"conversationId": "c1"}),
			sse("question", map[string]any{"questions": []any{map[string]any{"id": "scope", "text": "范围？"}}}),
			sse("result", map[string]any{"conversationId": "c1", "usage": map[string]any{"inputTokens": 500, "outputTokens": 50}})},
		proposalTurn(completeItems(), 2),
	)
	r, out := newTestRunner(t, f)
	res := r.RunCase(context.Background(), 3, vehicleCase())

	assert.True(t, res.Pass, "%v", res.Reasons)
	assert.Equal(t, "ev3zz", res.App)
	assert.Equal(t, 1, res.Questions)
	assert.Equal(t, 2, res.FixRounds)
	assert.Equal(t, int64(1500), res.Usage.InputTokens)
	assert.Equal(t, int64(350), res.Usage.OutputTokens)
	require.NotNil(t, res.DraftValid)
	assert.True(t, *res.DraftValid)
	assert.True(t, res.Discarded)
	assert.Empty(t, res.Pending)

	require.Len(t, f.chatArgs, 2)
	assert.Equal(t, "公司车辆管理", f.chatArgs[0]["message"])
	assert.Equal(t, "c1", f.chatArgs[1]["conversationId"])
	ans := f.chatArgs[1]["answers"].([]any)[0].(map[string]any)
	assert.Equal(t, "scope", ans["questionId"], "预置回答映射到模型实际提出的问题")
	assert.Equal(t, "h0", f.saved["ifContentHash"], "全部接受：以 baseContentHash 保存")
	assert.Len(t, f.saved["resources"], 5)
	assert.Equal(t, map[string]string{"ev3zz": "deleted"}, f.apps, "应用已丢弃")
	assert.NotContains(t, f.calls, "platform.confirmation.decide")

	dsl, err := os.ReadFile(filepath.Join(out, "create_vehicle.dsl.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(dsl), "kind: Navigation")
	_, err = os.Stat(filepath.Join(out, "create_vehicle.json"))
	assert.NoError(t, err)
}

func TestRunCaseFailures(t *testing.T) {
	// 第二次追问：失败；模型服务不可用时重试一次，仍失败记原因。
	q := []string{sse("question", map[string]any{"questions": []any{map[string]any{"id": "a", "text": "?"}}}), sse("result", map[string]any{})}
	f := newFakePlatform(q, q)
	r, _ := newTestRunner(t, f)
	res := r.RunCase(context.Background(), 1, vehicleCase())
	assert.False(t, res.Pass)
	assert.Contains(t, strings.Join(res.Reasons, ";"), "第 2 次追问")
	assert.True(t, res.Discarded)

	unavailable := []string{`{"code":"unavailable","message":"模型服务超时","retryable":true}`}
	f = newFakePlatform(unavailable, unavailable)
	r, _ = newTestRunner(t, f)
	res = r.RunCase(context.Background(), 2, vehicleCase())
	assert.False(t, res.Pass)
	assert.Equal(t, 1, res.Retries)
	assert.Contains(t, strings.Join(res.Reasons, ";"), "模型服务超时")
	assert.Len(t, f.chatArgs, 2)

	// 重试一次后成功。
	f = newFakePlatform(unavailable, proposalTurn(completeItems(), 0))
	r, _ = newTestRunner(t, f)
	res = r.RunCase(context.Background(), 2, vehicleCase())
	assert.True(t, res.Pass, "%v", res.Reasons)
	assert.Equal(t, 1, res.Retries)

	// 没有提议（只回复文本）。
	f = newFakePlatform([]string{sse("text_delta", map[string]any{"delta": "我无法完成"}), sse("result", map[string]any{})})
	r, _ = newTestRunner(t, f)
	res = r.RunCase(context.Background(), 4, vehicleCase())
	assert.False(t, res.Pass)
	assert.Contains(t, strings.Join(res.Reasons, ";"), "没有提议")
	assert.Contains(t, res.Text, "我无法完成")
}

// 每用户构建中应用数达到上限（app.max_unlaunched_per_user）时 platform.app.create 返回 conflict：用例记为失败并要求停止评测。
func TestRunCaseUnlaunchedLimit(t *testing.T) {
	f := newFakePlatform()
	f.createErr = map[string]any{"code": "conflict", "message": "构建中的应用过多，请先发布或丢弃"}
	r, _ := newTestRunner(t, f)
	res := r.RunCase(context.Background(), 1, vehicleCase())
	assert.False(t, res.Pass)
	assert.True(t, res.Stop, "达到上限后应停止评测")
	assert.Contains(t, strings.Join(res.Reasons, ";"), "构建中的应用过多")
	assert.Empty(t, f.chatArgs)
}

// 通用处理：任何返回 confirmation_required 的调用只记录确认链接，不等待、不批准（人工确认只能由用户本人完成）。
func TestRunCasePendingConfirmationNotApproved(t *testing.T) {
	f := newFakePlatform()
	f.confirm = map[string]bool{"platform.app.create": true}
	r, _ := newTestRunner(t, f)
	res := r.RunCase(context.Background(), 1, vehicleCase())
	assert.False(t, res.Pass)
	assert.True(t, res.Stop)
	require.Len(t, res.Pending, 1)
	assert.Equal(t, "platform.app.create", res.Pending[0].Capability)
	assert.Equal(t, "https://x/confirm/cf1", res.Pending[0].ConfirmURL)
	assert.NotContains(t, f.calls, "platform.confirmation.decide")

	// 丢弃若仍需确认（旧版本平台）：同样只记录链接。
	f = newFakePlatform(proposalTurn(completeItems(), 0))
	f.confirm = map[string]bool{"platform.app.discard": true}
	r, _ = newTestRunner(t, f)
	res = r.RunCase(context.Background(), 2, vehicleCase())
	assert.True(t, res.Pass, "%v", res.Reasons)
	assert.False(t, res.Discarded)
	require.Len(t, res.Pending, 1)
	assert.Equal(t, "platform.app.discard", res.Pending[0].Capability)
	assert.NotContains(t, f.calls, "platform.confirmation.decide")
}

func TestReport(t *testing.T) {
	ok := true
	results := []*Result{
		{Case: "create_crm", Template: "crm", Pass: true, FixRounds: 1, Questions: 0, Duration: 60 * time.Second, DraftValid: &ok,
			Usage: assistant.Usage{InputTokens: 1000, OutputTokens: 200}},
		{Case: "create_oa", Template: "oa", Pass: false, FixRounds: 3, Duration: 120 * time.Second,
			Reasons: []string{"提议有 1 个校验 error：Object/x 第 3 行：未知类型"}, Category: "模型能力"},
		{Case: "create_vehicle", Pass: true, FixRounds: 2, Questions: 1, Duration: 90 * time.Second, App: "ev3ab",
			Pending: []Pending{{Capability: "platform.app.discard", ConfirmURL: "https://x/confirm/c3"}}},
	}
	md := Report(results, ReportMeta{Model: "m1", URL: "https://x", Started: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)})
	assert.Contains(t, md, "通过率：2/3（66.7%）")
	assert.Contains(t, md, "| 模板 | 1/2")
	assert.Contains(t, md, "| 非模板 | 1/1")
	assert.Contains(t, md, "平均自动修复轮数：2.00")
	assert.Contains(t, md, "平均耗时：90.0 秒")
	assert.Contains(t, md, "## 失败用例")
	assert.Contains(t, md, "### create_oa")
	assert.Contains(t, md, "未知类型")
	assert.Contains(t, md, "模型能力")
	assert.Contains(t, md, "| create_vehicle |")
	assert.Contains(t, md, "## 待用户确认的操作")
	assert.Contains(t, md, "| ev3ab | create_vehicle | platform.app.discard | https://x/confirm/c3 |")
	assert.NotContains(t, md, "评测提前停止")
	assert.Contains(t, md, "精确名通过 2、同义名通过 0")
	syn := Report(append(results, &Result{Case: "create_asset", Template: "asset", Pass: true, Synonyms: map[string]string{"asset_assignment": "assignment"}}), ReportMeta{})
	assert.Contains(t, syn, "精确名通过 2、同义名通过 1")
	assert.Contains(t, syn, "通过（同义名 asset_assignment→assignment）")
	stopped := Report(append(results, &Result{Case: "create_x", Stop: true, Reasons: []string{"创建应用失败：构建中的应用过多"}}), ReportMeta{})
	assert.Contains(t, stopped, "评测提前停止")
}

// 评测断言 complete_app 与平台的完整性检查是同一规则（ADR-039）：run7（create_crm）的提议中平台给出的 incomplete
// 与评测的失败原因逐项相同。
func TestCompleteAppMatchesPlatformIncomplete(t *testing.T) {
	src, err := os.ReadFile("../../test/fixtures/assistant/complete_app/run7_create_crm.yaml")
	require.NoError(t, err)
	p := &assistant.Proposal{}
	for _, d := range splitDocs(string(src)) {
		r, err := assistant.ParseDSL(d)
		require.NoError(t, err)
		for k := range r {
			kind, name, _ := strings.Cut(k, "/")
			if kind == "Application" {
				continue
			}
			after := d
			p.Items = append(p.Items, assistant.ProposalItem{ID: k, Kind: kind, Name: name, Change: "added", After: &after})
		}
	}
	cand, err := assistant.ParseDSL(string(src))
	require.NoError(t, err)
	p.Incomplete = assistant.CompleteAppProblems(cand)
	require.Len(t, p.Incomplete, 4)

	c := &assistant.CreateCase{Name: "create_crm", InitialSource: baseDSL}
	c.Expect.Assertions = []assistant.Assertion{{Type: "complete_app"}}
	_, _, fails := evaluateProposal(baseDSL, p, c, nil)
	require.Len(t, fails, 1)
	assert.True(t, strings.HasSuffix(fails[0], "不是完整应用："+strings.Join(p.Incomplete, "；")), fails[0])
}
