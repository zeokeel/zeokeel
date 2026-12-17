package data

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// 导入导出中人员、部门、关联的可读名称（第 7.12.1、7.12.2 节，ADR-053）。

// Directory 是组织目录（authz.Directory 实现，cmd/zeokeel 注入）。
type Directory interface {
	// MatchUsers 返回每个键匹配到的用户（键：用户 ID、用户名、邮箱、显示名或 "显示名（用户名）"）；没有匹配的键不出现。
	MatchUsers(ctx context.Context, keys []string) (map[string][]uuid.UUID, error)
	// MatchDepartments 返回每个键匹配到的部门（键：部门 ID、编码、名称或路径 "上级/名称"）；没有匹配的键不出现。
	MatchDepartments(ctx context.Context, keys []string) (map[string][]uuid.UUID, error)
	// UserLabels 返回用户的可读名称（显示名；重名时 "显示名（用户名）"），MatchUsers 能原样解析回同一用户。
	UserLabels(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error)
	// DepartmentLabels 返回部门的可读名称（名称；重名时最短可区分路径），MatchDepartments 能原样解析回同一部门。
	DepartmentLabels(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error)
}

// nameKind 是需要解析名称的字段类别。
type nameKind int

const (
	kindNone nameKind = iota
	kindUser
	kindDept
	kindRef
)

// nameKindOf 返回字段的名称类别；跨应用引用与外部对象的引用只接受 ID（kindNone）。
func nameKindOf(app *model.App, f *model.Field) (nameKind, *model.Object) {
	switch f.Type {
	case model.TypeUser, model.TypeMultiuser:
		return kindUser, nil
	case model.TypeDepartment:
		return kindDept, nil
	case model.TypeRef, model.TypeMultiref:
		if f.Ref == nil || f.Ref.CrossApp() {
			return kindNone, nil
		}
		if to := app.Object(f.Ref.Object); to != nil && to.External == nil {
			return kindRef, to
		}
	}
	return kindNone, nil
}

// isUUID 报告 s 是合法的 UUID（原样作为 ID 传入写入管道）。
func isUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil
}

