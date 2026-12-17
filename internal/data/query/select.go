package query

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// Request 是 <object>.query 的输入（第 7.2 节）。
type Request struct {
	Filter         *Filter    `json:"filter,omitempty"`
	Search         string     `json:"search,omitempty"`
	Sort           []SortItem `json:"sort,omitempty"`
	Fields         []string   `json:"fields,omitempty"`
	Expand         []string   `json:"expand,omitempty"`
	Limit          int        `json:"limit,omitempty"`
	Cursor         *string    `json:"cursor,omitempty"`
	IncludeDeleted bool       `json:"includeDeleted,omitempty"`
}

// SortItem 是排序项。
type SortItem struct {
	Field string `json:"field"`
	Dir   string `json:"dir,omitempty"`
}

// GetRequest 是 <object>.get 的输入。
type GetRequest struct {
	ID             string   `json:"id"`
	Fields         []string `json:"fields,omitempty"`
	Expand         []string `json:"expand,omitempty"`
	IncludeDeleted bool     `json:"includeDeleted,omitempty"`
}

const (
	defaultLimit    = 50
	maxLimit        = 200
	maxSort         = 3
	maxExpand       = 5
	unindexedMaxRow = 10000
	truncateRunes   = 500
)

type colKind int

const (
	colValue   colKind = iota // jsonb 字段值
	colVisible                // bool：字段在该行是否可读
	colTitle                  // jsonb：expand 目标标题
	colOK                     // bool：expand 目标是否可读
	colKey                    // jsonb：排序键（游标）
)

// outCol 描述结果集中的一列。
type outCol struct {
	kind  colKind
	field *model.Field
	// key 非空时是结果中的键（<ref>.<field> 投影），否则为 field.Name。
	key string
	// forbidden 为 true 时 expand 目标对象整体不可读（不 JOIN）。
	forbidden bool
}

// Plan 是编译结果：SQL、参数与结果解码方式。
type Plan struct {
	SQL  string
	Args []any
	// SensitiveFields 是投影中的敏感字段稳定 ID（字段级读审计，第 7.3 节第 6 步）。
	SensitiveFields []string

	cols     []outCol
	list     bool // 列表：截断长文本、计算 hasMore 与 nextCursor
	limit    int
	sort     []sortKey
	digest   string
	signer   Signer
	expanded map[string]bool
	crossApp []*model.Field // 跨应用引用的 expand：由调用方通过目标应用的 get 能力展开
}

// CrossAppExpand 返回 expand 中的跨应用引用字段（第 5.5.3 节）：查询结果中这些字段仍是目标记录 ID，
// 由调用方通过 <目标应用>.<对象>.get 以当前用户身份取数后替换为 {id, title}，无权读取时为 null。
func (p *Plan) CrossAppExpand() []*model.Field { return p.crossApp }

type sortKey struct {
	field *model.Field
	desc  bool
}

