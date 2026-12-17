package printtpl

import (
	"errors"
	"fmt"
	"html/template"
	"strings"
)

// 二维码（ISO/IEC 18004）：字节模式，纠错等级 M，版本 1–10，按惩罚分在 8 种掩码中选最优。

// qrECM 是各版本纠错 M 的分块：每块纠错码字数、短块数、短块数据码字数、长块数（长块多 1 个数据码字）。
var qrECM = [11]struct{ ec, n1, d1, n2 int }{
	{},
	{10, 1, 16, 0}, {16, 1, 28, 0}, {26, 1, 44, 0}, {18, 2, 32, 0}, {24, 2, 43, 0},
	{16, 4, 27, 0}, {18, 4, 31, 0}, {22, 2, 38, 2}, {22, 3, 36, 2}, {26, 4, 43, 1},
}

// qrAlign 是各版本对齐图案中心坐标。
var qrAlign = [11][]int{
	{}, {}, {6, 18}, {6, 22}, {6, 26}, {6, 30}, {6, 34}, {6, 22, 38}, {6, 24, 42}, {6, 26, 46}, {6, 28, 50},
}

const qrMaxVersion = 10

func qrDataCodewords(v int) int {
	e := qrECM[v]
	return e.n1*e.d1 + e.n2*(e.d1+1)
}

// qrBlocks 返回各块的数据码字数（短块在前）。
func qrBlocks(v int) []int {
	e := qrECM[v]
	var out []int
	for i := 0; i < e.n1; i++ {
		out = append(out, e.d1)
	}
	for i := 0; i < e.n2; i++ {
		out = append(out, e.d1+1)
	}
	return out
}

func qrCountBits(v int) int {
	if v >= 10 {
		return 16
	}
	return 8
}

// qrVersionFor 返回能容纳 n 字节的最小版本。
func qrVersionFor(n int) (int, error) {
	for v := 1; v <= qrMaxVersion; v++ {
		if 4+qrCountBits(v)+8*n <= qrDataCodewords(v)*8 {
			return v, nil
		}
	}
	return 0, fmt.Errorf("二维码内容过长（%d 字节），最多 213 字节", n)
}

// --- GF(256) 与里德-所罗门 ---

func gfMul(x, y byte) byte {
	var z int
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>i)&1) * int(x)
	}
	return byte(z)
}

