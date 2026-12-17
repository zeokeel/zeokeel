package data

import (
	"context"
	"strconv"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// applyLookups 执行带值字段（x-zeokeel-lookup，ADR-064；第 7.5 节第 9 步默认值之后、第 10 步公式之前）：
// 新建时，或修改且来源 ref 改变时，对请求中未提供的带值字段从目标记录拷贝值（快照）。来源为 "parent" 时取组成明细的父记录。
// 来源 ref 被清空时带值字段同样清空；目标不存在或已删除时不改动。
func (s *Service) applyLookups(ctx context.Context, w *wctx, o *model.Object, rec, old, values map[string]any) error {
	for _, f := range o.Fields {
		lk := f.Lookup
		if lk == nil {
			continue
		}
		if _, given := values[f.Name]; given {
			continue
		}
		var src map[string]any
		var err error
		if lk.Ref == model.LookupParent {
			if o.Parent == nil || old != nil {
				continue // 明细的父记录不会改变：只在新建时带值
			}
			if w.composedChild(o) {
				src = w.composed.parentRec
			} else if src, err = s.refTarget(ctx, w, o, o.Parent.FK, rec); err != nil {
				return err
			}
		} else {
			if old != nil && jsonEqual(old[lk.Ref], rec[lk.Ref]) {
				continue
			}
			if rec[lk.Ref] == nil {
				if old != nil {
					delete(rec, f.Name)
				}
				continue
			}
			if src, err = s.refTarget(ctx, w, o, lk.Ref, rec); err != nil {
				return err
			}
		}
		if src == nil {
			continue
		}
		if v, ok := src[lk.Field]; ok && v != nil {
			rec[f.Name] = convertLookup(f, o, v)
		} else {
			delete(rec, f.Name)
		}
	}
	return nil
}

// convertLookup 按目标字段类型转换带值（money ↔ decimal 等同为十进制字符串，JSON 数字的 decimal 保持数字）。
func convertLookup(f *model.Field, _ *model.Object, v any) any {
	switch x := v.(type) {
	case float64:
		if f.Type.DecimalString() && !f.JSONNumber {
			return strconv.FormatFloat(x, 'f', -1, 64)
		}
	case string:
		if f.JSONNumber {
			if n, err := strconv.ParseFloat(x, 64); err == nil {
				return n
			}
		}
	}
	return v
}
