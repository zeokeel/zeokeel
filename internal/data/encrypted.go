package data

import (
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/data/sensitive"
)

// sealedPayload 生成写入第 11 步 jsonb_populate_record 使用的 payload（第 5.5.10 节）：
// cols 中的加密字段替换为密文，并追加盲索引列 _bidx_<字段短码>（bytea 以 \x 十六进制文本表示）。
// 返回追加了盲索引列的列名列表。rec 本身不修改（后续步骤仍使用明文）。
func sealedPayload(o *model.Object, cols []string, rec map[string]any) ([]string, []byte, error) {
	var out map[string]any
	all := cols
	for _, c := range cols {
		f := o.Field(c)
		if f == nil || !f.Encrypted {
			continue
		}
		if f.Crypto == nil {
			return nil, nil, contract.Errorf(contract.CodeInternal, "加密字段 %s 未配置数据密钥", f.Name)
		}
		bcol, err := sensitive.BlindIndexColumn(f.ID)
		if err != nil {
			return nil, nil, contract.Wrap(contract.CodeInternal, err, "加密字段的盲索引列名无效")
		}
		ct, bi, err := f.Crypto.Seal(f.ID, rec[c])
		if err != nil {
			return nil, nil, contract.Wrap(contract.CodeInternal, err, "加密字段 "+f.Name+" 失败")
		}
		if out == nil {
			out = make(map[string]any, len(rec)+2)
			for k, v := range rec {
				out[k] = v
			}
			all = append([]string(nil), cols...)
		}
		out[c] = ct
		if b, ok := bi.([]byte); ok {
			out[bcol] = `\x` + hex.EncodeToString(b)
		} else {
			out[bcol] = nil
		}
		all = append(all, bcol)
	}
	if out == nil {
		out = rec
	}
	payload, err := json.Marshal(out)
	return all, payload, err
}

// maskEncrypted 返回加密字段值替换为 "***" 的记录副本（null 保持 null），用于事件 outbox 的 record（第 5.5.10 节）。
// 流程需要明文时通过能力读取记录（有权限检查）。无加密字段时原样返回。
func maskEncrypted(o *model.Object, rec map[string]any) map[string]any {
	var out map[string]any
	for _, f := range o.Fields {
		if !f.Encrypted || rec[f.Name] == nil {
			continue
		}
		if out == nil {
			out = make(map[string]any, len(rec))
			for k, v := range rec {
				out[k] = v
			}
		}
		out[f.Name] = "***"
	}
	if out == nil {
		return rec
	}
	return out
}

// sealJobPayload 在任务入队前把加密字段的明文换成密文：过滤条件中对加密字段的等值值（eq / ne / in / nin）
// 与 bulk_update 的 values（第 5.5.10 节：platform.job.payload 不落明文）。执行时由 openJobPayload 还原。
func sealJobPayload(o *model.Object, p *jobPayload) error {
	return transformJobPayload(o, p, func(f *model.Field, s string) (string, error) {
		ct, _, err := f.Crypto.Seal(f.ID, s)
		if err != nil {
			return "", err
		}
		return ct.(string), nil
	})
}

// openJobPayload 是 sealJobPayload 的逆操作。
func openJobPayload(o *model.Object, p *jobPayload) error {
	return transformJobPayload(o, p, func(f *model.Field, s string) (string, error) {
		v, err := f.Crypto.Open(s)
		if err != nil {
			return "", err
		}
		pt, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("解密结果不是字符串：%T", v)
		}
		return pt, nil
	})
}

func transformJobPayload(o *model.Object, p *jobPayload, fn func(*model.Field, string) (string, error)) error {
	enc := func(name string) (*model.Field, error) {
		f := o.Field(name)
		if f == nil || !f.Encrypted {
			return nil, nil
		}
		if f.Crypto == nil {
			return nil, contract.Errorf(contract.CodeInternal, "加密字段 %s 未配置数据密钥", f.Name)
		}
		return f, nil
	}
	for k, v := range p.Values {
		f, err := enc(k)
		if err != nil {
			return err
		}
		if s, ok := v.(string); ok && f != nil {
			if p.Values[k], err = fn(f, s); err != nil {
				return contract.Wrap(contract.CodeInternal, err, "处理加密字段 "+f.Name+" 失败")
			}
		}
	}
	if len(p.Filter) == 0 || string(p.Filter) == "null" {
		return nil
	}
	var flt query.Filter
	if err := json.Unmarshal(p.Filter, &flt); err != nil {
		return contract.Wrap(contract.CodeInvalidInput, err, "filter 格式错误")
	}
	changed := false
	var walk func(x *query.Filter) error
	walk = func(x *query.Filter) error {
		if x == nil {
			return nil
		}
		for i := range x.And {
			if err := walk(&x.And[i]); err != nil {
				return err
			}
		}
		for i := range x.Or {
			if err := walk(&x.Or[i]); err != nil {
				return err
			}
		}
		if err := walk(x.Not); err != nil {
			return err
		}
		if x.Field == "" || !sensitive.FilterOpAllowed(x.Op) || x.Op == "is_null" {
			return nil
		}
		f, err := enc(x.Field)
		if err != nil || f == nil {
			return err
		}
		var v any
		if err := json.Unmarshal(x.Value, &v); err != nil {
			return contract.Wrap(contract.CodeInvalidInput, err, "filter 值格式错误")
		}
		conv := func(e any) (any, error) {
			s, ok := e.(string)
			if !ok {
				return e, nil // 非字符串由查询编译器报错
			}
			return fn(f, s)
		}
		switch t := v.(type) {
		case []any:
			for i := range t {
				if t[i], err = conv(t[i]); err != nil {
					return contract.Wrap(contract.CodeInternal, err, "处理加密字段 "+f.Name+" 失败")
				}
			}
		default:
			if v, err = conv(t); err != nil {
				return contract.Wrap(contract.CodeInternal, err, "处理加密字段 "+f.Name+" 失败")
			}
		}
		if x.Value, err = json.Marshal(v); err != nil {
			return err
		}
		changed = true
		return nil
	}
	if err := walk(&flt); err != nil {
		return err
	}
	if changed {
		b, err := json.Marshal(flt)
		if err != nil {
			return err
		}
		p.Filter = b
	}
	return nil
}
