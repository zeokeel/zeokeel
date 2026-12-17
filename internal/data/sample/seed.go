// Package sample 是测试环境示例数据的规则生成器（规格第 6.20.5 节，v2）：按依赖顺序处理对象，
// 先写入模板 samples/ 中的记录，再按字段类型、约束与字段名启发式生成其余记录，经写入管道（Writer）写入；
// 校验失败时换一组值重试，最多 5 次后跳过。只依赖标准库与 data/model（不新增依赖）。
package sample

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

const (
	// DefaultPerObject 是每个对象默认生成的记录数（第 6.20.5 节）。
	DefaultPerObject = 20
	// MaxPerObject 是 perObject 的上限。
	MaxPerObject = 200
	// MaxErrors 是任务结果中保留的错误条数。
	MaxErrors = 20
	// maxRetries 是单条记录校验失败后换值重试的次数。
	maxRetries = 5
	// poolLimit 是预先读取的已有记录 ID 数（引用字段的候选）。
	poolLimit = 200
)

// Ref 是示例记录中对另一条示例记录的引用（模板中写作 '@<_id>'，第 14.8.1 节）。
type Ref string

// Me 是人员字段的 "$me"（写入者）。
const Me = "$me"

// Record 是一条模板示例记录：ID 为示例 ID（可空），Fields 中相对时间已换算，引用为 Ref。
type Record struct {
	ID     string
	Fields map[string]any
}

// Writer 经写入管道写入测试环境（data.Service.SeedWriter 实现）。
type Writer interface {
	// Create 新建一条记录，返回记录 ID。校验失败返回 contract.Error。
	Create(ctx context.Context, object string, values map[string]any) (uuid.UUID, error)
	// Update 修改记录（回填环形引用）。
	Update(ctx context.Context, object string, id uuid.UUID, values map[string]any) error
	// IDs 返回对象中已有记录的 ID（最多 limit 个），作为引用字段的候选。
	IDs(ctx context.Context, object string, limit int) ([]uuid.UUID, error)
}

// Env 是生成环境。
type Env struct {
	Now time.Time
	// Users 是人员字段的候选：调用者在前，其后为测试环境成员。
	Users []uuid.UUID
	// Departments 是部门字段的候选；为空时不生成部门字段。
	Departments []uuid.UUID
	// Rand 为 nil 时按当前时间取种子。
	Rand *rand.Rand
}

// Options 是 <app>.testenv.seed 的输入（第 6.20.5 节）。
type Options struct {
	Objects        []string `json:"objects,omitempty"`
	PerObject      int      `json:"perObject,omitempty"`
	RunAutomations bool     `json:"runAutomations,omitempty"`
}

// Failure 是一条写入失败。
type Failure struct {
	Object  string `json:"object"`
	Message string `json:"message"`
}

// Result 是任务结果（第 6.20.5 节第 3 条）：{created: {对象: n}, skipped: {对象: n}, errors: [前 20 条]}。
type Result struct {
	Created map[string]int `json:"created"`
	Skipped map[string]int `json:"skipped"`
	Errors  []Failure      `json:"errors"`
}

func (r *Result) fail(object string, err error) {
	if len(r.Errors) < MaxErrors {
		r.Errors = append(r.Errors, Failure{Object: object, Message: err.Error()})
	}
}

// pendingRef 是一个待回填的引用字段：sample 非空时回填这些示例记录，否则随机取目标对象的记录。
type pendingRef struct {
	field, target string
	multi         bool
	sample        []string
}

type deferred struct {
	object string
	id     uuid.UUID
	refs   []pendingRef
}

type seeder struct {
	app       *model.App
	w         Writer
	env       Env
	g         *gen
	res       *Result
	pools     map[string][]string
	pending   map[string]bool
	sampleIDs map[string]string
	deferred  []deferred
	// used 记录 "<对象>.<ref 字段>" 已引用过的目标记录：生成时优先取未用过的目标（分散引用，避免唯一索引冲突）。
	used map[string]map[string]bool
	// uniq 记录 "<对象>.<唯一字段>" 已写入的文本值（model.Object.UniqueKeys）：生成时避开，避免唯一约束冲突。
	uniq map[string]map[string]bool
	// rules 是当前对象的字段间序关系（pairs.go）。
	rules []orderRule
	// later 是当前对象在初始状态下不填写的字段（laterFields）。
	later map[string]bool
}

