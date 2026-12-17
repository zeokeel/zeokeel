package expr

import (
	"errors"
	"fmt"
	"reflect"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

// userTypeName 是 user 变量的 CEL 对象类型名（第 5.15.1 节）。
const userTypeName = "zeokeel.User"

// objFields 描述一个平台对象类型（记录或 user）的字段。
type objFields struct {
	names []string
	types map[string]*cel.Type
}

// provider 在 cel-go 的类型注册表之上增加平台对象类型：记录按字段声明类型，
// 使编译期能发现未定义字段与类型错误；运行时值为 map[string]any（值为 NULL 的字段不出现）。
type provider struct {
	*types.Registry
	objs map[string]*objFields
}

func newProvider() (*provider, error) {
	reg, err := types.NewRegistry()
	if err != nil {
		return nil, err
	}
	p := &provider{Registry: reg, objs: map[string]*objFields{}}
	p.objs[userTypeName] = &objFields{
		names: []string{"id", "roles", "departments", "primaryDepartment", "level", "company", "companies"},
		types: map[string]*cel.Type{
			"id": cel.StringType, "roles": cel.ListType(cel.StringType),
			"departments": cel.ListType(cel.StringType), "primaryDepartment": cel.StringType, "level": cel.IntType,
			"company": cel.StringType, "companies": cel.ListType(cel.StringType), // ADR-095
		},
	}
	return p, nil
}

// addRecord 注册记录类型并返回其 CEL 类型。
func (p *provider) addRecord(prefix string, r *Record) (*cel.Type, error) {
	name := prefix + "." + r.Name
	if r.Name == "" {
		name = prefix
	}
	of := &objFields{types: map[string]*cel.Type{}}
	for _, f := range r.Fields {
		t, err := celTypeOf(f.Type)
		if err != nil {
			return nil, fmt.Errorf("字段 %s：%w", f.Name, err)
		}
		if _, dup := of.types[f.Name]; dup {
			return nil, fmt.Errorf("字段 %s 重复", f.Name)
		}
		of.names = append(of.names, f.Name)
		of.types[f.Name] = t
	}
	p.objs[name] = of
	return types.NewObjectType(name), nil
}

// FindStructType 实现 types.Provider。
func (p *provider) FindStructType(name string) (*types.Type, bool) {
	if _, ok := p.objs[name]; ok {
		return types.NewTypeTypeWithParam(types.NewObjectType(name)), true
	}
	return p.Registry.FindStructType(name)
}

// FindStructFieldNames 实现 types.Provider。
func (p *provider) FindStructFieldNames(name string) ([]string, bool) {
	if o, ok := p.objs[name]; ok {
		return o.names, true
	}
	return p.Registry.FindStructFieldNames(name)
}

// FindStructFieldType 实现 types.Provider。
func (p *provider) FindStructFieldType(name, field string) (*types.FieldType, bool) {
	o, ok := p.objs[name]
	if !ok {
		return p.Registry.FindStructFieldType(name, field)
	}
	t, ok := o.types[field]
	if !ok {
		return nil, false
	}
	return &types.FieldType{
		Type: t,
		IsSet: func(obj any) bool {
			m, ok := obj.(map[string]any)
			if !ok {
				return false
			}
			v, ok := m[field]
			return ok && v != nil
		},
		GetFrom: func(obj any) (any, error) {
			m, ok := obj.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("无法从 %T 读取字段 %s", obj, field)
			}
			v, ok := m[field]
			if !ok || v == nil {
				return nil, &NullFieldError{Type: name, Field: field}
			}
			return v, nil
		},
	}, true
}

// NewValue 实现 types.Provider：平台对象类型不能在表达式中构造。
func (p *provider) NewValue(name string, fields map[string]ref.Val) ref.Val {
	if _, ok := p.objs[name]; ok {
		return types.NewErr("不能在表达式中构造 %s", name)
	}
	return p.Registry.NewValue(name, fields)
}

// NullFieldError 是访问对象中值为 NULL（不出现）的字段时的求值错误。
type NullFieldError struct {
	Type  string // CEL 对象类型名
	Field string
}

func (e *NullFieldError) Error() string {
	return fmt.Sprintf("字段 %s 没有值（NULL 字段请先用 has() 判断）", e.Field)
}

// IsRecordNullField 报告 err 是否由访问记录（self、oldSelf、child 等）中值为 NULL 的字段引起。
// user 等非记录对象的缺失字段不算（第 5.5.5 节：校验规则遇到这类错误时跳过该规则）。
func IsRecordNullField(err error) bool {
	var nf *NullFieldError
	return errors.As(err, &nf) && nf.Type != userTypeName
}

// objVal 是平台对象类型的运行时值。
type objVal struct {
	typ     *types.Type
	m       map[string]any
	adapter types.Adapter
}

func (o *objVal) ConvertToNative(t reflect.Type) (any, error) {
	if reflect.TypeOf(o.m).AssignableTo(t) {
		return o.m, nil
	}
	return nil, fmt.Errorf("不能把 %s 转换为 %v", o.typ.TypeName(), t)
}

func (o *objVal) ConvertToType(t ref.Type) ref.Val {
	if t == types.TypeType {
		return o.typ
	}
	if t.TypeName() == o.typ.TypeName() {
		return o
	}
	return types.NewErr("不能把 %s 转换为 %s", o.typ.TypeName(), t.TypeName())
}

func (o *objVal) Equal(other ref.Val) ref.Val {
	ov, ok := other.(*objVal)
	if !ok || ov.typ.TypeName() != o.typ.TypeName() {
		return types.False
	}
	return o.adapter.NativeToValue(o.m).Equal(o.adapter.NativeToValue(ov.m))
}

func (o *objVal) Type() ref.Type { return o.typ }
func (o *objVal) Value() any     { return o.m }
