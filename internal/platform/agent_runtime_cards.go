package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// 对话卡片（第 21.3.4 节，ADR-275～278）。
//
// 记录 / 列表 / 图表卡片由运行时按能力结果自动生成，随 tool_result 事件的 card 字段下发给界面；发给模型的工具结果文本不变。
// 记录与列表卡片只带标识（应用、对象、记录 ID），内容由界面以员工本人身份实时读取；聚合卡片带聚合行（≤ 50 行）。
// present_chart / present_form 是元工具：前者展示模型整理的数据，后者向员工收集结构化信息（等价 ask_user 的结构化版本）。

const (
	AgentToolPresentChart = "present_chart"
	AgentToolPresentForm  = "present_form"

	agentCardListMax      = 5    // 列表卡片带的记录 ID 数
	agentCardFilterMaxLen = 2048 // 列表卡片带 filter 的序列化上限
	agentCardChartRowsMax = 50   // 聚合卡片带的行数上限

	agentChartTitleMax      = 100
	agentChartCategoriesMax = 50
	agentChartSeriesMax     = 8
	agentChartLabelMax      = 100

	agentFormTitleMax   = 100
	agentFormDescMax    = 1000
	agentFormFieldsMax  = 20
	agentFormOptionsMax = 50
	agentFormValuesMax  = 4096
)

const (
	agentPresentChartSchema = `{"type":"object","properties":{"type":{"type":"string","enum":["bar","line","pie","table"],"description":"图形：bar 柱状、line 折线（时间趋势）、pie 占比、table 表格"},"title":{"type":"string","minLength":1,"maxLength":100},"categories":{"type":"array","minItems":1,"maxItems":50,"items":{"type":"string","maxLength":100},"description":"横轴类目或扇区名（业务名称，不用内部值）"},"series":{"type":"array","minItems":1,"maxItems":8,"items":{"type":"object","properties":{"name":{"type":"string","maxLength":100},"values":{"type":"array","items":{"type":["number","null"]},"description":"与 categories 一一对应"}},"required":["name","values"]}},"unit":{"type":"string","maxLength":20},"note":{"type":"string","maxLength":200,"description":"数据口径说明"}},"required":["type","title","categories","series"],"additionalProperties":false}`
	agentPresentFormSchema  = `{"type":"object","properties":{"title":{"type":"string","minLength":1,"maxLength":100},"description":{"type":"string","maxLength":1000},"capability":{"type":"string","maxLength":200,"description":"要为哪个操作收集信息（工具名）：字段按该操作的参数生成"},"fieldNames":{"type":"array","maxItems":20,"items":{"type":"string"},"description":"只要该操作的这些参数"},"fields":{"type":"array","maxItems":20,"items":{"type":"object","properties":{"name":{"type":"string","pattern":"^[A-Za-z_][A-Za-z0-9_]{0,63}$"},"label":{"type":"string","maxLength":100},"type":{"type":"string","enum":["text","textarea","number","integer","boolean","date","datetime","select","multiselect"]},"required":{"type":"boolean"},"options":{"type":"array","maxItems":50,"items":{"type":"string","maxLength":100}},"description":{"type":"string","maxLength":200}},"required":["name","label","type"]}},"values":{"type":"object","description":"预填值"},"submitLabel":{"type":"string","maxLength":20}},"required":["title"],"additionalProperties":false}`
)

// agentCardToolDefs 是卡片元工具的定义（个人助理与 Agent 平台任务都下发）。
func agentCardToolDefs() []AgentToolDef {
	return []AgentToolDef{
		{Name: AgentToolPresentChart, Title: "展示图表", Description: "在对话里把你整理好的数据画成图表给员工看（柱状 / 折线 / 饼图 / 表格）。查询应用数据的统计（aggregate）结果会自动出图，不必再调用；跨应用汇总或计算后的数据才用它。只展示，不写入任何数据。", InputSchema: json.RawMessage(agentPresentChartSchema)},
		{Name: AgentToolPresentForm, Title: "请员工填写", Description: "需要员工一次补充多项信息时，在对话里给出一张表单（字段来自某个操作的参数，或你给的字段列表）；调用后任务等待员工提交，提交内容以【用户回答】给你。表单本身不写入数据，拿到回答后再调用相应操作。", InputSchema: json.RawMessage(agentPresentFormSchema)},
	}
}