// Run 为 app 的对象生成示例数据（第 6.20.5 节）：opt.Objects 为空时为全部对象（外部对象除外）。
// 单条记录的校验失败计入 skipped；写入出现非 contract.Error 的错误（连接断开等）时中止并返回该错误与已有结果。
func Run(ctx context.Context, app *model.App, w Writer, samples map[string][]Record, env Env, opt Options) (*Result, error) {
	if env.Rand == nil {
		env.Rand = rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0x5eed))
	}
	if env.Now.IsZero() {
		env.Now = time.Now()
	}
	per := opt.PerObject
	if per <= 0 {
		per = DefaultPerObject
	}
	s := &seeder{app: app, w: w, env: env, g: &gen{r: env.Rand, env: env, app: app},
		res:   &Result{Created: map[string]int{}, Skipped: map[string]int{}, Errors: []Failure{}},
		pools: map[string][]string{}, pending: map[string]bool{}, sampleIDs: map[string]string{},
		used: map[string]map[string]bool{}, uniq: map[string]map[string]bool{}}
	var selected []*model.Object
	if len(opt.Objects) == 0 {
		for _, o := range app.Objects {
			if !o.IsExternal() {
				selected = append(selected, o)
			}
		}
	} else {
		for _, name := range opt.Objects {
			o := app.Object(name)
			if o == nil || o.IsExternal() {
				s.res.fail(name, fmt.Errorf("对象 %s 不存在或不能写入", name))
				continue
			}
			if !slices.Contains(selected, o) {
				selected = append(selected, o)
			}
		}
	}
	// 引用候选：被引用对象与选中对象中的已有记录。
	need := map[string]bool{}
	for _, o := range selected {
		need[o.Name] = true
		s.pending[o.Name] = true
		for _, f := range o.Fields {
			if f.Ref != nil && !f.Ref.CrossApp() && app.Object(f.Ref.Object) != nil {
				need[f.Ref.Object] = true
			}
		}
	}
	for name := range need {
		ids, err := w.IDs(ctx, name, poolLimit)
		if err != nil {
			return s.res, fmt.Errorf("读取 %s 的已有记录: %w", name, err)
		}
		s.pools[name] = uuidStrings(ids)
	}
	for _, o := range order(selected) {
		if err := s.object(ctx, o, samples[o.Name], per); err != nil {
			return s.res, err
		}
	}
	return s.res, s.backfill(ctx)
}

