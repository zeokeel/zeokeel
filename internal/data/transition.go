package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

// 状态机流转（第 5.5.7 节、第 7.5 节第 8 步、第 8.7 节、第 11.5.2 节）。

// transitionProps 返回 transitions[].input 的属性与必填项。
func transitionProps(t *model.Transition) (obj, []string) {
	if len(t.Input) == 0 {
		return obj{}, nil
	}
	var in struct {
		Properties obj      `json:"properties"`
		Required   []string `json:"required"`
	}
	if err := json.Unmarshal(t.Input, &in); err != nil || in.Properties == nil {
		return obj{}, in.Required
	}
	return in.Properties, in.Required
}

// updateProps 返回对象 update inputSchema 中的字段属性。
func updateProps(o *model.Object) obj {
	var in struct {
		Properties obj `json:"properties"`
	}
	_ = json.Unmarshal(o.UpdateInput, &in)
	if in.Properties == nil {
		return obj{}
	}
	return in.Properties
}

// transitionInputSchema 按第 10.4.3 节生成流转能力的 inputSchema：
// {id, row_version, ...requiredFields, ...transition.input 的属性, comment?}；别名期旧名作为 deprecated 属性。
func transitionInputSchema(o *model.Object, t *model.Transition) json.RawMessage {
	props := obj{"id": idSchema(), "row_version": rowVersionSchema()}
	up := updateProps(o)
	for _, n := range t.RequiredFields {
		if p, ok := up[n]; ok {
			props[n] = p
		} else {
			props[n] = obj{}
		}
	}
	var olds []string
	for old, cur := range o.Aliases {
		if slices.Contains(t.RequiredFields, cur) {
			olds = append(olds, old)
		}
	}
	sort.Strings(olds)
	for _, old := range olds {
		cur := o.Aliases[old]
		p := obj{}
		if src, ok := props[cur].(map[string]any); ok {
			for k, v := range src {
				p[k] = v
			}
		}
		p["deprecated"] = true
		p["description"] = "已更名为 " + cur
		props[old] = p
	}
	in, req := transitionProps(t)
	for k, v := range in {
		if _, dup := props[k]; !dup {
			props[k] = v
		}
	}
	props["comment"] = obj{"type": "string", "maxLength": 2000, "title": "说明", "description": "可选：本次流转的说明"}
	return simpleInput(props, append([]string{"id", "row_version"}, req...)...)
}

// transitionReq 是流转调用的参数：记录字段（requiredFields）、流转 input 与 comment。
type transitionReq struct {
	id         uuid.UUID
	rowVersion int64
	fields     map[string]any
	input      map[string]any
	comment    string
	// args 是除 id、row_version 外的全部参数（冻结到审批实例中，审批通过后原样重放）。
	args map[string]any
}

func splitTransitionArgs(o *model.Object, t *model.Transition, args map[string]any) (*transitionReq, error) {
	r := &transitionReq{fields: map[string]any{}, input: map[string]any{}, args: map[string]any{}}
	in, _ := transitionProps(t)
	for k, v := range args {
		name := k
		if cur, ok := o.Aliases[k]; ok {
			name = cur
		}
		switch {
		case slices.Contains(t.RequiredFields, name):
			if _, dup := r.fields[name]; !dup || name == k {
				r.fields[name] = v
				r.args[name] = v // 冻结归一化后的参数
			}
			continue
		case k == "comment":
			s, ok := v.(string)
			if !ok {
				return nil, contract.Errorf(contract.CodeInvalidInput, "comment 必须是字符串")
			}
			r.comment = s
			r.args[k] = v
		case in[k] != nil:
			r.args[k] = v
			r.input[k] = v
		default:
			return nil, contract.Errorf(contract.CodeInvalidInput, "流转 %s 不接受参数 %s", t.Name, k)
		}
	}
	return r, nil
}

func parseTransitionReq(o *model.Object, t *model.Transition, call *contract.Call) (*transitionReq, error) {
	wr, err := parseWriteReq(call, true)
	if err != nil {
		return nil, err
	}
	r, err := splitTransitionArgs(o, t, wr.values)
	if err != nil {
		return nil, err
	}
	r.id, r.rowVersion = wr.id, wr.rowVersion
	return r, nil
}

