package dsl

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/invopop/jsonschema"

	"github.com/zeokeel/zeokeel/internal/schema/naming"
)

// 外部对象的注解名（不含 "<api-group>/" 前缀，第 10.9.6 节）。
const (
	AnnotationExternal    = "external"     // "<连接名>.<schema>.<表>"
	AnnotationExternalKey = "external-key" // 主键列名（映射为系统列 id）
)

// ExternalReadOnlyVerbs 是外部对象保留的生成动词；其余生成动词必须全部在 capabilities.disabled 中。
var ExternalReadOnlyVerbs = []string{"query", "get", "aggregate"}

// ExternalDisabledVerbs 返回外部对象必须禁用的生成动词（第 5.5.9 节顺序）。
func ExternalDisabledVerbs() []string {
	return []string{"create", "update", "assign", "delete", "restore", "history", "share", "unshare", "shares",
		"bulk_update", "bulk_transition", "bulk_delete", "import", "export"}
}

// External 是外部对象的来源（第 10.9.6 节）。
type External struct {
	Connection string
	Schema     string
	Table      string
	Key        string
}

// Group 返回应用 DSL 使用的 API 组名（校验第 1 步确定）。
func (a *App) Group() string { return a.group }

// ExternalOf 读取对象的外部注解。不是外部对象时 ok = false；注解格式错误时 ok = true 并返回错误。
func ExternalOf(o *Object, group string) (ext *External, ok bool, err error) {
	ref, has := o.Metadata.Annotations[group+"/"+AnnotationExternal]
	if !has {
		return nil, false, nil
	}
	parts := strings.Split(ref, ".")
	if len(parts) != 3 || slices.Contains(parts, "") {
		return nil, true, fmt.Errorf("外部对象注解 %s/%s = %q 格式应为 <连接名>.<schema>.<表>", group, AnnotationExternal, ref)
	}
	key := o.Metadata.Annotations[group+"/"+AnnotationExternalKey]
	if key == "" {
		return nil, true, fmt.Errorf("外部对象缺少注解 %s/%s（主键列名）", group, AnnotationExternalKey)
	}
	return &External{Connection: parts[0], Schema: parts[1], Table: parts[2], Key: key}, true, nil
}

// IsExternal 报告对象是否带外部注解（格式错误也视为外部对象）。
func (a *App) IsExternal(o *Object) bool {
	_, ok, _ := ExternalOf(o, a.group)
	return ok
}

// externalFieldTypes 是外部对象允许的字段逻辑类型（第 10.9.6 节类型映射表的结果）。
var externalFieldTypes = boolSet(TypeText, TypeLongtext, TypeInteger, TypeDecimal, TypeMoney, TypePercent, TypeBoolean,
	TypeDate, TypeDatetime, TypeTime, TypeEnum, TypeEmail, TypePhone, TypeURL, TypeJSON)

// externalRowScopes 是对外部对象适用的权限条目中允许的 rows（外部表没有 owner_id、created_by）。
var externalRowScopes = boolSet("", "all", "filter")

