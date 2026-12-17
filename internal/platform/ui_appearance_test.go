package platform

import (
	"bytes"
	"encoding/base64"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// solidImage 生成纯色 NRGBA 图片。
func solidImage(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return img
}

func pngBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegBytes(t *testing.T, img image.Image, q int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: q}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func dataURI(mime string, raw []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

// wantBgErr 断言是 dataUri 字段的 validation_failed，消息包含 sub。
func wantBgErr(t *testing.T, err error, sub string) {
	t.Helper()
	ce := asErr(t, err)
	if ce.Code != contract.CodeValidationFailed || len(ce.FieldErrors) != 1 || ce.FieldErrors[0].Field != "dataUri" {
		t.Fatalf("应为 dataUri 的 validation_failed: %+v", ce)
	}
	if !strings.Contains(ce.Message, sub) {
		t.Fatalf("消息 %q 应包含 %q", ce.Message, sub)
	}
}

func TestBackgroundRejectsInvalidInput(t *testing.T) {
	small := pngBytes(t, solidImage(600, 400, color.NRGBA{10, 20, 30, 255}))
	broken := pngBytes(t, solidImage(1000, 700, color.NRGBA{10, 20, 30, 255}))[:100]
	var gb bytes.Buffer
	if err := gif.Encode(&gb, solidImage(800, 600, color.NRGBA{1, 2, 3, 255}), nil); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, uri, sub string
	}{
		{"不是 data URI", "https://example.com/a.png", "PNG 或 JPEG"},
		{"声明为 gif", dataURI("image/gif", gb.Bytes()), "PNG 或 JPEG"},
		{"声明 png 实为 gif", dataURI("image/png", gb.Bytes()), "PNG 或 JPEG"},
		{"坏 base64", "data:image/png;base64,@@@@", "无法读取"},
		{"太小", dataURI("image/png", small), "640"},
		{"损坏的 png", dataURI("image/png", broken), "损坏"},
		{"超过 3 MB", dataURI("image/jpeg", append([]byte{0xFF, 0xD8, 0xFF}, make([]byte, 3<<20)...)), "3 MB"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := processBackgroundDataURI(tc.uri)
			wantBgErr(t, err, tc.sub)
		})
	}
}

// pngHeaderOnly 构造只有 IHDR 的 PNG（DecodeConfig 可读出尺寸），用于超大尺寸检查而不必生成大图。
func pngHeaderOnly(t *testing.T, w, h int) []byte {
	t.Helper()
	full := pngBytes(t, solidImage(1, 1, color.NRGBA{0, 0, 0, 255}))
	// 8 字节签名 + IHDR（长度 4 + 类型 4 + 数据 13 + CRC 4）
	ihdr := append([]byte(nil), full[:33]...)
	put := func(off, v int) {
		ihdr[off], ihdr[off+1], ihdr[off+2], ihdr[off+3] = byte(v>>24), byte(v>>16), byte(v>>8), byte(v)
	}
	put(16, w)
	put(20, h)
	// 重算 CRC
	crc := crc32.ChecksumIEEE(ihdr[12:29])
	put(29, int(crc))
	return ihdr
}

func TestBackgroundRejectsOversized(t *testing.T) {
	for _, d := range [][2]int{{8193, 1000}, {1000, 8193}, {8000, 6000}} {
		_, err := processBackgroundDataURI(dataURI("image/png", pngHeaderOnly(t, d[0], d[1])))
		wantBgErr(t, err, "过大")
	}
}

func TestBackgroundResizeAndEncode(t *testing.T) {
	// 3000×1500 的 PNG：左半黑、右半白 → 缩到 1920×960 的 JPEG
	img := solidImage(3000, 1500, color.NRGBA{255, 255, 255, 255})
	for y := 0; y < 1500; y++ {
		for x := 0; x < 1500; x++ {
			img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
		}
	}
	bg, err := processBackgroundDataURI(dataURI("image/png", pngBytes(t, img)))
	if err != nil {
		t.Fatal(err)
	}
	if bg.Width != 1920 || bg.Height != 960 {
		t.Fatalf("尺寸 = %d×%d", bg.Width, bg.Height)
	}
	if !bytes.HasPrefix(bg.Data, []byte{0xFF, 0xD8, 0xFF}) {
		t.Fatal("输出应为 JPEG")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(bg.Data))
	if err != nil || cfg.Width != 1920 || cfg.Height != 960 {
		t.Fatalf("JPEG 尺寸 %v %v", cfg, err)
	}
	if len(bg.Version) != 16 || strings.Trim(bg.Version, "0123456789abcdef") != "" {
		t.Fatalf("version = %q", bg.Version)
	}
	if bg.Stats.Min > 0.001 || bg.Stats.Max < 0.999 || math.Abs(bg.Stats.Mean-0.5) > 0.01 {
		t.Fatalf("亮度统计 = %+v", bg.Stats)
	}
	// 同样的输入得到同样的版本
	bg2, err := processBackgroundDataURI(dataURI("image/png", pngBytes(t, img)))
	if err != nil || bg2.Version != bg.Version {
		t.Fatalf("版本应稳定: %v %v", bg2, err)
	}
}

