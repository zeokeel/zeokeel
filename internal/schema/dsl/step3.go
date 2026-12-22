package dsl

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"
	jsv "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// JSONSchemaDialect 是内嵌 JSON Schema 的版本。
const JSONSchemaDialect = "https://json-schema.org/draft/2020-12/schema"

// 第 5.5.2 节：允许 / 禁止的关键字。
var (
	forbiddenKeywords = boolSet("$ref", "$dynamicRef", "if", "then", "else", "dependentSchemas",
		"patternProperties", "additionalProperties")
	fieldStdKeywords = boolSet("type", "title", "description", "format", "enum", "oneOf", "minLength", "maxLength",
		"pattern", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf", "minItems", "maxItems",
		"uniqueItems", "items", "default", "readOnly", "examples")
	fieldExtKeywords = boolSet("x-zeokeel-id", "x-zeokeel-type", "x-zeokeel-precision", "x-zeokeel-scale", "x-zeokeel-ref",
		"x-zeokeel-file", "x-zeokeel-formula", "x-zeokeel-rollup", "x-zeokeel-autonumber", "x-zeokeel-sensitive",
		"x-zeokeel-encrypted", "x-zeokeel-db", "x-zeokeel-validations", "x-zeokeel-ui", "x-zeokeel-titles", "x-zeokeel-lookup")
	// 参数 Schema（流转 input、Action input/output）中允许的扩展关键字。
	paramExtKeywords  = boolSet("x-zeokeel-type", "x-zeokeel-precision", "x-zeokeel-scale", "x-zeokeel-ui", "x-zeokeel-titles")
	itemsKeywords     = boolSet("type", "format", "enum", "oneOf", "title", "description", "minLength", "maxLength", "pattern")
	rootKeywords      = boolSet("$schema", "type", "title", "description", "required", "properties", "x-zeokeel-validations")
	paramRootKeywords = boolSet("$schema", "type", "title", "description", "required", "properties")
	oneOfKeywords     = boolSet("const", "title", "description")
	stringKeywords    = []string{"minLength", "maxLength", "pattern"}
	numberKeywords    = []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf"}
	arrayKeywords     = []string{"minItems", "maxItems", "uniqueItems", "items"}
)

func (v *validator) step3() {
	v.step = 3
	a := v.app
	if s := a.Application; s != nil {
		d := v.doc(s)
		if len(s.Spec.Webhooks) > 0 {
			v.unsupported(FeatureAppWebhooks, d, "/spec/webhooks")
		}
		if s.Spec.BI != nil && s.Spec.BI.Enabled {
			v.unsupported(FeatureAppBI, d, "/spec/bi")
		}
	}
	for _, o := range a.Objects {
		v.each(v.doc(o), "s3.object", "", func() { v.checkObjectSchema(o) })
	}
	for _, r := range a.Roles {
		v.each(v.doc(r), "s3.role", "", func() { v.checkRoleShape(r) })
	}
	for _, ac := range a.Actions {
		d := v.doc(ac)
		v.each(d, "s3.action", "", func() {
			if ac.Spec.Input != nil {
				v.checkParamSchema(d, "/spec/input")
			}
			if ac.Spec.Output != nil {
				v.checkParamSchema(d, "/spec/output")
			}
		})
	}
	for _, s := range a.Scripts {
		v.each(v.doc(s), "s3.script", "", func() { v.checkScript(s) })
	}
	for _, f := range a.Forms {
		d := v.doc(f)
		v.each(d, "s3.form", "", func() { v.checkUIElement(d, "/spec/uischema", &f.Spec.UISchema, "") })
	}
	for _, w := range a.Workflows {
		v.each(v.doc(w), "s3.workflow", "", func() { v.checkWorkflow(w) })
	}
	for _, ap := range a.Approvals {
		v.each(v.doc(ap), "s3.approval", "", func() {
			if ap.Spec.Timeout != nil {
				v.unsupported(FeatureApprovalTimeout, v.doc(ap), "/spec/timeout")
			}
			v.checkApprovalOrgFeature(ap)
		})
	}
	for _, vw := range a.Views {
		if t := vw.Spec.Type; t != "table" && t != "detail" {
			v.unsupported(FeatureViewTypePrefix+t, v.doc(vw), "/spec/type")
		}
	}
	v.checkDocumentShape()
}