func rsDivisor(degree int) []byte {
	r := make([]byte, degree)
	r[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := range r {
			r[j] = gfMul(r[j], root)
			if j+1 < len(r) {
				r[j] ^= r[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return r
}

// rsRemainder 计算数据码字的 ecLen 个纠错码字。
func rsRemainder(data []byte, ecLen int) []byte {
	div := rsDivisor(ecLen)
	r := make([]byte, ecLen)
	for _, b := range data {
		f := b ^ r[0]
		copy(r, r[1:])
		r[len(r)-1] = 0
		for i := range r {
			r[i] ^= gfMul(div[i], f)
		}
	}
	return r
}

// --- 格式与版本信息 ---

// qrFormatBits 返回纠错 M（格式位 00）与掩码 m 的 15 位格式信息（已与 101010000010010 异或）。
func qrFormatBits(mask int) int {
	data := 0<<3 | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	return (data<<10 | rem) ^ 0x5412
}

// qrVersionBits 返回版本 7 及以上的 18 位版本信息。
func qrVersionBits(v int) int {
	rem := v
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	return v<<12 | rem
}

// --- 矩阵 ---

type qrCode struct {
	version, size, mask int
	codewords           []byte
	mod                 [][]bool
	fn                  [][]bool
}

// at 返回 (x 列, y 行) 是否为深色。
func (q *qrCode) at(x, y int) bool { return q.mod[y][x] }

func newGrid(n int) [][]bool {
	g := make([][]bool, n)
	for i := range g {
		g[i] = make([]bool, n)
	}
	return g
}

func (q *qrCode) setFn(x, y int, dark bool) {
	q.mod[y][x] = dark
	q.fn[y][x] = true
}

// drawFunction 绘制定位、分隔、时序、对齐图案，并为格式与版本信息预留位置（先写占位）。
func (q *qrCode) drawFunction() {
	n := q.size
	for i := 0; i < n; i++ {
		q.setFn(6, i, i%2 == 0)
		q.setFn(i, 6, i%2 == 0)
	}
	finder := func(cx, cy int) {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := cx+dx, cy+dy
				if x < 0 || y < 0 || x >= n || y >= n {
					continue
				}
				d := max(iabs(dx), iabs(dy))
				q.setFn(x, y, d != 2 && d != 4)
			}
		}
	}
	finder(3, 3)
	finder(n-4, 3)
	finder(3, n-4)
	al := qrAlign[q.version]
	for i, ay := range al {
		for j, ax := range al {
			if (i == 0 && j == 0) || (i == 0 && j == len(al)-1) || (i == len(al)-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					q.setFn(ax+dx, ay+dy, max(iabs(dx), iabs(dy)) != 1)
				}
			}
		}
	}
	q.drawFormat(0)
	if q.version >= 7 {
		bits := qrVersionBits(q.version)
		for i := 0; i < 18; i++ {
			dark := (bits>>i)&1 == 1
			a, b := n-11+i%3, i/3
			q.setFn(a, b, dark)
			q.setFn(b, a, dark)
		}
	}
}

// drawFormat 写入两份格式信息与暗模块。
func (q *qrCode) drawFormat(mask int) {
	bits := qrFormatBits(mask)
	bit := func(i int) bool { return (bits>>i)&1 == 1 }
	n := q.size
	for i := 0; i <= 5; i++ {
		q.setFn(8, i, bit(i))
	}
	q.setFn(8, 7, bit(6))
	q.setFn(8, 8, bit(7))
	q.setFn(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		q.setFn(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		q.setFn(n-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		q.setFn(8, n-15+i, bit(i))
	}
	q.setFn(8, n-8, true)
}

// drawCodewords 按之字形从右下角开始放置码字比特（跳过功能区）。
func (q *qrCode) drawCodewords(data []byte) {
	n := q.size
	i := 0
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < n; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = n - 1 - vert
				}
				if !q.fn[y][x] && i < len(data)*8 {
					q.mod[y][x] = (data[i>>3]>>(7-i&7))&1 == 1
					i++
				}
			}
		}
	}
}

// qrMask 报告掩码 m 在 (x, y) 处是否翻转。
func qrMask(m, x, y int) bool {
	switch m {
	case 0:
		return (x+y)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (x+y)%3 == 0
	case 4:
		return (x/3+y/2)%2 == 0
	case 5:
		return x*y%2+x*y%3 == 0
	case 6:
		return (x*y%2+x*y%3)%2 == 0
	default:
		return ((x+y)%2+x*y%3)%2 == 0
	}
}

func (q *qrCode) applyMask(m int) {
	for y := 0; y < q.size; y++ {
		for x := 0; x < q.size; x++ {
			if !q.fn[y][x] && qrMask(m, x, y) {
				q.mod[y][x] = !q.mod[y][x]
			}
		}
	}
}

// penalty 按标准的四条规则计算惩罚分。
func (q *qrCode) penalty() int {
	n := q.size
	score := 0
	line := func(get func(i int) bool) {
		run := 1
		for i := 1; i < n; i++ {
			if get(i) == get(i-1) {
				run++
				continue
			}
			if run >= 5 {
				score += 3 + run - 5
			}
			run = 1
		}
		if run >= 5 {
			score += 3 + run - 5
		}
		// 规则 3：1011101 两侧带 4 个浅色
		for i := 0; i+11 <= n; i++ {
			a := [11]bool{}
			for k := range a {
				a[k] = get(i + k)
			}
			p1 := [11]bool{true, false, true, true, true, false, true, false, false, false, false}
			p2 := [11]bool{false, false, false, false, true, false, true, true, true, false, true}
			if a == p1 || a == p2 {
				score += 40
			}
		}
	}
	for y := 0; y < n; y++ {
		line(func(i int) bool { return q.mod[y][i] })
	}
	for x := 0; x < n; x++ {
		line(func(i int) bool { return q.mod[i][x] })
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if q.mod[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n {
				c := q.mod[y][x]
				if c == q.mod[y][x+1] && c == q.mod[y+1][x] && c == q.mod[y+1][x+1] {
					score += 3
				}
			}
		}
	}
	total := n * n
	k := iabs(dark*20-total*10) / total // |深色比例 - 50%| / 5%
	score += k * 10
	return score
}

