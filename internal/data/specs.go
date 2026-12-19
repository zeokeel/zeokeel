package data

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

type handler = func(ctx context.Context, call *contract.Call) (*contract.Result, error)

// AppCapabilities 返回应用快照中全部对象生成的能力（第 10.4.1 节）与应用级的评论能力（第 10.4.2 节）。
func (s *Service) AppCapabilities(app *model.App) ([]contract.CapabilitySpec, error) {
	var out []contract.CapabilitySpec
	for _, o := range app.Objects {
		specs, err := s.ObjectCapabilities(app, o)
		if err != nil {
			return nil, err
		}
		out = append(out, specs...)
	}
	out = append(out, s.commentCapabilities(app)...)
	return out, nil
}

// ObjectCapabilities 返回对象 o 生成的能力：query、get、aggregate、create、update、assign、delete、restore
// （capabilities.disabled 中列出的不生成；query、get 不能禁用）。handler 绑定 app 快照。
func (s *Service) ObjectCapabilities(app *model.App, o *model.Object) ([]contract.CapabilitySpec, error) {
	var out []contract.CapabilitySpec
	add := func(verb contract.Verb, kind contract.Kind, title, desc string, in, outSchema json.RawMessage, h handler, ex ...contract.Example) {
		if verb != contract.VerbQuery && verb != contract.VerbGet && o.Disables(string(verb)) {
			return
		}
		sp := contract.CapabilitySpec{
			ID: app.Key + "." + o.Name + "." + string(verb), Scope: contract.ScopeApp, App: app.Key,
			Kind: kind, Verb: verb, Title: title, Description: desc,
			Input: in, Output: outSchema, Examples: ex, Confirm: contract.ConfirmNone, Source: contract.SourceDSL,
			Handler: h,
		}
		if d := o.Descriptions[string(verb)]; d != "" {
			sp.Description = d
		}
		applyPolicy(&sp, app, o)
		out = append(out, sp)
	}
	name := o.Title
	if name == "" {
		name = o.Name
	}
	exID := exampleRecordID(o)
	add(contract.VerbQuery, contract.KindQuery, "查询"+name,
		fmt.Sprintf("按条件分页查询%s（对象 %s）。filter 支持 and/or/not 组合与 eq、in、contains、relative_date 等操作符；用 nextCursor 翻页；不返回总数，计数用 aggregate。", name, o.Name),
		queryInputSchema(app, o), queryOutputSchema(o), s.handleQuery(app, o), queryExamples(o)...)
	add(contract.VerbGet, contract.KindQuery, "读取"+name, fmt.Sprintf("按 ID 读取一条%s的全部可读字段（长文本不截断）。", name),
		getInputSchema(app, o), mustJSON(recordWithChildren(o)), s.handleGet(app, o),
		contract.Example{Title: "按 ID 读取", Input: json.RawMessage(`{"id":"` + exID + `"}`)})
	add(contract.VerbAggregate, contract.KindQuery, "统计"+name,
		fmt.Sprintf("对%s分组统计：count、count_distinct、sum、avg、min、max；可按枚举、人员、部门、关联、布尔字段及日期截断分组。", name),
		aggregateInputSchema(app, o), aggregateOutputSchema(), s.handleAggregate(app, o),
		contract.Example{Title: "计数", Input: json.RawMessage(`{"metrics":[{"fn":"count","as":"n"}]}`)})
	add(contract.VerbCreate, contract.KindMutation, "新建"+name, fmt.Sprintf("新建一条%s，返回记录 ID 与 row_version。", name),
		compositeInputSchema(app, o, o.CreateInput, false), mutationOutputSchema(), s.handleCreate(app, o), createExample(o))
	add(contract.VerbUpdate, contract.KindMutation, "修改"+name,
		fmt.Sprintf("修改一条%s：传 id 与读取时得到的 row_version，只需给出要修改的字段。", name),
		compositeInputSchema(app, o, o.UpdateInput, true), mutationOutputSchema(), s.handleUpdate(app, o), updateExample(o))
	if sm := o.StateMachine; sm != nil {
		for _, t := range sm.Transitions {
			tt := t.Title
			if tt == "" {
				tt = t.Name
			}
			sp := contract.CapabilitySpec{
				ID: app.Key + "." + o.Name + "." + t.Name, Scope: contract.ScopeApp, App: app.Key,
				Kind: contract.KindMutation, Verb: contract.VerbTransition, Title: tt,
				Description: fmt.Sprintf("对%s执行流转「%s」：状态 %s → %s。传 id 与 row_version。", name, tt, strings.Join(t.From, "/"), t.To),
				Input:       transitionInputSchema(o, t), Output: mutationOutputSchema(),
				Examples: []contract.Example{transitionExample(o, t)}, Confirm: contract.ConfirmNone, Source: contract.SourceDSL,
				Handler: s.handleTransition(app, o, t),
			}
			if d := o.Descriptions[t.Name]; d != "" {
				sp.Description = d
			}
			applyPolicy(&sp, app, o)
			out = append(out, sp)
		}
	}
	for _, cv := range o.Conversions { // 单据转换（ADR-066）
		out = append(out, s.conversionSpec(app, o, cv))
	}
	add(contract.VerbAssign, contract.KindMutation, "转移"+name+"负责人", fmt.Sprintf("修改%s的负责人（owner_id）：转移负责人或从公海领取。", name),
		assignInputSchema(), mutationOutputSchema(), s.handleAssign(app, o),
		contract.Example{Title: "转给指定用户", Input: json.RawMessage(`{"id":"` + exID + `","row_version":1,"owner_id":"` + exampleUserID + `"}`)})
	add(contract.VerbDelete, contract.KindMutation, "删除"+name, fmt.Sprintf("删除一条%s（软删除，可在保留期内恢复）。", name),
		deleteInputSchema(), mutationOutputSchema(), s.handleDelete(app, o),
		contract.Example{Title: "删除", Input: json.RawMessage(`{"id":"` + exID + `","row_version":1}`)})
	add(contract.VerbRestore, contract.KindMutation, "恢复"+name, fmt.Sprintf("恢复一条已删除的%s。", name),
		restoreInputSchema(), mutationOutputSchema(), s.handleRestore(app, o),
		contract.Example{Title: "恢复", Input: json.RawMessage(`{"id":"` + exID + `"}`)})
	if o.History {
		add(contract.VerbHistory, contract.KindQuery, name+"变更历史", fmt.Sprintf("按时间倒序读取一条%s的字段级变更历史（只含可读字段）。", name),
			historyInputSchema(), historyOutputSchema(), s.handleHistory(app, o),
			contract.Example{Title: "读取历史", Input: json.RawMessage(`{"id":"` + exID + `"}`)})
	}
	add(contract.VerbShare, contract.KindMutation, "共享"+name, fmt.Sprintf("把一条%s共享给用户、用户组或部门（read 只读，edit 可修改）。", name),
		shareInputSchema(), mutationOutputSchema(), s.handleShare(app, o),
		contract.Example{Title: "共享给用户", Input: json.RawMessage(`{"id":"` + exID + `","subject_type":"user","subject_id":"` + exampleUserID + `","level":"read"}`)})
	add(contract.VerbUnshare, contract.KindMutation, "取消共享"+name, fmt.Sprintf("取消一条%s对某个用户、用户组或部门的共享。", name),
		unshareInputSchema(), mutationOutputSchema(), s.handleUnshare(app, o),
		contract.Example{Title: "取消共享", Input: json.RawMessage(`{"id":"` + exID + `","subject_type":"user","subject_id":"` + exampleUserID + `"}`)})
	add(contract.VerbShares, contract.KindQuery, name+"的共享列表", fmt.Sprintf("列出一条%s的全部共享。", name),
		sharesInputSchema(), sharesOutputSchema(), s.handleShares(app, o),
		contract.Example{Title: "共享列表", Input: json.RawMessage(`{"id":"` + exID + `"}`)})
	// 没有可批量修改的字段（全部只读、计算或只有状态机字段）时不生成 bulk_update：values 至少要一个字段（ADR-468）
	if vals := bulkValuesExample(o); vals != `{}` {
		add(contract.VerbBulkUpdate, contract.KindJob, "批量修改"+name, fmt.Sprintf("按 ids 或 filter 批量修改%s的字段（后台任务，最多 10000 条；返回 jobId）。", name),
			bulkInputSchema(o, contract.VerbBulkUpdate), jobOutputSchema(), s.handleBulk(app, o, contract.VerbBulkUpdate),
			contract.Example{Title: "批量修改", Input: json.RawMessage(`{"ids":["` + exID + `"],"values":` + vals + `}`)})
	}
	if o.StateMachine != nil && len(o.StateMachine.Transitions) > 0 {
		add(contract.VerbBulkTransition, contract.KindJob, "批量流转"+name, fmt.Sprintf("按 ids 或 filter 批量执行%s的状态流转（后台任务，最多 10000 条；返回 jobId）。", name),
			bulkInputSchema(o, contract.VerbBulkTransition), jobOutputSchema(), s.handleBulk(app, o, contract.VerbBulkTransition),
			contract.Example{Title: "批量流转", Input: json.RawMessage(`{"ids":["` + exID + `"],"transition":"` + o.StateMachine.Transitions[0].Name + `"}`)})
	}
	add(contract.VerbBulkDelete, contract.KindJob, "批量删除"+name, fmt.Sprintf("按 ids 或 filter 批量删除%s（后台任务，最多 10000 条；返回 jobId）。", name),
		bulkInputSchema(o, contract.VerbBulkDelete), jobOutputSchema(), s.handleBulk(app, o, contract.VerbBulkDelete),
		contract.Example{Title: "批量删除", Input: json.RawMessage(`{"ids":["` + exID + `"]}`)})
	add(contract.VerbImport, contract.KindJob, "导入"+name, fmt.Sprintf("从已上传的 CSV / XLSX 导入%s：先 precheck 逐行校验（不写入），确认后 execute（后台任务）。", name),
		importInputSchema(o), jobOutputSchema(), s.handleImport(app, o),
		contract.Example{Title: "预检导入", Input: json.RawMessage(`{"file_id":"` + exampleFileID + `"}`)})
	add(contract.VerbExport, contract.KindJob, "导出"+name, fmt.Sprintf("按查询条件导出%s为 CSV / XLSX（后台任务，受每日导出额度限制；完成后可下载文件）。", name),
		exportInputSchema(o), jobOutputSchema(), s.handleExport(app, o),
		contract.Example{Title: "导出为 Excel", Input: json.RawMessage(`{"format":"xlsx"}`)})
	if verb, title, desc, in, outSchema, h, ok := s.printSpec(app, o); ok { // 有打印模板时（print.go，ADR-087）
		add(verb, contract.KindQuery, title, desc, in, outSchema, h, printExamples(app, o)...)
	}
	return out, nil
}