// keywords 检查映射 m 中的关键字。
func (v *validator) keywords(d *Document, ptr string, m map[string]any, allowed ...map[string]bool) {
	for _, k := range sortedKeys(m) {
		kp := ptr + "/" + escapePtr(k)
		ok := false
		for _, a := range allowed {
			ok = ok || a[k]
		}
		switch {
		case ok:
		case forbiddenKeywords[k] && k == "additionalProperties" && strings.HasSuffix(ptr, "/schema"):
			v.errorf(CodeKeyword, d, kp, "禁止使用 additionalProperties：对象级固定为 false，由平台设置")
		case forbiddenKeywords[k]:
			v.errorf(CodeKeyword, d, kp, "禁止使用关键字 %s，条件逻辑请用 CEL 规则（x-zeokeel-validations）表达", k)
		case strings.HasPrefix(k, "x-zeokeel-") && !fieldExtKeywords[k]:
			v.errorf(CodeKeyword, d, kp, "未知的扩展关键字 %s", k)
		default:
			v.errorf(CodeKeyword, d, kp, "此处不允许的关键字 %s", k)
		}
	}
}

func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (v *validator) checkObjectSchema(o *Object) {
	d := v.doc(o)
	sp := o.Spec
	if sp.StateMachine != nil {
		v.unsupported(FeatureStateMachine, d, "/spec/stateMachine")
	}
	if sp.Search != nil {
		v.unsupported(FeatureSearch, d, "/spec/search")
	}
	if sp.BI != nil {
		v.unsupported(FeatureObjectBI, d, "/spec/bi")
	}
	if sp.Company != nil {
		v.unsupported(FeatureObjectCompany, d, "/spec/company")
	}
	const root = "/spec/schema"
	raw, _ := lookup(d.Value, root).(map[string]any)
	before := len(v.ds.Errors())
	v.keywords(d, root, raw, rootKeywords)
	if s := sp.Schema.SchemaURI; s != "" && s != JSONSchemaDialect {
		v.errorf(CodeEmbedded, d, root+"/$schema", "$schema 必须是 %s（JSON Schema 2020-12）", JSONSchemaDialect)
	}
	if sp.Schema.Type != "object" {
		v.errorf(CodeEmbedded, d, root+"/type", "对象的 schema 必须是 type: object")
	}
	if len(sp.Schema.XValidations) > 0 {
		v.unsupported(FeatureValidations, d, root+"/x-zeokeel-validations")
	}
	v.checkRequired(d, root, sp.Schema)
	props, _ := raw["properties"].(map[string]any)
	for _, p := range sp.Schema.Properties {
		fp := root + "/properties/" + escapePtr(p.Name)
		fm, _ := props[p.Name].(map[string]any)
		v.checkFieldKeywords(d, fp, fm, false)
		v.checkField(d, fp, p.Schema)
	}
	if len(v.ds.Errors()) == before {
		v.replay(&embedDiagMemo, root+"\x00"+d.Source, d, func(sub *validator) { sub.compileEmbedded(d, root, raw, sp.Schema) })
	}
	if sp.StateMachine != nil {
		for i, tr := range sp.StateMachine.Transitions {
			if tr.Input != nil {
				v.checkParamSchema(d, fmt.Sprintf("/spec/stateMachine/transitions/%d/input", i))
			}
		}
	}
}

func (v *validator) checkRequired(d *Document, ptr string, s *Schema) {
	for i, r := range s.Required {
		if s.Properties.Get(r) == nil {
			v.errorf(CodeEmbedded, d, ptr+"/required/"+strconv.Itoa(i), "required 中的 %q 不是已声明的属性", r)
		}
	}
}

// checkFieldKeywords 检查字段（或参数属性）中的关键字；param 为 true 时按参数 Schema 的限制。
func (v *validator) checkFieldKeywords(d *Document, fp string, fm map[string]any, param bool) {
	if param {
		extra := map[string]bool{}
		if fm["type"] == "object" {
			extra = boolSet("properties", "required")
		}
		v.keywords(d, fp, fm, fieldStdKeywords, paramExtKeywords, extra)
		if pm, ok := fm["properties"].(map[string]any); ok {
			for _, k := range sortedKeys(pm) {
				sub, _ := pm[k].(map[string]any)
				v.checkFieldKeywords(d, fp+"/properties/"+escapePtr(k), sub, true)
			}
		}
	} else {
		v.keywords(d, fp, fm, fieldStdKeywords, fieldExtKeywords)
	}
	if items, ok := fm["items"].(map[string]any); ok {
		v.keywords(d, fp+"/items", items, itemsKeywords)
		v.checkOneOfKeywords(d, fp+"/items", items)
	}
	v.checkOneOfKeywords(d, fp, fm)
}

func (v *validator) checkOneOfKeywords(d *Document, fp string, fm map[string]any) {
	list, _ := fm["oneOf"].([]any)
	for i, it := range list {
		im, _ := it.(map[string]any)
		for _, k := range sortedKeys(im) {
			if !oneOfKeywords[k] {
				v.errorf(CodeKeyword, d, fmt.Sprintf("%s/oneOf/%d/%s", fp, i, escapePtr(k)),
					"oneOf 的每一项只允许 const、title、description，不允许 %s", k)
			}
		}
	}
}

