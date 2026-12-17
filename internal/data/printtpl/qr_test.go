package printtpl

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestQRVersionCapacity(t *testing.T) {
	for _, c := range []struct{ n, v int }{{1, 1}, {14, 1}, {15, 2}, {26, 2}, {27, 3}, {213, 10}} {
		v, err := qrVersionFor(c.n)
		if err != nil || v != c.v {
			t.Errorf("%d 字节：版本 %d, %v；期望 %d", c.n, v, err, c.v)
		}
	}
	if _, err := qrVersionFor(214); err == nil {
		t.Error("214 字节应超出版本 10")
	}
	// 各版本数据码字数（纠错 M）
	want := []int{16, 28, 44, 64, 86, 108, 124, 154, 182, 216}
	for v := 1; v <= 10; v++ {
		if got := qrDataCodewords(v); got != want[v-1] {
			t.Errorf("v%d 数据码字 = %d，期望 %d", v, got, want[v-1])
		}
	}
}

func TestQRFormatBits(t *testing.T) {
	// ISO/IEC 18004 表 C.1：纠错等级 M，掩码 0–7
	want := []string{
		"101010000010010", "101000100100101", "101111001111100", "101101101001011",
		"100010111111001", "100000011001110", "100111110010111", "100101010100000",
	}
	for m, w := range want {
		if got := fmt.Sprintf("%015b", qrFormatBits(m)); got != w {
			t.Errorf("掩码 %d：%s，期望 %s", m, got, w)
		}
	}
}

func TestQRVersionBits(t *testing.T) {
	if got := fmt.Sprintf("%018b", qrVersionBits(7)); got != "000111110010010100" {
		t.Errorf("v7 版本信息 = %s", got)
	}
	if got := fmt.Sprintf("%018b", qrVersionBits(10)); got != "001010010011010011" {
		t.Errorf("v10 版本信息 = %s", got)
	}
}

func TestQRReedSolomon(t *testing.T) {
	data := []byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17}
	want := []byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23}
	if got := rsRemainder(data, 10); !reflect.DeepEqual(got, want) {
		t.Errorf("RS = %v，期望 %v", got, want)
	}
}

func TestQRFunctionPatterns(t *testing.T) {
	q, err := encodeQR([]byte("https://erp.example.com/a/asset/objects/asset/0193a1b2-0000-7000-8000-000000000001"))
	if err != nil {
		t.Fatal(err)
	}
	n := q.size
	if n != 17+4*q.version {
		t.Fatalf("尺寸 %d 与版本 %d 不符", n, q.version)
	}
	finder := func(x0, y0 int) {
		for y := 0; y < 7; y++ {
			for x := 0; x < 7; x++ {
				ring := max(abs(x-3), abs(y-3))
				want := ring != 2
				if q.at(x0+x, y0+y) != want {
					t.Fatalf("定位图案 (%d,%d)+(%d,%d) 错误", x0, y0, x, y)
				}
			}
		}
	}
	finder(0, 0)
	finder(n-7, 0)
	finder(0, n-7)
	for i := 8; i < n-8; i++ {
		if q.at(i, 6) != (i%2 == 0) || q.at(6, i) != (i%2 == 0) {
			t.Fatalf("时序图案第 %d 个模块错误", i)
		}
	}
	if !q.at(8, n-8) {
		t.Error("暗模块缺失")
	}
}

// TestQRRoundTrip 用测试内的简易读取器按格式信息反掩码、逆序读出码字、去交织并解析字节模式，校验能还原原文。
func TestQRRoundTrip(t *testing.T) {
	for _, s := range []string{"A", "HELLO WORLD", "01234567", strings.Repeat("资产", 20), strings.Repeat("x", 120), strings.Repeat("Z", 213)} {
		q, err := encodeQR([]byte(s))
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if got := decodeQRForTest(t, q); got != s {
			t.Errorf("还原 %q，期望 %q（v%d mask %d）", got, s, q.version, q.mask)
		}
	}
}

