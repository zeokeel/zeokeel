package data

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
)

// 写入管道第 12 步：multiref 中间表、file / multifile 的 file_link 差异更新（第 13.1.2 节）。

// isSetLink 报告字段的值存放在关联表中（multiref 中间表、multifile 的 file_link），业务表没有列。
func isSetLink(f *model.Field) bool {
	return f.Type == model.TypeMultiref || f.Type == model.TypeMultifile
}

// isFileField 报告字段需要维护 file_link（file 与 multifile）。
func isFileField(f *model.Field) bool {
	return f.Type == model.TypeFile || f.Type == model.TypeMultifile
}

// linkFields 返回对象中需要第 12 步维护的字段。
func linkFields(o *model.Object) []*model.Field {
	var out []*model.Field
	for _, f := range o.Fields {
		if isSetLink(f) || f.Type == model.TypeFile {
			out = append(out, f)
		}
	}
	return out
}

// normalizeSet 把 multiref / multifile 的请求值规范为去重、升序的字符串数组；空数组与 null 为 nil（值为空的字段不出现）。
// 元素不是字符串时原样保留，由 linkErrors 报告。
func normalizeSet(v any) any {
	arr, ok := v.([]any)
	if !ok {
		return v
	}
	var strs []string
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			return v
		}
		if !slices.Contains(strs, s) {
			strs = append(strs, s)
		}
	}
	if len(strs) == 0 {
		return nil
	}
	sort.Strings(strs)
	out := make([]any, len(strs))
	for i, s := range strs {
		out[i] = s
	}
	return out
}

// normalizeLinks 规范请求值中的 multiref / multifile 字段（第 7 步合并前）。
func normalizeLinks(o *model.Object, values map[string]any) {
	for k, v := range values {
		if f := o.Field(k); f != nil && isSetLink(f) {
			values[k] = normalizeSet(v)
		}
	}
}

// setIDs 把规范化后的值转换为 UUID 列表；非法元素返回错误。
func setIDs(v any) ([]uuid.UUID, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case string:
		id, err := uuid.Parse(x)
		if err != nil {
			return nil, err
		}
		return []uuid.UUID{id}, nil
	case []any:
		out := make([]uuid.UUID, 0, len(x))
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("元素不是字符串")
			}
			id, err := uuid.Parse(s)
			if err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, nil
	}
	return nil, fmt.Errorf("值必须是 ID 数组")
}

// linkErrors 是第 10 步中关联字段的校验：ID 格式、multifile 文件数上限（第 13.1.2 节）。
func linkErrors(o *model.Object, rec map[string]any) []contract.FieldError {
	var errs []contract.FieldError
	for _, f := range linkFields(o) {
		v, ok := rec[f.Name]
		if !ok || v == nil {
			continue
		}
		ids, err := setIDs(v)
		if err != nil || (f.Type == model.TypeFile && len(ids) != 1) {
			errs = append(errs, contract.FieldError{Field: f.Name, Reason: "FieldValueInvalid", Message: "字段 " + f.Name + " 的值必须是 ID（uuid）"})
			continue
		}
		if f.Type == model.TypeMultifile && len(ids) > f.FileMaxCount() {
			errs = append(errs, contract.FieldError{Field: f.Name, Reason: "FieldValueInvalid",
				Message: fmt.Sprintf("字段 %s 最多 %d 个文件", f.Name, f.FileMaxCount())})
		}
	}
	return errs
}

// requireLinker 检查请求写入附件字段时已注入 Linker。
func (s *Service) requireLinker(o *model.Object, values map[string]any) error {
	if s.d.Linker != nil {
		return nil
	}
	for k := range values {
		if f := o.Field(k); f != nil && isFileField(f) {
			e := contract.Errorf(contract.CodeUnavailable, "附件服务不可用，暂不能写入字段 %s", k)
			e.Retryable = true
			return e
		}
	}
	return nil
}

