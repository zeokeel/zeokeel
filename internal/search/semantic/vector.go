package semantic

import (
	"strconv"
	"strings"
)

// FormatVector 返回 pgvector 的文本表示 "[x1,x2,…]"，在 SQL 中以 $n::vector 传入。
// 不引入 pgvector-go（第 19 章）：只需写入与距离运算，文本格式即可。
func FormatVector(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}