func TestBackgroundNoUpscaleAndJPEGInput(t *testing.T) {
	src := solidImage(800, 1000, color.NRGBA{200, 100, 50, 255})
	// 声明为 png 但实为 jpeg：按嗅探结果处理
	bg, err := processBackgroundDataURI(dataURI("image/png", jpegBytes(t, src, 90)))
	if err != nil {
		t.Fatal(err)
	}
	if bg.Width != 800 || bg.Height != 1000 {
		t.Fatalf("不应放大: %d×%d", bg.Width, bg.Height)
	}
	dec, err := jpeg.Decode(bytes.NewReader(bg.Data))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := dec.At(400, 500).RGBA()
	if absDiff(r>>8, 200) > 6 || absDiff(g>>8, 100) > 6 || absDiff(b>>8, 50) > 6 {
		t.Fatalf("颜色偏差过大: %d %d %d", r>>8, g>>8, b>>8)
	}
	want := relLuminance(200, 100, 50)
	if math.Abs(bg.Stats.Mean-want) > 0.005 || bg.Stats.Min > bg.Stats.Mean || bg.Stats.Max < bg.Stats.Mean {
		t.Fatalf("stats = %+v，want ≈ %v", bg.Stats, want)
	}
}

func TestBackgroundTransparentOnWhite(t *testing.T) {
	bg, err := processBackgroundDataURI(dataURI("image/png", pngBytes(t, solidImage(1000, 700, color.NRGBA{0, 0, 0, 0}))))
	if err != nil {
		t.Fatal(err)
	}
	if bg.Stats.Min < 0.99 {
		t.Fatalf("透明部分应铺白底: %+v", bg.Stats)
	}
}

func TestBackgroundQualityFallback(t *testing.T) {
	// 高频噪声图在 quality 82 下超过 450 KB，应降质量后仍 ≤ 450 KB（或已降到 62）
	img := image.NewNRGBA(image.Rect(0, 0, 1600, 1000))
	seed := uint32(1)
	for i := 0; i < len(img.Pix); i++ {
		seed = seed*1664525 + 1013904223
		img.Pix[i] = byte(seed >> 24)
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	bg, err := processBackgroundDataURI(dataURI("image/jpeg", jpegBytes(t, img, 90)))
	if err != nil {
		t.Fatal(err)
	}
	if bg.Quality == 82 {
		t.Fatalf("噪声图应降低质量，bytes=%d", len(bg.Data))
	}
	if len(bg.Data) > bgTargetBytes && bg.Quality != 62 {
		t.Fatalf("quality=%d bytes=%d", bg.Quality, len(bg.Data))
	}
}

func TestAreaResizeAverages(t *testing.T) {
	// 4×1：黑白黑白 → 缩到 2×1 每格都是 50% 灰（未做 gamma 处理，按 sRGB 值平均）
	src := image.NewNRGBA(image.Rect(0, 0, 4, 1))
	for x := 0; x < 4; x++ {
		v := byte(0)
		if x%2 == 1 {
			v = 255
		}
		src.SetNRGBA(x, 0, color.NRGBA{v, v, v, 255})
	}
	dst := areaResize(src, 2, 1)
	for x := 0; x < 2; x++ {
		if c := dst.RGBAAt(x, 0); absDiff(uint32(c.R), 128) > 1 {
			t.Fatalf("x=%d %v", x, c)
		}
	}
	// 3→2 非整数比例：[0,1.5)、[1.5,3)
	src3 := image.NewNRGBA(image.Rect(0, 0, 3, 1))
	src3.SetNRGBA(0, 0, color.NRGBA{0, 0, 0, 255})
	src3.SetNRGBA(1, 0, color.NRGBA{120, 120, 120, 255})
	src3.SetNRGBA(2, 0, color.NRGBA{240, 240, 240, 255})
	d3 := areaResize(src3, 2, 1)
	if c := d3.RGBAAt(0, 0); absDiff(uint32(c.R), 40) > 1 { // (0 + 0.5×120)/1.5
		t.Fatalf("左 %v", c)
	}
	if c := d3.RGBAAt(1, 0); absDiff(uint32(c.R), 200) > 1 { // (0.5×120 + 240)/1.5
		t.Fatalf("右 %v", c)
	}
}

func TestValidateAppearance(t *testing.T) {
	ok := []string{"plain", "custom", "builtin:aurora", "builtin:paper"}
	for _, b := range ok {
		if !validAppearanceBackground(b) {
			t.Errorf("%s 应合法", b)
		}
	}
	for _, b := range []string{"", "builtin:", "builtin:x", "image", "builtin:aurora "} {
		if validAppearanceBackground(b) {
			t.Errorf("%q 应非法", b)
		}
	}
}

func absDiff(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}
