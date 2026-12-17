// Package bi 生成 BI 视图（规格第 6.18 节）：由 DSL 与物理模型得到视图定义（physical.View），
// 比较新旧模型得到 switch 事务中的重建语句，并提供 <app>.bi.credentials.reset 能力。
package bi

import (
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// SystemColumns 是 BI 视图中出现的系统列（第 6.18 节），顺序即视图列顺序。
var SystemColumns = []string{"id", "created_at", "created_by", "updated_at", "updated_by", "owner_id"}

// M2MColumns 是中间表视图的列。
var M2MColumns = []string{"source_id", "target_id"}

// Enabled 报告应用是否开启 BI（Application.spec.bi.enabled）。
func Enabled(app *dsl.App) bool {
	return app != nil && app.Application != nil && app.Application.Spec.BI != nil && app.Application.Spec.BI.Enabled
}

// Views 由已校验的 DSL 与其物理模型生成 BI 视图定义（写入 Model.BIViews）。未开启 BI 时返回空切片。
// 顺序：按 DSL 中对象顺序，每个对象视图之后是它的中间表视图（按字段顺序）。
// 视图名超过 63 字节时报错（PG 会静默截断，不能依赖；DSL 校验第 4 步本应已拒绝）。
func Views(app *dsl.App, m *physical.Model) ([]*physical.View, error) {
	out := []*physical.View{}
	if !Enabled(app) {
		return out, nil
	}
	for _, o := range app.Objects {
		t := m.Tables[o.Metadata.ID]
		if t == nil && m.External[o.Metadata.ID] != nil {
			continue // 外部对象没有表，不生成 BI 视图（第 10.9.6 节）
		}
		if t == nil {
			return nil, fmt.Errorf("物理模型缺少对象 %s 的表", o.Metadata.Name)
		}
		name := naming.BIViewName(o.Metadata.Name)
		if err := checkLen(name); err != nil {
			return nil, err
		}
		include := map[string]bool{}
		if o.Spec.BI != nil {
			for _, n := range o.Spec.BI.IncludeSensitive {
				include[n] = true
			}
		}
		v := &physical.View{Name: name, Source: o.Metadata.ID, Columns: append([]string{}, SystemColumns...)}
		var m2m []*physical.View
		for _, p := range o.Spec.Schema.Properties {
			if lt, _ := p.Schema.LogicalType(); lt == dsl.TypeMultiref {
				if m.M2M[p.Schema.XID] == nil {
					return nil, fmt.Errorf("物理模型缺少字段 %s.%s 的中间表", o.Metadata.Name, p.Name)
				}
				n, err := naming.BIM2MViewName(o.Metadata.Name, p.Name)
				if err != nil {
					return nil, err
				}
				m2m = append(m2m, &physical.View{Name: n, Source: p.Schema.XID, Columns: append([]string{}, M2MColumns...)})
				continue
			}
			if p.Schema.IsEncrypted() || (p.Schema.IsSensitive() && !include[p.Name]) {
				continue // 加密字段一律排除（第 5.5.10 节）
			}
			c := t.ColumnByField(p.Schema.XID)
			if c == nil || strings.HasPrefix(c.Name, "_") {
				continue // multifile 等不建列的字段；_trash_ / _mig_ 列不出现
			}
			v.Columns = append(v.Columns, c.Name)
		}
		out = append(out, v)
		out = append(out, m2m...)
	}
	return out, nil
}

func checkLen(name string) error {
	if len(name) > naming.MaxIdentifierBytes {
		return fmt.Errorf("BI 视图名 %q 为 %d 字节，超过 %d 字节，请缩短名称", name, len(name), naming.MaxIdentifierBytes)
	}
	return nil
}