// tokensOf 返回单元格值中的文本（单值或多值）。
func tokensOf(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// match 是一个值的解析结果：匹配到的 ID 与命中的字段标题（关联：标题字段或业务字段）。
type match struct {
	ids   []uuid.UUID
	field string
}

// resolveNames 把导入行中人员、部门、关联列的可读名称解析为 ID（第 7.12.1 节）：同一文件中相同的值只解析一次；
// 找不到或有多个匹配时把字段错误记入该行（it.errs），该行在执行时失败。没有注入 Directory 时人员、部门不解析。
func (s *Service) resolveNames(ctx context.Context, app *model.App, o *model.Object, p *jobPayload, cols []string, items []jobItem) error {
	type col struct {
		f    *model.Field
		kind nameKind
		to   *model.Object
	}
	var fields []col
	for _, name := range cols {
		if name == "" {
			continue
		}
		f := o.Field(name)
		k, to := nameKindOf(app, f)
		if k == kindNone || (k != kindRef && s.d.Directory == nil) {
			continue
		}
		fields = append(fields, col{f: f, kind: k, to: to})
	}
	if len(fields) == 0 {
		return nil
	}
	var rc *reqCtx
	results := map[string]map[string]match{} // 字段名 → 值 → 结果
	for _, c := range fields {
		var keys []string
		for _, it := range items {
			for _, t := range tokensOf(it.values[c.f.Name]) {
				if !isUUID(t) && !slices.Contains(keys, t) {
					keys = append(keys, t)
				}
			}
		}
		if len(keys) == 0 {
			continue
		}
		res := map[string]match{}
		switch c.kind {
		case kindUser, kindDept:
			fn := s.d.Directory.MatchUsers
			if c.kind == kindDept {
				fn = s.d.Directory.MatchDepartments
			}
			m, err := fn(ctx, keys)
			if err != nil {
				return err
			}
			for k, ids := range m {
				res[k] = match{ids: ids}
			}
		case kindRef:
			if rc == nil {
				var err error
				if rc, err = s.newReqCtx(ctx, app, &contract.Call{Principal: p.principal(), CapabilityID: p.Capability}); err != nil {
					return err
				}
			}
			var err error
			if res, err = s.matchRecords(ctx, rc, c.to, keys); err != nil {
				return err
			}
		}
		results[c.f.Name] = res
	}
	for i := range items {
		it := &items[i]
		for _, c := range fields {
			res, ok := results[c.f.Name]
			v, has := it.values[c.f.Name]
			if !ok || !has {
				continue
			}
			resolve := func(t string) (string, bool) {
				if isUUID(t) {
					return t, true
				}
				m := res[t]
				if len(m.ids) == 1 {
					return m.ids[0].String(), true
				}
				it.errs = append(it.errs, nameError(c.f, c.kind, c.to, t, m))
				return t, false
			}
			switch x := v.(type) {
			case string:
				it.values[c.f.Name], _ = resolve(x)
			case []any:
				out := make([]any, 0, len(x))
				for _, e := range x {
					if t, ok := e.(string); ok {
						if id, ok := resolve(t); ok && !slices.Contains(out, any(id)) {
							out = append(out, id)
						}
					}
				}
				it.values[c.f.Name] = out
			}
		}
	}
	return nil
}

// nameError 是一个值解析失败的字段错误（业务语言，第 7.12.1 节）。
func nameError(f *model.Field, kind nameKind, to *model.Object, v string, m match) contract.FieldError {
	fe := contract.FieldError{Field: f.Name, Reason: "FieldValueNotFound"}
	n := len(m.ids)
	if n > 1 {
		fe.Reason = "FieldValueAmbiguous"
	}
	switch kind {
	case kindUser:
		if n > 1 {
			fe.Message = fmt.Sprintf("有 %d 位人员都叫 “%s”，请改填用户名或邮箱", n, v)
		} else {
			fe.Message = fmt.Sprintf("找不到人员 “%s”，请填写系统中的用户名、姓名或邮箱", v)
		}
	case kindDept:
		if n > 1 {
			fe.Message = fmt.Sprintf("有 %d 个部门都叫 “%s”，请填写带上级的路径（如 “销售部/华东”）", n, v)
		} else {
			fe.Message = fmt.Sprintf("找不到部门 “%s”，请填写部门名称、编码或带上级的路径（如 “销售部/华东”）", v)
		}
	case kindRef:
		obj := objectTitle(to)
		var names []string // 可用于匹配的字段标题：标题字段、唯一业务字段
		if tf := to.Field(to.TitleField); tf != nil && tf.Type.HasColumn() {
			names = append(names, fieldTitle(tf))
		}
		var keys []string
		for _, k := range to.BusinessKeys() {
			keys = append(keys, fieldTitle(k))
		}
		if n > 1 {
			keys = slices.DeleteFunc(keys, func(k string) bool { return k == m.field })
			if len(keys) > 0 {
				fe.Message = fmt.Sprintf("有 %d 条%s的%s都是 “%s”，请改填%s", n, obj, m.field, v, strings.Join(keys, "或"))
			} else {
				fe.Message = fmt.Sprintf("有 %d 条%s的%s都是 “%s”，请先修改重名的%s，或导入后在页面上选择", n, obj, m.field, v, obj)
			}
		} else {
			fe.Message = fmt.Sprintf("找不到%s “%s”，请填写%s的%s", obj, v, obj, strings.Join(append(names, keys...), "或"))
		}
	}
	return fe
}

func objectTitle(o *model.Object) string {
	if o.Title != "" {
		return o.Title
	}
	return o.Name
}

func fieldTitle(f *model.Field) string {
	if f.Title != "" {
		return f.Title
	}
	return f.Name
}

// matchFields 返回关联目标中用于按名称匹配的列：唯一业务字段（先）与标题字段（后）；加密字段不参与。
func matchFields(to *model.Object) []*model.Field {
	var out []*model.Field
	for _, k := range to.BusinessKeys() {
		if k.Type.HasColumn() && !k.Encrypted {
			out = append(out, k)
		}
	}
	if tf := to.Field(to.TitleField); tf != nil && tf.Type.HasColumn() && !tf.Encrypted && !slices.Contains(out, tf) {
		out = append(out, tf)
	}
	return out
}

// matchRecords 在当前用户可读（RLS）的未删除目标记录中按名称匹配（第 7.12.1 节）：依次按唯一业务字段、标题字段，
// 取第一个有结果的字段。
func (s *Service) matchRecords(ctx context.Context, rc *reqCtx, to *model.Object, keys []string) (map[string]match, error) {
	mf := matchFields(to)
	out := map[string]match{}
	if len(mf) == 0 || len(keys) == 0 {
		return out, nil
	}
	sel := []string{"id"}
	var conds []string
	for _, f := range mf {
		sel = append(sel, query.Ident(f.Name)+"::text")
		conds = append(conds, query.Ident(f.Name)+"::text = ANY($1)")
	}
	sqlText := "SELECT " + strings.Join(sel, ", ") + " FROM " + query.Ident(rc.app.Schema(), to.Name) +
		" WHERE deleted_at IS NULL AND (" + strings.Join(conds, " OR ") + ")"
	type row struct {
		id   uuid.UUID
		vals []*string
	}
	var rows []row
	err := s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
		r, err := tx.Query(ctx, sqlText, keys)
		if err != nil {
			return fmt.Errorf("按名称匹配%s: %w", objectTitle(to), err)
		}
		defer r.Close()
		for r.Next() {
			x := row{vals: make([]*string, len(mf))}
			dst := []any{&x.id}
			for i := range x.vals {
				dst = append(dst, &x.vals[i])
			}
			if err := r.Scan(dst...); err != nil {
				return err
			}
			rows = append(rows, x)
		}
		return r.Err()
	})
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		for i, f := range mf {
			var ids []uuid.UUID
			for _, x := range rows {
				if x.vals[i] != nil && *x.vals[i] == k && !slices.Contains(ids, x.id) {
					ids = append(ids, x.id)
				}
			}
			if len(ids) > 0 {
				out[k] = match{ids: ids, field: fieldTitle(f)}
				break
			}
		}
	}
	return out, nil
}

