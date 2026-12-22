package dsl

import (
	"encoding/json"
	"math/big"
)

// 字段长度与元素个数的平台上限（ADR-508）：与 PostgreSQL varchar 的上限一致；超过的声明没有实际意义，
// 还会使生成示例、成本估算按天文数字分配内存。
const (
	MaxFieldLength = 10 * 1024 * 1024
	MaxFieldItems  = 10000
)

// checkFieldBounds 检查字段约束是否互相矛盾（没有任何值能满足，ADR-508）与是否超出平台上限。
func (v *validator) checkFieldBounds(d *Document, fp string, s *Schema) {
	limit := func(k string, n *int, max int) bool {
		if n != nil && *n > max {
			v.errorf(CodeFieldType, d, fp+"/"+k, "%s（%d）超过平台上限 %d", k, *n, max)
			return false
		}
		return n != nil
	}
	minL, maxL := limit("minLength", s.MinLength, MaxFieldLength), limit("maxLength", s.MaxLength, MaxFieldLength)
	if minL && maxL && *s.MinLength > *s.MaxLength {
		v.errorf(CodeFieldType, d, fp+"/minLength", "minLength（%d）不能大于 maxLength（%d）：没有值能满足", *s.MinLength, *s.MaxLength)
	}
	minI, maxI := limit("minItems", s.MinItems, MaxFieldItems), limit("maxItems", s.MaxItems, MaxFieldItems)
	if minI && maxI && *s.MinItems > *s.MaxItems {
		v.errorf(CodeFieldType, d, fp+"/minItems", "minItems（%d）不能大于 maxItems（%d）：没有值能满足", *s.MinItems, *s.MaxItems)
	}
	if minI && s.UniqueItems != nil && *s.UniqueItems && s.Items != nil {
		if n := len(s.Items.Enum) + len(s.Items.OneOf); n > 0 && *s.MinItems > n {
			v.errorf(CodeFieldType, d, fp+"/minItems", "minItems（%d）大于不重复元素的个数（枚举只有 %d 个）：没有值能满足", *s.MinItems, n)
		}
	}
	v.checkNumberBounds(d, fp, s)
	if s.Items != nil {
		v.checkFieldBounds(d, fp+"/items", s.Items)
	}
}

func ratOf(n *json.Number) (*big.Rat, bool) {
	if n == nil {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(n.String())
	return r, ok
}

// checkNumberBounds 检查 minimum / maximum / exclusive* / multipleOf 是否留有可取的值。
func (v *validator) checkNumberBounds(d *Document, fp string, s *Schema) {
	lo, hasLo := ratOf(s.Minimum)
	hi, hasHi := ratOf(s.Maximum)
	exLo, hasExLo := ratOf(s.ExclusiveMinimum)
	exHi, hasExHi := ratOf(s.ExclusiveMaximum)
	if hasLo && hasHi && lo.Cmp(hi) > 0 {
		v.errorf(CodeFieldType, d, fp+"/minimum", "minimum（%s）不能大于 maximum（%s）：没有值能满足", s.Minimum, s.Maximum)
		return
	}
	// 下界取较紧的一个（exclusive 在相等时更紧），上界同理。
	lower, lowerEx, lowerKey := lo, false, "minimum"
	if hasExLo && (!hasLo || exLo.Cmp(lo) >= 0) {
		lower, lowerEx, lowerKey, hasLo = exLo, true, "exclusiveMinimum", true
	}
	upper, upperEx, upperKey := hi, false, "maximum"
	if hasExHi && (!hasHi || exHi.Cmp(hi) <= 0) {
		upper, upperEx, upperKey, hasHi = exHi, true, "exclusiveMaximum", true
	}
	if hasLo && hasHi {
		c := lower.Cmp(upper)
		if c > 0 || c == 0 && (lowerEx || upperEx) {
			key := upperKey
			if lowerEx && !upperEx {
				key = lowerKey
			}
			v.errorf(CodeFieldType, d, fp+"/"+key, "%s 与 %s 之间没有值能满足", lowerKey, upperKey)
			return
		}
	}
	m, hasM := ratOf(s.MultipleOf)
	if !hasM {
		return
	}
	if m.Sign() <= 0 {
		v.errorf(CodeFieldType, d, fp+"/multipleOf", "multipleOf 必须大于 0")
		return
	}
	if !hasLo || !hasHi {
		return
	}
	// 最小的 k 使 k·m 落在下界之上，再看 k·m 是否越过上界。
	q := new(big.Rat).Quo(lower, m)
	k := new(big.Int).Quo(q.Num(), q.Denom())
	if q.Sign() > 0 && !q.IsInt() || q.IsInt() && lowerEx {
		k.Add(k, big.NewInt(1))
	}
	cand := new(big.Rat).Mul(new(big.Rat).SetInt(k), m)
	if cand.Cmp(lower) < 0 || cand.Cmp(lower) == 0 && lowerEx {
		cand.Add(cand, m)
	}
	if c := cand.Cmp(upper); c > 0 || c == 0 && upperEx {
		v.errorf(CodeFieldType, d, fp+"/multipleOf", "%s 与 %s 之间没有 multipleOf（%s）的倍数：没有值能满足", lowerKey, upperKey, s.MultipleOf)
	}
}