func (s *Service) handleTransition(app *model.App, o *model.Object, t *model.Transition) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		req, err := parseTransitionReq(o, t, call)
		if err != nil {
			return nil, err
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			tr := w.o.Transition(t.Name)
			if tr == nil {
				return nil, contract.Errorf(contract.CodeNotFound, "流转 %s 已不存在", t.Name)
			}
			return s.opTransition(ctx, w, tr, req.id, &req.rowVersion, req, false)
		})
	}
}

// loadSystem 在系统上下文中加载记录（审批通过后的执行跳过第 3 步，第 7.5 节）。
func (s *Service) loadSystem(ctx context.Context, w *wctx, id uuid.UUID) (*loaded, error) {
	var raw []byte
	err := w.tx.QueryRow(ctx, "SELECT to_jsonb(t) FROM "+query.Ident(w.app.Schema(), w.o.Name)+" t WHERE t.id = $1 AND t.deleted_at IS NULL FOR UPDATE", id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, contract.Errorf(contract.CodeNotFound, "记录不存在或已删除")
	}
	if err != nil {
		return nil, fmt.Errorf("加载记录: %w", err)
	}
	rec, err := query.RecordJSON(w.o, raw)
	if err != nil {
		return nil, err
	}
	if err := s.loadLinks(ctx, w.tx, w.app, w.o, id, rec); err != nil {
		return nil, err
	}
	w.ids = append(w.ids, id)
	return &loaded{rec: rec}, nil
}

// hasRole 实现流转 roles（第 8.7 节）：省略时不限制；只有应用负责人豁免（业务管理员不豁免，第 8.3.1 节）。
func hasRole(subj *model.Subject, roles []string) bool {
	if len(roles) == 0 || subj.Admin {
		return true
	}
	for _, r := range roles {
		if slices.Contains(subj.RoleNames, r) {
			return true
		}
	}
	return false
}

// opTransition 执行流转。approved 为 true 时是审批通过后的执行：跳过第 3–6 步、不再创建审批。
func (s *Service) opTransition(ctx context.Context, w *wctx, t *model.Transition, id uuid.UUID, rv *int64, req *transitionReq, approved bool) (*mutationOut, error) {
	sm := w.o.StateMachine
	var l *loaded
	var err error
	if approved {
		if l, err = s.loadSystem(ctx, w, id); err != nil {
			return nil, err
		}
	} else {
		if l, err = s.load(ctx, w, id, t.Name, false); err != nil {
			return nil, err
		}
		if !hasRole(w.subj, t.Roles) {
			return nil, contract.Errorf(contract.CodeForbidden, "只有角色 %s 可以执行%s", strings.Join(t.Roles, "、"), title(t))
		}
		if rv != nil {
			if err := checkVersion(l, *rv); err != nil {
				return nil, err
			}
		}
		if err := checkFields(w.o, req.fields, writable(w.o, l.allowed), false); err != nil {
			return nil, err
		}
		if err := s.requireLinker(w.o, req.fields); err != nil {
			return nil, err
		}
		if err := s.checkLock(ctx, w, id); err != nil {
			return nil, err
		}
	}
	// 第 7 步
	normalizeLinks(w.o, req.fields)
	rec := copyRec(l.rec)
	for k, v := range req.fields {
		rec[k] = v
	}
	// 第 8 步：起始状态、input、guard、requiredFields
	from, _ := l.rec[sm.Field].(string)
	if !t.AllowsFrom(from) {
		return nil, contract.Errorf(contract.CodeRuleViolated, "当前状态 %s 不能执行%s", from, title(t))
	}
	if err := s.validateInput(t, req.input); err != nil {
		return nil, err
	}
	if t.Guard != "" {
		ok, err := s.condition(ctx, w, t.Guard, rec, req.input)
		if err != nil || !ok {
			msg := t.GuardMessage
			if msg == "" {
				msg = "不满足" + title(t) + "的条件"
			}
			return nil, contract.Errorf(contract.CodeRuleViolated, "%s", msg)
		}
	}
	var missing []contract.FieldError
	for _, n := range t.RequiredFields {
		if calc.IsEmpty(rec[n]) {
			missing = append(missing, contract.FieldError{Field: n, Reason: "FieldValueRequired", Message: "执行" + title(t) + "前必须填写 " + n})
		}
	}
	if len(missing) > 0 {
		e := contract.Errorf(contract.CodeValidationFailed, "%s", missing[0].Message)
		e.FieldErrors = missing
		return nil, e
	}
	needApproval := false
	if !approved && t.Approval != "" {
		needApproval = true
		if t.ApprovalWhen != "" {
			ok, err := s.condition(ctx, w, t.ApprovalWhen, rec, req.input)
			needApproval = err != nil || ok // 求值出错视为需要审批（第 5.5.7 节）
		}
	}
	rec[sm.Field] = t.To
	warns, err := s.compute(ctx, w, rec, l.rec, false)
	if err != nil {
		return nil, err
	}
	if needApproval {
		if s.d.Approvals == nil {
			e := contract.Errorf(contract.CodeUnavailable, "审批服务不可用")
			e.Retryable = true
			return nil, e
		}
		inst, err := s.d.Approvals.StartTransition(ctx, w.tx, &TransitionApproval{App: w.app, Object: w.o, RecordID: id, Transition: t,
			Input: req.args, Initiator: w.actor, Record: maskEncrypted(w.o, l.rec)}) // 快照持久化，加密字段为 "***"
		if err != nil {
			return nil, err
		}
		rowVersion, _ := l.rec["row_version"].(int64)
		return &mutationOut{ID: id.String(), RowVersion: rowVersion, Status: "pending_approval", ApprovalInstanceID: inst.String()}, nil
	}
	old, cur, err := s.update(ctx, w, w.o, id, rec, changedColumns(w.o, l.rec, rec), "", w.actor, true)
	if err != nil {
		return nil, err
	}
	if err := s.writeLinks(ctx, w, w.o, id, l.rec, rec, func(k string) bool { _, ok := req.fields[k]; return ok }); err != nil {
		return nil, err
	}
	carryLinks(w.o, l.rec, old)
	carryLinks(w.o, rec, cur)
	// 第 13a 步：过账与转换冲回（第 7.14 节，ADR-065、066），与状态变更同一事务；审批通过后的执行同样经过这里。
	if err := s.runPostings(ctx, w, w.o, t, cur); err != nil {
		return nil, err
	}
	data := map[string]any{"transition": t.Name, "from": from, "to": t.To, "input": req.input}
	if req.comment != "" {
		data["comment"] = req.comment
	}
	if err := s.afterWrite(ctx, w, w.o, evt{action: "transition", event: "transitioned", id: id, old: old, cur: cur, actor: w.actor,
		transition: t.Name, data: data}); err != nil {
		return nil, err
	}
	rowVersion, _ := cur["row_version"].(int64)
	return &mutationOut{ID: id.String(), RowVersion: rowVersion, Warnings: warns}, nil
}

