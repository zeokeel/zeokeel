package data

import (
	"encoding/json"
	"regexp"
	"slices"
	"sort"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

type obj = map[string]any

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// filterableFields 返回可用于过滤的字段名（含系统列与别名期旧名）。
func filterableFields(o *model.Object, pred func(*model.Field) bool) []string {
	var out []string
	for _, f := range o.AllFields() {
		if f.Type.HasColumn() && pred(f) {
			out = append(out, f.Name)
		}
	}
	var olds []string
	for old, cur := range o.Aliases {
		if f := o.Field(cur); f != nil && f.Type.HasColumn() && pred(f) {
			olds = append(olds, old)
		}
	}
	sort.Strings(olds)
	return append(out, olds...)
}

func anyField(*model.Field) bool { return true }

// returnableFields 返回 query / get 的 fields 可用的字段名（含 multiref、multifile 与别名期旧名）。
func returnableFields(o *model.Object) []string {
	out := filterableFields(o, anyField)
	for _, f := range o.Fields {
		if !f.Type.HasColumn() {
			out = append(out, f.Name)
		}
	}
	return out
}

func refNames(o *model.Object) []string {
	var out []string
	for _, f := range o.Fields {
		if f.Type == model.TypeRef && f.Ref != nil {
			out = append(out, f.Name)
		}
	}
	return out
}

// expandNames 返回 expand 可用的名字：关联字段与组成关系名（ADR-060）。
func expandNames(o *model.Object) []string {
	out := refNames(o)
	for _, c := range o.Compositions {
		out = append(out, c.Name)
	}
	return out
}

// fieldsItemSchema 是 fields 数组的元素：本对象可返回的字段，或 <同应用关联字段>.<目标字段> 投影（第 7.2 节）。
func fieldsItemSchema(o *model.Object, fields []string) obj {
	plain := obj{"type": "string", "enum": fields}
	refs := localRefNames(o)
	if len(refs) == 0 {
		return plain
	}
	return obj{"anyOf": []any{plain, obj{"type": "string", "pattern": "^(" + joinRe(refs) + `)\.[a-z][a-z0-9_]*$`}}}
}

// localRefNames 返回同应用 ref 字段名（<ref>.<目标字段> 过滤只适用于同应用引用）。
func localRefNames(o *model.Object) []string {
	var out []string
	for _, f := range o.Fields {
		if f.Type == model.TypeRef && f.Ref != nil && !f.Ref.CrossApp() {
			out = append(out, f.Name)
		}
	}
	return out
}

// filterNodeSchema 是第 7.2.1 节过滤节点的 JSON Schema（递归引用 #/$defs/<name>）。
func filterNodeSchema(fieldSchema obj, ops []string, name string) obj {
	ref := obj{"$ref": "#/$defs/" + name}
	return obj{
		"type": "object",
		"properties": obj{
			"field": fieldSchema,
			"op":    obj{"type": "string", "enum": ops},
			"value": obj{},
			"and":   obj{"type": "array", "items": ref},
			"or":    obj{"type": "array", "items": ref},
			"not":   ref,
		},
		"additionalProperties": false,
	}
}

func filterFieldSchema(o *model.Object) obj {
	s := obj{"type": "string", "description": "字段名，或 <关联字段>.<目标对象字段>（一层）"}
	alts := []any{obj{"enum": filterableFields(o, anyField)}}
	if refs := localRefNames(o); len(refs) > 0 {
		alts = append(alts, obj{"pattern": `^(` + joinRe(refs) + `)\.[a-z][a-z0-9_]*$`})
	}
	s["anyOf"] = alts
	return s
}

func joinRe(names []string) string {
	s := ""
	for i, n := range names {
		if i > 0 {
			s += "|"
		}
		s += regexp.QuoteMeta(n)
	}
	return s
}

func sortable(f *model.Field) bool {
	return !f.Type.IsArray() && f.Type != model.TypeJSON && f.Name != "id"
}

// queryInputSchema 生成 <obj>.query 的 inputSchema（第 7.2 节、第 10.4.3 节）。
func queryInputSchema(_ *model.App, o *model.Object) json.RawMessage {
	fields := returnableFields(o)
	return mustJSON(obj{
		"type":  "object",
		"$defs": obj{"node": filterNodeSchema(filterFieldSchema(o), query.Ops, "node")},
		"properties": obj{
			"filter": obj{"$ref": "#/$defs/node", "description": "过滤条件：{field, op, value}，或 and / or / not 组合"},
			"search": obj{"type": "string", "description": "全文检索关键词（P1）"},
			"sort": obj{"type": "array", "maxItems": 3, "items": obj{
				"type": "object",
				"properties": obj{
					"field": obj{"type": "string", "enum": filterableFields(o, sortable)},
					"dir":   obj{"type": "string", "enum": []string{"asc", "desc"}},
				},
				"required": []string{"field"}, "additionalProperties": false,
			}},
			"fields":         obj{"type": "array", "items": fieldsItemSchema(o, fields), "description": "省略时返回全部可读字段；<关联字段>.<目标字段> 返回关联记录的字段"},
			"expand":         obj{"type": "array", "maxItems": 5, "items": obj{"type": "string", "enum": nonNil(expandNames(o))}},
			"limit":          obj{"type": "integer", "minimum": 1, "maximum": 200, "default": 50},
			"cursor":         obj{"type": []string{"string", "null"}, "description": "上一页返回的 nextCursor"},
			"includeDeleted": obj{"type": "boolean", "description": "包含已删除记录（需要 delete 权限）"},
		},
		"additionalProperties": false,
	})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// getInputSchema 生成 <obj>.get 的 inputSchema。
func getInputSchema(_ *model.App, o *model.Object) json.RawMessage {
	return mustJSON(obj{
		"type": "object",
		"properties": obj{
			"id":             getIDSchema(o),
			"fields":         obj{"type": "array", "items": fieldsItemSchema(o, returnableFields(o))},
			"expand":         obj{"type": "array", "maxItems": 5, "items": obj{"type": "string", "enum": nonNil(expandNames(o))}},
			"includeDeleted": obj{"type": "boolean"},
		},
		"required":             []string{"id"},
		"additionalProperties": false,
	})
}

func groupable(f *model.Field) bool {
	switch f.Type {
	case model.TypeEnum, model.TypeUser, model.TypeDepartment, model.TypeRef, model.TypeBoolean, model.TypeDate, model.TypeDatetime:
		return true
	}
	return false
}

// aggregateInputSchema 生成 <obj>.aggregate 的 inputSchema（第 7.4 节）。
func aggregateInputSchema(_ *model.App, o *model.Object) json.RawMessage {
	groupFields := nonNil(filterableFields(o, groupable))
	hfield := obj{"type": "string", "description": "metrics 的 as 别名或 groupBy 字段"}
	return mustJSON(obj{
		"type": "object",
		"$defs": obj{
			"node":  filterNodeSchema(filterFieldSchema(o), query.Ops, "node"),
			"hnode": filterNodeSchema(hfield, []string{"eq", "ne", "gt", "gte", "lt", "lte", "between"}, "hnode"),
		},
		"properties": obj{
			"filter": obj{"$ref": "#/$defs/node"},
			"groupBy": obj{"type": "array", "maxItems": 3, "items": obj{"anyOf": []any{
				obj{"type": "string", "enum": groupFields},
				obj{"type": "object", "properties": obj{
					"field": obj{"type": "string", "enum": groupFields},
					"trunc": obj{"type": "string", "enum": query.Truncs},
				}, "required": []string{"field"}, "additionalProperties": false},
			}}},
			"metrics": obj{"type": "array", "minItems": 1, "maxItems": 10, "items": obj{
				"type": "object",
				"properties": obj{
					"fn":    obj{"type": "string", "enum": query.AggFns},
					"field": obj{"type": "string", "enum": filterableFields(o, anyField)},
					"as":    obj{"type": "string", "pattern": "^[a-z][a-z0-9_]{0,47}$"},
				},
				"required": []string{"fn", "as"}, "additionalProperties": false,
			}},
			"having": obj{"$ref": "#/$defs/hnode"},
			"sort": obj{"type": "array", "items": obj{
				"type":       "object",
				"properties": obj{"field": obj{"type": "string"}, "dir": obj{"type": "string", "enum": []string{"asc", "desc"}}},
				"required":   []string{"field"}, "additionalProperties": false,
			}},
			"limit": obj{"type": "integer", "minimum": 1, "maximum": 1000, "default": 100},
		},
		"required":             []string{"metrics"},
		"additionalProperties": false,
	})
}

// recordSchema 返回记录的 outputSchema（第 10.4.4 节），去掉 $schema 以便嵌入。
func recordSchema(o *model.Object) obj {
	if len(o.RecordOutput) == 0 {
		return obj{"type": "object"}
	}
	var m obj
	if err := json.Unmarshal(o.RecordOutput, &m); err != nil {
		return obj{"type": "object"}
	}
	delete(m, "$schema")
	return m
}

func queryOutputSchema(o *model.Object) json.RawMessage {
	return mustJSON(obj{"type": "object", "properties": obj{
		"items":      obj{"type": "array", "items": recordWithChildren(o)},
		"nextCursor": obj{"type": "string"},
		"hasMore":    obj{"type": "boolean"},
	}, "required": []string{"items", "hasMore"}})
}

func aggregateOutputSchema() json.RawMessage {
	return mustJSON(obj{"type": "object", "properties": obj{
		"items": obj{"type": "array", "items": obj{"type": "object"}},
	}, "required": []string{"items"}})
}

// mutationOutputSchema 是写能力的结果：标识性字段（第 10.7 节：重放只返回这些字段），
// 需要审批的流转返回 status = pending_approval 与实例 ID。
func mutationOutputSchema() json.RawMessage {
	return mustJSON(obj{"type": "object", "properties": obj{
		"id":                 obj{"type": "string", "format": "uuid"},
		"row_version":        obj{"type": "integer"},
		"status":             obj{"type": "string"},
		"approvalInstanceId": obj{"type": "string", "format": "uuid"},
		"warnings": obj{"type": "array", "items": obj{"type": "object", "properties": obj{
			"code": obj{"type": "string"}, "field": obj{"type": "string"}, "message": obj{"type": "string"},
		}}},
		"cascaded": obj{"type": "array", "items": obj{"type": "object"}},
	}, "required": []string{"id"}})
}

var idempotencyProp = obj{"type": "string", "minLength": 1, "maxLength": 128, "title": "幂等键",
	"description": "可选；同一幂等键的重复调用返回第一次的结果"}

func idSchema() obj { return obj{"type": "string", "format": "uuid", "title": "记录 ID"} }

func rowVersionSchema() obj {
	return obj{"type": "integer", "minimum": 1, "title": "行版本", "description": "读取记录时得到的 row_version，用于乐观并发控制"}
}

func simpleInput(props obj, required ...string) json.RawMessage {
	props["idempotency_key"] = idempotencyProp
	return mustJSON(obj{"type": "object", "properties": props, "required": required, "additionalProperties": false})
}

// assignInputSchema：{id, row_version, owner_id}（第 10.4.1 节）。
func assignInputSchema() json.RawMessage {
	return simpleInput(obj{"id": idSchema(), "row_version": rowVersionSchema(),
		"owner_id": obj{"type": "string", "format": "uuid", "title": "新负责人"}}, "id", "row_version", "owner_id")
}

func deleteInputSchema() json.RawMessage {
	return simpleInput(obj{"id": idSchema(), "row_version": rowVersionSchema()}, "id", "row_version")
}

func restoreInputSchema() json.RawMessage {
	return simpleInput(obj{"id": idSchema(), "row_version": rowVersionSchema()}, "id")
}

// writableInput 报告字段是否出现在 create / update 输入中（第 10.4.3 节）。
func writableInput(o *model.Object, f *model.Field) bool {
	if f.System || f.Computed() {
		return false
	}
	return o.StateMachine == nil || o.StateMachine.Field != f.Name
}

func containsStr(s []string, v string) bool { return slices.Contains(s, v) }

// maxInputSchema 是 inputSchema 的大小上限（第 10.4.3 节）。
const maxInputSchema = 8 * 1024

// compositeInputSchema 在父对象的 create / update inputSchema 中嵌入组成明细数组（第 10.4.3 节，ADR-060）：
// 明细项取明细对象的 create（新建）/ update（修改）输入属性，去掉指向父的外键；update 的明细项可带 id、row_version、_delete。
// 嵌入后超过 8 KB 时明细项降级为 {"type":"object"}，并在 description 中提示调用 <app>.<明细>.describe。
func compositeInputSchema(app *model.App, o *model.Object, raw json.RawMessage, update bool) json.RawMessage {
	if len(o.Compositions) == 0 || len(raw) == 0 {
		return raw
	}
	build := func(full bool) json.RawMessage {
		var m obj
		if err := json.Unmarshal(raw, &m); err != nil {
			return raw
		}
		props, _ := m["properties"].(map[string]any)
		if props == nil {
			props = obj{}
			m["properties"] = props
		}
		for _, rel := range o.Compositions {
			arr := obj{"type": "array", "title": relTitle(rel)}
			if rel.Max > 0 {
				arr["maxItems"] = rel.Max
			}
			if !update && rel.Min > 0 {
				arr["minItems"] = rel.Min
			}
			child := rel.Child
			switch {
			case child == nil:
				arr["items"] = obj{"type": "object"}
			case full:
				arr["items"] = childItemSchema(rel, update)
			default:
				arr["items"] = obj{"type": "object"}
				arr["description"] = "明细的字段见 " + app.Key + "." + child.Name + ".describe"
			}
			if update {
				desc := "补丁语义：新增行不带 id；修改行带 id（可带 row_version）且只传变化的字段；删除行传 {id, _delete: true}；未列出的行不变"
				if d, ok := arr["description"].(string); ok {
					desc += "。" + d
				}
				arr["description"] = desc
			}
			props[rel.Name] = arr
		}
		return mustJSON(m)
	}
	if out := build(true); len(out) <= maxInputSchema {
		return out
	}
	return build(false)
}

// childItemSchema 返回一行明细的 schema：明细对象的输入属性去掉父外键与 idempotency_key。
func childItemSchema(rel *model.Composition, update bool) obj {
	child := rel.Child
	src := child.CreateInput
	if update {
		src = child.UpdateInput
	}
	var m obj
	if len(src) == 0 || json.Unmarshal(src, &m) != nil {
		return obj{"type": "object"}
	}
	delete(m, "$schema")
	props, _ := m["properties"].(map[string]any)
	if props != nil {
		delete(props, rel.FK)
		delete(props, "idempotency_key")
		if update {
			props["_delete"] = obj{"type": "boolean", "description": "为 true 时删除该行（需要 id）"}
		}
	}
	var req []string
	if r, ok := m["required"].([]any); ok && !update {
		for _, x := range r {
			if s, _ := x.(string); s != "" && s != rel.FK {
				req = append(req, s)
			}
		}
	}
	if update {
		delete(m, "required") // 新增行不带 id；修改行只传变化的字段
	} else if req != nil {
		m["required"] = req
	} else {
		delete(m, "required")
	}
	return m
}

// recordWithChildren 是 get 的 outputSchema：记录，另含 expand 时返回的组成明细数组。
func recordWithChildren(o *model.Object) obj {
	m := recordSchema(o)
	if len(o.Compositions) == 0 {
		return m
	}
	props, _ := m["properties"].(map[string]any)
	if props == nil {
		return m
	}
	for _, rel := range o.Compositions {
		item := obj{"type": "object"}
		if rel.Child != nil {
			item = recordSchema(rel.Child)
		}
		props[rel.Name] = obj{"type": "array", "title": relTitle(rel), "items": item, "description": "expand 包含该关系名时返回"}
	}
	return m
}
