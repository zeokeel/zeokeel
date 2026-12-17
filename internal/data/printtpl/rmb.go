package printtpl

import (
	"errors"
	"math/big"
	"strings"
)

var (
	cnDigits  = []string{"零", "壹", "贰", "叁", "肆", "伍", "陆", "柒", "捌", "玖"}
	cnSmall   = []string{"", "拾", "佰", "仟"}
	cnSection = []string{"", "万", "亿", "万"}
	// rmbLimit 是可转换的上限（不含）：一亿亿元。
	rmbLimit = new(big.Int).Exp(big.NewInt(10), big.NewInt(16), nil)
)

// rmb 把金额转换为人民币大写（四舍五入到分）：如 1004 → 壹仟零肆元整，10000.10 → 壹万元壹角，0.05 → 伍分。
// 空值返回空串；无法解析或超过 9999 万亿时报错。
func rmb(v any) (string, error) {
	if isEmptyValue(v) {
		return "", nil
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
		return "", nil
	}
	r, _, ok := toRat(v)
	if !ok {
		return "", errors.New("rmb：金额格式不正确")
	}
	s := fixed(r, 2)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	intStr, frac := s[:len(s)-3], s[len(s)-2:]
	n, _ := new(big.Int).SetString(intStr, 10)
	if n.Cmp(rmbLimit) >= 0 {
		return "", errors.New("rmb：金额超出大写范围")
	}
	jiao, fen := int(frac[0]-'0'), int(frac[1]-'0')
	var b strings.Builder
	if neg {
		b.WriteString("负")
	}
	hasInt := n.Sign() > 0
	if hasInt {
		b.WriteString(intCN(intStr))
		b.WriteString("元")
	}
	switch {
	case jiao == 0 && fen == 0:
		if !hasInt {
			return "零元整", nil
		}
		b.WriteString("整")
	case jiao == 0:
		if hasInt {
			b.WriteString("零")
		}
		b.WriteString(cnDigits[fen] + "分")
	default:
		b.WriteString(cnDigits[jiao] + "角")
		if fen > 0 {
			b.WriteString(cnDigits[fen] + "分")
		}
	}
	return b.String(), nil
}

// intCN 把非负整数（十进制串，无前导零）写成大写，不含 "元"。
func intCN(s string) string {
	var b strings.Builder
	zero := false
	L := len(s)
	sectionNonZero := false
	highNonZero := false // 万亿段（第 13–16 位）有非零数字：亿段全零时仍写 "亿"
	for i := 0; i < L; i++ {
		pos := L - 1 - i
		d := int(s[i] - '0')
		if d == 0 {
			zero = true
		} else {
			if zero && b.Len() > 0 {
				b.WriteString("零")
			}
			zero = false
			b.WriteString(cnDigits[d] + cnSmall[pos%4])
			sectionNonZero = true
		}
		if pos%4 == 0 {
			if pos/4 == 3 && sectionNonZero {
				highNonZero = true
			}
			if pos > 0 && (sectionNonZero || (pos/4 == 2 && highNonZero)) {
				b.WriteString(cnSection[pos/4])
			}
			sectionNonZero = false
		}
	}
	return b.String()
}
