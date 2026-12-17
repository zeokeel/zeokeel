package workflow

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/zeokeel/zeokeel/internal/expr"
)

// SLADef 是对象 spec.sla 的一项（第 5.5.9 节，ADR-091），表达式已编译（self 为对象记录）。
type SLADef struct {
	Name, Title string
	// Calendar 为 SLA 的日历；为空时取 Application.spec.calendar，再为空时取 default。
	Calendar   string
	ObjectID   string
	ObjectName string
	TitleField string
	Start      *expr.Program // 为空表示 true
	Pause      *expr.Program // 为空表示不暂停
	Stop       *expr.Program
	Target     *expr.Program
	WarnBefore time.Duration
	DueField   string
	StateField string
	OnWarn     SLANotify
	OnBreach   SLANotify
	Record     *expr.Record
}

// SLANotify 是预警或超时的通知对象：记录的用户字段与应用角色。
type SLANotify struct {
	ToField string `json:"toField"`
	ToRole  string `json:"toRole"`
}

func (n SLANotify) empty() bool { return n.ToField == "" && n.ToRole == "" }

// writebackFields 返回对象全部 SLA 的写回字段。
func writebackFields(defs []*SLADef) map[string]bool {
	out := map[string]bool{}
	for _, d := range defs {
		if d.DueField != "" {
			out[d.DueField] = true
		}
		if d.StateField != "" {
			out[d.StateField] = true
		}
	}
	return out
}

// slaFieldType 按第 5.5.4 节推断字段的逻辑类型（与 dsl.Schema.LogicalType 一致）；无法推断时返回空串（不出现在 self 中）。
func slaFieldType(m map[string]any) string {
	if t, ok := m["x-zeokeel-type"].(string); ok && t != "" {
		return t
	}
	typ, _ := m["type"].(string)
	format, _ := m["format"].(string)
	switch typ {
	case "string":
		switch format {
		case "date":
			return "date"
		case "date-time":
			return "datetime"
		case "time":
			return "time"
		case "email":
			return "email"
		case "uri":
			return "url"
		case "uuid":
			if m["x-zeokeel-ref"] != nil {
				return "ref"
			}
			return ""
		}
		if m["enum"] != nil || m["oneOf"] != nil {
			return "enum"
		}
		return "text"
	case "integer":
		return "integer"
	case "number":
		return "decimal"
	case "boolean":
		return "boolean"
	case "object":
		return "json"
	}
	return ""
}

// buildSLADefs 编译各对象的 spec.sla，写入 d.SLAs（对象名 → 定义）。
func buildSLADefs(d *AppDefs, objects []Resource, eng *expr.Engine) error {
	for _, r := range objects {
		var s struct {
			TitleField string `json:"titleField"`
			Schema     struct {
				Properties map[string]map[string]any `json:"properties"`
			} `json:"schema"`
			SLA []struct {
				Name       string `json:"name"`
				Title      string `json:"title"`
				Calendar   string `json:"calendar"`
				Start      string `json:"start"`
				Pause      string `json:"pause"`
				Stop       string `json:"stop"`
				Target     string `json:"target"`
				WarnBefore string `json:"warnBefore"`
				Fields     struct {
					Due   string `json:"due"`
					State string `json:"state"`
				} `json:"fields"`
				OnWarn   struct{ Notify SLANotify } `json:"onWarn"`
				OnBreach struct{ Notify SLANotify } `json:"onBreach"`
			} `json:"sla"`
		}
		if err := json.Unmarshal(r.Spec, &s); err != nil || len(s.SLA) == 0 {
			continue
		}
		rec := &expr.Record{Name: r.Metadata.Name, Fields: expr.SystemFields()}
		for name, p := range s.Schema.Properties {
			if t := slaFieldType(p); t != "" {
				f := expr.Field{Name: name, Type: t}
				rec.Fields = append(rec.Fields, f)
			}
		}
		env, err := eng.Env(expr.FormulaDecls(rec), d.Loc)
		if err != nil {
			return fmt.Errorf("对象 %s 的服务时限: %w", r.Metadata.Name, err)
		}
		for _, x := range s.SLA {
			what := fmt.Sprintf("对象 %s 的服务时限 %s", r.Metadata.Name, x.Name)
			def := &SLADef{Name: x.Name, Title: x.Title, Calendar: x.Calendar, ObjectID: r.Metadata.ID, ObjectName: r.Metadata.Name,
				TitleField: s.TitleField, DueField: x.Fields.Due, StateField: x.Fields.State, OnWarn: x.OnWarn.Notify, OnBreach: x.OnBreach.Notify, Record: rec}
			if def.Title == "" {
				def.Title = x.Name
			}
			if x.WarnBefore != "" {
				if def.WarnBefore, err = time.ParseDuration(x.WarnBefore); err != nil {
					return fmt.Errorf("%s 的 warnBefore: %w", what, err)
				}
			}
			for _, c := range []struct {
				dst  **expr.Program
				src  string
				want expr.Result
			}{{&def.Start, x.Start, expr.BoolResult}, {&def.Pause, x.Pause, expr.BoolResult}, {&def.Stop, x.Stop, expr.BoolResult},
				{&def.Target, x.Target, expr.DurationResult}} {
				if *c.dst, err = compileProgram(env, what, c.src, c.want); err != nil {
					return err
				}
			}
			if def.Stop == nil || def.Target == nil {
				return fmt.Errorf("%s 缺少 stop 或 target", what)
			}
			if d.SLAs == nil {
				d.SLAs = map[string][]*SLADef{}
			}
			d.SLAs[r.Metadata.Name] = append(d.SLAs[r.Metadata.Name], def)
		}
	}
	return nil
}