func title(t *model.Transition) string {
	if t.Title != "" {
		return "「" + t.Title + "」"
	}
	return "流转 " + t.Name
}

// condition 求值 guard / approval.when：self 为记录，input 为流转参数（第 5.5.7 节）；
// 可用跨对象变量 ref / parent / children（ADR-062，按 RefDeps / ChildDeps 预取）。
func (s *Service) condition(ctx context.Context, w *wctx, src string, rec, input map[string]any) (bool, error) {
	x, err := s.cross(ctx, w, w.o, rec)
	if err != nil {
		return false, err
	}
	env, err := s.d.Expr.Env(expr.ConditionDecls(calc.Record(w.o), x.Options()...), w.app.Location())
	if err != nil {
		return false, err
	}
	p, err := env.Compile(src, expr.BoolResult)
	if err != nil {
		return false, err
	}
	self, err := w.calc.Self(w.o, rec)
	if err != nil {
		return false, err
	}
	act := expr.Activation{Self: self, User: w.euser, Now: w.now, Input: input, Org: s.d.Org}
	if err := w.calc.Bind(x, &act); err != nil {
		return false, err
	}
	return p.EvalBool(ctx, act)
}

// validateInput 按 transitions[].input 校验流转参数（第 8 步；审批通过后重新校验）。
func (s *Service) validateInput(t *model.Transition, input map[string]any) error {
	if len(t.Input) == 0 {
		return nil
	}
	return s.validateDoc(t, "urn:zeokeel:transition:"+t.ID+":"+t.Name, t.Input, input, "流转参数")
}

