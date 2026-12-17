package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
)

// 单据转换（第 7.14 节，ADR-066）：能力 <app>.<from>.<conversion> 从源单据生成目标单据（以调用者身份组成创建），
// 再以系统身份把转换数量回写到源明细的已转数量字段并记台账（kind = conversion）；
// 目标单据删除或执行 reverseOn 流转时按台账冲回。

// conversionOut 是转换能力的输出：新建的目标单据。
type conversionOut struct {
	Object     string `json:"object"`
	ID         string `json:"id"`
	RowVersion int64  `json:"row_version"`
}

func conversionTitle(cv *model.Conversion) string {
	if cv.Title != "" {
		return "「" + cv.Title + "」"
	}
	return "转换 " + cv.Name
}

// conversionReq 是转换能力的参数。
type conversionReq struct {
	id       uuid.UUID
	hasLines bool
	lines    []conversionLineReq
	values   map[string]any
}

type conversionLineReq struct {
	source uuid.UUID
	qty    any // nil 表示取剩余数量
}

func parseConversionReq(call *contract.Call) (*conversionReq, error) {
	d := json.NewDecoder(bytes.NewReader(orEmpty(call.Args)))
	d.UseNumber()
	var in struct {
		ID    string `json:"id"`
		Lines *[]struct {
			Source string `json:"source"`
			Qty    any    `json:"qty"`
		} `json:"lines"`
		Values         map[string]any `json:"values"`
		IdempotencyKey string         `json:"idempotency_key"`
	}
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误："+err.Error())
	}
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "id 不是合法的 UUID")
	}
	r := &conversionReq{id: id, values: in.Values}
	if in.Lines != nil {
		r.hasLines = true
		seen := map[uuid.UUID]bool{}
		for i, l := range *in.Lines {
			src, err := uuid.Parse(l.Source)
			if err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "lines[%d].source 不是合法的 UUID", i)
			}
			if seen[src] {
				return nil, contract.Errorf(contract.CodeInvalidInput, "lines[%d].source 重复", i)
			}
			seen[src] = true
			r.lines = append(r.lines, conversionLineReq{source: src, qty: l.Qty})
		}
	}
	return r, nil
}

// conversionQty 计算一行的转换数量：req 为空时取剩余（qty − converted），否则必须 > 0 且不超过剩余；
// 剩余为 0 且未指定数量时返回 ""（跳过该行）。结果按 scale 位小数舍入。
func conversionQty(req, qty, converted any, scale int) (string, error) {
	total, err := toRat(qty)
	if err != nil {
		total = toRatZero()
	}
	done, err := toRat(converted)
	if err != nil {
		done = toRatZero()
	}
	remain := total.Sub(total, done)
	if req == nil {
		if remain.Sign() <= 0 {
			return "", nil
		}
		return roundRat(remain, scale), nil
	}
	want, err := toRat(req)
	if err != nil {
		return "", contract.Errorf(contract.CodeInvalidInput, "转换数量不是数值")
	}
	if want.Sign() <= 0 {
		return "", contract.Errorf(contract.CodeInvalidInput, "转换数量必须大于 0")
	}
	if want.Cmp(remain) > 0 {
		e := contract.Errorf(contract.CodeRuleViolated, "转换数量 %s 超过剩余数量 %s", roundRat(want, scale), roundRat(remain, scale))
		e.Details = map[string]any{"reason": "exceeds_remaining", "remaining": roundRat(remain, scale)}
		return "", e
	}
	return roundRat(want, scale), nil
}

func toRatZero() *big.Rat { return new(big.Rat) }

