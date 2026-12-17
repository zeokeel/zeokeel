package platform

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"strings"

	"github.com/gabriel-vasile/mimetype"
)

// 自定义背景图的上传处理（ADR-437）：校验 → 解码 → 铺白底 → 面积平均缩放到长边 ≤ 1920 → JPEG 重编码 → 亮度统计。
// 只用标准库的解码器；服务端统一重编码，原始文件不落库（去掉 EXIF 等元数据，体积可控）。
const (
	bgMaxUploadBytes = 3 << 20    // 解码前（base64 解码后）的上限
	bgMaxSide        = 8192       // 任一边上限
	bgMaxPixels      = 40_000_000 // 像素总数上限（先读头部判断，避免解码超大图耗尽内存）
	bgMinLongSide    = 640        // 长边下限：再小作为全屏背景会明显模糊
	bgOutLongSide    = 1920       // 输出长边上限（不放大）
	bgTargetBytes    = 450 * 1024 // 输出超过此大小时降低 JPEG 质量
	bgStatsGrid      = 24         // 亮度统计网格
)

// bgQualities 是 JPEG 质量的降级顺序。
var bgQualities = []int{82, 72, 62}

// bgStats 是背景图的相对亮度统计（WCAG 相对亮度，0～1），前端据此计算保证文字对比度的最低暗化程度。
type bgStats struct {
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
	Mean float64 `json:"mean"`
}

// bgImage 是处理后的背景图。
type bgImage struct {
	Data    []byte // JPEG
	Width   int
	Height  int
	Quality int
	Version string // 输出字节 sha256 的前 16 个十六进制字符
	Stats   bgStats
}

func bgInvalid(msg string) error { return validation("dataUri", reasonInvalid, msg) }

// processBackgroundDataURI 校验并处理 data:image/(png|jpeg);base64,… 形式的背景图。
func processBackgroundDataURI(uri string) (*bgImage, error) {
	var b64 string
	ok := false
	for _, p := range []string{"data:image/png;base64,", "data:image/jpeg;base64,"} {
		if rest, found := strings.CutPrefix(uri, p); found {
			b64, ok = rest, true
			break
		}
	}
	if !ok {
		return nil, bgInvalid("背景图只支持 PNG 或 JPEG 图片")
	}
	if base64.StdEncoding.DecodedLen(len(b64)) > bgMaxUploadBytes+3 {
		return nil, bgInvalid("背景图不能超过 3 MB，请压缩后再上传")
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, bgInvalid("背景图数据无法读取，请重新选择图片")
	}
	if len(raw) > bgMaxUploadBytes {
		return nil, bgInvalid("背景图不能超过 3 MB，请压缩后再上传")
	}
	// 按内容嗅探（与声明的类型不符时以内容为准，但必须是 PNG 或 JPEG）
	var decodeCfg func([]byte) (image.Config, error)
	var decode func([]byte) (image.Image, error)
	switch mimetype.Detect(raw).String() {
	case "image/png":
		decodeCfg = func(b []byte) (image.Config, error) { return png.DecodeConfig(bytes.NewReader(b)) }
		decode = func(b []byte) (image.Image, error) { return png.Decode(bytes.NewReader(b)) }
	case "image/jpeg":
		decodeCfg = func(b []byte) (image.Config, error) { return jpeg.DecodeConfig(bytes.NewReader(b)) }
		decode = func(b []byte) (image.Image, error) { return jpeg.Decode(bytes.NewReader(b)) }
	default:
		return nil, bgInvalid("背景图只支持 PNG 或 JPEG 图片")
	}
	cfg, err := decodeCfg(raw)
	if err != nil {
		return nil, bgInvalid("图片文件已损坏或无法识别，请换一张图片")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > bgMaxSide || cfg.Height > bgMaxSide || cfg.Width*cfg.Height > bgMaxPixels {
		return nil, bgInvalid("图片尺寸过大（每边不超过 8192 像素、合计不超过 4000 万像素），请缩小后再上传")
	}
	if max(cfg.Width, cfg.Height) < bgMinLongSide {
		return nil, bgInvalid("图片太小（长边至少 640 像素），作为背景会模糊")
	}
	src, err := decode(raw)
	if err != nil {
		return nil, bgInvalid("图片文件已损坏或无法识别，请换一张图片")
	}
	return encodeBackground(src)
}

// encodeBackground 缩放、编码并统计亮度。
func encodeBackground(src image.Image) (*bgImage, error) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if long := max(w, h); long > bgOutLongSide {
		s := float64(bgOutLongSide) / float64(long)
		dw = max(1, int(math.Round(float64(w)*s)))
		dh = max(1, int(math.Round(float64(h)*s)))
	}
	out := areaResize(src, dw, dh)
	var data []byte
	var quality int
	for _, q := range bgQualities {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: q}); err != nil {
			return nil, err
		}
		data, quality = buf.Bytes(), q
		if len(data) <= bgTargetBytes {
			break
		}
	}
	sum := sha256.Sum256(data)
	return &bgImage{Data: data, Width: dw, Height: dh, Quality: quality, Version: hex.EncodeToString(sum[:])[:16], Stats: luminanceStats(out)}, nil
}

// areaWeights 计算面积平均缩放的一维权重：目标格 i 覆盖源区间 [i·s, (i+1)·s)，s = src/dst（≥ 1）。
type areaTap struct {
	src int
	w   float64
}

func areaWeights(srcN, dstN int) [][]areaTap {
	s := float64(srcN) / float64(dstN)
	taps := make([][]areaTap, dstN)
	for i := range dstN {
		lo, hi := float64(i)*s, float64(i+1)*s
		for x := int(math.Floor(lo)); x < srcN && float64(x) < hi; x++ {
			w := math.Min(hi, float64(x+1)) - math.Max(lo, float64(x))
			if w > 1e-9 {
				taps[i] = append(taps[i], areaTap{x, w})
			}
		}
	}
	return taps
}

