// brandassets 从品牌源目录中的两张源 logo 派生全部品牌图形（第 12.14 节、ADR-448）。
//
// 唯一事实源（入库，来自品牌仓库）：brands/<brand>/logo.svg 与 logo-dark.svg
//   - logo.svg：浅色版——白色圆角方块 + 彩色渐变标记
//   - logo-dark.svg：暗色版——黑色圆角方块 + 同一份彩色渐变标记
//
// 两个文件只允许方块底色不同；标记几何与颜色必须严格一致（测试校验）。
//
// 本工具在构建时把两张源 logo 派生到 -out-dir（不写回品牌目录，不入库）：
//   - logo-mark.svg（去掉方块底的透明彩色标记，供侧栏/界面使用）
//   - icons/{favicon.svg, favicon-dark.svg, icon.svg, icon-192.png, icon-512.png, maskable-512.png, apple-touch-icon.png}
//   - splash/*.png（iOS 启动图，浅色用 logo.svg、深色用 logo-dark.svg）
//   - extension-icons/icon{16,32,48,128}.png（浏览器扩展图标）
//
// 用法（仓库根目录）：go run ./tools/brandassets -brand-dir brands/official -out-dir build/brand/official；
// -links 输出移动端入口页的启动图标签。
// 图形用本目录的纯标准库光栅化器（svgrender.go，4×/8× 超采样）从源 SVG 直接渲染，结果确定；
// 生成物统一写入构建产物目录（CMake 编排），不再提交入库；改图形只改两张源 logo。
package main

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const (
	defaultBrandDir   = "brands/official"
	lightLogoName     = "logo.svg"
	darkLogoName      = "logo-dark.svg"
	markLogoRel       = "logo-mark.svg"
	brandIconsDir     = "icons/"
	brandSplashDir    = "splash/"
	extensionIconsDir = "extension-icons/"
)

var (
	// 启动图底色：与页面底色一致（浅色 bgLayout、深色 bgLayout），也是 manifest 的 background_color。
	splashLight = color.NRGBA{R: 0xF5, G: 0xF6, B: 0xF8, A: 0xFF}
	splashDark  = color.NRGBA{R: 0x0F, G: 0x11, B: 0x15, A: 0xFF}
)

// Kind 是图形的版式。
type Kind int

const (
	// KindAny：透明底、带圆角方块底的 logo（manifest purpose "any"、浏览器扩展图标）。
	KindAny Kind = iota
	// KindFull：满版不透明底（可遮罩图标与 apple-touch-icon，由系统裁成圆角或圆形）。
	KindFull
	// KindSplash：纯色底，中央放对应明暗的 logo（iOS 启动图）。
	KindSplash
)

// Spec 是一个输出的 PNG 文件（Path 相对构建产物输出目录）。
type Spec struct {
	Path string
	W, H int
	Kind Kind
	// 启动图：CSS 像素尺寸与像素比（用于 media 查询），以及是否深色（决定用 logo-dark.svg）。
	CSSW, CSSH, DPR int
	Dark            bool
	// KindFull：logo 相对画布的缩放（可遮罩图标缩小一些，留在安全区内）。
	MarkScale float64
}

// iPhone 竖屏尺寸（CSS 像素与像素比）：SE 到 17 系列。
var phones = []struct{ w, h, dpr int }{
	{375, 667, 2}, {414, 896, 2}, {375, 812, 3}, {390, 844, 3}, {428, 926, 3},
	{393, 852, 3}, {430, 932, 3}, {402, 874, 3}, {440, 956, 3}, {420, 912, 3},
}

