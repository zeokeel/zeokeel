package registry

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 字段错误的 reason（与第 5 章规则错误码一致）。
const (
	ReasonInvalid   = "FieldValueInvalid"
	ReasonRequired  = "FieldValueRequired"
	ReasonForbidden = "FieldValueForbidden"
	ReasonDuplicate = "FieldValueDuplicate"
)

// NormalizedArgs 是第 ④ 步的结果。
type NormalizedArgs struct {
	Args   json.RawMessage // 归一化参数：别名已映射、去掉 idempotency_key、键排序
	Frozen json.RawMessage // 冻结参数：归一化参数 + idempotency_key（确认执行时取回幂等键）
	Key    string          // idempotency_key（只对 Idempotent 能力有效）
	Hash   string          // Args 的 SHA-256（hex）
}

// NormalizeArgs 按调用管道第 ④ 步校验并归一化参数（不做别名映射）：JSON Schema 校验（列出全部错误）、提取幂等键、键排序与哈希。
// 失败时返回 invalid_input 的 *contract.Error。
func (c *Capability) NormalizeArgs(raw json.RawMessage) (*NormalizedArgs, error) {
	a, err := prepareArgs(c, nil, raw)
	if err != nil {
		return nil, err
	}
	return a, nil
}

// prepareArgs 执行调用管道第 ④ 步：别名归一化、JSON Schema 校验（列出全部错误）、提取幂等键、归一化与哈希。
func prepareArgs(c *Capability, aliases map[string]string, raw json.RawMessage) (*NormalizedArgs, *contract.Error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage(`{}`)
	}
	v, err := decodeJSON(raw)
	if err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "参数不是合法的 JSON")
	}
	if v == nil {
		v = map[string]any{}
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, contract.Errorf(contract.CodeInvalidInput, "参数必须是 JSON 对象")
	}
	var fes []contract.FieldError
	for old, cur := range aliases {
		ov, has := obj[old]
		if !has {
			continue
		}
		if _, dup := obj[cur]; dup {
			fes = append(fes, contract.FieldError{Field: old, Reason: ReasonInvalid,
				Message: fmt.Sprintf("字段 %s 已更名为 %s，不能同时提供新旧两个名字", old, cur)})
			continue
		}
		delete(obj, old)
		obj[cur] = ov
	}
	if err := c.ValidateInput(obj); err != nil {
		fes = append(fes, fieldErrors(err)...)
	}
	if len(fes) > 0 {
		sort.SliceStable(fes, func(i, j int) bool { return fes[i].Field < fes[j].Field })
		e := contract.Errorf(contract.CodeInvalidInput, "参数校验失败")
		e.FieldErrors = fes
		e.Hint = "请按 inputSchema 修正参数后重试"
		return nil, e
	}
	keyVal, hasKey := obj[IdempotencyKeyArg]
	delete(obj, IdempotencyKeyArg)
	args, err := json.Marshal(obj) // map 按键排序
	if err != nil {
		return nil, contract.Wrap(contract.CodeInternal, err, "内部错误")
	}
	sum := sha256.Sum256(args)
	p := &NormalizedArgs{Args: args, Frozen: args, Hash: hex.EncodeToString(sum[:])}
	if k, ok := keyVal.(string); ok && hasKey && c.Idempotent {
		p.Key = k
		obj[IdempotencyKeyArg] = k
		if p.Frozen, err = json.Marshal(obj); err != nil {
			return nil, contract.Wrap(contract.CodeInternal, err, "内部错误")
		}
	}
	return p, nil
}

var enPrinter = message.NewPrinter(language.English)

// fieldErrors 把 JSON Schema 校验错误展开为字段级错误（只取叶子错误）。
func fieldErrors(err error) []contract.FieldError {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []contract.FieldError{{Reason: ReasonInvalid, Message: err.Error()}}
	}
	var out []contract.FieldError
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, c := range e.Causes {
				walk(c)
			}
			return
		}
		out = append(out, leafErrors(e)...)
	}
	walk(ve)
	return out
}

func joinPath(loc []string, extra ...string) string {
	return strings.Join(append(append([]string(nil), loc...), extra...), ".")
}

func leafErrors(e *jsonschema.ValidationError) []contract.FieldError {
	field := joinPath(e.InstanceLocation)
	switch k := e.ErrorKind.(type) {
	case *kind.Required:
		out := make([]contract.FieldError, 0, len(k.Missing))
		for _, m := range k.Missing {
			out = append(out, contract.FieldError{Field: joinPath(e.InstanceLocation, m), Reason: ReasonRequired, Message: "缺少必填字段"})
		}
		return out
	case *kind.AdditionalProperties:
		out := make([]contract.FieldError, 0, len(k.Properties))
		for _, p := range k.Properties {
			out = append(out, contract.FieldError{Field: joinPath(e.InstanceLocation, p), Reason: ReasonForbidden, Message: "不允许的字段"})
		}
		return out
	case *kind.FalseSchema:
		return []contract.FieldError{{Field: field, Reason: ReasonForbidden, Message: "不允许的字段"}}
	case *kind.UniqueItems:
		return []contract.FieldError{{Field: field, Reason: ReasonDuplicate,
			Message: fmt.Sprintf("第 %d 项与第 %d 项重复", k.Duplicates[0], k.Duplicates[1])}}
	case *kind.Type:
		return []contract.FieldError{{Field: field, Reason: ReasonInvalid,
			Message: fmt.Sprintf("类型错误：应为 %s，实际为 %s", strings.Join(k.Want, " 或 "), k.Got)}}
	case *kind.Enum, *kind.Const:
		return []contract.FieldError{{Field: field, Reason: ReasonInvalid, Message: "取值不在允许的范围内"}}
	case *kind.Format:
		return []contract.FieldError{{Field: field, Reason: ReasonInvalid, Message: fmt.Sprintf("不是合法的 %s 格式", k.Want)}}
	case *kind.MinLength:
		return []contract.FieldError{{Field: field, Reason: ReasonInvalid, Message: fmt.Sprintf("长度不能少于 %d", k.Want)}}
	case *kind.MaxLength:
		return []contract.FieldError{{Field: field, Reason: ReasonInvalid, Message: fmt.Sprintf("长度不能超过 %d", k.Want)}}
	case *kind.Pattern:
		return []contract.FieldError{{Field: field, Reason: ReasonInvalid, Message: "格式不正确"}}
	}
	return []contract.FieldError{{Field: field, Reason: ReasonInvalid, Message: "取值无效：" + e.ErrorKind.LocalizedString(enPrinter)}}
}