// CompileQuery 编译 <object>.query（第 7.3 节）。
func CompileQuery(ctx context.Context, env *Env, o *model.Object, req *Request) (*Plan, error) {
	if req.Search != "" {
		return nil, invalid("全文检索（search）尚未提供")
	}
	limit := req.Limit
	switch {
	case limit == 0:
		limit = defaultLimit
	case limit < 1 || limit > maxLimit:
		return nil, invalid("limit 必须在 1–%d 之间", maxLimit)
	}
	c, err := newCompiler(ctx, env, o, "t")
	if err != nil {
		return nil, err
	}
	if req.IncludeDeleted {
		if err := c.requireDelete(); err != nil {
			return nil, err
		}
	}
	p := &Plan{list: true, limit: limit, signer: env.Signer}
	keys, err := c.sortKeys(req.Sort)
	if err != nil {
		return nil, err
	}
	p.sort, p.digest = keys, sortDigest(keys)
	var cur *cursor
	if req.Cursor != nil && *req.Cursor != "" {
		if cur, err = decodeCursor(env.Signer, *req.Cursor, p.digest, len(keys)); err != nil {
			return nil, err
		}
	}
	sel, joins, err := c.projection(p, req.Fields, req.Expand)
	if err != nil {
		return nil, err
	}
	for i, k := range keys {
		sel = append(sel, "to_jsonb("+col("t", k.field.Name)+") AS "+ident("__k"+strconv.Itoa(i+1)))
		p.cols = append(p.cols, outCol{kind: colKey, field: k.field})
	}
	where := []string{}
	if !req.IncludeDeleted {
		where = append(where, `t."deleted_at" IS NULL`)
	}
	where = append(where, c.rows(c.acc, "t"))
	if req.Filter != nil {
		w, err := c.where(o, "t", c.acc, req.Filter)
		if err != nil {
			return nil, err
		}
		where = append(where, "("+w+")")
	}
	if cur != nil {
		where = append(where, c.keyset(keys, cur))
	}
	var sb strings.Builder
	sb.WriteString("SELECT " + strings.Join(sel, ", ") + " FROM " + sourceOf(env.App, o, "t"))
	for _, j := range joins {
		sb.WriteString(" " + j)
	}
	sb.WriteString(" WHERE " + strings.Join(where, " AND "))
	sb.WriteString(" ORDER BY " + orderBy(keys) + " LIMIT " + strconv.Itoa(limit+1))
	p.SQL, p.Args = sb.String(), c.b.args
	return p, nil
}

// CompileGet 编译 <object>.get：返回全文（不截断）。
func CompileGet(ctx context.Context, env *Env, o *model.Object, req *GetRequest) (*Plan, error) {
	if err := checkID(o, req.ID); err != nil {
		return nil, err
	}
	c, err := newCompiler(ctx, env, o, "t")
	if err != nil {
		return nil, err
	}
	if req.IncludeDeleted {
		if err := c.requireDelete(); err != nil {
			return nil, err
		}
	}
	p := &Plan{limit: 1}
	sel, joins, err := c.projection(p, req.Fields, req.Expand)
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	sb.WriteString("SELECT " + strings.Join(sel, ", ") + " FROM " + sourceOf(env.App, o, "t"))
	for _, j := range joins {
		sb.WriteString(" " + j)
	}
	sb.WriteString(` WHERE t."id" = ` + c.b.param(req.ID) + "::" + idCast(o))
	if !req.IncludeDeleted {
		sb.WriteString(` AND t."deleted_at" IS NULL`)
	}
	sb.WriteString(" AND " + c.rows(c.acc, "t") + " LIMIT 1")
	p.SQL, p.Args = sb.String(), c.b.args
	return p, nil
}

func (c *compiler) requireDelete() error {
	es, err := c.env.Entries(c.ctx, c.obj, "delete", "t")
	if err != nil {
		return err
	}
	if len(es) == 0 {
		return forbidden("includeDeleted 需要 delete 权限")
	}
	return nil
}

// sortKeys 校验排序（第 7.2.2 节）。
func (c *compiler) sortKeys(items []SortItem) ([]sortKey, error) {
	if len(items) > maxSort {
		return nil, invalid("sort 最多 %d 项", maxSort)
	}
	keys := make([]sortKey, 0, len(items))
	for _, it := range items {
		if strings.Contains(it.Field, ".") {
			return nil, invalid("不能按关联对象的字段 %s 排序", it.Field)
		}
		f, err := resolve(c.obj, c.acc, it.Field)
		if err != nil {
			return nil, err
		}
		if err := rejectEncrypted(f, "排序"); err != nil {
			return nil, err
		}
		if f.Type.IsArray() || f.Type == model.TypeJSON {
			return nil, invalid("不能按字段 %s（%s）排序", it.Field, f.Type)
		}
		if f.Name == "id" {
			return nil, invalid("id 总是作为最后的排序键，不需要指定")
		}
		if !c.obj.Indexed(f.Name) && c.obj.EstimatedRows > unindexedMaxRow {
			return nil, invalid("字段 %s 没有索引，对象数据量超过 %d 行时不能按它排序", it.Field, unindexedMaxRow)
		}
		var desc bool
		switch it.Dir {
		case "", "asc":
		case "desc":
			desc = true
		default:
			return nil, invalid("排序方向必须是 asc 或 desc")
		}
		keys = append(keys, sortKey{field: f, desc: desc})
	}
	return keys, nil
}