// validateDoc 按 JSON Schema raw 校验 doc（编译结果按 key 缓存）；不通过时返回 validation_failed 与逐字段错误。
func (s *Service) validateDoc(key any, url string, raw json.RawMessage, doc any, what string) error {
	sch, err := s.compiled(key, url, raw)
	if err != nil {
		return fmt.Errorf("编译%s的 schema: %w", what, err)
	}
	b, _ := json.Marshal(doc)
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return contract.Wrap(contract.CodeInvalidInput, err, what+"不是合法 JSON")
	}
	if err := sch.Validate(v); err != nil {
		e := contract.Wrap(contract.CodeValidationFailed, err, what+"不符合要求："+err.Error())
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			for _, c := range leafErrors(ve) {
				field := strings.Join(c.InstanceLocation, ".")
				e.FieldErrors = append(e.FieldErrors, contract.FieldError{Field: field, Reason: "FieldValueInvalid", Message: c.Error()})
			}
		}
		return e
	}
	return nil
}

func leafErrors(ve *jsonschema.ValidationError) []*jsonschema.ValidationError {
	if len(ve.Causes) == 0 {
		return []*jsonschema.ValidationError{ve}
	}
	var out []*jsonschema.ValidationError
	for _, c := range ve.Causes {
		out = append(out, leafErrors(c)...)
	}
	return out
}

func (s *Service) compiled(key any, url string, raw json.RawMessage) (*jsonschema.Schema, error) {
	if v, ok := s.schemas.Load(key); ok {
		return v.(*jsonschema.Schema), nil
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	c := jsonfmt.NewCompiler() // Draft 2020-12、format 断言、平台 time 格式（第 5.5.2 节）
	if err := c.AddResource(url, doc); err != nil {
		return nil, err
	}
	sch, err := c.Compile(url)
	if err != nil {
		return nil, err
	}
	s.schemas.Store(key, sch)
	return sch, nil
}

// ApprovedTransition 是审批通过后要执行的流转（第 11.5.2 节第 4 条）；字段与 workflow.ApprovedTransition 对应，
// App 为快照（cmd/zeokeel 的适配器按应用 key 取当前快照）。
type ApprovedTransition struct {
	App                *model.App
	ObjectID           string
	RecordID           uuid.UUID
	Transition         string
	Input              json.RawMessage // 冻结的流转参数（TransitionApproval.Input：除 id、row_version 外的全部参数）
	Initiator          uuid.UUID
	ApprovalInstanceID uuid.UUID
	// Claim 在执行事务中、写入业务数据之前调用；返回 false 时直接提交并返回 nil。
	Claim func(ctx context.Context, tx pgx.Tx) (bool, error)
}

// RunApprovedTransition 以系统上下文执行审批通过的流转（实现 workflow.ApprovedTransitionRunner，第 7.5 节）：
// 执行第 1、2 步（不做幂等占位），跳过第 3–6 步，第 8 步重新求值 guard、requiredFields 与 input 校验，不再创建审批；
// updated_by 与历史操作人为发起人，审计记录 system 与审批实例 ID。返回的 contract 错误码区分暂时性与永久性错误。
func (s *Service) RunApprovedTransition(ctx context.Context, at ApprovedTransition) error {
	app := at.App
	o := app.ObjectByID(at.ObjectID)
	if o == nil || o.Transition(at.Transition) == nil {
		return contract.Errorf(contract.CodeNotFound, "流转 %s 已不存在", at.Transition)
	}
	var args map[string]any
	d := json.NewDecoder(bytes.NewReader(orEmpty(at.Input)))
	d.UseNumber()
	if err := d.Decode(&args); err != nil {
		return contract.Wrap(contract.CodeInvalidInput, err, "冻结的流转参数不是合法 JSON")
	}
	if args == nil {
		args = map[string]any{}
	}
	call := &contract.Call{CapabilityID: app.Key + "." + o.Name + "." + at.Transition, Args: orEmpty(at.Input),
		Principal: &contract.Principal{UserID: contract.SystemUserID, ClientID: "system", Channel: contract.ChannelWorkflow},
		RequestID: "approval:" + at.ApprovalInstanceID.String()}
	sys := &sysRun{initiator: at.Initiator, instanceID: at.ApprovalInstanceID, claim: at.Claim}
	_, err := s.writeWith(ctx, app, o, call, sys, func(ctx context.Context, w *wctx) (any, error) {
		t := w.o.Transition(at.Transition)
		if t == nil {
			return nil, contract.Errorf(contract.CodeNotFound, "流转 %s 已不存在", at.Transition)
		}
		req, err := splitTransitionArgs(w.o, t, args)
		if err != nil {
			return nil, err
		}
		return s.opTransition(ctx, w, t, at.RecordID, nil, req, true)
	})
	return err
}
