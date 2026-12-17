package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
)

// 声明式过账（第 7.14 节，ADR-065）：源对象执行 on 流转时，在同一事务内按 key 定位目标记录（余额）并加减；
// 每个源行的增量写入台账 posting_entry，reverseOn 流转按台账反向冲销。
//
// 并发正确性：
//   - 目标解析（必要时新建）按（目标对象名, key 的规范 JSON）排序；加锁与加减按（目标对象稳定 ID, 记录 ID）排序，
//     冲销与转换回写使用同一顺序，交叉键序的两张单据不会互相等待成环（不出现 40P01）。
//   - 约束（如 qty >= 0）由 systemPatch 在已持有行锁的目标行上求值，并发扣减同一余额只有一个成功。
//   - 台账的部分唯一索引保证同一源行未冲销时不会重复过账（409 conflict）。

// 台账 kind 与历史 action。
const (
	ledgerPosting    = "posting"
	ledgerConversion = "conversion"

	actionPosting           = "posting"
	actionPostingReverse    = "posting_reverse"
	actionConversion        = "conversion"
	actionConversionReverse = "conversion_reverse"
)

// postingRun 是一次写调用中过账 / 转换的运行状态（wctx.postings）：缓存已读取的源明细，
// 同一流转上多个 Posting 按同一组成关系过账时只读一次。
type postingRun struct {
	lines map[string][]map[string]any // "<关系名>/<父 ID>" → 明细记录
	// deferred 非空时目标记录变化引起的汇总重算被延迟（rollups 调用 deferRollups 登记），
	// 全部目标写完后由 flushRollups 按（对象定义顺序, 父记录 ID）一次刷新：汇总父记录总在全部目标行锁之后、按固定顺序加锁，
	// 不同仓库、物料顺序相反的并发过账也不会互相等待成环。
	deferred map[*model.Object]map[uuid.UUID][]*model.Field
}

// deferRollups 在过账延迟期间登记汇总目标并返回 true；不在延迟期间返回 false（rollups 照常立即重算）。
func (w *wctx) deferRollups(targets map[*model.Object]map[uuid.UUID][]*model.Field) bool {
	if w.postings == nil || w.postings.deferred == nil {
		return false
	}
	d := w.postings.deferred
	for p, byID := range targets {
		if d[p] == nil {
			d[p] = map[uuid.UUID][]*model.Field{}
		}
		for id, fs := range byID {
			for _, f := range fs {
				if !slices.Contains(d[p][id], f) {
					d[p][id] = append(d[p][id], f)
				}
			}
		}
	}
	return true
}