// conversionInputSchema 是转换能力的 inputSchema（第 10.4 节）。
func conversionInputSchema() json.RawMessage {
	return mustJSON(obj{
		"type": "object", "additionalProperties": false, "required": []string{"id"},
		"properties": obj{
			"id": idSchema(),
			"lines": obj{"type": "array", "maxItems": 1000, "description": "要转换的源明细与数量；省略时按全部未转数量转换",
				"items": obj{"type": "object", "additionalProperties": false, "required": []string{"source"},
					"properties": obj{
						"source": obj{"type": "string", "format": "uuid", "description": "源明细 ID"},
						"qty":    obj{"type": []string{"number", "string"}, "description": "转换数量；省略时取剩余数量"},
					}}},
			"values":          obj{"type": "object", "description": "覆盖目标单据表头字段的值"},
			"idempotency_key": obj{"type": "string", "maxLength": 128},
		},
	})
}

func conversionOutputSchema() json.RawMessage {
	return mustJSON(obj{"type": "object", "required": []string{"object", "id"}, "properties": obj{
		"object": obj{"type": "string"}, "id": idSchema(), "row_version": obj{"type": "integer"},
	}})
}

// conversionSpec 返回转换生成的能力 <app>.<from>.<name>（Tier 同 update）。
func (s *Service) conversionSpec(app *model.App, o *model.Object, cv *model.Conversion) contract.CapabilitySpec {
	tt := cv.Title
	if tt == "" {
		tt = cv.Name
	}
	toName := cv.To
	if to := app.Object(cv.To); to != nil && to.Title != "" {
		toName = to.Title
	}
	from := o.Title
	if from == "" {
		from = o.Name
	}
	sp := contract.CapabilitySpec{
		ID: app.Key + "." + o.Name + "." + cv.Name, Scope: contract.ScopeApp, App: app.Key,
		Kind: contract.KindMutation, Verb: contract.VerbAction, Title: tt,
		Description: fmt.Sprintf("由%s生成%s（%s）：传源单据 id；lines 可指定源明细与数量（省略时按全部未转数量），values 可覆盖%s表头字段。返回新单据的 id。",
			from, toName, tt, toName),
		Input: conversionInputSchema(), Output: conversionOutputSchema(),
		Examples: []contract.Example{{Title: tt, Input: json.RawMessage(`{"id":"` + exampleID + `"}`)}},
		Confirm:  contract.ConfirmNone, Source: contract.SourceDSL,
		Handler: s.handleConversion(app, o, cv),
	}
	if d := o.Descriptions[cv.Name]; d != "" {
		sp.Description = d
	}
	applyPolicy(&sp, app, o)
	return sp
}

func (s *Service) handleConversion(app *model.App, o *model.Object, cv *model.Conversion) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		req, err := parseConversionReq(call)
		if err != nil {
			return nil, err
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			cur := conversionByName(w.o, cv.Name)
			if cur == nil {
				return nil, contract.Errorf(contract.CodeNotFound, "转换 %s 已不存在", cv.Name)
			}
			return s.opConvert(ctx, w, cur, req)
		})
	}
}

func conversionByName(o *model.Object, name string) *model.Conversion {
	for _, cv := range o.Conversions {
		if cv.Name == name {
			return cv
		}
	}
	return nil
}

// convWriteBack 是一行源明细的回写：已加锁的源明细与转换数量。
type convWriteBack struct {
	line map[string]any
	id   uuid.UUID
	qty  string
}

