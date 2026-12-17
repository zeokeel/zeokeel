package printtpl

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

// toRat 把字符串（数据库 decimal / money 的 JSON 表示）或数值转换为精确有理数，并返回小数位数。
// 空值返回 ok = false。
func toRat(v any) (r *big.Rat, scale int, ok bool) {
	var s string
	if isEmptyValue(v) {
		return nil, 0, false
	}
	switch x := v.(type) {
	case nil:
		return nil, 0, false
	case string:
		s = strings.TrimSpace(x)
	case json.Number:
		s = string(x)
	case float64:
		s = strconv.FormatFloat(x, 'f', -1, 64)
	case float32:
		s = strconv.FormatFloat(float64(x), 'f', -1, 32)
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		s = fmt.Sprint(x)
	default:
		return nil, 0, false
	}
	if s == "" {
		return nil, 0, false
	}
	r, good := new(big.Rat).SetString(s)
	if !good {
		return nil, 0, false
	}
	if i := strings.IndexByte(s, '.'); i >= 0 {
		scale = len(s) - i - 1
		if e := strings.IndexAny(s, "eE"); e > i {
			scale = e - i - 1
		}
	}
	return r, scale, true
}

// fixed 按小数位四舍五入（远离零）输出定点小数字符串。
func fixed(r *big.Rat, digits int) string {
	neg := r.Sign() < 0
	a := new(big.Rat).Abs(r)
	pow := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil)
	n := new(big.Int).Mul(a.Num(), pow)
	q, m := new(big.Int).QuoRem(n, a.Denom(), new(big.Int))
	if new(big.Int).Mul(m, big.NewInt(2)).Cmp(a.Denom()) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	s := q.String()
	if digits > 0 {
		if len(s) <= digits {
			s = strings.Repeat("0", digits-len(s)+1) + s
		}
		s = s[:len(s)-digits] + "." + s[len(s)-digits:]
	}
	if neg && strings.Trim(s, "0.") != "" {
		s = "-" + s
	}
	return s
}

// group 给定点小数的整数部分加千分位。
func group(s string) string {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	intPart, frac := s, ""
	if i := strings.IndexByte(s, '.'); i >= 0 {
		intPart, frac = s[:i], s[i:]
	}
	var b strings.Builder
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	out := b.String() + frac
	if neg {
		out = "-" + out
	}
	return out
}

// trimZeros 去掉小数末尾的 0（及多余的小数点）。
func trimZeros(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// emptyValue 代替记录中的 null：模板可以继续取下级字段（.record.supplier.title 为空串），
// 打印为空串，if / default 视为空。
type emptyValue map[string]any

// String 输出空串。
func (emptyValue) String() string { return "" }

// normalize 把 nil 换成 emptyValue（只处理第一层，嵌套对象保留原值）。
func normalize(r Record) Record {
	if r == nil {
		return Record{}
	}
	out := make(Record, len(r))
	for k, v := range r {
		if v == nil {
			out[k] = emptyValue(nil)
		} else {
			out[k] = v
		}
	}
	return out
}

// isEmptyValue 报告 v 是否为 nil 或 emptyValue。
func isEmptyValue(v any) bool {
	if v == nil {
		return true
	}
	_, ok := v.(emptyValue)
	return ok
}
