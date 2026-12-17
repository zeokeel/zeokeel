package printtpl

import (
	"reflect"
	"strings"
	"testing"
)

func TestCode128Patterns(t *testing.T) {
	if len(code128Patterns) != 107 {
		t.Fatalf("码型数 = %d", len(code128Patterns))
	}
	for i, p := range code128Patterns {
		n := 0
		for _, c := range p {
			n += int(c - '0')
		}
		want := 11
		if i == 106 {
			want = 13
		}
		if n != want {
			t.Errorf("码型 %d（%s）模块数 = %d", i, p, n)
		}
	}
}

func TestCode128Codes(t *testing.T) {
	cases := map[string][]int{
		"ABC123":     {104, 33, 34, 35, 17, 18, 19, 67, 106},
		"123456":     {105, 12, 34, 56, 44, 106},
		"12345":      {104, 17, 99, 23, 45, 0, 106},
		"AB12345678": {104, 33, 34, 99, 12, 34, 56, 78, 0, 106},
		"1234AB":     {105, 12, 34, 100, 33, 34, 0, 106},
	}
	for in, want := range cases {
		got, err := code128Codes(in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		// 校验位单独核对：除最后两位外按公式重算
		sum := got[0]
		for i := 1; i < len(got)-2; i++ {
			sum += i * got[i]
		}
		if got[len(got)-2] != sum%103 {
			t.Errorf("%s: 校验位 %d，应为 %d", in, got[len(got)-2], sum%103)
		}
		if want[len(want)-2] == 0 {
			want[len(want)-2] = sum % 103
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: 码字 %v，期望 %v", in, got, want)
		}
	}
	if _, err := code128Codes("中文"); err == nil {
		t.Error("非 ASCII 应报错")
	}
	if _, err := code128Codes(""); err == nil {
		t.Error("空串应报错")
	}
}

func TestBarcodeImg(t *testing.T) {
	h, err := barcode("PO-2026-001")
	if err != nil {
		t.Fatal(err)
	}
	s := string(h)
	if !strings.HasPrefix(s, `<img class="zk-barcode" alt="PO-2026-001" src="data:image/svg+xml;base64,`) {
		t.Errorf("barcode 输出 = %s", s)
	}
	svg := decodeImgSVG(t, s)
	if !strings.Contains(svg, "<svg") || !strings.Contains(svg, "<rect") {
		t.Errorf("svg = %s", svg)
	}
}

// 空值不生成条码与二维码（单号尚未生成时整张单据仍可打印）。
func TestBarcodeEmpty(t *testing.T) {
	for _, v := range []any{nil, "", "  "} {
		if h, err := barcode(v); err != nil || h != "" {
			t.Fatalf("barcode(%v) = %q %v", v, h, err)
		}
		if h, err := qrcode(v); err != nil || h != "" {
			t.Fatalf("qrcode(%v) = %q %v", v, h, err)
		}
	}
}