// bulkValuesExample 构造批量修改示例的 values：依次尝试可写的文本 / 枚举字段、其他非引用字段、引用字段，
// 取第一个示例通过属性 Schema 的字段（规则同 fieldExample）。没有任何可用字段时返回 {}（此时不生成 bulk_update）。
func bulkValuesExample(o *model.Object) string {
	props := updateProps(o)
	rank := func(f *model.Field) int {
		switch {
		case f.Type == model.TypeText || f.Type == model.TypeLongtext || f.Type == model.TypeEnum:
			return 0
		case !bulkExampleRefType(f.Type):
			return 1
		}
		return 2
	}
	for r := range 3 {
		for _, f := range o.Fields {
			p, inProps := props[f.Name]
			if !inProps || f.System || f.Computed() || f.ReadOnly || (o.StateMachine != nil && o.StateMachine.Field == f.Name) || rank(f) != r {
				continue
			}
			if v, ok := fieldExample(f, p); ok {
				return string(mustJSON(map[string]any{f.Name: v}))
			}
		}
	}
	return `{}`
}

// bulkExampleRefType 报告字段是否引用其他记录或文件（批量修改示例里最后才选）。
func bulkExampleRefType(t model.LogicalType) bool {
	switch t {
	case model.TypeUser, model.TypeDepartment, model.TypeRef, model.TypeFile, model.TypeID:
		return true
	}
	return false
}