// Specs 返回全部输出 PNG 文件（顺序固定，便于测试与生成）。
func Specs() []Spec {
	out := []Spec{
		{Path: brandIconsDir + "icon-192.png", W: 192, H: 192, Kind: KindAny},
		{Path: brandIconsDir + "icon-512.png", W: 512, H: 512, Kind: KindAny},
		{Path: brandIconsDir + "maskable-512.png", W: 512, H: 512, Kind: KindFull, MarkScale: 0.78},
		{Path: brandIconsDir + "apple-touch-icon.png", W: 180, H: 180, Kind: KindFull, MarkScale: 1},
	}
	for _, p := range phones {
		for _, dark := range []bool{false, true} {
			scheme := "light"
			if dark {
				scheme = "dark"
			}
			w, h := p.w*p.dpr, p.h*p.dpr
			out = append(out, Spec{
				Path: fmt.Sprintf("%s%dx%d-%s.png", brandSplashDir, w, h, scheme),
				W:    w, H: h, Kind: KindSplash, CSSW: p.w, CSSH: p.h, DPR: p.dpr, Dark: dark,
			})
		}
	}
	for _, size := range []int{16, 32, 48, 128} {
		out = append(out, Spec{
			Path: fmt.Sprintf("%sicon%d.png", extensionIconsDir, size),
			W:    size, H: size, Kind: KindAny,
		})
	}
	return out
}

// StartupLink 返回移动端入口页中启动图的 link 标签（href 指向站点 /splash/；由品牌插件从构建产物目录提供，移动端带 /m/ 前缀）。
func StartupLink(s Spec) string {
	scheme := "light"
	if s.Dark {
		scheme = "dark"
	}
	return fmt.Sprintf(`<link rel="apple-touch-startup-image" media="(device-width: %dpx) and (device-height: %dpx) and (-webkit-device-pixel-ratio: %d) and (orientation: portrait) and (prefers-color-scheme: %s)" href="/splash/%dx%d-%s.png" />`,
		s.CSSW, s.CSSH, s.DPR, scheme, s.W, s.H, scheme)
}

// ---- 源 logo 加载 ----

type logos struct {
	light, dark         *logoSVG
	lightTile, darkTile color.NRGBA
	lightRaw, darkRaw   []byte
}

var (
	logoMu    sync.Mutex
	current   *logos
	tileCache = map[string]*image.NRGBA{}
)

// findRepoRoot 从本文件位置推断仓库根目录（tools/brandassets → ../..）。
func findRepoRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if ok {
		root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(defaultBrandDir), lightLogoName)); err == nil {
			return root, nil
		}
	}
	return filepath.Abs("../..")
}

// loadLogos 读取品牌源目录的两张源 logo 并校验：浅/深色只允许方块底色不同；返回按文档顺序绘制的图形。
func loadLogos(brandDir string) (*logos, error) {
	read := func(name string) ([]byte, error) {
		p := filepath.Join(brandDir, name)
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", p, err)
		}
		return b, nil
	}
	lightRaw, err := read(lightLogoName)
	if err != nil {
		return nil, err
	}
	darkRaw, err := read(darkLogoName)
	if err != nil {
		return nil, err
	}
	light, err := parseLogoSVG(lightRaw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", lightLogoName, err)
	}
	dark, err := parseLogoSVG(darkRaw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", darkLogoName, err)
	}
	lightTile, err := tileColor(light)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", lightLogoName, err)
	}
	darkTile, err := tileColor(dark)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", darkLogoName, err)
	}
	if lightTile == darkTile {
		return nil, fmt.Errorf("浅色与暗色 logo 的方块底色相同（%v），应分别为白底/黑底", lightTile)
	}
	lm, err := stripTile(lightRaw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", lightLogoName, err)
	}
	dm, err := stripTile(darkRaw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", darkLogoName, err)
	}
	if !bytes.Equal(lm, dm) {
		return nil, fmt.Errorf("浅色与暗色 logo 的标记部分不一致：只允许方块底色不同（见 brands/README.md）")
	}
	return &logos{light: light, dark: dark, lightTile: lightTile, darkTile: darkTile, lightRaw: lightRaw, darkRaw: darkRaw}, nil
}