// checkExternal：外部对象的校验规则（第 10.9.6 节，第 5 步）。
func (v *validator) checkExternal() {
	a := v.app
	ext := map[string]bool{}
	for _, o := range a.Objects {
		d := v.doc(o)
		e, ok, err := ExternalOf(o, v.group)
		if !ok {
			continue
		}
		ext[o.Metadata.Name] = true
		if v.unsupported(FeatureExternal, d, "/metadata/annotations") {
			continue
		}
		if err != nil {
			v.errorf(CodeSemantic, d, "/metadata/annotations", "%v", err)
			continue
		}
		if e.Connection != "local" {
			v.errorf(CodeSemantic, d, "/metadata/annotations",
				"外部对象本期只支持 local 连接（平台库本身），连接名 %q 不可用", e.Connection)
		}
		for _, verb := range ExternalDisabledVerbs() {
			if !o.Spec.Disabled(verb) {
				v.errorf(CodeSemantic, d, "/spec/capabilities/disabled",
					"外部对象只读：capabilities.disabled 必须包含 %s（除 query、get、aggregate 外的全部生成动词）", verb)
			}
		}
		if o.Spec.StateMachine != nil {
			v.errorf(CodeSemantic, d, "/spec/stateMachine", "外部对象不能有 stateMachine")
		}
		if len(o.Spec.Indexes) > 0 {
			v.errorf(CodeSemantic, d, "/spec/indexes", "外部对象不能声明 indexes（平台不对外部表执行 DDL）")
		}
		if len(o.Spec.Relations) > 0 {
			v.errorf(CodeSemantic, d, "/spec/relations", "外部对象不能声明 relations")
		}
		if o.Spec.Schema == nil {
			continue
		}
		for _, p := range o.Spec.Schema.Properties {
			fp := "/spec/schema/properties/" + p.Name
			s := p.Schema
			for _, kw := range []struct {
				set  bool
				name string
			}{{s.XFormula != "", "x-zeokeel-formula"}, {s.XRollup != nil, "x-zeokeel-rollup"},
				{s.XAutonumber != nil, "x-zeokeel-autonumber"}, {s.XDB != nil, "x-zeokeel-db"}} {
				if kw.set {
					v.errorf(CodeSemantic, d, fp, "外部对象的字段 %s 不能使用 %s", p.Name, kw.name)
				}
			}
			if lt, ok := s.LogicalType(); ok && !externalFieldTypes[lt] {
				v.errorf(CodeSemantic, d, fp, "外部对象的字段 %s 不能是 %s 类型", p.Name, lt)
			}
		}
	}
	if len(ext) == 0 {
		return
	}
	for _, o := range a.Objects {
		if ext[o.Metadata.Name] || o.Spec.Schema == nil {
			continue
		}
		d := v.doc(o)
		for _, p := range o.Spec.Schema.Properties {
			if r := p.Schema.XRef; r != nil && r.App == "" && ext[r.Object] {
				v.refErr(d, "/spec/schema/properties/"+p.Name+"/x-zeokeel-ref", "不能引用外部对象 %s", r.Object)
			}
		}
		for name, rel := range o.Spec.Relations {
			if ext[rel.Object] {
				v.refErr(d, "/spec/relations/"+name, "关系不能指向外部对象 %s", rel.Object)
			}
		}
	}
	for _, r := range a.Roles {
		d := v.doc(r)
		for i, p := range r.Spec.Permissions {
			pp := fmt.Sprintf("/spec/permissions/%d", i)
			star := slices.Contains(p.Objects, "*")
			applies := star
			explicit := false
			for _, n := range p.Objects {
				if ext[n] {
					applies, explicit = true, true
				}
			}
			if !applies {
				continue
			}
			if explicit {
				for j, ac := range p.Actions {
					if ac != "read" && ac != "*" {
						v.errorf(CodeSemantic, d, fmt.Sprintf("%s/actions/%d", pp, j), "外部对象只能授予 read（%s）", ac)
					}
				}
			}
			for j, row := range p.Rows {
				if !externalRowScopes[row.Scope] {
					v.errorf(CodeSemantic, d, fmt.Sprintf("%s/rows/%d", pp, j),
						"条目适用于外部对象，rows 只能使用 all 或 filter（外部表没有 owner_id、created_by），不能用 %s；请把外部对象单独列出", row.Scope)
				}
			}
		}
	}
}

// ExternalRecordOutputSchema 返回外部对象记录的 outputSchema（第 10.4.4 节、第 10.9.6 节）：
// 系统列只有 id（字符串，主键的文本形式，不限定为 uuid）。
func ExternalRecordOutputSchema(o *Object) (json.RawMessage, error) {
	raw, err := RecordOutputSchema(o)
	if err != nil {
		return nil, err
	}
	var full jsonschema.Schema
	if err := json.Unmarshal(raw, &full); err != nil {
		return nil, fmt.Errorf("解析记录 Schema: %w", err)
	}
	props := jsonschema.NewProperties()
	props.Set("id", &jsonschema.Schema{Type: "string", Title: "记录 ID"})
	for p := full.Properties.Oldest(); p != nil; p = p.Next() {
		if !naming.IsSystemColumn(p.Key) {
			props.Set(p.Key, p.Value)
		}
	}
	full.Properties = props
	return marshalCompact(&full), nil
}