func TestQRMaskChosenByPenalty(t *testing.T) {
	q, err := encodeQR([]byte("HELLO WORLD"))
	if err != nil {
		t.Fatal(err)
	}
	best := -1
	bestScore := 0
	for m := 0; m < 8; m++ {
		c := buildQR(q.version, q.codewords, m)
		if s := c.penalty(); best < 0 || s < bestScore {
			best, bestScore = m, s
		}
	}
	if q.mask != best {
		t.Errorf("选用掩码 %d，惩罚分最小的是 %d", q.mask, best)
	}
}

func TestQRCodeImg(t *testing.T) {
	h, err := qrcode("https://x.t/a1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(h), `<img class="zk-qrcode" alt="https://x.t/a1" src="data:image/svg+xml;base64,`) {
		t.Errorf("qrcode = %s", h)
	}
	svg := decodeImgSVG(t, string(h))
	if !strings.Contains(svg, `viewBox="0 0 29 29"`) { // v1：21 + 两侧静区各 4
		t.Errorf("svg = %.200s", svg)
	}
	if _, err := qrcode(strings.Repeat("x", 300)); err == nil {
		t.Error("超长内容应报错")
	}
}

func decodeImgSVG(t *testing.T, img string) string {
	t.Helper()
	i := strings.Index(img, "base64,")
	j := strings.LastIndex(img, `"`)
	b, err := base64.StdEncoding.DecodeString(img[i+7 : j])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func decodeQRForTest(t *testing.T, q *qrCode) string {
	t.Helper()
	n := q.size
	// 读格式信息（左上副本），确认掩码
	var bits int
	for i := 0; i <= 5; i++ {
		if q.at(8, i) {
			bits |= 1 << i
		}
	}
	if q.at(8, 7) {
		bits |= 1 << 6
	}
	if q.at(8, 8) {
		bits |= 1 << 7
	}
	if q.at(7, 8) {
		bits |= 1 << 8
	}
	for i := 9; i < 15; i++ {
		if q.at(14-i, 8) {
			bits |= 1 << i
		}
	}
	mask := -1
	for m := 0; m < 8; m++ {
		if qrFormatBits(m) == bits {
			mask = m
		}
	}
	if mask < 0 {
		t.Fatalf("格式信息 %015b 无法识别", bits)
	}
	fn := qrFunctionMap(q.version)
	var raw []byte
	var cur byte
	nb := 0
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
				if fn[y][x] {
					continue
				}
				b := q.at(x, y) != qrMask(mask, x, y)
				cur <<= 1
				if b {
					cur |= 1
				}
				nb++
				if nb == 8 {
					raw = append(raw, cur)
					cur, nb = 0, 0
				}
			}
		}
	}
	// 去交织数据码字
	blocks := qrBlocks(q.version)
	var data [][]byte
	for _, bl := range blocks {
		data = append(data, make([]byte, 0, bl))
	}
	k := 0
	maxLen := blocks[len(blocks)-1]
	for i := 0; i < maxLen; i++ {
		for b, bl := range blocks {
			if i < bl {
				data[b] = append(data[b], raw[k])
				k++
			}
		}
	}
	var all []byte
	for _, d := range data {
		all = append(all, d...)
	}
	// 解析：模式 0100、长度、字节
	br := bitReader{b: all}
	if m := br.read(4); m != 4 {
		t.Fatalf("模式 %04b", m)
	}
	ccBits := 8
	if q.version >= 10 {
		ccBits = 16
	}
	l := br.read(ccBits)
	out := make([]byte, l)
	for i := range out {
		out[i] = byte(br.read(8))
	}
	return string(out)
}

type bitReader struct {
	b   []byte
	pos int
}

func (r *bitReader) read(n int) int {
	v := 0
	for i := 0; i < n; i++ {
		bit := (r.b[r.pos/8] >> (7 - r.pos%8)) & 1
		v = v<<1 | int(bit)
		r.pos++
	}
	return v
}