// opConvert 执行转换：锁定源单据（读谓词 + 源对象上 <name> 动作授权）、求值 when 与映射、以调用者身份组成创建目标单据、
// 以系统身份回写已转数量并记台账，最后在源单据上发 record.converted 事件。
func (s *Service) opConvert(ctx context.Context, w *wctx, cv *model.Conversion, req *conversionReq) (*conversionOut, error) {
	src := w.o
	to := w.app.Object(cv.To)
	if to == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "转换 %s 的目标对象 %s 不存在", cv.Name, cv.To)
	}
	what := conversionTitle(cv)
	l, err := s.load(ctx, w, req.id, cv.Name, false)
	if err != nil {
		return nil, err
	}
	if cv.When != "" {
		ok, err := s.condition(ctx, w, cv.When, l.rec, nil)
		if err != nil || !ok {
			return nil, contract.Errorf(contract.CodeRuleViolated, "当前单据不满足%s的条件", what)
		}
	}
	self, err := w.calc.Self(src, l.rec)
	if err != nil {
		return nil, err
	}
	act := expr.Activation{Self: self, User: w.euser, Now: w.now, Org: s.d.Org}
	header, err := s.convMap(ctx, w, src, nil, to, cv.Map, act, what)
	if err != nil {
		return nil, err
	}
	for k, v := range req.values {
		header[k] = v
	}
	var children []compositeIn
	var wbs []convWriteBack
	var srcRel *model.Composition
	if cl := cv.Lines; cl != nil {
		if srcRel = src.Composition(cl.From); srcRel == nil {
			return nil, fmt.Errorf("转换 %s 的源组成关系 %s 不存在", cv.Name, cl.From)
		}
		dstRel := to.Composition(cl.To)
		if dstRel == nil {
			return nil, fmt.Errorf("转换 %s 的目标组成关系 %s 不存在", cv.Name, cl.To)
		}
		srcChild, dstChild := compChild(w.app, srcRel), compChild(w.app, dstRel)
		lines, err := s.sourceLines(ctx, w, srcRel, req.id, true)
		if err != nil {
			return nil, err
		}
		wanted := map[uuid.UUID]*conversionLineReq{}
		for i := range req.lines {
			wanted[req.lines[i].source] = &req.lines[i]
		}
		found := map[uuid.UUID]bool{}
		var items []childItem
		for _, line := range lines {
			id, _ := uuid.Parse(fmt.Sprint(line["id"]))
			lr := wanted[id]
			if req.hasLines && lr == nil {
				continue
			}
			found[id] = true
			lact := act
			if lact.Line, err = w.calc.Self(srcChild, line); err != nil {
				return nil, err
			}
			if cl.Where != "" {
				ok, err := s.evalBool(ctx, w, expr.ConversionDecls(calc.Record(src), calc.Record(srcChild)), cl.Where, lact, what)
				if err != nil {
					return nil, err
				}
				if !ok {
					if lr != nil {
						return nil, contract.Errorf(contract.CodeRuleViolated, "所选明细不满足%s的条件", what)
					}
					continue
				}
			}
			var qty string
			if cl.Source != "" {
				var reqQty any
				if lr != nil {
					reqQty = lr.qty
				}
				if qty, err = conversionQty(reqQty, line[cl.Source], line[cl.Converted], fieldScale(srcChild.Field(cl.Converted))); err != nil {
					return nil, err
				}
				if qty == "" {
					if lr != nil {
						return nil, contract.Errorf(contract.CodeRuleViolated, "所选明细已全部转换")
					}
					continue
				}
			}
			vals, err := s.convMap(ctx, w, src, srcChild, dstChild, cl.Map, lact, what)
			if err != nil {
				return nil, err
			}
			if cl.Target != "" && qty != "" {
				if vals[cl.Target], err = celJSON(dstChild.Field(cl.Target), qty, w.app.Location()); err != nil {
					return nil, exprErr(what, err)
				}
			}
			if cl.SourceRef != "" {
				vals[cl.SourceRef] = id.String()
			}
			items = append(items, childItem{values: vals, index: len(items)})
			if cl.Source != "" {
				wbs = append(wbs, convWriteBack{line: line, id: id, qty: qty})
			}
		}
		for _, lr := range req.lines {
			if !found[lr.source] {
				return nil, contract.Errorf(contract.CodeNotFound, "明细 %s 不属于该单据或已删除", lr.source)
			}
		}
		if len(items) == 0 {
			return nil, contract.Errorf(contract.CodeRuleViolated, "没有可以%s的明细", cv.Title)
		}
		children = append(children, compositeIn{rel: dstRel, items: items})
	}
	newID, cur, err := s.createComposite(ctx, w, to, header, children)
	if err != nil {
		return nil, err
	}
	if len(wbs) > 0 {
		srcChild := compChild(w.app, srcRel)
		err := s.withDeferredRollups(ctx, w, func() error {
			return s.systemContext(ctx, w, func() error {
				for _, wb := range wbs { // 源明细已按 ID 升序加锁
					deltas := map[string]string{cv.Lines.Converted: wb.qty}
					lineID := wb.id
					if err := s.insertLedger(ctx, w, ledgerEntry{postingID: cv.ID, kind: ledgerConversion, sourceObject: src.ID, sourceID: req.id,
						sourceLineID: &lineID, targetObject: to.ID, targetID: newID, deltas: deltas}, what); err != nil {
						return err
					}
					if _, err := s.systemPatch(ctx, w, srcChild, wb.line, deltas, nil, actionConversion); err != nil {
						return err
					}
				}
				return nil
			})
		})
		if err != nil {
			return nil, err
		}
	}
	data := map[string]any{"conversion": cv.Name, "target": map[string]any{"object": to.Name, "id": newID.String()}}
	if err := s.emitRecord(ctx, w, src, "record.converted", l.rec, data); err != nil {
		return nil, err
	}
	rv, _ := cur["row_version"].(int64)
	if rv == 0 {
		rv = 1
	}
	return &conversionOut{Object: to.Name, ID: newID.String(), RowVersion: rv}, nil
}