// ---- 导出 ----

// exportLabels 把一页导出结果中人员、部门、关联的 ID 换成可读名称（第 7.12.2 节）。cache 跨页复用（字段名 → ID → 名称）。
func (s *Service) exportLabels(ctx context.Context, rc *reqCtx, o *model.Object, fields []string, items []map[string]any,
	cache map[string]map[string]string) error {
	for _, name := range fields {
		f := o.Field(name)
		if f == nil {
			continue
		}
		k, to := nameKindOf(rc.app, f)
		if k == kindNone || (k != kindRef && s.d.Directory == nil) {
			continue
		}
		known := cache[name]
		if known == nil {
			known = map[string]string{}
			cache[name] = known
		}
		var ids []uuid.UUID
		for _, it := range items {
			for _, t := range idTokens(it[name]) {
				if _, ok := known[t]; ok {
					continue
				}
				if id, err := uuid.Parse(t); err == nil && !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
		}
		if len(ids) > 0 {
			var labels map[uuid.UUID]string
			var err error
			switch k {
			case kindUser:
				labels, err = s.d.Directory.UserLabels(ctx, ids)
			case kindDept:
				labels, err = s.d.Directory.DepartmentLabels(ctx, ids)
			case kindRef:
				labels, err = s.recordLabels(ctx, rc, to, ids)
			}
			if err != nil {
				return err
			}
			for _, id := range ids {
				l, ok := labels[id]
				if !ok || l == "" {
					l = id.String()
				}
				known[id.String()] = l
			}
		}
		for _, it := range items {
			switch x := it[name].(type) {
			case string:
				if l, ok := known[x]; ok {
					it[name] = l
				}
			case []any:
				out := make([]any, len(x))
				for i, e := range x {
					out[i] = e
					if t, ok := e.(string); ok {
						if l, ok := known[t]; ok {
							out[i] = l
						}
					}
				}
				it[name] = out
			}
		}
	}
	return nil
}

// idTokens 返回查询结果中引用值的 ID 文本（单值、多值）。
func idTokens(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		return tokensOf(x)
	}
	return nil
}

// recordLabels 返回关联目标记录的可读名称：标题字段的值；在可读记录中不唯一时为唯一业务字段的值；名称不能原样解析回
// 同一记录时（与其他记录的业务字段相同等）不给出（调用方输出 ID）。
func (s *Service) recordLabels(ctx context.Context, rc *reqCtx, to *model.Object, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	tf := to.Field(to.TitleField)
	keys := slices.DeleteFunc(matchFields(to), func(f *model.Field) bool { return f == tf })
	if tf == nil || !tf.Type.HasColumn() || tf.Encrypted {
		tf = nil
	}
	if tf == nil && len(keys) == 0 {
		return out, nil
	}
	t := query.Ident(rc.app.Schema(), to.Name)
	sel := []string{"t.id"}
	if tf != nil {
		col := query.Ident(tf.Name)
		sel = append(sel, "t."+col+"::text", "(SELECT count(*) FROM "+t+" x WHERE x."+col+" = t."+col+" AND x.deleted_at IS NULL)")
	} else {
		sel = append(sel, "NULL::text", "0::bigint")
	}
	for _, k := range keys {
		sel = append(sel, "t."+query.Ident(k.Name)+"::text")
	}
	sqlText := "SELECT " + strings.Join(sel, ", ") + " FROM " + t + " t WHERE t.id = ANY($1) AND t.deleted_at IS NULL"
	err := s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
		r, err := tx.Query(ctx, sqlText, ids)
		if err != nil {
			return fmt.Errorf("读取%s的名称: %w", objectTitle(to), err)
		}
		defer r.Close()
		for r.Next() {
			var id uuid.UUID
			var title *string
			var n int64
			kv := make([]*string, len(keys))
			dst := []any{&id, &title, &n}
			for i := range kv {
				dst = append(dst, &kv[i])
			}
			if err := r.Scan(dst...); err != nil {
				return err
			}
			switch {
			case title != nil && *title != "" && n == 1:
				out[id] = *title
			default:
				for _, v := range kv {
					if v != nil && *v != "" {
						out[id] = *v
						break
					}
				}
			}
		}
		return r.Err()
	})
	if err != nil {
		return nil, err
	}
	// 校验往返：名称按导入规则必须解析回同一条记录
	var labels []string
	for _, l := range out {
		if !slices.Contains(labels, l) {
			labels = append(labels, l)
		}
	}
	back, err := s.matchRecords(ctx, rc, to, labels)
	if err != nil {
		return nil, err
	}
	for id, l := range out {
		if m := back[l]; len(m.ids) != 1 || m.ids[0] != id {
			delete(out, id)
		}
	}
	return out, nil
}