// qrFunctionMap 返回版本 v 的功能区标记（[行][列]）。
func qrFunctionMap(v int) [][]bool {
	n := 17 + 4*v
	q := &qrCode{version: v, size: n, mod: newGrid(n), fn: newGrid(n)}
	q.drawFunction()
	return q.fn
}

// buildQR 用给定掩码生成矩阵。
func buildQR(v int, codewords []byte, mask int) *qrCode {
	n := 17 + 4*v
	q := &qrCode{version: v, size: n, mask: mask, codewords: codewords, mod: newGrid(n), fn: newGrid(n)}
	q.drawFunction()
	q.drawCodewords(codewords)
	q.applyMask(mask)
	q.drawFormat(mask)
	return q
}

// qrCodewords 生成数据比特流、填充，分块计算纠错码字并交织。
func qrCodewords(data []byte, v int) []byte {
	capBits := qrDataCodewords(v) * 8
	var bits []bool
	put := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (val>>i)&1 == 1)
		}
	}
	put(4, 4)
	put(len(data), qrCountBits(v))
	for _, b := range data {
		put(int(b), 8)
	}
	put(0, min(4, capBits-len(bits)))
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	for pad := 0; len(bits) < capBits; pad ^= 1 {
		put([]int{0xEC, 0x11}[pad], 8)
	}
	all := make([]byte, len(bits)/8)
	for i, b := range bits {
		if b {
			all[i>>3] |= 1 << (7 - i&7)
		}
	}
	ecLen := qrECM[v].ec
	var dataBlocks, ecBlocks [][]byte
	k := 0
	for _, bl := range qrBlocks(v) {
		d := all[k : k+bl]
		k += bl
		dataBlocks = append(dataBlocks, d)
		ecBlocks = append(ecBlocks, rsRemainder(d, ecLen))
	}
	var out []byte
	longest := len(dataBlocks[len(dataBlocks)-1])
	for i := 0; i < longest; i++ {
		for _, d := range dataBlocks {
			if i < len(d) {
				out = append(out, d[i])
			}
		}
	}
	for i := 0; i < ecLen; i++ {
		for _, e := range ecBlocks {
			out = append(out, e[i])
		}
	}
	return out
}

// encodeQR 生成二维码：选最小版本，按惩罚分选掩码。
func encodeQR(data []byte) (*qrCode, error) {
	if len(data) == 0 {
		return nil, errors.New("二维码内容不能为空")
	}
	v, err := qrVersionFor(len(data))
	if err != nil {
		return nil, err
	}
	cw := qrCodewords(data, v)
	var best *qrCode
	bestScore := 0
	for m := 0; m < 8; m++ {
		c := buildQR(v, cw, m)
		if s := c.penalty(); best == nil || s < bestScore {
			best, bestScore = c, s
		}
	}
	return best, nil
}

// qrcode 生成二维码图片（内联 SVG data URI，四周 4 模块静区）。
func qrcode(v any) (template.HTML, error) {
	s := fmt.Sprint(valueOrEmpty(v))
	if strings.TrimSpace(s) == "" {
		return "", nil // 空值不生成二维码
	}
	q, err := encodeQR([]byte(s))
	if err != nil {
		return "", err
	}
	const quiet = 4
	w := q.size + 2*quiet
	var p strings.Builder
	for y := 0; y < q.size; y++ {
		for x := 0; x < q.size; x++ {
			if q.mod[y][x] {
				fmt.Fprintf(&p, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`+
		`<rect width="100%%" height="100%%" fill="#fff"/><path fill="#000" d="%s"/></svg>`, w, w, p.String())
	return imgTag("zk-qrcode", s, svg), nil
}

func iabs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
