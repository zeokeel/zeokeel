package expr

import (
	"errors"
	"math"
	"math/big"
	"strconv"
)

// roundHalfEven 实现 round(x, n)：银行家舍入（half-even），保留 n 位小数（n 可为负）。
// 以 x 的最短十进制表示为准做精确十进制舍入，与 SQL 端 round_half_even(numeric, int)
// 对同一十进制字面量的结果一致（第 6 章、第 8.6 节）。
func roundHalfEven(x float64, n int64) (float64, error) {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return 0, errors.New("round：参数不是有限数")
	}
	if n < -308 || n > 308 {
		return 0, errors.New("round：小数位数超出范围")
	}
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(x, 'g', -1, 64))
	if !ok {
		return 0, errors.New("round：无法解析参数")
	}
	scale := new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(abs64(n)), nil))
	if n >= 0 {
		r.Mul(r, scale)
	} else {
		r.Quo(r, scale)
	}
	// q = trunc(r)，frac = |r - q|
	q := new(big.Int).Quo(r.Num(), r.Denom())
	frac := new(big.Rat).Sub(r, new(big.Rat).SetInt(q))
	frac.Abs(frac)
	half := big.NewRat(1, 2)
	switch c := frac.Cmp(half); {
	case c > 0, c == 0 && q.Bit(0) == 1:
		if r.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	res := new(big.Rat).SetInt(q)
	if n >= 0 {
		res.Quo(res, scale)
	} else {
		res.Mul(res, scale)
	}
	f, _ := res.Float64()
	if f == 0 {
		f = 0 // 去掉 -0
	}
	return f, nil
}

func abs64(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