func orderBy(keys []sortKey) string {
	parts := make([]string, 0, len(keys)+1)
	for _, k := range keys {
		s := col("t", k.field.Name) + dirSQL(k.desc)
		if !k.field.NotNull {
			s += " NULLS LAST"
		}
		parts = append(parts, s)
	}
	idDesc := len(keys) > 0 && keys[len(keys)-1].desc
	return strings.Join(append(parts, `t."id"`+dirSQL(idDesc)), ", ")
}

func dirSQL(desc bool) string {
	if desc {
		return " DESC"
	}
	return " ASC"
}

// projection 生成投影列与 expand 的 JOIN（第 7.3 节第 2、3 步，第 8.8 节读规则第 3 条）。
func (c *compiler) projection(p *Plan, fields, expand []string) ([]string, []string, error) {
	o := c.obj
	var names, projs []string
	if len(fields) == 0 {
		for _, f := range o.AllFields() {
			if f.Name == "id" || f.Name == "row_version" || !readable(f) || (!f.System && c.acc.hidden(f.Name)) {
				continue
			}
			names = append(names, f.Name)
		}
	} else {
		for _, n := range fields {
			if strings.Contains(n, ".") {
				if !slices.Contains(projs, n) {
					projs = append(projs, n)
				}
				continue
			}
			f := o.Field(n)
			if f == nil {
				return nil, nil, invalid("对象 %s 没有字段 %s", o.Name, n)
			}
			if !readable(f) {
				return nil, nil, invalid("字段 %s（%s）暂不支持在查询中返回", n, f.Type)
			}
			if !f.System && c.acc.hidden(f.Name) {
				return nil, nil, forbidden("无权读取字段 %s", n)
			}
			if f.Name != "id" && f.Name != "row_version" && !slices.Contains(names, f.Name) {
				names = append(names, f.Name)
			}
		}
	}
	if len(expand) > maxExpand {
		return nil, nil, invalid("expand 最多 %d 个", maxExpand)
	}
	p.expanded = map[string]bool{}
	for _, n := range expand {
		f := o.Field(n)
		if f == nil || f.Type != model.TypeRef || f.Ref == nil {
			return nil, nil, invalid("expand 只能是关联字段：%s", n)
		}
		if p.expanded[f.Name] || slices.Contains(p.crossApp, f) {
			return nil, nil, invalid("expand 重复：%s", n)
		}
		if c.acc.hidden(f.Name) {
			return nil, nil, forbidden("无权读取字段 %s", n)
		}
		if f.Ref.CrossApp() {
			p.crossApp = append(p.crossApp, f)
		} else {
			p.expanded[f.Name] = true
		}
		if !slices.Contains(names, f.Name) {
			names = append(names, f.Name)
		}
	}
	sel := []string{idProjection(o), `to_jsonb(t."row_version") AS "row_version"`}
	p.cols = []outCol{{kind: colValue, field: o.Field("id")}, {kind: colValue, field: o.Field("row_version")}}
	var joins []string
	for _, n := range names {
		f := o.Field(n)
		if f.Sensitive {
			p.SensitiveFields = append(p.SensitiveFields, f.ID)
		}
		val := c.valueExpr("t", f)
		if f.System || c.acc.uniform(f.Name) {
			sel = append(sel, "to_jsonb("+val+") AS "+ident(f.Name))
			p.cols = append(p.cols, outCol{kind: colValue, field: f})
		} else {
			sel = append(sel, "CASE WHEN "+c.visible(c.acc, "t", f.Name)+" THEN to_jsonb("+val+") END AS "+ident(f.Name),
				c.visible(c.acc, "t", f.Name)+" AS "+ident(f.Name+".__visible"))
			p.cols = append(p.cols, outCol{kind: colValue, field: f}, outCol{kind: colVisible, field: f})
		}
		if p.expanded[f.Name] {
			s, j, err := c.expandRef(p, f)
			if err != nil {
				return nil, nil, err
			}
			sel = append(sel, s...)
			if j != "" {
				joins = append(joins, j)
			}
		}
	}
	s, j, err := c.refProjections(p, projs)
	if err != nil {
		return nil, nil, err
	}
	return append(sel, s...), append(joins, j...), nil
}