// exampleFileID 是导入示例中的文件 ID。
const exampleFileID = "01900000-0000-7000-8000-00000000f11e"

// 示例中使用的固定 ID（契约测试预先写入该记录）。
const (
	exampleID     = "01900000-0000-7000-8000-00000000e001"
	exampleUserID = "01900000-0000-7000-8000-00000000e0aa"
)

// ExampleRecordID 是示例中使用的记录 ID（供契约测试预置数据）。
const ExampleRecordID = exampleID

// ExampleUserID 是 assign 示例中的新负责人。
const ExampleUserID = exampleUserID

func exampleValue(f *model.Field) any {
	switch f.Type {
	case model.TypeEnum:
		if len(f.Enum) > 0 {
			return f.Enum[0]
		}
	case model.TypeDecimal, model.TypeMoney:
		return "100.00"
	case model.TypeInteger:
		return 1
	case model.TypePercent:
		return 0.5
	case model.TypeBoolean:
		return true
	case model.TypeDate:
		return "2026-12-10"
	case model.TypeDatetime:
		return "2026-12-10T08:00:00Z"
	case model.TypeTime:
		return "08:00:00"
	case model.TypeEmail:
		return "a@example.com"
	case model.TypeURL:
		return "https://example.com"
	case model.TypeRef, model.TypeUser, model.TypeDepartment, model.TypeFile:
		return exampleUUID
	case model.TypeMultiref, model.TypeMultiuser, model.TypeMultifile:
		return []any{exampleUUID}
	case model.TypeMultienum:
		if len(f.Enum) > 0 {
			return []any{f.Enum[0]}
		}
	case model.TypeJSON:
		return map[string]any{}
	}
	return "示例"
}

