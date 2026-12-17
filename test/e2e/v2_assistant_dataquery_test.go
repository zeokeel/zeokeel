package e2e

// 应用站点的数据问答（第 14.10 节、ADR-056）：普通使用者以 mode: "data" 提问，助手的查询与统计以本人身份
// 经完整调用管道执行。两个 "本人" 数据范围的员工各自只查到自己的报销单，统计也只计本人的记录；
// 数据问答的工具集中没有构建工具。

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
)

func TestV2AssistantDataQueryRespectsRowScope(t *testing.T) {
	e := setupV2(t, v2Options{AI: true, Script: fakellm.Script{Cases: []fakellm.Case{{
		Name:  "data-query",
		Match: "我有哪些报销单",
		Turns: []fakellm.Turn{
			{Text: "我来查一下。", ToolCalls: []fakellm.ToolCall{
				{Name: "expense_claim_query", Arguments: json.RawMessage(`{"fields":["title"],"limit":50}`)},
				{Name: "expense_claim_aggregate", Arguments: json.RawMessage(`{"metrics":[{"fn":"count","as":"n"}]}`)},
			}},
			{Text: "| 报销事由 |\n| --- |\n| 见上 |"},
		},
	}}}})
	const app = "exp"
	e.createFromTemplate(e.admin, app, "费用报销", "expense", app+".expense_claim.query")

	aliceID, alice := e.makeEndUser("alice_data")
	bobID, bob := e.makeEndUser("bob_data")
	e.bindRole(e.admin, app, "employee", aliceID)
	e.bindRole(e.admin, app, "employee", bobID)
	e.eventually(30*time.Second, "员工角色生效", func() bool {
		code, _ := e.call(alice, app+".expense_claim.query", map[string]any{})
		code2, _ := e.call(bob, app+".expense_claim.query", map[string]any{})
		return code == http.StatusOK && code2 == http.StatusOK
	})
	for _, c := range []struct{ sid, title string }{
		{alice, "爱丽丝的差旅报销"}, {alice, "爱丽丝的办公用品"}, {bob, "鲍勃的招待费"},
	} {
		e.callOK(c.sid, app+".expense_claim.create", map[string]any{"title": c.title})
	}

	// 普通使用者可调用助手状态（能力级授权同 chat）
	st := e.callOK(alice, app+".assistant.status", map[string]any{})
	assert.Equal(t, true, st["configured"])

	ask := func(sid string) (titles []string, count float64) {
		t.Helper()
		code, evs, errOut := e.chat(sid, app, map[string]any{"message": "我有哪些报销单？一共几张", "mode": "data"})
		require.Equal(t, http.StatusOK, code, "%v", errOut)
		require.Nil(t, lastEvent(evs, "error"), "%v", lastEvent(evs, "error"))
		for _, ev := range evs {
			if ev.Event != "tool_result" {
				continue
			}
			require.Equal(t, true, ev.Data["ok"], "%v", ev.Data)
			res, _ := ev.Data["result"].(map[string]any)
			for _, it := range asSlice(res["items"]) {
				m := it.(map[string]any)
				if s, ok := m["title"].(string); ok {
					titles = append(titles, s)
				}
				if n, ok := m["n"].(float64); ok {
					count = n
				}
			}
		}
		return titles, count
	}
	titles, n := ask(alice)
	assert.ElementsMatch(t, []string{"爱丽丝的差旅报销", "爱丽丝的办公用品"}, titles, "只查到本人的报销单")
	assert.EqualValues(t, 2, n, "统计只计本人的记录")
	titles, n = ask(bob)
	assert.Equal(t, []string{"鲍勃的招待费"}, titles)
	assert.EqualValues(t, 1, n)
	e.requireNoLLMErrors()

	// 数据问答的模型请求：工具集只有查询、统计与追问，系统提示词不含 DSL
	reqs := e.llm.Requests()
	require.NotEmpty(t, reqs)
	for _, tool := range reqs[0].Tools {
		assert.True(t, tool == "ask_user" || strings.HasSuffix(tool, "_query") || strings.HasSuffix(tool, "_aggregate"), tool)
	}
	assert.Contains(t, reqs[0].Tools, "expense_claim_query")
	require.NotEmpty(t, reqs[0].Messages)
	assert.Contains(t, reqs[0].Messages[0].Content, "数据问答")
	assert.NotContains(t, reqs[0].Messages[0].Content, "propose_changes")
}
