package expr

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"cel.dev/cel-go/cel"
)

// Field 描述记录中的一个字段（规格第 5.5.4 节）。Type 为逻辑类型（x-zeokeel-type）。
// MaxLength / MaxItems 为 Schema 中声明的上界，用于成本估算（第 5.15.3 节），0 表示未声明。
type Field struct {
	Name      string
	Type      string
	MaxLength int
	MaxItems  int
}

// Record 描述一条记录（self、oldSelf、child 的结构）。Name 用于生成 CEL 对象类型名。
type Record struct {
	Name   string
	Fields []Field
	// MaxItems 是记录作为 children.<关系名> 列表元素时的列表上界（组成关系 maxItems，成本估算用）；0 表示 1000。
	MaxItems int
}

// field 按名称查找字段。
func (r *Record) field(name string) (Field, bool) {
	for _, f := range r.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

// SystemFields 返回业务表的系统列（第 4.7 节）在 CEL 中可见的部分。
func SystemFields() []Field {
	return []Field{
		{Name: "id", Type: "ref"},
		{Name: "created_at", Type: "datetime"},
		{Name: "created_by", Type: "user"},
		{Name: "updated_at", Type: "datetime"},
		{Name: "updated_by", Type: "user"},
		{Name: "owner_id", Type: "user"},
		{Name: "row_version", Type: "integer"},
		{Name: "deleted_at", Type: "datetime"},
		{Name: "deleted_by", Type: "user"},
	}
}

// celTypeOf 返回逻辑类型在 CEL 中的类型（第 5.5.4 节 "CEL 中的类型" 列）。
func celTypeOf(logical string) (*cel.Type, error) {
	switch logical {
	case "text", "longtext", "richtext", "time", "enum", "user", "department", "ref", "file",
		"email", "phone", "url", "autonumber":
		return cel.StringType, nil
	case "integer":
		return cel.IntType, nil
	case "decimal", "money", "percent":
		return cel.DoubleType, nil
	case "boolean":
		return cel.BoolType, nil
	case "date", "datetime":
		return cel.TimestampType, nil
	case "multienum", "multiuser", "multiref", "multifile":
		return cel.ListType(cel.StringType), nil
	case "json":
		return cel.MapType(cel.StringType, cel.DynType), nil
	}
	return nil, fmt.Errorf("未知的逻辑类型 %q", logical)
}

// Value 把记录的 JSON 表示（第 5.5.4 节 "JSON 表示" 列，或等价的 Go 值）转换为 CEL 绑定值。
// 值为 nil 的字段被省略（第 5.15.1 节：值为 NULL 的字段不出现在 self 中）。
// date 转换为应用时区 loc 当日 00:00 的 timestamp。
func (r *Record) Value(raw map[string]any, loc *time.Location) (map[string]any, error) {
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		f, ok := r.field(k)
		if !ok {
			return nil, fmt.Errorf("记录 %s 没有字段 %s", r.Name, k)
		}
		cv, err := FieldValue(f, v, loc)
		if err != nil {
			return nil, err
		}
		if cv != nil {
			out[k] = cv
		}
	}
	return out, nil
}

// FieldValue 把单个字段的 JSON 表示转换为 CEL 绑定值；v 为 nil 时返回 nil。
func FieldValue(f Field, v any, loc *time.Location) (any, error) {
	if v == nil {
		return nil, nil
	}
	if loc == nil {
		loc = time.UTC
	}
	bad := func() (any, error) {
		return nil, fmt.Errorf("字段 %s（%s）的值 %v 类型不正确", f.Name, f.Type, v)
	}
	switch f.Type {
	case "integer":
		switch x := v.(type) {
		case int:
			return int64(x), nil
		case int32:
			return int64(x), nil
		case int64:
			return x, nil
		case uint64:
			if x > math.MaxInt64 {
				return bad()
			}
			return int64(x), nil
		case float64:
			if x != math.Trunc(x) || math.Abs(x) > 1<<53 {
				return bad()
			}
			return int64(x), nil
		case json.Number:
			n, err := x.Int64()
			if err != nil {
				return bad()
			}
			return n, nil
		case string:
			n, err := strconv.ParseInt(x, 10, 64)
			if err != nil {
				return bad()
			}
			return n, nil
		}
		return bad()
	case "decimal", "money", "percent":
		switch x := v.(type) {
		case float64:
			return x, nil
		case float32:
			return float64(x), nil
		case int:
			return float64(x), nil
		case int64:
			return float64(x), nil
		case json.Number:
			n, err := x.Float64()
			if err != nil {
				return bad()
			}
			return n, nil
		case string:
			n, err := strconv.ParseFloat(x, 64)
			if err != nil {
				return bad()
			}
			return n, nil
		}
		return bad()
	case "boolean":
		if b, ok := v.(bool); ok {
			return b, nil
		}
		return bad()
	case "date":
		switch x := v.(type) {
		case time.Time:
			y, m, d := x.Date()
			return time.Date(y, m, d, 0, 0, 0, 0, loc), nil
		case string:
			d, err := time.ParseInLocation(time.DateOnly, x, loc)
			if err != nil {
				return bad()
			}
			return d, nil
		}
		return bad()
	case "datetime":
		switch x := v.(type) {
		case time.Time:
			return x, nil
		case string:
			d, err := time.Parse(time.RFC3339Nano, x)
			if err != nil {
				return bad()
			}
			return d, nil
		}
		return bad()
	case "multienum", "multiuser", "multiref", "multifile":
		switch x := v.(type) {
		case []string:
			return x, nil
		case []any:
			out := make([]string, len(x))
			for i, e := range x {
				s, ok := e.(string)
				if !ok {
					return bad()
				}
				out[i] = s
			}
			return out, nil
		}
		return bad()
	case "json":
		if m, ok := v.(map[string]any); ok {
			return m, nil
		}
		return bad()
	}
	if _, err := celTypeOf(f.Type); err != nil {
		return nil, err
	}
	if s, ok := v.(string); ok {
		return s, nil
	}
	return bad()
}