// exampleUUID 是示例中引用类字段使用的固定 ID（示例只用于说明与契约测试中的 Schema 校验）。
const exampleUUID = "0193e6a0-0000-7000-8000-000000000001"

// createExample 用必填字段（文本、枚举等简单类型）构造示例；可选字段不出现。
func createExample(o *model.Object) contract.Example {
	in := map[string]any{}
	props := createProps(o)
	for _, n := range createRequired(o) {
		f := o.Field(n)
		if f == nil || !writableInput(o, f) {
			continue
		}
		if v, ok := fieldExample(f, props[n]); ok {
			in[n] = v
		}
	}
	return contract.Example{Title: "新建", Input: mustJSON(in)}
}

// updateExample 用第一个示例通过属性 Schema 的可写文本字段构造 "修改一个字段" 的示例；都不行时只含 id 与 row_version。
func updateExample(o *model.Object) contract.Example {
	in := map[string]any{"id": exampleID, "row_version": 1}
	props := updateProps(o)
	for _, f := range o.Fields {
		if !writableInput(o, f) || f.Type != model.TypeText {
			continue
		}
		p, _ := props[f.Name].(obj)
		if _, has, _ := schemaExample(p); has {
			if v, ok := fieldExample(f, p); ok {
				in[f.Name] = v
				break
			}
			continue
		}
		if v, ok := firstValid(p, func() (any, bool) { return "示例（已修改）", true }, func() (any, bool) { return schemaValue(p) }); ok {
			in[f.Name] = v
			break
		}
	}
	return contract.Example{Title: "修改一个字段", Input: mustJSON(in)}
}

