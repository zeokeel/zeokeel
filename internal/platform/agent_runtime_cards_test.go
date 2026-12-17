package platform

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 对话卡片（ADR-275～277）：运行时按能力结果生成卡片、present_chart / present_form 参数解析。

func cardOf(t *testing.T, capID string, verb contract.Verb, input, value string) map[string]any {
	t.Helper()
	info := AgentToolInfo{ID: capID, Verb: verb}
	return agentResultCard(info, json.RawMessage(input), json.RawMessage(value))
}

func TestAgentResultCardRecord(t *testing.T) {
	for _, verb := range []string{"get", "create", "update", "transition"} {
		c := cardOf(t, "crm.customer."+verb, "", `{}`, `{"id":"r1","row_version":2,"name":"华东建设"}`)
		if c == nil || c["type"] != "record" || c["app"] != "crm" || c["object"] != "customer" || c["recordId"] != "r1" || c["verb"] != verb {
			t.Fatalf("%s 应生成记录卡片: %+v", verb, c)
		}
		if _, leaked := c["name"]; leaked {
			t.Fatalf("记录卡片不应带字段值: %+v", c)
		}
	}
	// 动作能力（如 approve）也是 transition 语义：按 Verb 判定
	if c := cardOf(t, "crm.order.approve", contract.VerbTransition, `{}`, `{"id":"o1"}`); c == nil || c["recordId"] != "o1" || c["verb"] != "transition" {
		t.Fatalf("Verb=transition 的流转动作应生成记录卡片: %+v", c)
	}
	// 结果没有 id、删除、平台能力、非对象能力不生成
	cases := []struct{ cap, value string }{
		{"crm.customer.get", `{"name":"x"}`},
		{"crm.customer.delete", `{"id":"r1"}`},
		{"platform.agent.task.get", `{"id":"r1"}`},
		{"crm.file.get", `{"id":"f1"}`},
		{"crm.customer.update", `{"status":"pending_approval","approvalInstanceId":"a1","id":"r1"}`},
		{"crm.customer.get", `not json`},
	}
	for _, tc := range cases {
		if c := cardOf(t, tc.cap, "", `{}`, tc.value); c != nil {
			t.Fatalf("%s %s 不应生成卡片: %+v", tc.cap, tc.value, c)
		}
	}
}

func TestAgentResultCardList(t *testing.T) {
	items := []string{}
	for i := 1; i <= 7; i++ {
		items = append(items, fmt.Sprintf(`{"id":"r%d","name":"客户%d"}`, i, i))
	}
	val := `{"items":[` + strings.Join(items, ",") + `],"hasMore":true,"nextCursor":"c2"}`
	in := `{"filter":{"field":"status","op":"eq","value":"active"},"search":"华东","limit":7}`
	c := cardOf(t, "crm.customer.query", "", in, val)
	if c == nil || c["type"] != "list" || c["app"] != "crm" || c["object"] != "customer" {
		t.Fatalf("query 应生成列表卡片: %+v", c)
	}
	ids, _ := c["recordIds"].([]string)
	if len(ids) != 5 || ids[0] != "r1" || ids[4] != "r5" {
		t.Fatalf("列表卡片应带前 5 条 ID: %+v", c["recordIds"])
	}
	if c["count"] != 7 || c["hasMore"] != true || c["search"] != "华东" {
		t.Fatalf("列表卡片 count/hasMore/search 错误: %+v", c)
	}
	f, _ := c["filter"].(json.RawMessage)
	if !strings.Contains(string(f), `"status"`) {
		t.Fatalf("列表卡片应带 filter: %+v", c)
	}
	// 0 条也给卡片（"没有符合条件的记录"）
	if c := cardOf(t, "crm.customer.query", "", `{}`, `{"items":[],"hasMore":false}`); c == nil || c["count"] != 0 {
		t.Fatalf("0 条应生成空列表卡片: %+v", c)
	}
	// filter 超过 2 KB 不带
	big := `{"filter":{"field":"name","op":"contains","value":"` + strings.Repeat("长", 1000) + `"}}`
	if c := cardOf(t, "crm.customer.query", "", big, `{"items":[{"id":"r1"}],"hasMore":false}`); c == nil || c["filter"] != nil {
		t.Fatalf("超长 filter 不应带: %+v", c)
	}
}