// visible 返回字段 name 在行上可读的谓词：允许它的条目的行谓词之 OR，再 OR 共享（共享记录的字段集合是最宽的）。
func (c *compiler) visible(acc *access, alias, name string) string {
	var parts []string
	for _, e := range acc.entries {
		if !slices.Contains(e.Deny, name) {
			parts = append(parts, "("+c.b.frag(e.Rows)+")")
		}
	}
	parts = append(parts, c.share(acc.obj, alias))
	return joinOr(parts)
}

// expandRef 生成 expand 的标题列与 LEFT JOIN；关联同样套用目标对象的行级谓词（第 7.3 节）。
func (c *compiler) expandRef(p *Plan, f *model.Field) ([]string, string, error) {
	to := c.env.App.Object(f.Ref.Object)
	if to == nil {
		return nil, "", invalid("关联对象 %s 不存在", f.Ref.Object)
	}
	x := c.b.newAlias()
	tacc, err := c.access(to, x)
	if err != nil {
		return nil, "", err
	}
	if len(tacc.entries) == 0 {
		p.cols = append(p.cols, outCol{kind: colOK, field: f, forbidden: true})
		return []string{"false AS " + ident(f.Name+".__ok")}, "", nil
	}
	var title string
	switch tf := to.Field(to.TitleField); {
	case tf == nil || !tf.Type.HasColumn() || tacc.hidden(tf.Name):
		title = "NULL::jsonb"
	case tf.System || tacc.uniform(tf.Name):
		title = "to_jsonb(" + col(x, tf.Name) + ")"
	default:
		title = "CASE WHEN " + c.visible(tacc, x, tf.Name) + " THEN to_jsonb(" + col(x, tf.Name) + ") END"
	}
	sel := []string{title + " AS " + ident(f.Name+".__title"), "(" + x + `."id" IS NOT NULL) AS ` + ident(f.Name+".__ok")}
	p.cols = append(p.cols, outCol{kind: colTitle, field: f}, outCol{kind: colOK, field: f})
	join := "LEFT JOIN " + sourceOf(c.env.App, to, x) + " ON " + x + `."id" = ` + col("t", f.Name) + " AND " + c.rows(tacc, x)
	return sel, join, nil
}

// readable 报告字段能否出现在查询结果中：有列的字段，以及 multiref（中间表）、multifile（file_link）。
func readable(f *model.Field) bool {
	return f.Type.HasColumn() || (f.Type == model.TypeMultiref && f.M2MTable != "") || f.Type == model.TypeMultifile
}

// valueExpr 返回字段值的 SQL 表达式：列；multiref 为中间表目标 ID 的升序数组；multifile 为 file_link 文件 ID 的升序数组
// （没有关联时为 NULL，结果中省略）。
func (c *compiler) valueExpr(alias string, f *model.Field) string {
	switch {
	case f.Type == model.TypeMultiref:
		return "(SELECT array_agg(m.\"target_id\" ORDER BY m.\"target_id\") FROM " + ident(c.env.App.Schema(), f.M2MTable) +
			" m WHERE m.\"source_id\" = " + alias + `."id")`
	case f.Type == model.TypeMultifile:
		return "(SELECT array_agg(l.\"file_id\" ORDER BY l.\"file_id\") FROM " + ident(c.env.App.SysSchema(), "file_link") +
			" l WHERE l.\"object_id\" = " + c.b.param(c.obj.ID) + " AND l.\"record_id\" = " + alias + `."id" AND l."field_id" = ` + c.b.param(f.ID) + ")"
	}
	return col(alias, f.Name)
}