func compChild(app *model.App, c *model.Composition) *model.Object {
	if c.Child != nil {
		return c.Child
	}
	return app.Object(c.ChildName)
}

// emitRecord 发一条带记录快照的事件（加密字段掩码）。
func (s *Service) emitRecord(ctx context.Context, w *wctx, o *model.Object, typ string, rec map[string]any, extra map[string]any) error {
	data := map[string]any{"actor": map[string]any{"id": w.actor.String(), "clientId": w.call.Principal.ClientID}, "record": maskEncrypted(o, rec)}
	for k, v := range extra {
		data[k] = v
	}
	return s.emit(ctx, w, o, typ, data)
}

func (s *Service) evalBool(ctx context.Context, w *wctx, d expr.Decls, src string, act expr.Activation, what string) (bool, error) {
	env, err := s.d.Expr.Env(d, w.app.Location())
	if err != nil {
		return false, err
	}
	p, err := env.Compile(src, expr.BoolResult)
	if err != nil {
		return false, exprErr(what, err)
	}
	ok, err := p.EvalBool(ctx, act)
	if err != nil {
		return false, exprErr(what, err)
	}
	return ok, nil
}

// convMap 求值映射 m（目标字段 → CEL），self 为源表头，line 为源明细（表头映射时 lineObj 为 nil）。
func (s *Service) convMap(ctx context.Context, w *wctx, src, lineObj, dst *model.Object, m map[string]string, act expr.Activation, what string) (map[string]any, error) {
	out := map[string]any{}
	if len(m) == 0 {
		return out, nil
	}
	var lr *expr.Record
	if lineObj != nil {
		lr = calc.Record(lineObj)
	}
	env, err := s.d.Expr.Env(expr.ConversionDecls(calc.Record(src), lr), w.app.Location())
	if err != nil {
		return nil, err
	}
	for _, k := range sortedKeys(m) {
		f := dst.Field(k)
		if f == nil {
			return nil, fmt.Errorf("转换的目标字段 %s.%s 不存在", dst.Name, k)
		}
		p, err := env.Compile(m[k], expr.AnyResult)
		if err != nil {
			return nil, exprErr(what, err)
		}
		v, err := p.Eval(ctx, act)
		if err != nil {
			return nil, exprErr(what, err)
		}
		if out[k], err = celJSON(f, v, w.app.Location()); err != nil {
			return nil, exprErr(what, err)
		}
		if out[k] == nil {
			delete(out, k)
		}
	}
	return out, nil
}