func TestAgentResultCardChart(t *testing.T) {
	val := `{"items":[{"region":"east","total":"1200.50"},{"region":"north","total":"800"}]}`
	c := cardOf(t, "crm.order.aggregate", "", `{"groupBy":["region"],"metrics":[{"fn":"sum","field":"amount","as":"total"}],"limit":10}`, val)
	if c == nil || c["type"] != "chart" || c["source"] != "aggregate" || c["chart"] != "bar" || c["app"] != "crm" || c["object"] != "order" {
		t.Fatalf("aggregate 应生成柱状图卡片: %+v", c)
	}
	agg, _ := c["aggregate"].(map[string]json.RawMessage)
	if agg == nil || !strings.Contains(string(agg["metrics"]), `"total"`) || !strings.Contains(string(agg["groupBy"]), "region") {
		t.Fatalf("图表卡片应带 groupBy/metrics: %+v", c["aggregate"])
	}
	if items, _ := c["items"].([]json.RawMessage); len(items) != 2 {
		t.Fatalf("图表卡片应带聚合行: %+v", c["items"])
	}
	// 无分组 → 指标数字
	if c := cardOf(t, "crm.order.aggregate", "", `{"metrics":[{"fn":"count","as":"n"}]}`, `{"items":[{"n":3}]}`); c == nil || c["chart"] != "metric" {
		t.Fatalf("无分组应为 metric: %+v", c)
	}
	// 按日期截断分组 → 折线
	if c := cardOf(t, "crm.order.aggregate", "", `{"groupBy":[{"field":"created_at","trunc":"month"}],"metrics":[{"fn":"count","as":"n"}]}`, `{"items":[{"created_at":"2026-11-01","n":3}]}`); c == nil || c["chart"] != "line" {
		t.Fatalf("日期截断分组应为 line: %+v", c)
	}
	// 超过 50 行截断
	rows := make([]string, 0, 60)
	for i := range 60 {
		rows = append(rows, fmt.Sprintf(`{"region":"r%d","n":%d}`, i, i))
	}
	c = cardOf(t, "crm.order.aggregate", "", `{"groupBy":["region"],"metrics":[{"fn":"count","as":"n"}]}`, `{"items":[`+strings.Join(rows, ",")+`]}`)
	if items, _ := c["items"].([]json.RawMessage); len(items) != 50 || c["truncated"] != true {
		t.Fatalf("超过 50 行应截断并标记: %d %+v", len(items), c["truncated"])
	}
}

func presentCall(name, input string) agentToolCall {
	return agentToolCall{ID: "call-1", Name: name, Input: json.RawMessage(input)}
}

func TestAgentParsePresentChart(t *testing.T) {
	card, err := agentParsePresentChart(presentCall(AgentToolPresentChart,
		`{"type":"bar","title":"各区域销售额","categories":["华东","华北"],"series":[{"name":"销售额","values":[1200.5,null]}],"unit":"元","note":"含税"}`))
	if err != nil {
		t.Fatalf("合法参数应通过: %v", err)
	}
	if card["type"] != "chart" || card["source"] != "model" || card["chart"] != "bar" || card["title"] != "各区域销售额" || card["unit"] != "元" || card["note"] != "含税" {
		t.Fatalf("present_chart 卡片错误: %+v", card)
	}
	data, _ := card["data"].(map[string]any)
	if data == nil || len(data["categories"].([]string)) != 2 {
		t.Fatalf("卡片应带 data: %+v", card)
	}
	bad := []string{
		`{"type":"radar","title":"x","categories":["a"],"series":[{"name":"s","values":[1]}]}`,
		`{"type":"bar","title":"","categories":["a"],"series":[{"name":"s","values":[1]}]}`,
		`{"type":"bar","title":"x","categories":["a","b"],"series":[{"name":"s","values":[1]}]}`,
		`{"type":"bar","title":"x","categories":["a"],"series":[]}`,
		`{"type":"line","title":"x","categories":[],"series":[{"name":"s","values":[]}]}`,
		`{"type":"pie","title":"x","categories":["a"],"series":[{"name":"s","values":["多"]}]}`,
		`not json`,
	}
	for _, in := range bad {
		if _, err := agentParsePresentChart(presentCall(AgentToolPresentChart, in)); err == nil {
			t.Fatalf("应拒绝: %s", in)
		}
	}
	nine := make([]string, 9)
	for i := range nine {
		nine[i] = fmt.Sprintf(`{"name":"s%d","values":[1]}`, i)
	}
	if _, err := agentParsePresentChart(presentCall(AgentToolPresentChart, `{"type":"bar","title":"x","categories":["a"],"series":[`+strings.Join(nine, ",")+`]}`)); err == nil {
		t.Fatal("超过 8 个系列应拒绝")
	}
}