// createRequired 返回 create 的必填字段：取自 create inputSchema 的 required（有默认值的字段在 create 中不必填，
// 第 10.4.3 节）；没有 inputSchema 时按对象必填字段去掉有默认值的。
func createRequired(o *model.Object) []string {
	if len(o.CreateInput) > 0 {
		var in struct {
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(o.CreateInput, &in); err == nil {
			return in.Required
		}
	}
	var out []string
	for _, n := range o.Required {
		if f := o.Field(n); f != nil && f.Default == nil {
			out = append(out, n)
		}
	}
	return out
}

// createProps 返回对象 create inputSchema 中的字段属性。
func createProps(o *model.Object) obj {
	var in struct {
		Properties obj `json:"properties"`
	}
	_ = json.Unmarshal(o.CreateInput, &in)
	if in.Properties == nil {
		return obj{}
	}
	return in.Properties
}

// fieldExample 返回字段 f 的示例值，p 为该字段在 inputSchema 中的属性（可为 nil）。示例必须通过 inputSchema
// （第 10.1.1 节）：属性给出 examples 或 pattern 时按 schemaExample 取值（pattern 无法生成时返回 false，
// 必填字段的这种情况已在 DSL 校验第 5 步报错）；否则先按逻辑类型取固定值，不满足属性 Schema（minLength、
// multipleOf、minItems 等）时改按属性 Schema 生成（schemaValue），仍不满足时返回 false（ADR-468）。
func fieldExample(f *model.Field, p any) (any, bool) {
	m, _ := p.(obj)
	if v, has, ok := schemaExample(m); has {
		if ok && !propValid(m, v) {
			return nil, false
		}
		return v, ok
	}
	return firstValid(m, func() (any, bool) {
		v := exampleValue(f)
		// DSL 中 `type: number` 的 decimal / money 字段，inputSchema 为 number（第 5 章逻辑类型推断），示例给数值
		if (f.Type == model.TypeDecimal || f.Type == model.TypeMoney) && m["type"] == "number" {
			v = 100.0
		}
		if _, isNum := v.(float64); isNum || f.Type == model.TypeInteger || f.Type == model.TypePercent {
			v = clampExample(v, m, f.Type == model.TypeInteger)
		}
		return v, true
	}, func() (any, bool) {
		if len(m) == 0 {
			return nil, false
		}
		return schemaValue(m)
	})
}

// clampExample 把数值示例放进属性 Schema 的 minimum / exclusiveMinimum / maximum / exclusiveMaximum 范围内
// （例如年度 2000–2100），使示例通过 inputSchema。integer 时结果取整。
func clampExample(v any, m obj, integer bool) any {
	x, ok := v.(float64)
	if i, isInt := v.(int); isInt {
		x, ok = float64(i), true
	}
	if !ok {
		return v
	}
	step := 0.01
	if integer {
		step = 1
	}
	if lo, has := m["minimum"].(float64); has && x < lo {
		x = lo
	}
	if lo, has := m["exclusiveMinimum"].(float64); has && x <= lo {
		x = lo + step
	}
	if hi, has := m["maximum"].(float64); has && x > hi {
		x = hi
	}
	if hi, has := m["exclusiveMaximum"].(float64); has && x >= hi {
		x = hi - step
	}
	if integer {
		return int(math.Ceil(x))
	}
	return x
}

// schemaExample 从属性 Schema 取示例：有 examples 时取第一个（has = ok = true）；有 pattern 时按 pattern
// 确定地生成（满足 minLength / maxLength，失败时 ok = false）；两者都没有时 has = false。
func schemaExample(p obj) (v any, has, ok bool) {
	if ex, _ := p["examples"].([]any); len(ex) > 0 {
		return ex[0], true, true
	}
	pat, _ := p["pattern"].(string)
	if pat == "" {
		return nil, false, false
	}
	num := func(k string) int { f, _ := p[k].(float64); return int(f) }
	s, ok := jsonfmt.PatternExample(pat, num("minLength"), num("maxLength"))
	return s, true, ok
}

// applyPolicy 设置风险、注解、scope、层级（第 10.1.2、10.1.3、10.4.1、8.2 节）。
func applyPolicy(sp *contract.CapabilitySpec, app *model.App, o *model.Object) {
	objTier := o.Tier
	if objTier == "" {
		objTier = contract.TierExtended
	}
	sp.Risk = contract.RiskLow
	if sp.Kind == contract.KindQuery {
		sp.Annotations = contract.Annotations{ReadOnly: true, Idempotent: true}
		sp.Scopes = []string{"app:" + app.Key + ":read"}
		sp.RateClass, sp.Audit, sp.Tier = contract.RateRead, contract.AuditReadAsync, contract.TierCore
		if sp.Verb == contract.VerbHistory || sp.Verb == contract.VerbShares {
			sp.Tier = contract.TierExtended
		}
	} else {
		sp.Scopes = []string{"app:" + app.Key + ":write"}
		sp.RateClass, sp.Audit, sp.Idempotent = contract.RateWrite, contract.AuditMutation, true
		sp.Tier = objTier
		switch sp.Verb {
		case contract.VerbCreate:
		case contract.VerbUpdate, contract.VerbAssign, contract.VerbTransition, contract.VerbDelete, contract.VerbShare, contract.VerbUnshare:
			sp.Annotations.Destructive = true
		case contract.VerbRestore:
			sp.Annotations.Idempotent = true
		}
		switch sp.Verb {
		case contract.VerbAssign, contract.VerbDelete, contract.VerbRestore, contract.VerbShare, contract.VerbUnshare:
			sp.Tier = contract.TierExtended
		}
		switch sp.Verb {
		case contract.VerbDelete, contract.VerbRestore, contract.VerbShare, contract.VerbUnshare:
			sp.Risk = contract.RiskMedium
		}
		// 批量与导入导出：后台任务，风险高（第 7.11 节、第 10.1.2 节）。批量操作默认人工确认；导入（界面自带预检与确认两步）
		// 与导出（只读）不强制确认，MCP 通道按第 10.6.2 节第 3 条（Risk ≥ high）仍需确认（ADR-054）。
		if sp.Kind == contract.KindJob {
			sp.Risk, sp.Confirm, sp.Tier = contract.RiskHigh, contract.ConfirmHuman, contract.TierExtended
			if sp.Verb == contract.VerbImport || sp.Verb == contract.VerbExport {
				sp.Confirm = contract.ConfirmNone
			}
			sp.Annotations.Destructive = sp.Verb != contract.VerbExport
		}
	}
	if objTier == contract.TierHidden {
		sp.Tier = contract.TierHidden
	}
	sp.Expose = contract.Exposure{MCP: sp.Tier != contract.TierHidden, UI: true}
}

// transitionExample 构造流转示例：requiredFields 与 input 的必填参数取示例值（规则同 fieldExample；input 参数按属性 Schema 生成）。
func transitionExample(o *model.Object, t *model.Transition) contract.Example {
	in := map[string]any{"id": exampleID, "row_version": 1}
	up := updateProps(o)
	for _, n := range t.RequiredFields {
		if f := o.Field(n); f != nil {
			if v, ok := fieldExample(f, up[n]); ok {
				in[n] = v
			}
		}
	}
	props, req := transitionProps(t)
	for _, n := range req {
		p, _ := props[n].(map[string]any)
		if v, has, ok := schemaExample(p); has {
			if ok {
				in[n] = v
			}
			continue
		}
		if v, ok := firstValid(p, func() (any, bool) { return schemaValue(p) }); ok {
			in[n] = v
		}
	}
	return contract.Example{Title: t.Title, Input: mustJSON(in)}
}