var maxSizeRe = regexp.MustCompile(`^[1-9][0-9]*(B|KB|MB|GB|KiB|MiB|GiB)$`)

// checkField 检查字段的逻辑类型与扩展关键字（第 5.5.3、5.5.4 节）。
func (v *validator) checkField(d *Document, fp string, s *Schema) {
	if s.Title == "" {
		v.errorf(CodeFieldType, d, fp, "字段必须给出 title")
	}
	if s.Type == "" {
		v.errorf(CodeFieldType, d, fp, "字段必须给出 type")
		return
	}
	lt, ok := s.LogicalType()
	if !ok {
		switch {
		case s.Type == "string" && s.Format == "uuid":
			v.errorf(CodeFieldType, d, fp, "string + format: uuid 无法推断逻辑类型，必须给出 x-zeokeel-type（user / department / file），关联记录请给出 x-zeokeel-ref")
		default:
			v.errorf(CodeFieldType, d, fp, "type: %s 无法推断逻辑类型，必须给出 x-zeokeel-type", s.Type)
		}
		return
	}
	info, known := LogicalTypes[lt]
	if !known {
		v.errorf(CodeFieldType, d, fp+"/x-zeokeel-type", "未知的逻辑类型 %q", lt)
		return
	}
	if !v.feat.LogicalTypes[lt] {
		p := fp
		if s.XType != "" {
			p = fp + "/x-zeokeel-type"
		}
		v.errorf(CodeUnsupported, d, p, "逻辑类型 %s 尚未支持", lt)
	}
	// JSON 类型与 format
	wantType := info.JSONType
	if lt == TypeDecimal && s.Type == "number" {
		wantType = "number"
	}
	if s.Type != wantType {
		v.errorf(CodeFieldType, d, fp+"/type", "逻辑类型 %s 的 type 应为 %s", lt, wantType)
	}
	if s.Format != info.Format {
		if info.Format != "" {
			v.errorf(CodeFieldType, d, fp+"/format", "逻辑类型 %s 要求 format: %s", lt, info.Format)
		} else {
			v.errorf(CodeFieldType, d, fp+"/format", "逻辑类型 %s 不使用 format", lt)
		}
	}
	// 关键字与 type 的适用性
	raw, _ := lookup(d.Value, fp).(map[string]any)
	applicable := func(kws []string, types []string, what string) {
		if contains(types, s.Type) {
			return
		}
		for _, k := range kws {
			if _, ok := raw[k]; ok {
				v.errorf(CodeFieldType, d, fp+"/"+k, "%s 只适用于%s类型", k, what)
			}
		}
	}
	applicable(stringKeywords, []string{"string"}, "字符串")
	applicable(numberKeywords, []string{"number", "integer"}, "数值")
	applicable(arrayKeywords, []string{"array"}, "数组")
	v.checkFieldBounds(d, fp, s)
	// 枚举
	hasEnum := len(s.Enum) > 0 || len(s.OneOf) > 0
	switch lt {
	case TypeEnum:
		v.checkEnum(d, fp, s)
	case TypeMultienum:
		if s.Items == nil || (len(s.Items.Enum) == 0 && len(s.Items.OneOf) == 0) {
			v.errorf(CodeFieldType, d, fp+"/items", "multienum 的 items 必须给出枚举（enum 或 oneOf）")
		} else {
			v.checkEnum(d, fp+"/items", s.Items)
		}
	default:
		if hasEnum {
			v.errorf(CodeFieldType, d, fp, "逻辑类型 %s 不能声明枚举（enum / oneOf）", lt)
		}
	}
	// 数组元素
	if info.JSONType == "array" {
		switch {
		case s.Items == nil:
			v.errorf(CodeFieldType, d, fp, "数组字段必须给出 items")
		case info.ItemsUUID && (s.Items.Type != "string" || s.Items.Format != "uuid"):
			v.errorf(CodeFieldType, d, fp+"/items", "%s 的 items 必须是 {type: string, format: uuid}", lt)
		case lt == TypeMultienum && s.Items.Type != "string":
			v.errorf(CodeFieldType, d, fp+"/items", "multienum 的 items 必须是字符串枚举")
		}
	}
	// 精度
	if s.XPrecision != nil || s.XScale != nil {
		if lt != TypeDecimal && lt != TypeMoney {
			p := fp + "/x-zeokeel-precision"
			if s.XPrecision == nil {
				p = fp + "/x-zeokeel-scale"
			}
			v.errorf(CodeFieldType, d, p, "x-zeokeel-precision / x-zeokeel-scale 只适用于 decimal、money")
		} else if p, sc := s.PrecisionScale(); sc > p {
			v.errorf(CodeFieldType, d, fp+"/x-zeokeel-scale", "小数位 %d 不能大于精度 %d", sc, p)
		}
	}
	// 引用
	if s.XRef != nil {
		if lt != TypeRef && lt != TypeMultiref {
			v.errorf(CodeFieldType, d, fp+"/x-zeokeel-ref", "x-zeokeel-ref 只适用于 ref、multiref")
		}
		if s.XRef.App != "" {
			v.unsupported(FeatureCrossAppRef, d, fp+"/x-zeokeel-ref/app")
			if s.XRef.OnDelete != "" {
				v.errorf(CodeFieldType, d, fp+"/x-zeokeel-ref/onDelete", "跨应用引用不建外键，不能设置 onDelete")
			}
			if lt == TypeMultiref {
				// 跨应用引用的列是单个 uuid（第 5.5.3 节），multiref 的中间表需要同应用的外键。
				v.errorf(CodeFieldType, d, fp+"/x-zeokeel-ref/app", "跨应用引用只适用于 ref，不适用于 multiref")
			}
		}
	} else if lt == TypeRef || lt == TypeMultiref {
		v.errorf(CodeFieldType, d, fp, "%s 必须给出 x-zeokeel-ref", lt)
	}
	// 附件
	if s.XFile != nil {
		if lt != TypeFile && lt != TypeMultifile {
			v.errorf(CodeFieldType, d, fp+"/x-zeokeel-file", "x-zeokeel-file 只适用于 file、multifile")
		} else {
			v.unsupported(FeatureFile, d, fp+"/x-zeokeel-file")
		}
		if s.XFile.MaxSize != "" && !maxSizeRe.MatchString(s.XFile.MaxSize) {
			v.errorf(CodeFieldType, d, fp+"/x-zeokeel-file/maxSize", "maxSize %q 格式非法，应如 20MiB（单位 B、KB、MB、GB、KiB、MiB、GiB）", s.XFile.MaxSize)
		}
		if s.XFile.MaxCount != nil && lt != TypeMultifile {
			v.errorf(CodeFieldType, d, fp+"/x-zeokeel-file/maxCount", "maxCount 只适用于 multifile")
		}
	}
	// 计算字段
	computed := 0
	for _, c := range []bool{s.XFormula != "", s.XRollup != nil, s.XAutonumber != nil} {
		if c {
			computed++
		}
	}
	if computed > 1 {
		v.errorf(CodeFieldType, d, fp, "x-zeokeel-formula、x-zeokeel-rollup、x-zeokeel-autonumber 只能出现一个")
	}
	if s.IsComputed() {
		if !s.IsReadOnly() {
			v.errorf(CodeFieldType, d, fp+"/readOnly", "计算字段、汇总字段、自动编号必须设置 readOnly: true")
		}
		if s.Default != nil {
			v.errorf(CodeFieldType, d, fp+"/default", "计算字段不能设置 default")
		}
	}
	if s.XFormula != "" {
		v.unsupported(FeatureFormula, d, fp+"/x-zeokeel-formula")
	}
	if s.XRollup != nil {
		v.unsupported(FeatureRollup, d, fp+"/x-zeokeel-rollup")
		if s.XRollup.Aggregate != "count" && s.XRollup.Field == "" {
			v.errorf(CodeFieldType, d, fp+"/x-zeokeel-rollup", "aggregate: %s 必须给出 field", s.XRollup.Aggregate)
		}
		// 异步汇总（P2）尚无实现：明确报错，不静默按 sync 执行（第 5.5.6 节，ADR-473）。
		if s.XRollup.Mode == "async" {
			v.errorf(CodeUnsupported, d, fp+"/x-zeokeel-rollup/mode", "汇总 mode: async 暂不支持，请删除 mode 或改为 sync（同步汇总）")
		}
	}
	if s.XAutonumber != nil && lt != TypeAutonumber {
		v.errorf(CodeFieldType, d, fp+"/x-zeokeel-autonumber", "x-zeokeel-autonumber 只适用于 x-zeokeel-type: autonumber")
	}
	if lt == TypeAutonumber {
		if s.XAutonumber == nil {
			v.errorf(CodeFieldType, d, fp, "autonumber 必须给出 x-zeokeel-autonumber")
		} else {
			v.unsupported(FeatureAutonumber, d, fp+"/x-zeokeel-autonumber")
		}
	}
	if s.IsSensitive() {
		v.unsupported(FeatureSensitive, d, fp+"/x-zeokeel-sensitive")
	}
	v.checkEncrypted(d, fp, s, lt)
	v.checkDeviceWidget(d, fp, s, lt) // ui_device.go（ADR-098）
	if len(s.XValidations) > 0 {
		v.unsupported(FeatureValidations, d, fp+"/x-zeokeel-validations")
	}
	if s.XDB != nil && s.XDB.Column != "" {
		v.errorf(CodeFieldType, d, fp+"/x-zeokeel-db/column", "禁止使用 x-zeokeel-db.column：物理列名一律等于字段名")
	}
}