// withDeferredRollups 执行 fn，期间目标记录引起的汇总重算延迟，fn 成功后按（对象定义顺序, 父记录 ID）刷新。
// 可嵌套：只有最外层刷新。
func (s *Service) withDeferredRollups(ctx context.Context, w *wctx, fn func() error) error {
	st := w.postingState()
	if st.deferred != nil {
		return fn()
	}
	st.deferred = map[*model.Object]map[uuid.UUID][]*model.Field{}
	err := fn()
	pending := st.deferred
	st.deferred = nil
	if err != nil {
		return err
	}
	return s.systemContext(ctx, w, func() error {
		for _, p := range w.app.Objects {
			byID := pending[p]
			ids := make([]uuid.UUID, 0, len(byID))
			for id := range byID {
				ids = append(ids, id)
			}
			slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
			for _, id := range ids {
				if err := s.recalcParent(ctx, w, p, id, byID[id], 0); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (w *wctx) postingState() *postingRun {
	if w.postings == nil {
		w.postings = &postingRun{lines: map[string][]map[string]any{}}
	}
	return w.postings
}

// postingLine 是一个源行（或表头）对某目标的增量，对应台账中的一条。
type postingLine struct {
	postingID string
	title     string
	lineID    *uuid.UUID        // 源明细；表头级过账为 nil
	deltas    map[string]string // 目标字段 → 十进制增量（已按目标列舍入）
}

// postingOp 是对一条目标记录的加减与赋值（同一目标的多行已合并）。
type postingOp struct {
	target  *model.Object
	key     map[string]any // 目标字段 → JSON 值
	keyText string         // key 的规范 JSON（排序用）
	inc     map[string]string
	set     map[string]any
	create  bool
	missing string // 找不到目标且不能新建时的业务消息
	lines   []postingLine
	id      uuid.UUID // 解析后的目标记录 ID
}

// keyText 返回 key 的规范 JSON（键按字典序）。
func keyText(key map[string]any) string {
	b, _ := json.Marshal(key)
	return string(b)
}

// mergePostingOps 按（目标对象名, key）排序并合并同一目标：增量十进制相加，赋值后者覆盖，源行全部保留。
func mergePostingOps(ops []*postingOp) []*postingOp {
	sort.SliceStable(ops, func(i, j int) bool {
		if ops[i].target.Name != ops[j].target.Name {
			return ops[i].target.Name < ops[j].target.Name
		}
		return ops[i].keyText < ops[j].keyText
	})
	var out []*postingOp
	for _, op := range ops {
		if n := len(out); n > 0 && out[n-1].target == op.target && out[n-1].keyText == op.keyText {
			m := out[n-1]
			for k, v := range op.inc {
				if cur, ok := m.inc[k]; ok {
					m.inc[k] = addDecimal(cur, v, fieldScale(m.target.Field(k)))
				} else {
					m.inc[k] = v
				}
			}
			for k, v := range op.set {
				if m.set == nil {
					m.set = map[string]any{}
				}
				m.set[k] = v
			}
			m.create = m.create || op.create
			m.lines = append(m.lines, op.lines...)
			continue
		}
		cp := *op
		cp.inc = copyDeltas(op.inc)
		cp.lines = slices.Clone(op.lines)
		out = append(out, &cp)
	}
	return out
}

func copyDeltas(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// sortByTargetID 按（目标对象稳定 ID, 记录 ID）排序：加锁顺序（与台账 ORDER BY target_object, target_id 一致）。
func sortByTargetID(ops []*postingOp) {
	sort.SliceStable(ops, func(i, j int) bool {
		if ops[i].target.ID != ops[j].target.ID {
			return ops[i].target.ID < ops[j].target.ID
		}
		return bytes.Compare(ops[i].id[:], ops[j].id[:]) < 0
	})
}

// ---- 十进制 ----

// fieldScale 返回数值字段的小数位：integer 为 0，其余为列的小数位（与 systemPatch 的 round(Δ, scale) 一致，
// 台账记录的增量因此与实际加减的值完全相同）。
func fieldScale(f *model.Field) int {
	if f == nil || f.Type == model.TypeInteger {
		return 0
	}
	return f.Scale
}

// toRat 把数值（int64、float64、json.Number、十进制字符串）转换为有理数；浮点按最短十进制表示。
func toRat(v any) (*big.Rat, error) {
	var s string
	switch x := v.(type) {
	case nil:
		return nil, fmt.Errorf("数值为空")
	case int64:
		return new(big.Rat).SetInt64(x), nil
	case int:
		return new(big.Rat).SetInt64(int64(x)), nil
	case uint64:
		return new(big.Rat).SetUint64(x), nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, fmt.Errorf("数值不是有限数")
		}
		s = strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		s = string(x)
	case string:
		s = x
	default:
		return nil, fmt.Errorf("值 %v 不是数值", v)
	}
	r, ok := new(big.Rat).SetString(strings.TrimSpace(s))
	if !ok {
		return nil, fmt.Errorf("值 %q 不是数值", s)
	}
	return r, nil
}

// roundRat 按 scale 位小数银行家舍入，返回十进制字符串。
func roundRat(r *big.Rat, scale int) string {
	pow := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
	num := new(big.Int).Mul(r.Num(), pow)
	q, m := new(big.Int).QuoRem(num, r.Denom(), new(big.Int))
	// 余数与分母比较决定进位：|2m| 与 denom
	twice := new(big.Int).Abs(m)
	twice.Lsh(twice, 1)
	switch c := twice.Cmp(r.Denom()); {
	case c > 0, c == 0 && q.Bit(0) == 1:
		if num.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	neg := q.Sign() < 0
	digits := new(big.Int).Abs(q).String()
	if scale > 0 {
		if len(digits) <= scale {
			digits = strings.Repeat("0", scale-len(digits)+1) + digits
		}
		digits = digits[:len(digits)-scale] + "." + digits[len(digits)-scale:]
	}
	if neg {
		digits = "-" + digits
	}
	return digits
}

// postingDelta 把增量表达式的结果按目标字段舍入为十进制字符串；整数字段不接受小数。
func postingDelta(f *model.Field, v any) (string, error) {
	if f == nil {
		return "", fmt.Errorf("目标字段不存在")
	}
	r, err := toRat(v)
	if err != nil {
		return "", err
	}
	if f.Type == model.TypeInteger && !r.IsInt() {
		return "", fmt.Errorf("字段 %s 是整数，增量 %s 不是整数", f.Name, r.FloatString(6))
	}
	return roundRat(r, fieldScale(f)), nil
}

func negDecimal(s string) string {
	switch {
	case strings.HasPrefix(s, "-"):
		return s[1:]
	case strings.Trim(s, "0.") == "":
		return s
	}
	return "-" + s
}

func addDecimal(a, b string, scale int) string {
	ra, err1 := toRat(a)
	rb, err2 := toRat(b)
	if err1 != nil || err2 != nil {
		return a
	}
	return roundRat(new(big.Rat).Add(ra, rb), scale)
}

func cmpDecimal(a, b any) (int, error) {
	ra, err := toRat(a)
	if err != nil {
		return 0, err
	}
	rb, err := toRat(b)
	if err != nil {
		return 0, err
	}
	return ra.Cmp(rb), nil
}

// celJSON 把表达式结果转换为字段的 JSON 表示（key / set / 转换映射）。
func celJSON(f *model.Field, v any, loc *time.Location) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch f.Type {
	case model.TypeInteger, model.TypeDecimal, model.TypeMoney:
		s, err := postingDelta(f, v)
		if err != nil || f.Type != model.TypeInteger {
			return s, err
		}
		return strconv.ParseInt(s, 10, 64)
	case model.TypePercent:
		r, err := toRat(v)
		if err != nil {
			return nil, err
		}
		return json.Number(roundRat(r, 6)), nil
	case model.TypeBoolean:
		if b, ok := v.(bool); ok {
			return b, nil
		}
	case model.TypeDate:
		if t, ok := v.(time.Time); ok {
			return t.In(loc).Format(time.DateOnly), nil
		}
	case model.TypeDatetime:
		if t, ok := v.(time.Time); ok {
			return t.UTC().Format(time.RFC3339Nano), nil
		}
	}
	switch x := v.(type) {
	case string, bool, []any, map[string]any:
		return x, nil
	case int64, float64, json.Number:
		if f.Type.IsNumeric() {
			return x, nil
		}
		return fmt.Sprint(x), nil
	}
	return nil, fmt.Errorf("值类型 %T 与字段 %s 不符", v, f.Name)
}

// ---- 第 13a 步 ----

func postingTitle(p *model.Posting) string {
	if p.Title != "" {
		return "「" + p.Title + "」"
	}
	return "过账 " + p.Name
}

// runPostings 执行第 13a 步：o 的记录 rec 刚执行流转 t（新状态已写入）。依次冲销 reverseOn 含 t 的过账、
// 冲回 reverseOn 含 t 的转换已转数量，再执行 on 含 t 的过账。普通流转与审批通过后的执行（RunApprovedTransition）都经过这里。
func (s *Service) runPostings(ctx context.Context, w *wctx, o *model.Object, t *model.Transition, rec map[string]any) error {
	id, err := uuid.Parse(fmt.Sprint(rec["id"]))
	if err != nil {
		return fmt.Errorf("过账：记录 ID: %w", err)
	}
	for _, p := range o.Postings {
		if slices.Contains(p.ReverseOn, t.Name) {
			if err := s.reverseLedger(ctx, w, ledgerQuery{postingID: p.ID, sourceID: &id}, actionPostingReverse, nil); err != nil {
				return err
			}
		}
	}
	for _, cv := range w.app.Converted[o.Name] {
		if slices.Contains(cv.ReverseOn, t.Name) {
			if err := s.reverseConversion(ctx, w, cv, id); err != nil {
				return err
			}
		}
	}
	var ops []*postingOp
	for _, p := range o.Postings {
		if !slices.Contains(p.On, t.Name) {
			continue
		}
		pops, err := s.postingOps(ctx, w, o, p, rec)
		if err != nil {
			return err
		}
		ops = append(ops, pops...)
	}
	if len(ops) == 0 {
		return nil
	}
	return s.applyPostings(ctx, w, o, id, mergePostingOps(ops))
}

// sourceLines 在系统上下文中读取组成关系 c 下父记录 parent 的未删除明细（按 ID 升序）；lock 为 true 时 FOR UPDATE。
func (s *Service) sourceLines(ctx context.Context, w *wctx, c *model.Composition, parent uuid.UUID, lock bool) ([]map[string]any, error) {
	cacheKey := c.Name + "/" + parent.String()
	if !lock {
		if v, ok := w.postingState().lines[cacheKey]; ok {
			return v, nil
		}
	}
	child := c.Child
	if child == nil {
		child = w.app.Object(c.ChildName)
	}
	if child == nil {
		return nil, fmt.Errorf("组成关系 %s 的明细对象 %s 不存在", c.Name, c.ChildName)
	}
	sqlText := "SELECT to_jsonb(c) FROM " + query.Ident(w.app.Schema(), child.Name) + " c WHERE c." + query.Ident(c.FK) +
		" = $1 AND c.deleted_at IS NULL ORDER BY c.id"
	if lock {
		sqlText += " FOR UPDATE"
	}
	var out []map[string]any
	err := s.systemContext(ctx, w, func() error {
		rows, err := w.tx.Query(ctx, sqlText, parent)
		if err != nil {
			return fmt.Errorf("读取明细 %s: %w", child.Name, err)
		}
		raws, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		if err != nil {
			return fmt.Errorf("读取明细 %s: %w", child.Name, err)
		}
		for _, raw := range raws {
			rec, err := query.RecordJSON(child, raw)
			if err != nil {
				return err
			}
			out = append(out, rec)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !lock {
		w.postingState().lines[cacheKey] = out
	}
	return out, nil
}

// exprErr 把过账 / 转换表达式的编译或求值错误转换为业务错误。
func exprErr(what string, err error) error {
	return contract.Wrap(contract.CodeRuleViolated, err, what+"的表达式无法计算："+err.Error())
}

// postingOps 求值一个 Posting 在记录 rec 上的 where / key / increment / set，得到未合并的 op。
func (s *Service) postingOps(ctx context.Context, w *wctx, o *model.Object, p *model.Posting, rec map[string]any) ([]*postingOp, error) {
	what := postingTitle(p)
	target := w.app.Object(p.Target)
	if target == nil {
		return nil, fmt.Errorf("过账 %s 的目标对象 %s 不存在", p.Name, p.Target)
	}
	var lineObj *model.Object
	lines := []map[string]any{nil}
	if p.For != "" {
		c := o.Composition(p.For)
		if c == nil {
			return nil, fmt.Errorf("过账 %s 的组成关系 %s 不存在", p.Name, p.For)
		}
		srcID, _ := uuid.Parse(fmt.Sprint(rec["id"]))
		var err error
		if lines, err = s.sourceLines(ctx, w, c, srcID, false); err != nil {
			return nil, err
		}
		if lineObj = c.Child; lineObj == nil {
			lineObj = w.app.Object(c.ChildName)
		}
	}
	var lineRec *expr.Record
	if lineObj != nil {
		lineRec = calc.Record(lineObj)
	}
	env, err := s.d.Expr.Env(expr.PostingDecls(calc.Record(o), lineRec), w.app.Location())
	if err != nil {
		return nil, err
	}
	compile := func(src string, want expr.Result) (*expr.Program, error) {
		prog, err := env.Compile(src, want)
		if err != nil {
			return nil, exprErr(what, err)
		}
		return prog, nil
	}
	self, err := w.calc.Self(o, rec)
	if err != nil {
		return nil, err
	}
	keys := sortedKeys(p.Key)
	var ops []*postingOp
	for _, line := range lines {
		act := expr.Activation{Self: self, User: w.euser, Now: w.now, Org: s.d.Org}
		var lineID *uuid.UUID
		if line != nil {
			if act.Line, err = w.calc.Self(lineObj, line); err != nil {
				return nil, err
			}
			id, _ := uuid.Parse(fmt.Sprint(line["id"]))
			lineID = &id
		}
		if p.Where != "" {
			prog, err := compile(p.Where, expr.BoolResult)
			if err != nil {
				return nil, err
			}
			ok, err := prog.EvalBool(ctx, act)
			if err != nil {
				return nil, exprErr(what, err)
			}
			if !ok {
				continue
			}
		}
		op := &postingOp{target: target, key: map[string]any{}, inc: map[string]string{}, create: p.Create}
		eval := func(field, src string) (any, *model.Field, error) {
			f := target.Field(field)
			if f == nil {
				return nil, nil, fmt.Errorf("过账 %s 的目标字段 %s 不存在", p.Name, field)
			}
			prog, err := compile(src, expr.AnyResult)
			if err != nil {
				return nil, nil, err
			}
			v, err := prog.Eval(ctx, act)
			if err != nil {
				return nil, nil, exprErr(what, err)
			}
			return v, f, nil
		}
		for _, k := range keys {
			v, f, err := eval(k, p.Key[k])
			if err != nil {
				return nil, err
			}
			if op.key[k], err = celJSON(f, v, w.app.Location()); err != nil {
				return nil, exprErr(what, err)
			}
		}
		for _, k := range sortedKeys(p.Increment) {
			v, f, err := eval(k, p.Increment[k])
			if err != nil {
				return nil, err
			}
			if v == nil {
				continue // 增量为空视为不变
			}
			if op.inc[k], err = postingDelta(f, v); err != nil {
				return nil, exprErr(what, err)
			}
		}
		for _, k := range sortedKeys(p.Set) {
			v, f, err := eval(k, p.Set[k])
			if err != nil {
				return nil, err
			}
			if op.set == nil {
				op.set = map[string]any{}
			}
			if op.set[k], err = celJSON(f, v, w.app.Location()); err != nil {
				return nil, exprErr(what, err)
			}
		}
		op.keyText = keyText(op.key)
		op.missing = s.missingMessage(p, target, op.key)
		op.lines = []postingLine{{postingID: p.ID, title: what, lineID: lineID, deltas: copyDeltas(op.inc)}}
		ops = append(ops, op)
	}
	return ops, nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// missingMessage 返回目标不存在且不能新建时的业务消息，如 "未找到对应的预算：研发部 2026 差旅"（key 值按字段顺序列出）。
func (s *Service) missingMessage(p *model.Posting, target *model.Object, key map[string]any) string {
	name := target.Title
	if name == "" {
		name = target.Name
	}
	var parts []string
	for _, f := range target.Fields {
		if v, ok := key[f.Name]; ok && v != nil {
			parts = append(parts, fmt.Sprint(v))
		}
	}
	msg := "未找到对应的" + name
	if len(parts) > 0 {
		msg += "：" + strings.Join(parts, " ")
	}
	if p.Title != "" {
		msg += "，无法" + p.Title
	}
	return msg
}

// applyPostings 在系统上下文中执行合并后的 op：先按（目标对象名, key）顺序解析或新建目标，
// 再按（目标对象 ID, 记录 ID）顺序加锁、写台账、加减与赋值。
func (s *Service) applyPostings(ctx context.Context, w *wctx, src *model.Object, srcID uuid.UUID, ops []*postingOp) error {
	return s.withDeferredRollups(ctx, w, func() error { return s.applyPostingsNow(ctx, w, src, srcID, ops) })
}

func (s *Service) applyPostingsNow(ctx context.Context, w *wctx, src *model.Object, srcID uuid.UUID, ops []*postingOp) error {
	return s.systemContext(ctx, w, func() error {
		for _, op := range ops {
			id, found, err := s.findPostingTarget(ctx, w, op.target, op.key)
			if err != nil {
				return err
			}
			if !found {
				if !op.create {
					e := contract.Errorf(contract.CodeRuleViolated, "%s", op.missing)
					e.Details = map[string]any{"reason": "posting_target_missing", "object": op.target.Name, "key": op.key}
					return e
				}
				if id, err = s.createTarget(ctx, w, op); err != nil {
					return err
				}
			}
			op.id = id
		}
		sortByTargetID(ops)
		for _, op := range ops {
			old, err := s.lockRecord(ctx, w, op.target, op.id)
			if err != nil {
				return err
			}
			for _, ln := range op.lines {
				if err := s.insertLedger(ctx, w, ledgerEntry{postingID: ln.postingID, kind: ledgerPosting, sourceObject: src.ID, sourceID: srcID,
					sourceLineID: ln.lineID, targetObject: op.target.ID, targetID: op.id, deltas: ln.deltas}, ln.title); err != nil {
					return err
				}
			}
			if _, err := s.systemPatch(ctx, w, op.target, old, op.inc, op.set, actionPosting); err != nil {
				return err
			}
		}
		return nil
	})
}

// findPostingTarget 按 key 查找未删除的目标记录（NULL 用 IS NOT DISTINCT FROM 比较），不加锁。
func (s *Service) findPostingTarget(ctx context.Context, w *wctx, o *model.Object, key map[string]any) (uuid.UUID, bool, error) {
	var conds []string
	var args []any
	for _, k := range sortedKeys(key) {
		f := o.Field(k)
		if f == nil {
			return uuid.Nil, false, fmt.Errorf("对象 %s 没有字段 %s", o.Name, k)
		}
		v := key[k]
		if v != nil {
			v = fmt.Sprint(v)
		}
		args = append(args, v)
		conds = append(conds, fmt.Sprintf("t.%s IS NOT DISTINCT FROM $%d::%s", query.Ident(k), len(args), f.Type.CastType()))
	}
	conds = append(conds, "t.deleted_at IS NULL")
	var id uuid.UUID
	err := w.tx.QueryRow(ctx, "SELECT t.id FROM "+query.Ident(w.app.Schema(), o.Name)+" t WHERE "+strings.Join(conds, " AND ")+
		" ORDER BY t.id LIMIT 1", args...).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("查找过账目标 %s: %w", o.Name, err)
	}
	return id, true, nil
}

// createTarget 新建过账目标：默认值 + key + set，增量字段从 0 起算，owner_id 为空；
// INSERT … ON CONFLICT DO NOTHING，被并发事务抢先新建时等待其提交后改用已有记录。
func (s *Service) createTarget(ctx context.Context, w *wctx, op *postingOp) (uuid.UUID, error) {
	o := op.target
	rec := map[string]any{}
	for _, f := range o.Fields {
		if f.Default != nil {
			if v := s.defaultValue(w, f.Default); v != nil {
				rec[f.Name] = v
			}
		}
	}
	for k, v := range op.key {
		rec[k] = v
	}
	for k, v := range op.set {
		rec[k] = v
	}
	for k := range op.inc {
		if o.Field(k).Type == model.TypeInteger {
			rec[k] = int64(0)
		} else {
			rec[k] = "0"
		}
	}
	if sm := o.StateMachine; sm != nil {
		rec[sm.Field] = sm.Initial
	}
	if _, err := w.calc.Formulas(ctx, o, rec, w.euser, w.now); err != nil {
		return uuid.Nil, err
	}
	saved := w.o
	w.o = o
	err := s.autonumbers(ctx, w, rec)
	w.o = saved
	if err != nil {
		return uuid.Nil, err
	}
	cols, payload, err := sealedPayload(o, columns(o), rec)
	if err != nil {
		return uuid.Nil, err
	}
	tbl := query.Ident(w.app.Schema(), o.Name)
	sel := make([]string, len(cols))
	for i, c := range cols {
		cols[i] = query.Ident(c)
		sel[i] = "r." + cols[i]
	}
	id := s.d.NewID()
	var raw []byte
	err = w.tx.QueryRow(ctx, "INSERT INTO "+tbl+" AS t (id, created_at, created_by, updated_at, updated_by, owner_id, row_version, _calc_rev, "+
		strings.Join(cols, ", ")+") SELECT $1, now(), $2, now(), $2, NULL, 1, $3, "+strings.Join(sel, ", ")+
		" FROM jsonb_populate_record(NULL::"+tbl+", $4) r ON CONFLICT DO NOTHING RETURNING to_jsonb(t)", id, w.actor, o.CalcRev, payload).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		got, found, err := s.findPostingTarget(ctx, w, o, op.key)
		if err != nil {
			return uuid.Nil, err
		}
		if !found {
			e := contract.Errorf(contract.CodeConflict, "%s正在被其他操作修改，请重试", o.Title)
			e.Retryable = true
			return uuid.Nil, e
		}
		return got, nil
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("新建过账目标 %s: %w", o.Name, err)
	}
	cur, err := query.RecordJSON(o, raw)
	if err != nil {
		return uuid.Nil, err
	}
	w.ids = append(w.ids, id)
	if err := s.afterWrite(ctx, w, o, evt{action: actionPosting, event: "created", id: id, cur: cur, actor: w.actor}); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// lockRecord 在系统上下文中按 ID 锁定未删除的记录（FOR UPDATE）。
func (s *Service) lockRecord(ctx context.Context, w *wctx, o *model.Object, id uuid.UUID) (map[string]any, error) {
	var raw []byte
	err := w.tx.QueryRow(ctx, "SELECT to_jsonb(t) FROM "+query.Ident(w.app.Schema(), o.Name)+" t WHERE t.id = $1 AND t.deleted_at IS NULL FOR UPDATE", id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		name := o.Title
		if name == "" {
			name = o.Name
		}
		return nil, contract.Errorf(contract.CodeRuleViolated, "相关的%s已被删除，无法更新", name)
	}
	if err != nil {
		return nil, fmt.Errorf("锁定 %s: %w", o.Name, err)
	}
	rec, err := query.RecordJSON(o, raw)
	if err != nil {
		return nil, err
	}
	if err := s.loadLinks(ctx, w.tx, w.app, o, id, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// ---- 台账 ----

type ledgerEntry struct {
	postingID    string
	kind         string
	sourceObject string
	sourceID     uuid.UUID
	sourceLineID *uuid.UUID
	targetObject string
	targetID     uuid.UUID
	deltas       map[string]string
}

// insertLedger 写一条台账；同一（过账, 源单, 源行, 目标）已有未冲销条目时返回 409（重复过账）。
func (s *Service) insertLedger(ctx context.Context, w *wctx, e ledgerEntry, title string) error {
	deltas, err := json.Marshal(e.deltas)
	if err != nil {
		return err
	}
	tbl := query.Ident(w.app.SysSchema(), "posting_entry")
	var id uuid.UUID
	err = w.tx.QueryRow(ctx, "INSERT INTO "+tbl+` (id, posting_id, kind, source_object, source_id, source_line_id, target_object, target_id, deltas, generation, at, actor)
SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9,
  coalesce((SELECT max(p.generation) FROM `+tbl+` p WHERE p.posting_id = $2 AND p.source_id = $5
    AND coalesce(p.source_line_id, p.source_id) = coalesce($6::uuid, $5) AND p.target_id = $8), 0) + 1, $10, $11
ON CONFLICT DO NOTHING RETURNING id`,
		s.d.NewID(), e.postingID, e.kind, e.sourceObject, e.sourceID, e.sourceLineID, e.targetObject, e.targetID, deltas, w.now, w.actor).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		ce := contract.Errorf(contract.CodeConflict, "该单据已执行过%s，不能重复执行", title)
		ce.Details = map[string]any{"reason": "already_posted"}
		return ce
	}
	if err != nil {
		return fmt.Errorf("写过账台账: %w", err)
	}
	return nil
}

// ledgerQuery 选择要冲销的台账条目：postingID 必填，sourceID / targetID 二选一。
type ledgerQuery struct {
	postingID string
	sourceID  *uuid.UUID
	targetID  *uuid.UUID
}

// reverseLedger 冲销未冲销的台账条目：按（目标对象, 目标 ID）顺序锁定条目与记录，加反向增量（history action 为 action），
// 再标记 reversed_at / reversed_by。patchTarget 为 nil 时增量作用于条目的目标记录（过账）；
// 否则由它给出作用的对象与记录（转换：作用于源明细）。
func (s *Service) reverseLedger(ctx context.Context, w *wctx, q ledgerQuery, action string,
	patchTarget func(sourceLineID *uuid.UUID, targetObject string, targetID uuid.UUID) (*model.Object, uuid.UUID, error)) error {
	return s.withDeferredRollups(ctx, w, func() error { return s.reverseLedgerNow(ctx, w, q, action, patchTarget) })
}

func (s *Service) reverseLedgerNow(ctx context.Context, w *wctx, q ledgerQuery, action string,
	patchTarget func(sourceLineID *uuid.UUID, targetObject string, targetID uuid.UUID) (*model.Object, uuid.UUID, error)) error {
	return s.systemContext(ctx, w, func() error {
		tbl := query.Ident(w.app.SysSchema(), "posting_entry")
		where, arg := "source_id = $2", any(nil)
		if q.sourceID != nil {
			arg = *q.sourceID
		} else {
			where, arg = "target_id = $2", *q.targetID
		}
		rows, err := w.tx.Query(ctx, "SELECT id, source_line_id, target_object, target_id, deltas FROM "+tbl+
			" WHERE posting_id = $1 AND "+where+" AND reversed_at IS NULL ORDER BY target_object, target_id, id FOR UPDATE", q.postingID, arg)
		if err != nil {
			return fmt.Errorf("读取过账台账: %w", err)
		}
		type entry struct {
			id           uuid.UUID
			sourceLineID *uuid.UUID
			targetObject string
			targetID     uuid.UUID
			deltas       map[string]string
		}
		var entries []entry
		for rows.Next() {
			var e entry
			var raw []byte
			if err := rows.Scan(&e.id, &e.sourceLineID, &e.targetObject, &e.targetID, &raw); err != nil {
				rows.Close()
				return fmt.Errorf("读取过账台账: %w", err)
			}
			if err := json.Unmarshal(raw, &e.deltas); err != nil {
				rows.Close()
				return fmt.Errorf("解析台账增量: %w", err)
			}
			entries = append(entries, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("读取过账台账: %w", err)
		}
		if len(entries) == 0 {
			return nil
		}
		// 按作用记录合并反向增量
		var ops []*postingOp
		byRec := map[string]*postingOp{}
		for _, e := range entries {
			o := w.app.ObjectByID(e.targetObject)
			id := e.targetID
			if patchTarget != nil {
				if o, id, err = patchTarget(e.sourceLineID, e.targetObject, e.targetID); err != nil {
					return err
				}
			}
			if o == nil {
				return contract.Errorf(contract.CodeRuleViolated, "过账目标对象已不存在，无法冲销")
			}
			k := o.ID + "/" + id.String()
			op := byRec[k]
			if op == nil {
				op = &postingOp{target: o, id: id, inc: map[string]string{}}
				byRec[k] = op
				ops = append(ops, op)
			}
			for f, d := range e.deltas {
				neg := negDecimal(d)
				if cur, ok := op.inc[f]; ok {
					op.inc[f] = addDecimal(cur, neg, fieldScale(o.Field(f)))
				} else {
					op.inc[f] = neg
				}
			}
			op.lines = append(op.lines, postingLine{lineID: &e.id})
		}
		sortByTargetID(ops)
		var ids []uuid.UUID
		for _, op := range ops {
			old, err := s.lockRecord(ctx, w, op.target, op.id)
			if err != nil {
				return err
			}
			if _, err := s.systemPatch(ctx, w, op.target, old, op.inc, nil, action); err != nil {
				return err
			}
			for _, ln := range op.lines {
				ids = append(ids, *ln.lineID)
			}
		}
		if _, err := w.tx.Exec(ctx, "UPDATE "+tbl+" SET reversed_at = $2, reversed_by = $3 WHERE id = ANY($1)", ids, w.now, w.actor); err != nil {
			return fmt.Errorf("标记台账已冲销: %w", err)
		}
		return nil
	})
}