func preloadLogos(brandDir string) (*logos, error) {
	lg, err := loadLogos(brandDir)
	if err != nil {
		return nil, err
	}
	logoMu.Lock()
	current = lg
	tileCache = map[string]*image.NRGBA{}
	logoMu.Unlock()
	return lg, nil
}

func mustLogos() *logos {
	logoMu.Lock()
	defer logoMu.Unlock()
	if current != nil {
		return current
	}
	root, err := findRepoRoot()
	if err != nil {
		panic(fmt.Sprintf("brandassets: 找不到仓库根目录: %v", err))
	}
	lg, err := loadLogos(filepath.Join(root, filepath.FromSlash(defaultBrandDir)))
	if err != nil {
		panic(fmt.Sprintf("brandassets: %v", err))
	}
	current = lg
	return current
}

// tileColor 取 logo 最底层满版圆角方块的纯色填充（必须存在：满版图标与遮罩安全区都以它为底色）。
func tileColor(src *logoSVG) (color.NRGBA, error) {
	for _, sh := range src.shapes {
		if sh.paint.kind != paintSolid || len(sh.polys) == 0 {
			continue
		}
		minX, minY := src.width, src.height
		maxX, maxY := 0.0, 0.0
		for _, poly := range sh.polys {
			for _, q := range poly {
				minX, minY = min(minX, q.x), min(minY, q.y)
				maxX, maxY = max(maxX, q.x), max(maxY, q.y)
			}
		}
		if minX <= 0.5 && minY <= 0.5 && maxX >= src.width-0.5 && maxY >= src.height-0.5 {
			return sh.paint.solid, nil
		}
	}
	return color.NRGBA{}, fmt.Errorf("找不到满版圆角方块底（需为 viewBox 大小的 <rect> 纯色填充）")
}

// stripTile 去掉 logo 的满版方块底，得到透明背景的彩色标记（logo-mark.svg 的来源）。
func stripTile(raw []byte) ([]byte, error) {
	text := string(raw)
	vb := regexp.MustCompile(`viewBox="([^"]*)"`).FindStringSubmatch(text)
	if len(vb) != 2 {
		return nil, fmt.Errorf("缺少 viewBox")
	}
	nums := parseNumbers(vb[1])
	if len(nums) != 4 || nums[2] <= 0 || nums[3] <= 0 {
		return nil, fmt.Errorf("viewBox 非法: %q", vb[1])
	}
	vbW, vbH := strconvF(nums[2]), strconvF(nums[3])
	widthRe := regexp.MustCompile(`\bwidth="([^"]+)"`)
	heightRe := regexp.MustCompile(`\bheight="([^"]+)"`)
	lines := strings.SplitAfter(text, "\n")
	removed := false
	var out strings.Builder
	for _, line := range lines {
		tr := strings.TrimSpace(line)
		if !removed && strings.HasPrefix(tr, "<rect") {
			wm, hm := widthRe.FindStringSubmatch(tr), heightRe.FindStringSubmatch(tr)
			if len(wm) == 2 && len(hm) == 2 && strconvF(parseNum(wm[1])) == vbW && strconvF(parseNum(hm[1])) == vbH &&
				strings.Contains(tr, `x="0"`) && strings.Contains(tr, `y="0"`) {
				removed = true
				continue
			}
		}
		out.WriteString(line)
	}
	if !removed {
		return nil, fmt.Errorf("找不到满版方块底 <rect>")
	}
	return []byte(out.String()), nil
}

func strconvF(v float64) string {
	return fmt.Sprintf("%g", v)
}

// derivedSVGs 返回由两张源 logo 派生的 SVG 文件：透明标记、favicon（浅/深）与 manifest 的 icon.svg。
func derivedSVGs(lg *logos) (map[string][]byte, error) {
	mark, err := stripTile(lg.lightRaw)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		markLogoRel:                        mark,
		brandIconsDir + "favicon.svg":      lg.lightRaw,
		brandIconsDir + "favicon-dark.svg": lg.darkRaw,
		brandIconsDir + "icon.svg":         lg.lightRaw,
	}, nil
}

