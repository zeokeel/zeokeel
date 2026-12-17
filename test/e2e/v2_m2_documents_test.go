package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 主从单据（M2，ADR-060～066）三个模板的主流程（测试版，真实后端）：
//   - 采购：请购（组成创建，两行明细）→ 审批 → 部分转换为订单 → 再转剩余 → 已全部转换时拒绝 → 订单作废冲回已转数量 →
//     订单下单 → 转入库验收 → 订单自动完成（complete 守卫用 children 跨对象变量）；
//   - 进销存：入库确认过账 → 出库数量超过库存时确认被拒、整体回滚 → 正常出库 → 冲销出库、冲销入库；
//   - 报销：预算占用 → 超预算时审批通过后执行失败（approved_failed，单据仍待审批）→ 作废退回预算。

// m2App 从模板新建测试版应用并灌入示例数据，返回 flowRun（boss 绑定到全部业务角色）。
func m2App(t *testing.T, e *v2env, org *flowOrg, key, template string) *flowRun {
	t.Helper()
	e.createDraftApp(e.admin, key, template, template, "")
	e.waitTestEnv(e.admin, key, "就绪", testEnvReady)
	e.runAppJob(e.admin, key+".testenv.seed", map[string]any{})
	runTemplateFlow(t, e, org, key, nil)
	return &flowRun{t: t, e: e, org: org, key: key, ids: map[string]string{}, obj: map[string]string{}}
}

// deep 递归换掉占位符（明细数组中的对象也处理，见 flowRun.resolve）。
func (f *flowRun) deep(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, it := range x {
			out[k] = f.deep(it)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, it := range x {
			out[i] = f.deep(it)
		}
		return out
	}
	return f.resolve(v)
}

// call 以平台管理员（测试版应用管理员）调用本应用能力，返回 HTTP 状态与输出。
func (f *flowRun) call(object, op string, args map[string]any) (int, map[string]any) {
	return f.e.callTest(f.e.admin, f.cap(object, op), f.deep(args), "")
}

func (f *flowRun) must(object, op string, args map[string]any) map[string]any {
	f.t.Helper()
	code, out := f.call(object, op, args)
	require.Equal(f.t, http.StatusOK, code, "%s.%s：%v", object, op, out)
	return out
}

// rec 读取对象 object 的记录 id（可带 expand）。
func (f *flowRun) rec(object, id string, expand ...string) map[string]any {
	args := map[string]any{"id": id}
	if len(expand) > 0 {
		args["expand"] = expand
	}
	return f.must(object, "get", args)
}

// lines 读取单据的组成明细（按行键 field 的值索引）。
func (f *flowRun) lines(object, id, key string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, l := range asSlice(f.rec(object, id, "lines")["lines"]) {
		m := l.(map[string]any)
		out[fmt.Sprint(m[key])] = m
	}
	return out
}

// trans 执行流转，返回 HTTP 状态与输出（不等待）。
func (f *flowRun) trans(object, id, name string) (int, map[string]any) {
	return f.call(object, name, map[string]any{"id": id, "row_version": rv(f.rec(object, id))})
}

