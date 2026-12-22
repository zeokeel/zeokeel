package workflow

import "testing"

// 内置模板的分页写法（ADR-505：查询 limit 上限 200，超过一页时用 switch 跳回查询步骤）：
// 第一次没有 cursor，之后带上一页的 nextCursor，hasMore 为 false 时结束；每页的记录都处理到。
func TestMachinePagingByJumpBack(t *testing.T) {
	wf := compileT(t, `[
	  {"find": {"call": "zeokeel", "with": {"capability": "crm.plan.query",
	      "args": {"limit": 200, "cursor": "${ has(context.cursor) ? context.cursor : null }"}},
	    "export": {"as": "${ {'plans': output.items, 'cursor': output.hasMore ? output.nextCursor : null, 'more': output.hasMore} }"}}},
	  {"each": {"for": {"each": "item", "in": "${ context.plans }"}, "do": [
	    {"c": {"call": "zeokeel", "with": {"capability": "crm.task.create", "args": {"plan": "${ task.item.id }"}}}}
	  ]}},
	  {"next": {"switch": [{"more": {"when": "${ context.more }", "then": "find"}}, {"done": {"then": "end"}}]}}
	]`)
	var cursors []any
	h := &fakeHost{respond: func(c fakeCall) (any, error) {
		if c.cap != "crm.plan.query" {
			return map[string]any{"id": "t"}, nil
		}
		cur := c.args.(map[string]any)["cursor"]
		cursors = append(cursors, cur)
		if cur == nil {
			return map[string]any{"items": []any{map[string]any{"id": "p1"}, map[string]any{"id": "p2"}}, "hasMore": true, "nextCursor": "c2"}, nil
		}
		return map[string]any{"items": []any{map[string]any{"id": "p3"}}, "hasMore": false}, nil
	}}
	_, out := runT(t, wf, h, map[string]any{})
	if out.Status != FlowCompleted {
		t.Fatalf("%+v", out)
	}
	if len(cursors) != 2 || cursors[0] != nil || cursors[1] != "c2" {
		t.Fatalf("游标 %v", cursors)
	}
	var plans []any
	keys := map[string]bool{}
	for _, c := range h.calls {
		if c.cap == "crm.task.create" {
			plans = append(plans, c.args.(map[string]any)["plan"])
			if keys[c.key] {
				t.Fatalf("跳回后同一位置的调用复用了幂等键 %s：平台会当作重复调用、不再执行", c.key)
			}
			keys[c.key] = true
		}
	}
	if len(plans) != 3 || plans[0] != "p1" || plans[2] != "p3" {
		t.Fatalf("处理的记录 %v", plans)
	}
}