// writable 返回可写入的业务字段：非计算、非只读、非状态字段、非附件、非跨应用引用，且出现在 create inputSchema 中。
func writable(o *model.Object, cons map[string]constraint, hasInput bool) []*model.Field {
	var out []*model.Field
	for _, f := range o.Fields {
		if f.System || f.Computed() || f.ReadOnly || (o.StateMachine != nil && o.StateMachine.Field == f.Name) {
			continue
		}
		switch f.Type {
		case model.TypeFile, model.TypeMultifile, model.TypeAutonumber, model.TypeID:
			continue
		}
		if f.Ref != nil && f.Ref.CrossApp() {
			continue
		}
		if hasInput {
			if _, ok := cons[f.Name]; !ok {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

func required(o *model.Object, f *model.Field) bool {
	return f.NotNull || slices.Contains(o.Required, f.Name)
}

func (s *seeder) object(ctx context.Context, o *model.Object, recs []Record, per int) error {
	delete(s.pending, o.Name)
	s.res.Created[o.Name], s.res.Skipped[o.Name] = 0, 0
	s.g.o = o
	cons, hasInput := constraints(o)
	fields := writable(o, cons, hasInput)
	s.rules = orderRules(o)
	s.later = laterFields(o)
	cons = s.g.propagate(s.rules, cons)
	check := compileInput(o)
	for _, rec := range recs {
		id, ok, err := s.writeOne(ctx, o, check, func() (map[string]any, []pendingRef) { return s.fromSample(o, fields, cons, rec) })
		if err != nil {
			return err
		}
		if ok && rec.ID != "" {
			s.sampleIDs[rec.ID] = id.String()
		}
	}
	for n := len(recs); n < per; n++ {
		if _, _, err := s.writeOne(ctx, o, check, func() (map[string]any, []pendingRef) { return s.generate(o, fields, cons) }); err != nil {
			return err
		}
	}
	return nil
}

// compileInput 编译对象的 create inputSchema，用于写入前的本地检查（避免明显不合法的值往返数据库）；没有时返回 nil。
func compileInput(o *model.Object) *jsonschema.Schema {
	if len(o.CreateInput) == 0 {
		return nil
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(o.CreateInput))
	if err != nil {
		return nil
	}
	c := jsonfmt.NewCompiler()
	url := "urn:zeokeel:sample:" + o.Name
	if c.AddResource(url, doc) != nil {
		return nil
	}
	sch, err := c.Compile(url)
	if err != nil {
		return nil
	}
	return sch
}

func precheck(sch *jsonschema.Schema, vals map[string]any) error {
	if sch == nil {
		return nil
	}
	b, err := json.Marshal(vals)
	if err != nil {
		return err
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return err
	}
	if err := sch.Validate(v); err != nil {
		return contract.Errorf(contract.CodeValidationFailed, "不符合输入要求：%v", err)
	}
	return nil
}

// retryable 报告错误是否是换一组值可能通过的校验类错误；ok = false 表示不是 contract.Error（致命错误）。
func retryable(err error) (retry, ok bool) {
	var ce *contract.Error
	if !errors.As(err, &ce) {
		return false, false
	}
	switch ce.Code {
	case contract.CodeInvalidInput, contract.CodeValidationFailed, contract.CodeRuleViolated, contract.CodeConflict:
		return true, true
	}
	return false, true
}

// writeOne 写入一条记录：校验失败时重新生成并重试，最多 maxRetries 次后计入 skipped。
func (s *seeder) writeOne(ctx context.Context, o *model.Object, check *jsonschema.Schema, build func() (map[string]any, []pendingRef)) (uuid.UUID, bool, error) {
	var last error
	for range maxRetries + 1 {
		vals, refs := build()
		if err := precheck(check, vals); err != nil {
			last = err
			continue
		}
		id, err := s.w.Create(ctx, o.Name, vals)
		if err == nil {
			s.res.Created[o.Name]++
			s.markUsed(o, vals)
			s.pools[o.Name] = append(s.pools[o.Name], id.String())
			if len(refs) > 0 {
				s.deferred = append(s.deferred, deferred{object: o.Name, id: id, refs: refs})
			}
			return id, true, nil
		}
		retry, isContract := retryable(err)
		if !isContract {
			return uuid.Nil, false, fmt.Errorf("写入 %s: %w", o.Name, err)
		}
		last = err
		if !retry {
			break
		}
	}
	s.res.Skipped[o.Name]++
	s.res.fail(o.Name, last)
	return uuid.Nil, false, nil
}

// generate 由规则生成一条记录。引用尚未写入（同一环中后处理）的对象且字段可空时，留空并登记回填。
// 字段按序关系的拓扑顺序生成：被比较的一方先生成，另一方在与它导出的界限求交集后的区间内生成；
// 由默认值补齐的字段以默认值参与区间计算（默认值不满足已有界限时改为生成）。
func (s *seeder) generate(o *model.Object, fields []*model.Field, cons map[string]constraint) (map[string]any, []pendingRef) {
	vals := map[string]any{}
	known := map[string]any{} // vals 与将由默认值补齐的字段
	ruled := inOrderRules(s.rules)
	var refs []pendingRef
	for _, f := range orderFields(fields, s.rules) {
		if s.later[f.Name] && !required(o, f) {
			continue // 初始状态的记录不填写后续环节的字段
		}
		c := s.g.orderBounds(s.rules, f.Name, known, cons)
		if f.Default != nil && !required(o, f) && s.g.r.IntN(2) == 0 {
			if !ruled[f.Name] {
				continue // 由字段默认值补齐
			}
			if d, ok := s.g.defaultOf(f); ok && s.g.within(f, c, d) {
				known[f.Name] = d
				continue
			}
		}
		v, ok, ref := s.fieldValue(o, f, c)
		if ref != nil {
			refs = append(refs, *ref)
		}
		if ok {
			vals[f.Name] = v
			known[f.Name] = v
		}
	}
	s.g.orderDates(o, vals, cons)
	s.g.applySpans(o, fields, vals, cons)
	s.g.applyConditionals(o, fields, vals, cons)
	s.distinct(o, vals, cons)
	return vals, refs
}

// distinct 使生成记录中唯一字段（只含一个字段的 unique 索引）的文本值不与已写入的值重复：
// 取值池很小时（如 "类别名称" 只有几个候选、示例数据已用掉一部分）在末尾加序号区分。有 pattern 约束的字段不改。
func (s *seeder) distinct(o *model.Object, vals map[string]any, cons map[string]constraint) {
	for _, k := range o.UniqueKeys {
		v, ok := vals[k].(string)
		used := s.uniq[o.Name+"."+k]
		if !ok || !used[v] {
			continue
		}
		f := o.Field(k)
		c := cons[k]
		if f == nil || c.Pattern != "" {
			continue
		}
		hi := firstPositive(c.MaxLength, f.MaxLength)
		for n := 2; ; n++ {
			suffix := fmt.Sprintf(" %d", n)
			base := v
			if hi > 0 && utf8.RuneCountInString(base)+utf8.RuneCountInString(suffix) > hi {
				keep := hi - utf8.RuneCountInString(suffix)
				if keep <= 0 {
					break
				}
				base = string([]rune(base)[:keep])
			}
			if cand := base + suffix; !used[cand] {
				vals[k] = cand
				break
			}
		}
	}
}

// 办结类字段的识别词：只有流程推进到后续环节（归还、完成、关闭、付款、驳回等）才填写。计划类字段（预计、计划、截止）除外。
var (
	laterEn = []string{"returned", "actual", "completed", "complete", "completion", "finished", "finish", "done", "closed", "close",
		"resolved", "resolution", "paid", "reached", "rectified", "checkout", "terminate", "terminated", "termination", "lost",
		"reject", "rejected", "decline", "declined", "scrap", "scrapped", "cancel", "cancelled", "canceled", "satisfaction"}
	laterZh = []string{"归还日期", "归还时间", "归还状况", "实际", "完成", "关闭", "解决", "驳回", "拒绝", "流失", "报废", "终止",
		"取消", "满意度", "付款日期", "支付日期", "到账", "签离", "办结", "整改日期"}
	plannedEn = []string{"expected", "expect", "planned", "plan", "due", "estimate", "estimated", "deadline", "target"}
	plannedZh = []string{"预计", "计划", "预期", "期望", "截止", "要求"}
)

// laterFields 返回有状态机的对象在初始状态（新建记录所处的状态，第 5.5.7 节）下不应填写的字段：
// 只能在后续状态发起的流转的 requiredFields（如归还的归还日期、归还状况；能从初始状态发起的流转也需要的字段除外，
// 如提交时必填的收款人），以及按字段名识别的办结类字段（如完成日期、淘汰原因：即使能从初始状态直接办结也不预先填写）。
func laterFields(o *model.Object) map[string]bool {
	sm := o.StateMachine
	if sm == nil {
		return nil
	}
	out, now := map[string]bool{}, map[string]bool{}
	for _, t := range sm.Transitions {
		for _, f := range t.RequiredFields {
			if t.AllowsFrom(sm.Initial) {
				now[f] = true
			} else {
				out[f] = true
			}
		}
	}
	for f := range now {
		delete(out, f)
	}
	for _, f := range o.Fields {
		if hasAny(f, laterEn, laterZh) && !hasAny(f, plannedEn, plannedZh) {
			out[f.Name] = true
		}
	}
	return out
}

func (s *seeder) fieldValue(o *model.Object, f *model.Field, c constraint) (any, bool, *pendingRef) {
	var pool []string
	if f.Ref != nil {
		pool = s.pools[f.Ref.Object]
		if len(pool) == 0 && f.Ref.Object != o.Name && s.pending[f.Ref.Object] && !required(o, f) {
			return nil, false, &pendingRef{field: f.Name, target: f.Ref.Object, multi: f.Type == model.TypeMultiref}
		}
	}
	if f.Type == model.TypeRef {
		if fresh := s.unused(o, f, pool); len(fresh) > 0 {
			pool = fresh
		}
	}
	v, ok := s.g.value(f, c, pool)
	return v, ok, nil
}

func (s *seeder) unused(o *model.Object, f *model.Field, pool []string) []string {
	used := s.used[o.Name+"."+f.Name]
	var out []string
	for _, id := range pool {
		if !used[id] {
			out = append(out, id)
		}
	}
	return out
}

// markUsed 记录一条已写入记录的 ref 字段与唯一字段的取值。
func (s *seeder) markUsed(o *model.Object, vals map[string]any) {
	for _, k := range o.UniqueKeys {
		if v, ok := vals[k].(string); ok {
			key := o.Name + "." + k
			if s.uniq[key] == nil {
				s.uniq[key] = map[string]bool{}
			}
			s.uniq[key][v] = true
		}
	}
	for _, f := range o.Fields {
		if f.Type != model.TypeRef {
			continue
		}
		if id, ok := vals[f.Name].(string); ok {
			k := o.Name + "." + f.Name
			if s.used[k] == nil {
				s.used[k] = map[string]bool{}
			}
			s.used[k][id] = true
		}
	}
}

// fromSample 由示例记录构造写入值：忽略当前草稿中不存在或不可写的字段；引用换成实际记录 ID（目标尚未写入时登记回填）；
// "$me" 换成调用者；示例中缺少的必填字段与部门、多人字段由规则生成器补齐（第 14.8.1 节）。
func (s *seeder) fromSample(o *model.Object, fields []*model.Field, cons map[string]constraint, rec Record) (map[string]any, []pendingRef) {
	vals := map[string]any{}
	var refs []pendingRef
	var missing []*model.Field
	for _, f := range fields {
		raw, ok := rec.Fields[f.Name]
		if !ok || raw == nil {
			if required(o, f) || f.Type == model.TypeDepartment || f.Type == model.TypeMultiuser {
				missing = append(missing, f)
			}
			continue
		}
		switch v := raw.(type) {
		case Ref:
			if id, ok := s.sampleIDs[string(v)]; ok {
				vals[f.Name] = id
			} else if f.Ref != nil && s.pending[f.Ref.Object] {
				refs = append(refs, pendingRef{field: f.Name, target: f.Ref.Object, sample: []string{string(v)}})
			}
		case []any:
			var out []any
			var later []string
			for _, x := range v {
				if r, isRef := x.(Ref); isRef {
					if id, ok := s.sampleIDs[string(r)]; ok {
						out = append(out, id)
					} else {
						later = append(later, string(r))
					}
					continue
				}
				out = append(out, x)
			}
			if len(out) > 0 {
				vals[f.Name] = out
			}
			if len(later) > 0 && f.Ref != nil && s.pending[f.Ref.Object] {
				refs = append(refs, pendingRef{field: f.Name, target: f.Ref.Object, multi: true, sample: later})
			}
		case string:
			if v == Me && (f.Type == model.TypeUser || f.Type == model.TypeMultiuser) {
				if len(s.env.Users) > 0 {
					vals[f.Name] = s.env.Users[0].String()
				}
				continue
			}
			vals[f.Name] = decimalJSON(f, v)
		default:
			vals[f.Name] = decimalJSON(f, v)
		}
	}
	// 补齐的字段与示例给出的值、默认值满足字段间序关系（按拓扑顺序生成）。
	known := map[string]any{}
	for _, f := range fields {
		if v, ok := vals[f.Name]; ok {
			known[f.Name] = v
		} else if d, ok := s.g.defaultOf(f); ok && !slices.Contains(missing, f) {
			known[f.Name] = d
		}
	}
	for _, f := range orderFields(missing, s.rules) {
		if v, ok, ref := s.fieldValue(o, f, s.g.orderBounds(s.rules, f.Name, known, cons)); ok {
			vals[f.Name] = v
			known[f.Name] = v
		} else if ref != nil {
			refs = append(refs, *ref)
		}
	}
	return vals, refs
}

// backfill 回填环形引用中先写入时留空的字段（第 6.20.5 节第 2 条）。
func (s *seeder) backfill(ctx context.Context) error {
	for _, d := range s.deferred {
		vals := map[string]any{}
		for _, r := range d.refs {
			if len(r.sample) > 0 {
				var ids []any
				for _, sid := range r.sample {
					if id, ok := s.sampleIDs[sid]; ok {
						ids = append(ids, id)
					}
				}
				switch {
				case len(ids) == 0:
				case r.multi:
					vals[r.field] = ids
				default:
					vals[r.field] = ids[0]
				}
				continue
			}
			pool := s.pools[r.target]
			if len(pool) == 0 {
				continue
			}
			if r.multi {
				v, _ := s.g.subset(pool, constraint{}, 0)
				vals[r.field] = v
			} else {
				vals[r.field] = s.g.pick(pool)
			}
		}
		if len(vals) == 0 {
			continue
		}
		if err := s.w.Update(ctx, d.object, d.id, vals); err != nil {
			if _, isContract := retryable(err); !isContract {
				return fmt.Errorf("回填 %s: %w", d.object, err)
			}
			s.res.fail(d.object, err)
		}
	}
	return nil
}

func uuidStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}