// loadLinks 读取记录的 multiref / multifile 值（升序），写入 rec。
func (s *Service) loadLinks(ctx context.Context, tx pgx.Tx, app *model.App, o *model.Object, id uuid.UUID, rec map[string]any) error {
	for _, f := range o.Fields {
		if !isSetLink(f) {
			continue
		}
		var ids []uuid.UUID
		var err error
		if f.Type == model.TypeMultiref {
			err = tx.QueryRow(ctx, "SELECT coalesce(array_agg(m.target_id ORDER BY m.target_id), '{}') FROM "+query.Ident(app.Schema(), f.M2MTable)+
				" m WHERE m.source_id = $1", id).Scan(&ids)
		} else {
			err = tx.QueryRow(ctx, "SELECT coalesce(array_agg(l.file_id ORDER BY l.file_id), '{}') FROM "+query.Ident(app.SysSchema(), "file_link")+
				" l WHERE l.object_id = $1 AND l.record_id = $2 AND l.field_id = $3", o.ID, id, f.ID).Scan(&ids)
		}
		if err != nil {
			return fmt.Errorf("读取关联 %s: %w", f.Name, err)
		}
		delete(rec, f.Name)
		if len(ids) > 0 {
			v := make([]any, len(ids))
			for i, x := range ids {
				v[i] = x.String()
			}
			rec[f.Name] = v
		}
	}
	return nil
}

// carryLinks 把 src 中的 multiref / multifile 值复制到 dst（RETURNING 的行不含这些字段）。
func carryLinks(o *model.Object, src, dst map[string]any) {
	if dst == nil {
		return
	}
	for _, f := range o.Fields {
		if !isSetLink(f) {
			continue
		}
		if v, ok := src[f.Name]; ok && v != nil {
			dst[f.Name] = v
		} else {
			delete(dst, f.Name)
		}
	}
}

func diffIDs(old, cur []uuid.UUID) (added, removed []uuid.UUID) {
	for _, id := range cur {
		if !slices.Contains(old, id) {
			added = append(added, id)
		}
	}
	for _, id := range old {
		if !slices.Contains(cur, id) {
			removed = append(removed, id)
		}
	}
	return added, removed
}

// writeLinks 执行第 12 步：对 touched 中的关联字段按 old → rec 做差异更新。
// 新增的文件先经 Linker.CheckFiles 校验；移除的文件在删除 file_link 后交给 Linker.ReleaseUnlinked。
func (s *Service) writeLinks(ctx context.Context, w *wctx, o *model.Object, id uuid.UUID, old, rec map[string]any, touched func(string) bool) error {
	var released []uuid.UUID
	for _, f := range linkFields(o) {
		if !touched(f.Name) {
			continue
		}
		before, err := setIDs(old[f.Name])
		if err != nil {
			return err
		}
		after, err := setIDs(rec[f.Name])
		if err != nil {
			return contract.Errorf(contract.CodeValidationFailed, "字段 %s 的值必须是 ID", f.Name)
		}
		added, removed := diffIDs(before, after)
		if len(added) == 0 && len(removed) == 0 {
			continue
		}
		if f.Type == model.TypeMultiref {
			tbl := query.Ident(w.app.Schema(), f.M2MTable)
			if len(removed) > 0 {
				if _, err := w.tx.Exec(ctx, "DELETE FROM "+tbl+" WHERE source_id = $1 AND target_id = ANY($2)", id, removed); err != nil {
					return fmt.Errorf("删除关联 %s: %w", f.Name, err)
				}
			}
			if len(added) > 0 {
				if _, err := w.tx.Exec(ctx, "INSERT INTO "+tbl+" (source_id, target_id) SELECT $1, x FROM unnest($2::uuid[]) x ON CONFLICT DO NOTHING", id, added); err != nil {
					return fmt.Errorf("写入关联 %s: %w", f.Name, err)
				}
			}
			continue
		}
		if s.d.Linker == nil {
			return s.requireLinker(o, map[string]any{f.Name: nil})
		}
		link := query.Ident(w.app.SysSchema(), "file_link")
		if len(added) > 0 {
			if err := s.d.Linker.CheckFiles(ctx, w.tx, w.app.Ref(), o.ID, f.ID, w.actor, added); err != nil {
				return err
			}
			if _, err := w.tx.Exec(ctx, "INSERT INTO "+link+" (file_id, object_id, record_id, field_id) SELECT x, $2, $3, $4 FROM unnest($1::uuid[]) x ON CONFLICT DO NOTHING",
				added, o.ID, id, f.ID); err != nil {
				return fmt.Errorf("写入 file_link %s: %w", f.Name, err)
			}
		}
		if len(removed) > 0 {
			if _, err := w.tx.Exec(ctx, "DELETE FROM "+link+" WHERE file_id = ANY($1) AND object_id = $2 AND record_id = $3 AND field_id = $4",
				removed, o.ID, id, f.ID); err != nil {
				return fmt.Errorf("删除 file_link %s: %w", f.Name, err)
			}
			released = append(released, removed...)
		}
	}
	if len(released) > 0 {
		if err := s.d.Linker.ReleaseUnlinked(ctx, w.tx, w.app.Ref(), released); err != nil {
			return err
		}
	}
	return nil
}