func (v *validator) checkEnum(d *Document, fp string, s *Schema) {
	if len(s.Enum) > 0 && len(s.OneOf) > 0 {
		v.errorf(CodeFieldType, d, fp, "枚举只能用 enum 或 oneOf 之一")
		return
	}
	if len(s.Enum) == 0 && len(s.OneOf) == 0 {
		v.errorf(CodeFieldType, d, fp, "enum 类型必须给出 oneOf（需要显示名时）或 enum")
		return
	}
	seen := map[string]bool{}
	check := func(p string, val any) {
		str, ok := val.(string)
		if !ok {
			v.errorf(CodeFieldType, d, p, "枚举值必须是字符串")
			return
		}
		if seen[str] {
			v.errorf(CodeFieldType, d, p, "枚举值 %q 重复", str)
		}
		seen[str] = true
	}
	for i, e := range s.Enum {
		check(fp+"/enum/"+strconv.Itoa(i), e)
	}
	if len(s.Enum) > 0 && len(seen) < len(s.Enum) {
		// 重复已在上面逐项报告；补一条整体路径的诊断，便于定位。
		v.errorf(CodeFieldType, d, fp+"/enum", "enum 中有重复的值")
	}
	for i, o := range s.OneOf {
		check(fmt.Sprintf("%s/oneOf/%d/const", fp, i), o.Const)
	}
}