func TestAgentParsePresentFormFields(t *testing.T) {
	ix := agentToolIndex{Known: map[string]AgentToolInfo{}, Names: newAgentToolNames(nil)}
	f, err := agentParsePresentForm(presentCall(AgentToolPresentForm,
		`{"title":"补充出差信息","description":"填好后我来提交申请","fields":[{"name":"city","label":"目的地","type":"text","required":true},{"name":"days","label":"天数","type":"integer"},{"name":"level","label":"舱位","type":"select","options":["经济舱","商务舱"]},{"name":"start","label":"出发日期","type":"date","required":true},{"name":"tags","label":"标签","type":"multiselect","options":["紧急"]},{"name":"memo","label":"说明","type":"textarea"},{"name":"hotel","label":"需要酒店","type":"boolean"}],"values":{"city":"上海"},"submitLabel":"交给助理"}`), 3, 1, ix)
	if err != nil {
		t.Fatalf("合法表单应通过: %v", err)
	}
	if f.ID != "form_3_1" || f.Form["id"] != "form_3_1" || f.Form["title"] != "补充出差信息" || f.Form["submitLabel"] != "交给助理" {
		t.Fatalf("表单 ID/标题错误: %+v", f.Form)
	}
	if f.Question["kind"] != "form" || f.Question["id"] != "form_3_1" || f.Question["text"] != "补充出差信息" {
		t.Fatalf("表单问题错误: %+v", f.Question)
	}
	raw, _ := json.Marshal(f.Form["schema"])
	s := string(raw)
	for _, want := range []string{`"required":["city","start"]`, `"title":"目的地"`, `"type":"integer"`, `"enum":["经济舱","商务舱"]`, `"format":"date"`, `"uniqueItems":true`, `"type":"boolean"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("表单 schema 缺少 %s: %s", want, s)
		}
	}
	if vals, _ := f.Form["values"].(map[string]any); vals["city"] != "上海" {
		t.Fatalf("预填值错误: %+v", f.Form["values"])
	}
	bad := []string{
		`{"title":"x"}`,
		`{"title":"","fields":[{"name":"a","label":"A","type":"text"}]}`,
		`{"title":"x","fields":[{"name":"a","label":"A","type":"file"}]}`,
		`{"title":"x","fields":[{"name":"a","label":"A","type":"text"},{"name":"a","label":"B","type":"text"}]}`,
		`{"title":"x","fields":[{"name":"a","label":"A","type":"select"}]}`,
		`{"title":"x","capability":"no_such_tool"}`,
	}
	for _, in := range bad {
		if _, err := agentParsePresentForm(presentCall(AgentToolPresentForm, in), 1, 1, ix); err == nil {
			t.Fatalf("应拒绝: %s", in)
		}
	}
}

func TestAgentParsePresentFormFromCapability(t *testing.T) {
	input := `{"type":"object","properties":{"name":{"type":"string","title":"客户名称","maxLength":100},"level":{"type":"string","title":"等级","enum":["a","b"],"x-zeokeel-titles":{"a":"重要"}},"owner":{"$ref":"#/$defs/user"},"amount":{"type":"number","title":"金额"},"address":{"type":"object","title":"地址"},"idempotency_key":{"type":"string"},"row_version":{"type":"integer"},"signed_on":{"type":"string","format":"date","title":"签约日"}},"required":["name","owner","idempotency_key"],"additionalProperties":false}`
	ix := agentToolIndex{Known: map[string]AgentToolInfo{
		"crm.customer.create": {ID: "crm.customer.create", Title: "新建客户", Kind: contract.KindMutation, Input: json.RawMessage(input)},
	}, Names: newAgentToolNames([]string{"crm.customer.create"})}
	f, err := agentParsePresentForm(presentCall(AgentToolPresentForm, `{"title":"新客户信息","capability":"crm_customer_create"}`), 2, 1, ix)
	if err != nil {
		t.Fatalf("按能力派生应通过: %v", err)
	}
	sch, _ := f.Form["schema"].(map[string]any)
	props, _ := sch["properties"].(map[string]any)
	for _, k := range []string{"name", "level", "amount", "signed_on"} {
		if props[k] == nil {
			t.Fatalf("应保留字段 %s: %+v", k, props)
		}
	}
	for _, k := range []string{"owner", "address", "idempotency_key", "row_version"} {
		if props[k] != nil {
			t.Fatalf("应去掉字段 %s: %+v", k, props)
		}
	}
	if req, _ := sch["required"].([]string); len(req) != 1 || req[0] != "name" {
		t.Fatalf("required 只保留派生后的字段: %+v", sch["required"])
	}
	if f.Form["capabilityTitle"] != "新建客户" {
		t.Fatalf("应带能力标题: %+v", f.Form)
	}
	// fieldNames 收窄
	f, err = agentParsePresentForm(presentCall(AgentToolPresentForm, `{"title":"x","capability":"crm_customer_create","fieldNames":["amount"]}`), 2, 2, ix)
	if err != nil {
		t.Fatal(err)
	}
	props = f.Form["schema"].(map[string]any)["properties"].(map[string]any)
	if len(props) != 1 || props["amount"] == nil || f.ID != "form_2_2" {
		t.Fatalf("fieldNames 应收窄字段: %+v", props)
	}
}

// 能力参数的 description 是给模型看的（"标题。说明。可选值：a=甲、b=乙"）：表单里只留说明，可选值转为带业务名的选项。
func TestAgentFormPropFromCapability(t *testing.T) {
	p := agentFormPropFromCapability(map[string]any{
		"type": "string", "title": "行业", "enum": []any{"it", "finance"},
		"description": "行业。可选值：it=信息技术、finance=金融",
	})
	if _, ok := p["description"]; ok {
		t.Fatalf("只有标题与可选值时不留说明: %+v", p)
	}
	one, _ := p["oneOf"].([]any)
	if len(one) != 2 || one[0].(map[string]any)["const"] != "it" || one[0].(map[string]any)["title"] != "信息技术" {
		t.Fatalf("可选值应转为 oneOf: %+v", p)
	}
	if _, ok := p["enum"]; ok {
		t.Fatalf("有 oneOf 后去掉 enum: %+v", p)
	}
	q := agentFormPropFromCapability(map[string]any{"type": "string", "title": "客户名称", "description": "客户名称。企业全称"})
	if q["description"] != "企业全称" {
		t.Fatalf("说明去掉标题前缀: %+v", q)
	}
	// 可选值没覆盖全部 enum 时保留 enum（不猜）
	r := agentFormPropFromCapability(map[string]any{"type": "string", "title": "x", "enum": []any{"a", "b"}, "description": "x。可选值：a=甲"})
	if _, ok := r["oneOf"]; ok {
		t.Fatalf("可选值不完整时不转换: %+v", r)
	}
}

func TestAgentFormSchemaFromCapabilityOrder(t *testing.T) {
	s, err := agentFormSchemaFromCapability(json.RawMessage(`{"type":"object","properties":{"industry":{"type":"string","title":"行业"},"name":{"type":"string","title":"名称"}}}`), []string{"name", "industry"})
	if err != nil {
		t.Fatal(err)
	}
	props := s["properties"].(map[string]any)
	if props["name"].(map[string]any)["x-zeokeel-order"] != 0 || props["industry"].(map[string]any)["x-zeokeel-order"] != 1 {
		t.Fatalf("字段顺序应按 fieldNames: %+v", props)
	}
}