func isAgentCardTool(name string) bool {
	return name == AgentToolPresentChart || name == AgentToolPresentForm
}

// agentCardTarget 由能力 ID 推出卡片的应用、对象与动词；平台能力与非对象能力返回 ok=false。
func agentCardTarget(info AgentToolInfo) (app, object, verb string, ok bool) {
	parts := strings.Split(info.ID, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[0] == "platform" {
		return "", "", "", false
	}
	switch parts[1] {
	case "file", "files", "approval", "flow", "view", "views", "search", "dsl", "assistant", "report", "dashboard",
		"role", "roles", "member", "members", "app", "migration", "testenv", "ui", "sla":
		return "", "", "", false
	}
	verb = string(info.Verb)
	if verb == "" {
		verb = parts[2]
	}
	return parts[0], parts[1], verb, true
}

// agentResultCard 按能力结果生成卡片（ADR-275、276）；不适用时返回 nil。
func agentResultCard(info AgentToolInfo, input, value json.RawMessage) map[string]any {
	app, object, verb, ok := agentCardTarget(info)
	if !ok {
		return nil
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(value, &out); err != nil || out == nil {
		return nil
	}
	switch verb {
	case "get", "create", "update", "transition":
		var id string
		if json.Unmarshal(out["id"], &id) != nil || strings.TrimSpace(id) == "" {
			return nil
		}
		var status string
		_ = json.Unmarshal(out["status"], &status)
		if status == "pending_approval" {
			return nil // 等待审批：结果出来后再给卡片（ADR-278）
		}
		return map[string]any{"type": "record", "app": app, "object": object, "recordId": id, "verb": verb}
	case "query":
		var items []map[string]json.RawMessage
		if json.Unmarshal(out["items"], &items) != nil {
			return nil
		}
		ids := make([]string, 0, agentCardListMax)
		for _, it := range items {
			var id string
			if json.Unmarshal(it["id"], &id) == nil && id != "" && len(ids) < agentCardListMax {
				ids = append(ids, id)
			}
		}
		var hasMore bool
		_ = json.Unmarshal(out["hasMore"], &hasMore)
		card := map[string]any{"type": "list", "app": app, "object": object, "recordIds": ids, "count": len(items), "hasMore": hasMore}
		var in struct {
			Filter json.RawMessage `json:"filter"`
			Search string          `json:"search"`
		}
		if json.Unmarshal(input, &in) == nil {
			if f := bytes.TrimSpace(in.Filter); len(f) > 0 && !bytes.Equal(f, []byte("null")) && len(f) <= agentCardFilterMaxLen {
				card["filter"] = json.RawMessage(f)
			}
			if s := strings.TrimSpace(in.Search); s != "" {
				card["search"] = truncateAgentRunes(s, 200)
			}
		}
		return card
	case "aggregate":
		var items []json.RawMessage
		if json.Unmarshal(out["items"], &items) != nil {
			return nil
		}
		var in struct {
			GroupBy []json.RawMessage `json:"groupBy"`
			Metrics json.RawMessage   `json:"metrics"`
		}
		if json.Unmarshal(input, &in) != nil || len(bytes.TrimSpace(in.Metrics)) == 0 {
			return nil
		}
		chart := "bar"
		if len(in.GroupBy) == 0 {
			chart = "metric"
		} else {
			var g struct {
				Trunc string `json:"trunc"`
			}
			if json.Unmarshal(in.GroupBy[0], &g) == nil && g.Trunc != "" {
				chart = "line"
			}
		}
		groupBy, _ := json.Marshal(in.GroupBy)
		if len(in.GroupBy) == 0 {
			groupBy = []byte("[]")
		}
		card := map[string]any{
			"type": "chart", "source": "aggregate", "app": app, "object": object, "chart": chart,
			"aggregate": map[string]json.RawMessage{"groupBy": groupBy, "metrics": in.Metrics},
		}
		if len(items) > agentCardChartRowsMax {
			items = items[:agentCardChartRowsMax]
			card["truncated"] = true
		}
		card["items"] = items
		return card
	}
	return nil
}

// agentParsePresentChart 校验 present_chart 参数并生成图表卡片（ADR-276）。
func agentParsePresentChart(call agentToolCall) (map[string]any, error) {
	var in struct {
		Type       string   `json:"type"`
		Title      string   `json:"title"`
		Categories []string `json:"categories"`
		Series     []struct {
			Name   string     `json:"name"`
			Values []*float64 `json:"values"`
		} `json:"series"`
		Unit string `json:"unit"`
		Note string `json:"note"`
	}
	if call.InputError != "" {
		return nil, fmt.Errorf("参数不合法：%s", call.InputError)
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return nil, fmt.Errorf("参数不合法：values 只能是数字或 null，其他字段见工具说明")
	}
	switch in.Type {
	case "bar", "line", "pie", "table":
	default:
		return nil, fmt.Errorf("type 只能是 bar、line、pie、table")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" || utf8.RuneCountInString(title) > agentChartTitleMax {
		return nil, fmt.Errorf("title 必填且不超过 %d 个字", agentChartTitleMax)
	}
	if len(in.Categories) == 0 || len(in.Categories) > agentChartCategoriesMax {
		return nil, fmt.Errorf("categories 需要 1–%d 个", agentChartCategoriesMax)
	}
	cats := make([]string, len(in.Categories))
	for i, c := range in.Categories {
		cats[i] = truncateAgentRunes(strings.TrimSpace(c), agentChartLabelMax)
	}
	if len(in.Series) == 0 || len(in.Series) > agentChartSeriesMax {
		return nil, fmt.Errorf("series 需要 1–%d 个", agentChartSeriesMax)
	}
	series := make([]map[string]any, 0, len(in.Series))
	for i, s := range in.Series {
		if len(s.Values) != len(cats) {
			return nil, fmt.Errorf("series[%d].values 的个数（%d）必须与 categories（%d）相同", i, len(s.Values), len(cats))
		}
		series = append(series, map[string]any{"name": truncateAgentRunes(strings.TrimSpace(s.Name), agentChartLabelMax), "values": s.Values})
	}
	card := map[string]any{
		"type": "chart", "source": "model", "chart": in.Type, "title": title,
		"data": map[string]any{"categories": cats, "series": series},
	}
	if u := strings.TrimSpace(in.Unit); u != "" {
		card["unit"] = truncateAgentRunes(u, 20)
	}
	if n := strings.TrimSpace(in.Note); n != "" {
		card["note"] = truncateAgentRunes(n, 200)
	}
	return card, nil
}

// agentPresentForm 是一次 present_form 的解析结果。
type agentPresentForm struct {
	ID       string
	Form     map[string]any // tool_result.form
	Question map[string]any // tool_result.questions[0]（通知与等待文案用）
}

var agentFormFieldName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// agentParsePresentForm 校验 present_form 参数并生成表单（ADR-277）。n 为本回合第几个表单（从 1 起）。
func agentParsePresentForm(call agentToolCall, turnSeq, n int, ix agentToolIndex) (agentPresentForm, error) {
	var in struct {
		Title       string          `json:"title"`
		Description string          `json:"description"`
		Capability  string          `json:"capability"`
		FieldNames  []string        `json:"fieldNames"`
		Fields      []agentFormSpec `json:"fields"`
		Values      json.RawMessage `json:"values"`
		SubmitLabel string          `json:"submitLabel"`
	}
	if call.InputError != "" {
		return agentPresentForm{}, fmt.Errorf("参数不合法：%s", call.InputError)
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return agentPresentForm{}, fmt.Errorf("参数不是合法 JSON 对象")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" || utf8.RuneCountInString(title) > agentFormTitleMax {
		return agentPresentForm{}, fmt.Errorf("title 必填且不超过 %d 个字", agentFormTitleMax)
	}
	if utf8.RuneCountInString(in.Description) > agentFormDescMax {
		return agentPresentForm{}, fmt.Errorf("description 不超过 %d 个字", agentFormDescMax)
	}
	var schema map[string]any
	capTitle := ""
	switch {
	case len(in.Fields) > 0:
		s, err := agentFormSchemaFromFields(in.Fields)
		if err != nil {
			return agentPresentForm{}, err
		}
		schema = s
	case strings.TrimSpace(in.Capability) != "":
		id, ok := ix.Names.capID(strings.TrimSpace(in.Capability))
		info, known := ix.Known[id]
		if !ok || !known {
			return agentPresentForm{}, fmt.Errorf("没有这个操作（capability），请用工具列表或 search_capabilities 返回的工具名")
		}
		s, err := agentFormSchemaFromCapability(info.Input, in.FieldNames)
		if err != nil {
			return agentPresentForm{}, err
		}
		schema, capTitle = s, info.Title
	default:
		return agentPresentForm{}, fmt.Errorf("fields 与 capability 至少给一个")
	}
	id := fmt.Sprintf("form_%d_%d", turnSeq, n)
	form := map[string]any{"id": id, "title": title, "schema": schema}
	if d := strings.TrimSpace(in.Description); d != "" {
		form["description"] = d
	}
	if capTitle != "" {
		form["capabilityTitle"] = capTitle
	}
	if l := strings.TrimSpace(in.SubmitLabel); l != "" {
		form["submitLabel"] = truncateAgentRunes(l, 20)
	}
	if v := bytes.TrimSpace(in.Values); len(v) > 0 && !bytes.Equal(v, []byte("null")) {
		var vals map[string]any
		if json.Unmarshal(v, &vals) != nil {
			return agentPresentForm{}, fmt.Errorf("values 必须是对象（字段名 → 预填值）")
		}
		if len(v) <= agentFormValuesMax {
			props, _ := schema["properties"].(map[string]any)
			for k := range vals {
				if props[k] == nil {
					delete(vals, k)
				}
			}
			if len(vals) > 0 {
				form["values"] = vals
			}
		}
	}
	return agentPresentForm{ID: id, Form: form, Question: map[string]any{"id": id, "text": title, "kind": "form"}}, nil
}

// agentFormSpec 是 present_form 给定的一个字段。
type agentFormSpec struct {
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Options     []string `json:"options"`
	Description string   `json:"description"`
}

func agentFormSchemaFromFields(fields []agentFormSpec) (map[string]any, error) {
	if len(fields) > agentFormFieldsMax {
		return nil, fmt.Errorf("fields 不超过 %d 个", agentFormFieldsMax)
	}
	props := map[string]any{}
	order := []string{}
	required := []string{}
	for i, f := range fields {
		name := strings.TrimSpace(f.Name)
		if !agentFormFieldName.MatchString(name) {
			return nil, fmt.Errorf("fields[%d].name 只能用字母、数字、下划线", i)
		}
		if props[name] != nil {
			return nil, fmt.Errorf("fields[%d].name 重复（%s）", i, name)
		}
		label := truncateAgentRunes(strings.TrimSpace(f.Label), 100)
		if label == "" {
			label = name
		}
		p := map[string]any{"title": label}
		if d := strings.TrimSpace(f.Description); d != "" {
			p["description"] = truncateAgentRunes(d, 200)
		}
		opts := make([]string, 0, len(f.Options))
		for _, o := range f.Options {
			if o = strings.TrimSpace(o); o != "" && !slices.Contains(opts, o) {
				opts = append(opts, truncateAgentRunes(o, 100))
			}
		}
		if len(opts) > agentFormOptionsMax {
			return nil, fmt.Errorf("fields[%d].options 不超过 %d 个", i, agentFormOptionsMax)
		}
		switch f.Type {
		case "text":
			p["type"], p["maxLength"] = "string", 500
		case "textarea":
			p["type"], p["maxLength"] = "string", 4000
			p["x-zeokeel-widget"] = "textarea"
		case "number":
			p["type"] = "number"
		case "integer":
			p["type"] = "integer"
		case "boolean":
			p["type"] = "boolean"
		case "date":
			p["type"], p["format"] = "string", "date"
		case "datetime":
			p["type"], p["format"] = "string", "date-time"
		case "select":
			if len(opts) == 0 {
				return nil, fmt.Errorf("fields[%d] 是选择题，需要 options", i)
			}
			p["type"], p["enum"] = "string", opts
		case "multiselect":
			if len(opts) == 0 {
				return nil, fmt.Errorf("fields[%d] 是多选题，需要 options", i)
			}
			p["type"], p["uniqueItems"] = "array", true
			p["items"] = map[string]any{"type": "string", "enum": opts}
		default:
			return nil, fmt.Errorf("fields[%d].type 只能是 text、textarea、number、integer、boolean、date、datetime、select、multiselect", i)
		}
		props[name] = p
		order = append(order, name)
		if f.Required {
			required = append(required, name)
		}
	}
	s := map[string]any{"type": "object", "properties": props, "x-zeokeel-order": order}
	if len(required) > 0 {
		s["required"] = required
	}
	return s, nil
}

// agentFormSchemaFromCapability 从能力 inputSchema 的顶层属性派生表单：去掉幂等键、行版本、引用（$ref）、对象与 uuid
// （关联记录、人员需要选择器，本期不支持）；fieldNames 非空时只保留这些属性。
func agentFormSchemaFromCapability(input json.RawMessage, fieldNames []string) (map[string]any, error) {
	var src struct {
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
	}
	if err := json.Unmarshal(input, &src); err != nil || len(src.Properties) == 0 {
		return nil, fmt.Errorf("这个操作没有可填写的参数，请改用 fields 给出字段")
	}
	props := map[string]any{}
	// 字段顺序：给了 fieldNames 按其顺序，否则按参数名排序
	names := make([]string, 0, len(src.Properties))
	if len(fieldNames) > 0 {
		for _, k := range fieldNames {
			if _, ok := src.Properties[k]; ok && !slices.Contains(names, k) {
				names = append(names, k)
			}
		}
	} else {
		for k := range src.Properties {
			names = append(names, k)
		}
		slices.Sort(names)
	}
	for _, k := range names {
		p := src.Properties[k]
		if k == "idempotency_key" || k == "row_version" || !agentFormFieldName.MatchString(k) {
			continue
		}
		if !agentFormPropSupported(p) {
			continue
		}
		fp := agentFormPropFromCapability(p)
		fp["x-zeokeel-order"] = len(props)
		props[k] = fp
		if len(props) >= agentFormFieldsMax {
			break
		}
	}
	if len(props) == 0 {
		return nil, fmt.Errorf("这个操作没有可在表单里填写的参数，请改用 fields 给出字段")
	}
	required := []string{}
	for _, r := range src.Required {
		if props[r] != nil {
			required = append(required, r)
		}
	}
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s, nil
}

// agentFormPropFromCapability 把能力参数的 schema 转为表单字段：能力参数的 description 是给模型看的
// （"标题。说明。可选值：a=甲、b=乙"，见 schema/dsl.fieldDescription），表单里去掉标题前缀与可选值段，
// 可选值覆盖全部 enum 时转为带业务名的 oneOf（下拉框显示业务名而不是内部值）。不修改入参。
func agentFormPropFromCapability(p map[string]any) map[string]any {
	out := make(map[string]any, len(p)+1)
	for k, v := range p {
		out[k] = v
	}
	if items, ok := p["items"].(map[string]any); ok {
		out["items"] = agentFormPropFromCapability(items)
	}
	desc, _ := p["description"].(string)
	if desc == "" {
		return out
	}
	title, _ := p["title"].(string)
	labels := map[string]string{}
	keep := []string{}
	for i, part := range strings.Split(desc, "。") {
		part = strings.TrimSpace(part)
		switch {
		case part == "", i == 0 && part == title:
		case strings.HasPrefix(part, "可选值："):
			for _, kv := range strings.Split(strings.TrimPrefix(part, "可选值："), "、") {
				if k, v, ok := strings.Cut(kv, "="); ok {
					labels[k] = v
				}
			}
		default:
			keep = append(keep, part)
		}
	}
	if len(keep) > 0 {
		out["description"] = strings.Join(keep, "。")
	} else {
		delete(out, "description")
	}
	if enum, ok := p["enum"].([]any); ok && len(enum) > 0 {
		one := make([]any, 0, len(enum))
		for _, e := range enum {
			l, ok := labels[fmt.Sprint(e)]
			if !ok {
				return out
			}
			one = append(one, map[string]any{"const": e, "title": l})
		}
		delete(out, "enum")
		out["oneOf"] = one
	}
	return out
}

func agentFormPropSupported(p map[string]any) bool {
	if p == nil {
		return false
	}
	if _, ok := p["$ref"]; ok {
		return false
	}
	if f, _ := p["format"].(string); f == "uuid" {
		return false
	}
	types := []string{}
	switch t := p["type"].(type) {
	case string:
		types = append(types, t)
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok && s != "null" {
				types = append(types, s)
			}
		}
	}
	if len(types) != 1 {
		return false
	}
	switch types[0] {
	case "string", "number", "integer", "boolean":
		return true
	case "array":
		items, _ := p["items"].(map[string]any)
		_, hasEnum := items["enum"]
		return hasEnum
	}
	return false
}

// agentCardExtra 是能力成功结果的 tool_result 附加字段（有卡片时 {card}）。
func agentCardExtra(info AgentToolInfo, input, value json.RawMessage) map[string]any {
	if card := agentResultCard(info, input, value); card != nil {
		return map[string]any{"card": card}
	}
	return nil
}

func agentCardToolTitle(name string) string {
	if name == AgentToolPresentForm {
		return "请你填写"
	}
	return "展示图表"
}

// agentCardOutcome 是一次卡片元工具调用的结果。
type agentCardOutcome struct {
	Raw       json.RawMessage
	IsError   bool
	Extra     map[string]any
	WaitingID string // present_form 成功：任务进入 waiting_user 的问题 ID
}

// runAgentCardTool 执行 present_chart / present_form（不调用能力、无副作用）。
func runAgentCardTool(call agentToolCall, turnSeq int, formSeq *int, ix agentToolIndex) agentCardOutcome {
	fail := func(err error) agentCardOutcome {
		raw, _ := json.Marshal(map[string]any{"error": map[string]any{"code": "invalid_input", "message": err.Error()}})
		return agentCardOutcome{Raw: raw, IsError: true, Extra: map[string]any{"error": true}}
	}
	switch call.Name {
	case AgentToolPresentChart:
		card, err := agentParsePresentChart(call)
		if err != nil {
			return fail(err)
		}
		return agentCardOutcome{Raw: json.RawMessage(`{"status":"shown"}`), Extra: map[string]any{"card": card}}
	case AgentToolPresentForm:
		*formSeq++
		f, err := agentParsePresentForm(call, turnSeq, *formSeq, ix)
		if err != nil {
			return fail(err)
		}
		raw, _ := json.Marshal(map[string]any{"status": "waiting_user", "questionId": f.ID})
		return agentCardOutcome{Raw: raw, WaitingID: f.ID, Extra: map[string]any{
			"status": "waiting_user", "questionId": f.ID, "questions": []map[string]any{f.Question}, "form": f.Form,
		}}
	}
	return fail(fmt.Errorf("未知的卡片工具"))
}

// emitResumedToolResult 在确认 / 审批回灌后补发该调用的 tool_result（ADR-278）：成功时按结果生成记录卡片，
// 对话里该步骤从 "等你确认" 变为 "完成"。
func (s *Service) emitResumedToolResult(ctx context.Context, taskID uuid.UUID, turnSeq int, call TurnToolCall, isError bool) {
	if call.ID == "" {
		return
	}
	payload := map[string]any{
		"turnSeq": turnSeq, "callId": call.ID, "capabilityId": call.CapabilityID, "sideEffect": call.SideEffect,
		"ok": !isError, "resumed": true,
	}
	if isError {
		payload["error"] = true
	} else {
		// 只按能力 ID 的动词判定（get/create/update/transition）；自定义动作名的流转确认后不出卡片，步骤链接仍在。
		if card := agentResultCard(AgentToolInfo{ID: call.CapabilityID}, nil, call.Result); card != nil {
			payload["card"] = card
		}
	}
	s.agentEmitEvent(ctx, taskID, TaskEventToolResult, payload)
}