// num 把十进制文本 / 数字规范为去掉多余小数零的文本。
func num(v any) string {
	s := fmt.Sprint(v)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

func TestM2DocumentTemplates(t *testing.T) {
	e := setupV2(t, v2Options{})
	e.needCaps(t, e.admin, "WP5", "", "platform.template.list")
	org := e.setupFlowOrg(t)

	t.Run("采购：请购→审批→部分转订单→冲回→转入库→订单完成", func(t *testing.T) {
		e := e.forT(t)
		f := m2App(t, e, org, "m2pur", "purchase")
		req := f.must("purchase_request", "create", map[string]any{"title": "M2 采购笔记本与显示器", "category": "it", "required_date": "%today+14",
			"lines": []any{
				map[string]any{"item_name": "笔记本电脑", "quantity": 10, "unit_price": "6000.00"},
				map[string]any{"item_name": "显示器", "quantity": 4, "unit_price": "1500.00"},
			}})
		reqID := req["id"].(string)
		f.ids["req"], f.obj["req"] = reqID, "purchase_request"
		assert.Equal(t, "66000", num(f.rec("purchase_request", reqID)["lines_total"]), "明细合计")
		code, out := f.trans("purchase_request", reqID, "submit")
		require.Equal(t, http.StatusOK, code, "%v", out)
		f.await("提交", "req", "status", "approved")

		ls := f.lines("purchase_request", reqID, "item_name")
		laptop, monitor := ls["笔记本电脑"]["id"].(string), ls["显示器"]["id"].(string)
		// 部分转换：只转 6 台笔记本
		po1 := f.must("purchase_request", "to_order", map[string]any{"id": reqID, "lines": []any{map[string]any{"source": laptop, "qty": 6}}})
		assert.Equal(t, "purchase_order", po1["object"])
		ls = f.lines("purchase_request", reqID, "item_name")
		assert.Equal(t, "6", num(ls["笔记本电脑"]["converted_qty"]))
		assert.Equal(t, "0", num(ls["显示器"]["converted_qty"]))
		// 超过剩余数量 → rule_violated，整体回滚
		code, out = f.call("purchase_request", "to_order", map[string]any{"id": reqID, "lines": []any{map[string]any{"source": laptop, "qty": 5}}})
		assert.Equal(t, http.StatusUnprocessableEntity, code, "%v", out)
		assert.Equal(t, "rule_violated", out["code"], "%v", out)
		// 再转剩余（缺省为全部剩余）
		po2 := f.must("purchase_request", "to_order", map[string]any{"id": reqID})
		ls = f.lines("purchase_request", reqID, "item_name")
		assert.Equal(t, "10", num(ls["笔记本电脑"]["converted_qty"]))
		assert.Equal(t, "4", num(ls["显示器"]["converted_qty"]))
		pl := f.lines("purchase_order", po2["id"].(string), "item_name")
		assert.Equal(t, "4", num(pl["笔记本电脑"]["quantity"]))
		assert.Equal(t, "4", num(pl["显示器"]["quantity"]))
		// 已全部转换 → 拒绝
		code, out = f.call("purchase_request", "to_order", map[string]any{"id": reqID})
		assert.Equal(t, http.StatusUnprocessableEntity, code, "%v", out)
		// 订单作废 → 冲回已转数量
		code, out = f.trans("purchase_order", po2["id"].(string), "cancel")
		require.Equal(t, http.StatusOK, code, "%v", out)
		ls = f.lines("purchase_request", reqID, "item_name")
		assert.Equal(t, "6", num(ls["笔记本电脑"]["converted_qty"]))
		assert.Equal(t, "0", num(ls["显示器"]["converted_qty"]), "作废的订单冲回 %s", monitor)

		// 第一张订单：下单 → 转入库验收（全部到货）→ 流程自动完成订单
		poID := po1["id"].(string)
		f.ids["po"], f.obj["po"] = poID, "purchase_order"
		f.must("purchase_order", "update", map[string]any{"id": poID, "row_version": rv(f.rec("purchase_order", poID)),
			"supplier": "@sample:supplier", "order_date": "%today", "expected_date": "%today+7"})
		code, out = f.trans("purchase_order", poID, "issue")
		require.Equal(t, http.StatusOK, code, "%v", out)
		f.await("下单", "po", "status", "issued")
		gr := f.must("purchase_order", "to_receipt", map[string]any{"id": poID})
		assert.Equal(t, "goods_receipt", gr["object"])
		assert.Equal(t, "6", num(f.lines("purchase_order", poID, "item_name")["笔记本电脑"]["received_qty"]))
		f.await("验收后", "po", "status", "completed")
	})

	t.Run("进销存：入库过账→出库库存不足被拒→冲销", func(t *testing.T) {
		e := e.forT(t)
		f := m2App(t, e, org, "m2inv", "inventory")
		wh := f.must("warehouse", "create", map[string]any{"code": "M2-WH", "name": "M2 主仓"})["id"].(string)
		it := f.must("item", "create", map[string]any{"name": "M2 打印纸", "category": "office", "unit": "box", "purchase_price": "25.00"})["id"].(string)
		bal := func() string {
			rows := items(t, f.must("stock_balance", "query", map[string]any{"filter": map[string]any{"and": []any{
				map[string]any{"field": "item", "op": "eq", "value": it}, map[string]any{"field": "warehouse", "op": "eq", "value": wh}}}}))
			if len(rows) == 0 {
				return "<无>"
			}
			return num(rows[0]["qty"])
		}
		si := f.must("stock_in", "create", map[string]any{"warehouse": wh, "reason": "purchase", "in_date": "%today",
			"lines": []any{map[string]any{"item": it, "quantity": 100, "unit_price": "25.00"}}})["id"].(string)
		code, out := f.trans("stock_in", si, "confirm")
		require.Equal(t, http.StatusOK, code, "%v", out)
		assert.Equal(t, "100", bal(), "入库确认后余额")
		assert.Equal(t, "100", num(f.rec("item", it)["on_hand"]), "物品现存量汇总")

		outDoc := func(alias string, qty int) string {
			id := f.must("stock_out", "create", map[string]any{"warehouse": wh, "purpose": "requisition", "reason": "部门领用", "out_date": "%today",
				"lines": []any{map[string]any{"item": it, "quantity": qty}}})["id"].(string)
			f.ids[alias], f.obj[alias] = id, "stock_out"
			code, out := f.trans("stock_out", id, "submit")
			require.Equal(t, http.StatusOK, code, "%v", out)
			f.await("出库审批", alias, "status", "approved")
			return id
		}
		big := outDoc("big", 500)
		code, out = f.trans("stock_out", big, "confirm")
		assert.Equal(t, http.StatusUnprocessableEntity, code, "%v", out)
		assert.Equal(t, "rule_violated", out["code"], "%v", out)
		assert.Contains(t, fmt.Sprint(out["message"]), "库存", "业务文案：%v", out)
		assert.Equal(t, "approved", f.rec("stock_out", big)["status"], "确认失败整体回滚")
		assert.Equal(t, "100", bal())

		small := outDoc("small", 5)
		code, out = f.trans("stock_out", small, "confirm")
		require.Equal(t, http.StatusOK, code, "%v", out)
		assert.Equal(t, "95", bal())
		// 冲销出库 → 退回；冲销入库 → 扣回
		code, out = f.trans("stock_out", small, "reverse")
		require.Equal(t, http.StatusOK, code, "%v", out)
		assert.Equal(t, "100", bal())
		code, out = f.trans("stock_in", si, "reverse")
		require.Equal(t, http.StatusOK, code, "%v", out)
		assert.Equal(t, "0", bal())
		// 已冲销的入库不能再冲销
		code, _ = f.trans("stock_in", si, "reverse")
		assert.Equal(t, http.StatusUnprocessableEntity, code)
	})

	t.Run("报销：预算占用→超预算被拒→作废退回预算", func(t *testing.T) {
		e := e.forT(t)
		f := m2App(t, e, org, "m2exp", "expense")
		me := e.callOK(e.admin, "platform.user.get", map[string]any{"id": org.me})
		deps := asSlice(me["departments"])
		require.NotEmpty(t, deps, "%v", me)
		dept := deps[0].(map[string]any)["id"]
		cat := f.must("expense_category", "create", map[string]any{"code": "M2CAT", "name": "M2 培训费", "single_limit": "100000.00"})["id"].(string)
		bud := f.must("budget", "create", map[string]any{"department": dept, "year": time.Now().Year(), "category": cat, "amount": "500.00"})["id"].(string)
		used := func() string { return num(f.rec("budget", bud)["used"]) }

		claim := func(alias, amount string) string {
			id := f.must("expense_claim", "create", map[string]any{"title": "M2 培训报销 " + alias, "payee_name": "测试员工", "payee_account": "6222000011112222",
				"lines": []any{map[string]any{"category": cat, "summary": "培训课程", "occurred_on": "%today", "amount": amount}}})["id"].(string)
			f.ids[alias], f.obj[alias] = id, "expense_claim"
			code, out := f.trans("expense_claim", id, "submit")
			require.Equal(t, http.StatusOK, code, "%v", out)
			return id
		}
		c1 := claim("c1", "300.00")
		f.await("报销 1 审批", "c1", "status", "approved")
		assert.Equal(t, "300", used(), "批准时占用预算")

		c2 := claim("c2", "300.00")
		// 审批通过后执行批准时过账失败：实例 approved_failed，单据仍在审批中，预算不变
		e.eventually(120*time.Second, "超预算的报销审批执行失败", func() bool {
			for _, sid := range []string{org.bossSID, org.adminSID} {
				for _, task := range items(t, e.callTestOK(sid, f.key+".approval.list_tasks", map[string]any{}, "")) {
					e.callTestOK(sid, f.key+".approval.decide", map[string]any{"taskId": task["taskId"], "decision": "approve", "comment": "同意"}, "")
				}
			}
			for _, in := range items(t, e.callTestOK(e.admin, f.key+".approval.list_instances", map[string]any{"role": "all", "status": "approved_failed"}, "")) {
				if in["recordId"] == c2 {
					return true
				}
			}
			return false
		})
		assert.Equal(t, "in_approval", f.rec("expense_claim", c2)["status"])
		assert.Equal(t, "300", used())

		// 作废已批准的报销单 → 退回预算
		code, out := f.trans("expense_claim", c1, "cancel")
		require.Equal(t, http.StatusOK, code, "%v", out)
		assert.Equal(t, "cancelled", f.rec("expense_claim", c1)["status"])
		assert.Equal(t, "0", used(), "作废退回预算")

		// M3 组织审批（ADR-072、073）：超过 5 万元 → 逐级上级（与部门经理同一人时去重跳过）→ 财务总监与财务并行会签；
		// 部门经理通过后抄送财务。
		cat3 := f.must("expense_category", "create", map[string]any{"code": "M3CAT", "name": "M3 设备费", "single_limit": "1000000.00"})["id"].(string)
		bud3 := f.must("budget", "create", map[string]any{"department": dept, "year": time.Now().Year(), "category": cat3, "amount": "100000.00"})["id"].(string)
		big := f.must("expense_claim", "create", map[string]any{"title": "M3 大额报销", "payee_name": "测试员工", "payee_account": "6222000011112222",
			"lines": []any{map[string]any{"category": cat3, "summary": "设备采购", "occurred_on": "%today", "amount": "60000.00"}}})["id"].(string)
		f.ids["big"], f.obj["big"] = big, "expense_claim"
		code, out = f.trans("expense_claim", big, "submit")
		require.Equal(t, http.StatusOK, code, "%v", out)
		f.await("大额报销审批", "big", "status", "approved")
		var inst string
		for _, in := range items(t, e.callTestOK(e.admin, f.key+".approval.list_instances", map[string]any{"role": "all", "status": "approved"}, "")) {
			if in["recordId"] == big {
				inst, _ = in["id"].(string)
			}
		}
		require.NotEmpty(t, inst)
		got := e.callTestOK(e.admin, f.key+".approval.get", map[string]any{"id": inst}, "")
		steps := map[string]map[string]any{}
		for _, s := range asSlice(got["steps"]) {
			m := s.(map[string]any)
			steps[fmt.Sprint(m["name"])] = m
		}
		require.Contains(t, steps, "cfo", "%v", got["steps"])
		var branches []string
		for _, b := range asSlice(steps["cfo"]["parallel"]) {
			branches = append(branches, fmt.Sprint(b.(map[string]any)["name"]))
		}
		assert.ElementsMatch(t, []string{"cfo", "finance"}, branches, "财务总监与财务会签：%v", steps["cfo"])
		chained := false
		for _, s := range steps {
			chained = chained || s["chainOf"] == "line_managers"
		}
		assert.True(t, chained, "逐级上级展开为子步骤：%v", got["steps"])
		assert.Equal(t, "60000", num(f.rec("budget", bud3)["used"]), "批准时占用预算")
	})
}