// EnumValues 返回枚举字段（enum 或 multienum 的 items）的选项值。
func (s *Schema) EnumValues() []string {
	src := s
	if s.Type == "array" && s.Items != nil {
		src = s.Items
	}
	var out []string
	for _, e := range src.Enum {
		if str, ok := e.(string); ok {
			out = append(out, str)
		}
	}
	for _, o := range src.OneOf {
		if str, ok := o.Const.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

// compileEmbedded 用 JSON Schema 2020-12 元模式校验并编译内嵌 Schema（开启 AssertFormat），
// 检查 pattern 能被 Go RE2 编译，并用各字段 Schema 校验其 default。
func (v *validator) compileEmbedded(d *Document, root string, raw map[string]any, s *Schema) {
	patternsOK := true
	var walkPatterns func(ptr string, m map[string]any)
	walkPatterns = func(ptr string, m map[string]any) {
		if p, ok := m["pattern"].(string); ok {
			if _, err := regexp.Compile(p); err != nil {
				patternsOK = false
				v.errorf(CodeEmbedded, d, ptr+"/pattern", "pattern 不是合法的正则表达式或不能被 Go RE2 编译：%v", err)
			}
		}
		for _, k := range []string{"items"} {
			if sub, ok := m[k].(map[string]any); ok {
				walkPatterns(ptr+"/"+k, sub)
			}
		}
		if props, ok := m["properties"].(map[string]any); ok {
			for _, k := range sortedKeys(props) {
				if sub, ok := props[k].(map[string]any); ok {
					walkPatterns(ptr+"/properties/"+escapePtr(k), sub)
				}
			}
		}
	}
	walkPatterns(root, raw)
	if !patternsOK {
		return
	}
	if _, err := compileSchema(raw); err != nil {
		for _, le := range leafErrors(err) {
			v.errorf(CodeEmbedded, d, root+pointerOf(le.InstanceLocation), "不符合 JSON Schema 2020-12 元模式：%s", translate(le))
		}
		return
	}
	// default 必须符合字段自身的 Schema
	props, _ := raw["properties"].(map[string]any)
	for _, p := range s.Properties {
		if p.Schema.Default == nil {
			continue
		}
		if IsRuntimeDefault(p.Schema.Default) {
			// 运行时默认值（第 6.3 节）：不按字段 Schema 校验，只检查与逻辑类型匹配。
			rd := p.Schema.Default.(string)
			lt, _ := p.Schema.LogicalType()
			ptr := root + "/properties/" + escapePtr(p.Name) + "/default"
			if want, ok := RuntimeDefaultType(rd); !ok {
				v.errorf(CodeEmbedded, d, ptr, "未知的运行时默认值 %s（可用：$me、$my_department、$today、$now）", rd)
			} else if want != lt {
				v.errorf(CodeEmbedded, d, ptr, "运行时默认值 %s 只能用于 %s 类型的字段", rd, want)
			}
			continue
		}
		fm, _ := props[p.Name].(map[string]any)
		fs := map[string]any{}
		for k, val := range fm {
			if k != "default" && !strings.HasPrefix(k, "x-zeokeel-") && k != "examples" {
				fs[k] = val
			}
		}
		sch, err := compileSchema(fs)
		if err != nil {
			continue
		}
		if err := sch.Validate(fm["default"]); err != nil {
			msgs := []string{}
			for _, le := range leafErrors(err) {
				msgs = append(msgs, translate(le))
			}
			v.errorf(CodeEmbedded, d, root+"/properties/"+escapePtr(p.Name)+"/default", "默认值不符合字段定义：%s", strings.Join(msgs, "；"))
		}
	}
}

// compileSchema 编译一份内嵌 JSON Schema（2020-12，format 作断言）。
func compileSchema(doc map[string]any) (*jsv.Schema, error) {
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return CompileJSONSchema(b)
}

// checkParamSchema 检查流转 input、Action input/output 等参数 Schema（关键字限制同第 5.5.2 节）。
func (v *validator) checkParamSchema(d *Document, root string) {
	raw, _ := lookup(d.Value, root).(map[string]any)
	before := len(v.ds.Errors())
	v.keywords(d, root, raw, paramRootKeywords)
	if t, _ := raw["type"].(string); t != "object" {
		v.errorf(CodeEmbedded, d, root+"/type", "参数 Schema 必须是 type: object")
	}
	if props, ok := raw["properties"].(map[string]any); ok {
		for _, k := range sortedKeys(props) {
			fm, _ := props[k].(map[string]any)
			v.checkFieldKeywords(d, root+"/properties/"+escapePtr(k), fm, true)
		}
	}
	var s Schema
	if b, err := json.Marshal(raw); err == nil {
		_ = decodeJSON(b, &s)
	}
	v.checkRequired(d, root, &s)
	if len(v.ds.Errors()) == before {
		v.replay(&embedDiagMemo, root+"\x00"+d.Source, d, func(sub *validator) { sub.compileEmbedded(d, root, raw, &Schema{}) })
	}
}

func (v *validator) checkRoleShape(r *Role) {
	d := v.doc(r)
	if len(r.Spec.AppActions) > 0 {
		v.unsupported(FeatureRoleAppActions, d, "/spec/appActions")
	}
	if r.Spec.ScopedByDepartment {
		v.unsupported(FeatureRoleScopedByDept, d, "/spec/scopedByDepartment")
	}
	for i, p := range r.Spec.Permissions {
		pp := fmt.Sprintf("/spec/permissions/%d", i)
		if p.When != "" {
			v.unsupported(FeatureRoleWhen, d, pp+"/when")
		}
		if p.Fields != nil {
			v.unsupported(FeatureRoleFields, d, pp+"/fields")
		}
		for j, row := range p.Rows {
			rp := fmt.Sprintf("%s/rows/%d", pp, j)
			switch {
			case (row.Scope == "") == (row.Filter == ""):
				v.errorf(CodeSemantic, d, rp, "数据范围必须恰好给出 scope 或 filter 之一")
			case row.Filter != "":
				v.unsupported(FeatureRoleRowFilter, d, rp+"/filter")
			default:
				v.unsupported(FeatureRoleScopePrefix+row.Scope, d, rp+"/scope")
			}
			fieldScope := row.Scope == "field" || row.Scope == "departmentField"
			if fieldScope && row.Field == "" {
				v.errorf(CodeSemantic, d, rp, "scope: %s 必须给出 field", row.Scope)
			}
			if row.Field != "" && !fieldScope {
				v.errorf(CodeSemantic, d, rp+"/field", "只有 scope: field 或 departmentField 才能给出 field")
			}
			if row.IncludeChildren && row.Scope != "departmentField" {
				v.errorf(CodeSemantic, d, rp+"/includeChildren", "includeChildren 只能用于 scope: departmentField")
			}
			if row.IncludeSubsidiaries != nil && row.Scope != "company" {
				v.errorf(CodeSemantic, d, rp+"/includeSubsidiaries", "includeSubsidiaries 只能用于 scope: company")
			}
		}
	}
}

// checkScript 用 goja 解析脚本：语法错误（含 import / export）、缺少顶层 main 均报错（第 5.9.2 节）。
func (v *validator) checkScript(s *Script) {
	d := v.doc(s)
	if s.Spec.SourceFile != "" {
		v.errorf(CodeEmbedded, d, "/spec/sourceFile", "sourceFile 只用于导出目录，导入时应替换为 source")
		return
	}
	if s.Spec.Source == "" {
		v.errorf(CodeEmbedded, d, "/spec", "缺少 source")
		return
	}
	prog, err := parser.ParseFile(nil, s.Metadata.Name+".js", s.Spec.Source, 0)
	if err != nil {
		v.errorf(CodeEmbedded, d, "/spec/source", "脚本语法错误（不支持 ES 模块 import / export）：%v", err)
		return
	}
	for _, st := range prog.Body {
		if fd, ok := st.(*ast.FunctionDeclaration); ok && fd.Function.Name != nil && fd.Function.Name.Name == "main" {
			return
		}
	}
	v.errorf(CodeEmbedded, d, "/spec/source", "脚本必须在顶层定义函数 main(ctx, input)")
}

var layoutTypes = boolSet("VerticalLayout", "HorizontalLayout", "Group", "Categorization", "Category")

// checkUIElement 检查 JSON Forms UI Schema 的结构（第 5.10 节）。
func (v *validator) checkUIElement(d *Document, ptr string, e *UIElement, parent string) {
	switch {
	case e.Type == "Control" && e.Scope == "":
		v.errorf(CodeEmbedded, d, ptr, "Control 必须给出 scope")
	case layoutTypes[e.Type] && e.Elements == nil:
		v.errorf(CodeEmbedded, d, ptr, "%s 必须给出 elements", e.Type)
	case e.Type == "Category" && parent != "Categorization":
		v.errorf(CodeEmbedded, d, ptr, "Category 只能出现在 Categorization 中")
	case parent == "Categorization" && e.Type != "Category":
		v.errorf(CodeEmbedded, d, ptr, "Categorization 中只能包含 Category")
	}
	if e.Rule != nil {
		v.checkUICondition(d, ptr+"/rule/condition", &e.Rule.Condition)
	}
	for i := range e.Elements {
		v.checkUIElement(d, fmt.Sprintf("%s/elements/%d", ptr, i), &e.Elements[i], e.Type)
	}
}

func (v *validator) checkUICondition(d *Document, ptr string, c *UICondition) {
	switch c.Type {
	case "x-zeokeel-cel":
		if c.Expression == "" {
			v.errorf(CodeEmbedded, d, ptr, "x-zeokeel-cel 条件必须给出 expression")
		}
	case "AND", "OR":
		if len(c.Conditions) == 0 {
			v.errorf(CodeEmbedded, d, ptr, "%s 条件必须给出 conditions", c.Type)
		}
		for i := range c.Conditions {
			v.checkUICondition(d, fmt.Sprintf("%s/conditions/%d", ptr, i), &c.Conditions[i])
		}
	default:
		if c.Scope == "" || c.Schema == nil {
			v.errorf(CodeEmbedded, d, ptr, "Schema 条件必须给出 scope 与 schema")
		}
	}
}

var semverRe = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

// 第 5.7.1 节：平台不支持的调用与运行方式。
var (
	unsupportedCalls = boolSet("grpc", "openapi", "asyncapi", "a2a")
	unsupportedRuns  = boolSet("container", "shell")
	// supportedCalls 是运行时编译器接受的 call 取值（internal/workflow compile.go）。
	supportedCalls = boolSet(brand.ID, brand.CallDefault, "http", "mcp")
)

// checkWorkflow 检查第 5.7 节的约定与第 5.7.1 节的子集，并用 Open Workflow 官方 Go SDK v4.1.0
// 解析校验整份文档（第 5.16 节第 3 步）。
func (v *validator) checkWorkflow(w *Workflow) {
	d := v.doc(w)
	doc := w.Spec.Document
	if key := v.app.Key; key != "" && doc.Namespace != key {
		v.errorf(CodeEmbedded, d, "/spec/document/namespace", "document.namespace 必须等于应用 key %q", key)
	}
	if want := strings.ReplaceAll(w.Metadata.Name, "_", "-"); doc.Name != want {
		v.errorf(CodeEmbedded, d, "/spec/document/name", "document.name 必须为 %q（metadata.name 中的 _ 替换为 -）", want)
	}
	if !semverRe.MatchString(doc.Version) {
		v.errorf(CodeEmbedded, d, "/spec/document/version", "document.version %q 不是语义化版本号", doc.Version)
	}
	if w.Spec.Evaluate == nil || w.Spec.Evaluate.Language != "cel" {
		v.errorf(CodeEmbedded, d, "/spec/evaluate", "必须写明 evaluate.language: cel（平台只支持 CEL）")
	}
	raw, _ := lookup(d.Value, "/spec").(map[string]any)
	// 已由平台规则报告的位置：document 标识、使用不支持的调用或运行方式的任务
	covered := []string{"/spec/document"}
	walkTasks(raw["do"], "/spec/do", func(ptr string, task map[string]any) {
		call, isCall := task["call"].(string)
		if isCall && unsupportedCalls[call] {
			covered = append(covered, ptr)
			v.errorf(CodeEmbedded, d, ptr+"/call", "不支持的调用 call: %s（第 5.7.1 节）", call)
		} else if isCall && !supportedCalls[call] {
			// 其余取值在 Open Workflow 中是自定义函数，运行时只认平台能力调用（ADR-508）
			covered = append(covered, ptr)
			v.errorf(CodeEmbedded, d, ptr+"/call", "不支持的调用 call: %q：只能是 %s（调用平台能力）、http 或 mcp（第 5.7.1 节）", call, brand.CallDefault)
		} else if call == "http" {
			v.unsupported(FeatureWorkflowHTTP, d, ptr+"/call")
		} else if call == "mcp" {
			v.unsupported(FeatureWorkflowMCP, d, ptr+"/call")
		}
		if run, ok := task["run"].(map[string]any); ok {
			for k := range run {
				switch {
				case unsupportedRuns[k]:
					covered = append(covered, ptr)
					v.errorf(CodeEmbedded, d, ptr+"/run/"+k, "不支持的运行方式 run: %s（第 5.7.1 节）", k)
				case k == "script":
					v.unsupported(FeatureWorkflowScript, d, ptr+"/run/script")
				case k == "workflow":
					v.unsupported(FeatureWorkflowSubflow, d, ptr+"/run/workflow")
				}
			}
		}
		if _, ok := task["fork"]; ok {
			v.unsupported(FeatureWorkflowFork, d, ptr+"/fork")
		}
	})
	walkAny(raw, "/spec", func(ptr string, m map[string]any) {
		if _, ok := m["correlate"]; ok {
			v.errorf(CodeEmbedded, d, ptr+"/correlate", "不支持事件关联 correlate（第 5.7 节）")
		}
	})
	if raw == nil {
		return
	}
	v.checkEventFilters(d, raw)
	v.checkFlowDirectives(d, raw["do"], "/spec/do")
	v.checkWorkflowConventions(d, raw)
	v.checkWorkflowSDK(d, raw, func(ptr string) bool {
		for _, c := range covered {
			if ptr == c || strings.HasPrefix(ptr, c+"/") {
				return true
			}
		}
		return false
	})
}

// walkTasks 遍历 Open Workflow 任务列表（do、for.do、try.do、catch.do、fork.branches）中定义为映射的任务。
func walkTasks(list any, ptr string, fn func(ptr string, task map[string]any)) {
	walkTaskDefs(list, ptr, func(tp, _ string, def any) {
		if task, ok := def.(map[string]any); ok {
			fn(tp, task)
		}
	})
}

// walkAny 遍历通用值中的全部映射。
func walkAny(v any, ptr string, fn func(ptr string, m map[string]any)) {
	switch x := v.(type) {
	case map[string]any:
		fn(ptr, x)
		for k, c := range x {
			walkAny(c, ptr+"/"+escapePtr(k), fn)
		}
	case []any:
		for i, c := range x {
			walkAny(c, ptr+"/"+strconv.Itoa(i), fn)
		}
	}
}

// checkApprovalOrgFeature 对组织审批的新键（ADR-072～075）给出 "尚未支持"（M5 以前）。
func (v *validator) checkApprovalOrgFeature(ap *Approval) {
	if v.feat.unsupported(FeatureApprovalOrg) == "" {
		return
	}
	d := v.doc(ap)
	if o := ap.Spec.OnReject; o != nil && o.Value == "" {
		v.unsupported(FeatureApprovalOrg, d, "/spec/onReject")
	}
	if ap.Spec.Dedupe != "" || ap.Spec.SelfApprove != "" || ap.Spec.AllowDelegate != nil {
		v.unsupported(FeatureApprovalOrg, d, "/spec")
	}
	for i, s := range ap.Spec.Steps {
		sp := fmt.Sprintf("/spec/steps/%d", i)
		for key, set := range map[string]bool{"parallel": len(s.Parallel) > 0, "join": s.Join != "", "cc": len(s.CC) > 0, "ccOn": s.CCOn != "",
			"editableFields": len(s.EditableFields) > 0, "approverRequired": len(s.ApproverRequired) > 0} {
			if set {
				v.unsupported(FeatureApprovalOrg, d, sp+"/"+key)
			}
		}
		for j, as := range s.Assignees {
			p := fmt.Sprintf("%s/assignees/%d/", sp, j)
			for key, set := range map[string]bool{"managerChain": as.ManagerChain != nil, "leaderChain": as.LeaderChain != nil,
				"departmentLeader": as.DepartmentLeader != nil, "position": as.Position != nil, "roleInDepartment": as.RoleInDepartment != nil} {
				if set {
					v.unsupported(FeatureApprovalOrg, d, p+key)
				}
			}
		}
	}
}