// areaResize 按面积平均把 src 缩放到 dw×dh（dw ≤ 源宽、dh ≤ 源高），透明部分铺白底；结果不透明。
// 逐行读取源图并累加，不另外复制整幅源图（40M 像素的源图只多占几行的缓冲）。
func areaResize(src image.Image, dw, dh int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	xt, yt := areaWeights(sw, dw), areaWeights(sh, dh)
	// 源行 → 覆盖它的目标行及权重
	rowTo := make([][]areaTap, sh)
	for dy, taps := range yt {
		for _, tp := range taps {
			rowTo[tp.src] = append(rowTo[tp.src], areaTap{dy, tp.w})
		}
	}
	acc := make([]float64, dw*dh*3)
	line := make([]float64, sw*3)
	hline := make([]float64, dw*3)
	for sy := range sh {
		if len(rowTo[sy]) == 0 {
			continue
		}
		readRowOnWhite(src, b.Min.Y+sy, line)
		for dx, taps := range xt {
			var r, g, bl float64
			for _, tp := range taps {
				r += line[tp.src*3] * tp.w
				g += line[tp.src*3+1] * tp.w
				bl += line[tp.src*3+2] * tp.w
			}
			hline[dx*3], hline[dx*3+1], hline[dx*3+2] = r, g, bl
		}
		for _, to := range rowTo[sy] {
			row := acc[to.src*dw*3 : (to.src+1)*dw*3]
			for i, v := range hline {
				row[i] += v * to.w
			}
		}
	}
	norm := (float64(sw) / float64(dw)) * (float64(sh) / float64(dh))
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for i := range dw * dh {
		out.Pix[i*4] = clamp8(acc[i*3] / norm)
		out.Pix[i*4+1] = clamp8(acc[i*3+1] / norm)
		out.Pix[i*4+2] = clamp8(acc[i*3+2] / norm)
		out.Pix[i*4+3] = 255
	}
	return out
}

func clamp8(v float64) uint8 {
	v = math.Round(v)
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// readRowOnWhite 把源图第 y 行转为 sRGB 0～255 的 RGB（铺白底）写入 line。常见类型走快速路径。
func readRowOnWhite(src image.Image, y int, line []float64) {
	b := src.Bounds()
	switch m := src.(type) {
	case *image.YCbCr:
		for x := b.Min.X; x < b.Max.X; x++ {
			yi, ci := m.YOffset(x, y), m.COffset(x, y)
			r, g, bl := color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
			i := (x - b.Min.X) * 3
			line[i], line[i+1], line[i+2] = float64(r), float64(g), float64(bl)
		}
	case *image.NRGBA:
		p := m.Pix[m.PixOffset(b.Min.X, y):]
		for x := 0; x < b.Dx(); x++ {
			a := float64(p[x*4+3]) / 255
			white := 255 * (1 - a)
			line[x*3] = float64(p[x*4])*a + white
			line[x*3+1] = float64(p[x*4+1])*a + white
			line[x*3+2] = float64(p[x*4+2])*a + white
		}
	case *image.RGBA:
		p := m.Pix[m.PixOffset(b.Min.X, y):]
		for x := 0; x < b.Dx(); x++ {
			white := 255 - float64(p[x*4+3]) // 预乘 alpha
			line[x*3] = float64(p[x*4]) + white
			line[x*3+1] = float64(p[x*4+1]) + white
			line[x*3+2] = float64(p[x*4+2]) + white
		}
	case *image.Gray:
		p := m.Pix[m.PixOffset(b.Min.X, y):]
		for x := 0; x < b.Dx(); x++ {
			v := float64(p[x])
			line[x*3], line[x*3+1], line[x*3+2] = v, v, v
		}
	default:
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := src.At(x, y).RGBA() // 预乘 alpha，16 位
			white := float64(0xffff - a)
			i := (x - b.Min.X) * 3
			line[i] = (float64(r) + white) / 257
			line[i+1] = (float64(g) + white) / 257
			line[i+2] = (float64(bl) + white) / 257
		}
	}
}

// srgbToLinear 是 sRGB 分量（0～255）的线性化（WCAG 2.x 相对亮度定义）。
func srgbToLinear(v float64) float64 {
	c := v / 255
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

// relLuminance 是 sRGB 颜色（0～255）的 WCAG 相对亮度。
func relLuminance(r, g, b float64) float64 {
	return 0.2126*srgbToLinear(r) + 0.7152*srgbToLinear(g) + 0.0722*srgbToLinear(b)
}

// luminanceStats 把图片按面积平均缩到 24×24 网格（边长不足 24 的一边按 1 像素一格），统计各格相对亮度。
func luminanceStats(img *image.RGBA) bgStats {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	grid := areaResize(img, min(bgStatsGrid, w), min(bgStatsGrid, h))
	st := bgStats{Min: math.Inf(1), Max: math.Inf(-1)}
	n := len(grid.Pix) / 4
	for i := range n {
		l := relLuminance(float64(grid.Pix[i*4]), float64(grid.Pix[i*4+1]), float64(grid.Pix[i*4+2]))
		st.Min = math.Min(st.Min, l)
		st.Max = math.Max(st.Max, l)
		st.Mean += l
	}
	st.Mean /= float64(n)
	round4 := func(v float64) float64 { return math.Round(v*10000) / 10000 }
	st.Min, st.Max, st.Mean = round4(st.Min), round4(st.Max), round4(st.Mean)
	return st
}
