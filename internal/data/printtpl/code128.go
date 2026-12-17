package printtpl

import (
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"html/template"
	"strings"
)

// code128Patterns 是 Code 128 的 107 个码型（条、空交替的模块宽度），下标即码值；106 为终止符（含末尾 2 模块终止条）。
var code128Patterns = [...]string{
	"212222", "222122", "222221", "121223", "121322", "131222", "122213", "122312", "132212", "221213",
	"221312", "231212", "112232", "122132", "122231", "113222", "123122", "123221", "223211", "221132",
	"221231", "213212", "223112", "312131", "311222", "321122", "321221", "312212", "322112", "322211",
	"212123", "212321", "232121", "111323", "131123", "131321", "112313", "132113", "132311", "211313",
	"231113", "231311", "112133", "112331", "132131", "113123", "113321", "133121", "313121", "211331",
	"231131", "213113", "213311", "213131", "311123", "311321", "331121", "312113", "312311", "332111",
	"314111", "221411", "431111", "111224", "111422", "121124", "121421", "141122", "141221", "112214",
	"112412", "122114", "122411", "142112", "142211", "241211", "221114", "413111", "241112", "134111",
	"111242", "121142", "121241", "114212", "124112", "124211", "411212", "421112", "421211", "212141",
	"214121", "412121", "111143", "111341", "131141", "114113", "114311", "411113", "411311", "113141",
	"114131", "311141", "411131", "211412", "211214", "211232", "2331112",
}

const (
	c128CodeC  = 99
	c128CodeB  = 100
	c128StartB = 104
	c128StartC = 105
	c128Stop   = 106
)

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// digitRun 返回从 i 开始的连续数字个数。
func digitRun(s string, i int) int {
	n := 0
	for i+n < len(s) && isDigit(s[i+n]) {
		n++
	}
	return n
}

// code128Codes 把文本编码为码值序列（含起始符、校验位与终止符）。只支持可打印 ASCII（32–126），
// 在字符集 B 与 C 之间自动切换：开头或结尾至少 4 位、中间至少 6 位连续数字时用 C（两位一码）。
func code128Codes(s string) ([]int, error) {
	if s == "" {
		return nil, errors.New("条码内容不能为空")
	}
	if len(s) > 80 {
		return nil, errors.New("条码内容最多 80 个字符")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 32 || s[i] > 126 {
			return nil, fmt.Errorf("条码只支持英文字母、数字与常用符号：%q", s)
		}
	}
	useC := func(i int) bool {
		n := digitRun(s, i)
		if i+n == len(s) || i == 0 {
			return n >= 4
		}
		return n >= 6
	}
	var codes []int
	set := byte(0)
	i := 0
	for i < len(s) {
		if useC(i) {
			n := digitRun(s, i)
			if n%2 == 1 {
				// 奇数位：第一位用 B 编码
				if set != 'B' {
					codes = append(codes, startOrSwitch(set, 'B'))
					set = 'B'
				}
				codes = append(codes, int(s[i])-32)
				i++
				n--
			}
			if set != 'C' {
				codes = append(codes, startOrSwitch(set, 'C'))
				set = 'C'
			}
			for ; n > 0; n -= 2 {
				codes = append(codes, int(s[i]-'0')*10+int(s[i+1]-'0'))
				i += 2
			}
			continue
		}
		if set != 'B' {
			codes = append(codes, startOrSwitch(set, 'B'))
			set = 'B'
		}
		codes = append(codes, int(s[i])-32)
		i++
	}
	sum := codes[0]
	for k := 1; k < len(codes); k++ {
		sum += k * codes[k]
	}
	return append(codes, sum%103, c128Stop), nil
}

func startOrSwitch(from, to byte) int {
	switch {
	case from == 0 && to == 'B':
		return c128StartB
	case from == 0:
		return c128StartC
	case to == 'B':
		return c128CodeB
	default:
		return c128CodeC
	}
}

// barcode 生成 Code 128 条码图片（内联 SVG data URI），下方带可读文本。
func barcode(v any) (template.HTML, error) {
	s := strings.TrimSpace(fmt.Sprint(valueOrEmpty(v)))
	if s == "" {
		return "", nil // 空值不生成条码
	}
	codes, err := code128Codes(s)
	if err != nil {
		return "", err
	}
	const quiet, h, textH = 10, 50, 14
	var bars strings.Builder
	x := quiet
	for _, c := range codes {
		for k, w := range code128Patterns[c] {
			n := int(w - '0')
			if k%2 == 0 {
				fmt.Fprintf(&bars, `<rect x="%d" y="0" width="%d" height="%d"/>`, x, n, h)
			}
			x += n
		}
	}
	width := x + quiet
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" shape-rendering="crispEdges">`+
		`<rect width="100%%" height="100%%" fill="#fff"/><g fill="#000">%s</g>`+
		`<text x="%d" y="%d" font-family="monospace" font-size="11" text-anchor="middle" fill="#000">%s</text></svg>`,
		width, h+textH, width, h+textH, bars.String(), width/2, h+textH-2, html.EscapeString(s))
	return imgTag("zk-barcode", s, svg), nil
}

// imgTag 输出内联 SVG 图片标签。
func imgTag(class, alt, svg string) template.HTML {
	return template.HTML(fmt.Sprintf(`<img class="%s" alt="%s" src="data:image/svg+xml;base64,%s">`,
		class, html.EscapeString(alt), base64.StdEncoding.EncodeToString([]byte(svg))))
}

// valueOrEmpty 把 nil 转为空串。
func valueOrEmpty(v any) any {
	if isEmptyValue(v) {
		return ""
	}
	return v
}