// reverseConversion 冲回转换 cv 以 target 为目标单据记下的已转数量（目标删除或 reverseOn 流转）。
func (s *Service) reverseConversion(ctx context.Context, w *wctx, cv *model.Conversion, target uuid.UUID) error {
	src := w.app.Object(cv.From)
	if src == nil || cv.Lines == nil {
		return nil
	}
	rel := src.Composition(cv.Lines.From)
	if rel == nil {
		return nil
	}
	child := compChild(w.app, rel)
	return s.reverseLedger(ctx, w, ledgerQuery{postingID: cv.ID, targetID: &target}, actionConversionReverse,
		func(lineID *uuid.UUID, _ string, _ uuid.UUID) (*model.Object, uuid.UUID, error) {
			if lineID == nil {
				return nil, uuid.Nil, fmt.Errorf("转换台账缺少源明细")
			}
			return child, *lineID, nil
		})
}

// reverseConverted 在目标单据 o 的记录 id 被删除时冲回以它为目标的全部转换（opDelete 调用，ADR-066）。
func (s *Service) reverseConverted(ctx context.Context, w *wctx, o *model.Object, id uuid.UUID) error {
	cvs := slices.Clone(w.app.Converted[o.Name])
	slices.SortFunc(cvs, func(a, b *model.Conversion) int {
		switch {
		case a.ID < b.ID:
			return -1
		case a.ID > b.ID:
			return 1
		}
		return 0
	})
	for _, cv := range cvs {
		if err := s.reverseConversion(ctx, w, cv, id); err != nil {
			return err
		}
	}
	return nil
}

// restoreConverted 在目标单据 o 的记录 id 被恢复时，按删除时冲销的台账（reversed_at = 删除时间）重新回写已转数量
// 并记新的台账条目（opRestore 调用，ADR-066）。期间源明细剩余不足时源明细约束失败（rule_violated），恢复整体回滚。
func (s *Service) restoreConverted(ctx context.Context, w *wctx, o *model.Object, id uuid.UUID, deletedAt any) error {
	if deletedAt == nil {
		return nil
	}
	cvs := slices.Clone(w.app.Converted[o.Name])
	slices.SortFunc(cvs, func(a, b *model.Conversion) int { return strings.Compare(a.ID, b.ID) })
	return s.withDeferredRollups(ctx, w, func() error {
		return s.systemContext(ctx, w, func() error {
			for _, cv := range cvs {
				src := w.app.Object(cv.From)
				if src == nil || cv.Lines == nil || src.Composition(cv.Lines.From) == nil {
					continue
				}
				child := compChild(w.app, src.Composition(cv.Lines.From))
				rows, err := w.tx.Query(ctx, "SELECT source_object, source_id, source_line_id, deltas FROM "+query.Ident(w.app.SysSchema(), "posting_entry")+
					" WHERE posting_id = $1 AND target_id = $2 AND reversed_at = $3::timestamptz AND source_line_id IS NOT NULL ORDER BY source_line_id, id",
					cv.ID, id, fmt.Sprint(deletedAt))
				if err != nil {
					return fmt.Errorf("读取转换台账: %w", err)
				}
				var es []ledgerEntry
				for rows.Next() {
					e := ledgerEntry{postingID: cv.ID, kind: ledgerConversion, targetObject: o.ID, targetID: id}
					var raw []byte
					if err := rows.Scan(&e.sourceObject, &e.sourceID, &e.sourceLineID, &raw); err != nil {
						rows.Close()
						return fmt.Errorf("读取转换台账: %w", err)
					}
					if err := json.Unmarshal(raw, &e.deltas); err != nil {
						rows.Close()
						return fmt.Errorf("解析台账增量: %w", err)
					}
					es = append(es, e)
				}
				rows.Close()
				if err := rows.Err(); err != nil {
					return fmt.Errorf("读取转换台账: %w", err)
				}
				for _, e := range es {
					old, err := s.lockRecord(ctx, w, child, *e.sourceLineID)
					if err != nil {
						return err
					}
					if err := s.insertLedger(ctx, w, e, conversionTitle(cv)); err != nil {
						return err
					}
					if _, err := s.systemPatch(ctx, w, child, old, e.deltas, nil, actionConversion); err != nil {
						return err
					}
				}
			}
			return nil
		})
	})
}
