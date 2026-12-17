package dsl

import (
	"slices"
	"strconv"
)

// InheritIDs 让单个资源文本 text 沿用基线文档 base 中同一资源（kind 与 metadata.name 相同）的稳定 ID：
// 缺少 metadata.id 时写入基线的资源 ID；Object 中缺少 x-zeokeel-id 的字段按字段名、缺少 id 的流转按流转名、
// 缺少 id 的索引按（字段列表, unique）沿用基线中对应元素的 ID。已有的 ID 不变，键顺序与注释保持。
// AI 构建助手的候选只给出资源内容（第 14.3 节），由此避免已有资源与字段被当作删除后新增。
// text 不是同一资源时原样返回；text 有语法错误时返回诊断。
func InheritIDs(text string, base *Document) (string, Diagnostics) {
	docs, ds := Parse([]byte(text))
	if ds.HasErrors() {
		return text, ds
	}
	if len(docs) != 1 || base == nil || docs[0].Kind() != base.Kind() || docs[0].Name() != base.Name() {
		return text, nil
	}
	d := docs[0]
	var edits []edit
	add := func(mapPtr, key, value, after string) {
		n := d.nodeAt(mapPtr)
		if value == "" || n == nil || entry(n, key) != nil {
			return
		}
		if e, ok := insertEdit(text, d, n, key, value, after); ok {
			edits = append(edits, e)
		}
	}
	add("/metadata", "id", base.ID(), "name")
	o, ok := d.Resource.(*Object)
	bo, bok := base.Resource.(*Object)
	if ok && bok {
		if o.Spec.Schema != nil {
			for _, p := range o.Spec.Schema.Properties {
				if bf := bo.Field(p.Name); bf != nil && p.Schema != nil && p.Schema.XID == "" {
					add("/spec/schema/properties/"+escapePtr(p.Name), "x-zeokeel-id", bf.XID, "title")
				}
			}
		}
		if sm, bsm := o.Spec.StateMachine, bo.Spec.StateMachine; sm != nil && bsm != nil {
			for i, t := range sm.Transitions {
				if t.ID != "" {
					continue
				}
				for _, bt := range bsm.Transitions {
					if bt.Name == t.Name {
						add("/spec/stateMachine/transitions/"+strconv.Itoa(i), "id", bt.ID, "name")
					}
				}
			}
		}
		for i, ix := range o.Spec.Indexes {
			if ix.ID != "" {
				continue
			}
			for _, bx := range bo.Spec.Indexes {
				if bx.Unique == ix.Unique && slices.Equal(bx.Fields, ix.Fields) {
					add("/spec/indexes/"+strconv.Itoa(i), "id", bx.ID, "")
					break
				}
			}
		}
	}
	if len(edits) == 0 {
		return text, nil
	}
	out := applyEdits(text, edits)
	if _, ds := Parse([]byte(out)); ds.HasErrors() {
		return text, append(ds, Diagnostic{Severity: SeverityError, Step: 1, Code: CodeSyntax, Doc: -1,
			Message: "沿用稳定 ID 后文档无法解析（请改用块格式书写该映射）"})
	}
	return out, nil
}
