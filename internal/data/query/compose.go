package query

import (
	"context"
	"slices"
	"strings"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 组成明细读取与关联字段投影（规格第 7.2 节，ADR-060）。

// refProjections 生成 <ref>.<field> 一级显示投影：每个 ref 字段 LEFT JOIN 一次目标表（目标对象的读谓词、未删除），
// 目标字段按目标对象的字段读规则投影，结果键为 "<ref>.<field>"。无权读的目标记录对应值省略。
func (c *compiler) refProjections(p *Plan, projs []string) ([]string, []string, error) {
	if len(projs) == 0 {
		return nil, nil, nil
	}
	type target struct {
		alias string
		acc   *access
		obj   *model.Object
	}
	joined := map[string]*target{}
	var sel, joins []string
	for _, n := range projs {
		refName, fieldName, _ := strings.Cut(n, ".")
		f := c.obj.Field(refName)
		if f == nil || f.Type != model.TypeRef || f.Ref == nil || f.Ref.CrossApp() || strings.Contains(fieldName, ".") {
			return nil, nil, invalid("%s 不是可投影的关联字段（<关联字段>.<目标字段>，只读一层）", n)
		}
		if c.acc.hidden(f.Name) {
			return nil, nil, forbidden("无权读取字段 %s", refName)
		}
		tg := joined[f.Name]
		if tg == nil {
			to := c.env.App.Object(f.Ref.Object)
			if to == nil {
				return nil, nil, invalid("关联对象 %s 不存在", f.Ref.Object)
			}
			x := c.b.newAlias()
			acc, err := c.access(to, x)
			if err != nil {
				return nil, nil, err
			}
			if len(acc.entries) == 0 {
				return nil, nil, forbidden("无权读取对象 %s", to.Name)
			}
			tg = &target{alias: x, acc: acc, obj: to}
			joined[f.Name] = tg
			joins = append(joins, "LEFT JOIN "+sourceOf(c.env.App, to, x)+" ON "+x+`."id" = `+col("t", f.Name)+" AND "+x+`."deleted_at" IS NULL AND `+c.rows(acc, x))
		}
		tf := tg.obj.Field(fieldName)
		if tf == nil || tf.Name != fieldName || !tf.Type.HasColumn() {
			return nil, nil, invalid("对象 %s 没有字段 %s", tg.obj.Name, fieldName)
		}
		if tf.Sensitive || tf.Encrypted {
			return nil, nil, forbidden("敏感字段不能投影：%s", n)
		}
		if !tf.System && tg.acc.hidden(tf.Name) {
			return nil, nil, forbidden("无权读取字段 %s", n)
		}
		val := col(tg.alias, tf.Name)
		if tf.System || tg.acc.uniform(tf.Name) {
			sel = append(sel, "to_jsonb("+val+") AS "+ident(n))
			p.cols = append(p.cols, outCol{kind: colValue, field: tf, key: n})
		} else {
			vis := c.visible(tg.acc, tg.alias, tf.Name)
			sel = append(sel, "CASE WHEN "+vis+" THEN to_jsonb("+val+") END AS "+ident(n), vis+" AS "+ident(n+".__visible"))
			p.cols = append(p.cols, outCol{kind: colValue, field: tf, key: n}, outCol{kind: colVisible, field: tf, key: n})
		}
	}
	return sel, joins, nil
}

// CompileChildren 编译组成关系 rel 的明细读取：父记录 parentIDs 的未删除明细，套用明细对象的读谓词
// （明细读谓词即父读谓词的 EXISTS 包装），按父、orderBy（缺省 created_at, id）排序；不截断长文本。
// 对明细对象没有读权限时返回 forbidden。
func CompileChildren(ctx context.Context, env *Env, rel *model.Composition, parentIDs []string) (*Plan, error) {
	child := rel.Child
	if child == nil {
		return nil, invalid("组成关系 %s 的明细对象不存在", rel.Name)
	}
	c, err := newCompiler(ctx, env, child, "t")
	if err != nil {
		return nil, err
	}
	p := &Plan{limit: len(parentIDs) * max(rel.Max, 1)}
	sel, joins, err := c.projection(p, nil, nil)
	if err != nil {
		return nil, err
	}
	// 父外键总在结果中（按父分组）
	fk := child.Field(rel.FK)
	if fk == nil {
		return nil, invalid("明细对象 %s 没有字段 %s", child.Name, rel.FK)
	}
	if !slices.ContainsFunc(p.cols, func(oc outCol) bool { return oc.kind == colValue && oc.field == fk }) {
		sel = append(sel, "to_jsonb("+col("t", fk.Name)+") AS "+ident(fk.Name))
		p.cols = append(p.cols, outCol{kind: colValue, field: fk})
	}
	order := []string{col("t", fk.Name)}
	for _, n := range rel.OrderBy {
		if f := child.Field(n); f != nil && f.Type.HasColumn() && !slices.Contains(order, col("t", f.Name)) {
			order = append(order, col("t", f.Name))
		}
	}
	order = append(order, `t."created_at"`, `t."id"`)
	ids := parentIDs
	if ids == nil {
		ids = []string{}
	}
	var sb strings.Builder
	sb.WriteString("SELECT " + strings.Join(sel, ", ") + " FROM " + sourceOf(env.App, child, "t"))
	for _, j := range joins {
		sb.WriteString(" " + j)
	}
	sb.WriteString(" WHERE " + col("t", fk.Name) + " = ANY(" + c.b.param(ids) + "::uuid[])")
	sb.WriteString(` AND t."deleted_at" IS NULL AND ` + c.rows(c.acc, "t"))
	sb.WriteString(" ORDER BY " + strings.Join(order, ", "))
	p.SQL, p.Args = sb.String(), c.b.args
	return p, nil
}