// ---- 渲染 ----

func tileFor(lg *logos, which string, size int, scale float64, bg *color.NRGBA) *image.NRGBA {
	logoMu.Lock()
	defer logoMu.Unlock()
	key := fmt.Sprintf("%s|%d|%.4f|", which, size, scale)
	if bg != nil {
		key += fmt.Sprintf("%02x%02x%02x", bg.R, bg.G, bg.B)
	}
	if img, ok := tileCache[key]; ok {
		return img
	}
	src := lg.light
	if which == "dark" {
		src = lg.dark
	}
	img := rasterizeLogo(src, size, scale)
	if bg != nil {
		img = compositeOnBackground(img, *bg)
	}
	tileCache[key] = img
	return img
}

// Render 生成一张图（结果缓存复用；调用方只读）。
func Render(s Spec) *image.NRGBA {
	lg := mustLogos()
	switch s.Kind {
	case KindFull:
		scale := s.MarkScale
		if scale <= 0 {
			scale = 1
		}
		bg := lg.lightTile
		return tileFor(lg, "light", s.W, scale, &bg)
	case KindSplash:
		bg := splashLight
		if s.Dark {
			bg = splashDark
		}
		img := image.NewNRGBA(image.Rect(0, 0, s.W, s.H))
		fillSolid(img, bg)
		dpr := s.DPR
		if dpr <= 0 {
			dpr = 1
		}
		// logo 方块 112 CSS 像素（标记约 86 CSS 像素，与旧版 88 像素的标记视觉大小一致），居中略偏上。
		tileSize := 112 * dpr
		which := "light"
		if s.Dark {
			which = "dark"
		}
		tile := tileFor(lg, which, tileSize, 1, nil)
		ox := (s.W - tileSize) / 2
		oy := (s.H-tileSize)/2 - s.W/20
		compositeOver(img, tile, ox, oy)
		return img
	default: // KindAny
		return tileFor(lg, "light", s.W, 1, nil)
	}
}

// Encode 以最高压缩输出 PNG（同一输入总是同一字节）。
func Encode(img *image.NRGBA) []byte {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		panic(fmt.Sprintf("brandassets: 编码 PNG: %v", err)) // 写入内存缓冲区不会失败
	}
	return buf.Bytes()
}

func writeFile(root, rel string, data []byte) error {
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

// generate 把品牌源目录两张源 logo 的全部派生产物写入 outDir。
func generate(brandDir, outDir string) error {
	lg, err := preloadLogos(brandDir)
	if err != nil {
		return err
	}
	svgs, err := derivedSVGs(lg)
	if err != nil {
		return err
	}
	svgPaths := make([]string, 0, len(svgs))
	for p := range svgs {
		svgPaths = append(svgPaths, p)
	}
	sort.Strings(svgPaths)
	for _, p := range svgPaths {
		if err := writeFile(outDir, p, svgs[p]); err != nil {
			return err
		}
	}
	for _, s := range Specs() {
		if err := writeFile(outDir, s.Path, Encode(Render(s))); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	brandDir := flag.String("brand-dir", defaultBrandDir, "品牌源目录（含 logo.svg 与 logo-dark.svg）")
	outDir := flag.String("out-dir", "build/brand/official", "派生产物输出目录（构建产物，不入库）")
	links := flag.Bool("links", false, "只输出移动端入口页的 apple-touch-startup-image 标签（粘贴到 web/apps/mobile/index.html）")
	flag.Parse()
	if *links {
		for _, s := range Specs() {
			if s.Kind == KindSplash {
				fmt.Println("    " + StartupLink(s))
			}
		}
		return
	}
	if err := generate(*brandDir, *outDir); err != nil {
		fmt.Fprintln(os.Stderr, "brandassets:", err)
		os.Exit(1)
	}
}
