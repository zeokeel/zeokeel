package main

import (
	"bytes"
	"encoding/json"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func at(t *testing.T, s Spec, x, y int) color.NRGBA {
	t.Helper()
	return Render(s).NRGBAAt(x, y)
}

func find(t *testing.T, path string) Spec {
	t.Helper()
	for _, s := range Specs() {
		if s.Path == path {
			return s
		}
	}
	t.Fatalf("没有 %s", path)
	return Spec{}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// 源 logo：浅色白底、暗色黑底，标记部分必须逐字节一致且是彩色渐变（不得单色/currentColor）。
func TestSourceLogosLightDark(t *testing.T) {
	root := repoRoot(t)
	lg, err := loadLogos(filepath.Join(root, filepath.FromSlash(defaultBrandDir)))
	if err != nil {
		t.Fatalf("loadLogos: %v", err)
	}
	if lg.lightTile != (color.NRGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Errorf("浅色底应为 #FFFFFF：%v", lg.lightTile)
	}
	if lg.darkTile != (color.NRGBA{R: 0, G: 0, B: 0, A: 255}) {
		t.Errorf("暗色底应为 #000000：%v", lg.darkTile)
	}
	if bytes.Equal(lg.lightRaw, lg.darkRaw) {
		t.Fatal("浅色与暗色源 logo 不应完全相同")
	}
	lm, err := stripTile(lg.lightRaw)
	if err != nil {
		t.Fatal(err)
	}
	dm, err := stripTile(lg.darkRaw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(lm, dm) {
		t.Error("浅色与暗色 logo 的标记部分应完全一致（只允许方块底色不同）")
	}
	for _, raw := range [][]byte{lg.lightRaw, lg.darkRaw} {
		s := string(raw)
		if strings.Contains(s, "currentColor") {
			t.Error("源 logo 不得使用 currentColor（应为固定彩色渐变，见 brands/README.md）")
		}
		if strings.Count(s, "<linearGradient") < 4 {
			t.Errorf("源 logo 应包含彩色渐变标记，实际 %d 个 linearGradient", strings.Count(s, "<linearGradient"))
		}
	}
}

// 透明标记与 favicon/icon 都由两张源 logo 派生。
func TestDerivedSVGs(t *testing.T) {
	lg := mustLogos()
	svgs, err := derivedSVGs(lg)
	if err != nil {
		t.Fatal(err)
	}
	mark := string(svgs[markLogoRel])
	if strings.Contains(mark, `width="1254"`) && strings.Contains(mark, `height="1254"`) && strings.Contains(mark, "<rect") {
		t.Error("logo-mark.svg 应去掉方块底")
	}
	if !strings.Contains(mark, "<g ") || !strings.Contains(mark, "<linearGradient") {
		t.Error("logo-mark.svg 应保留彩色标记与渐变")
	}
	if _, err := parseLogoSVG([]byte(mark)); err != nil {
		t.Errorf("logo-mark.svg 无法解析：%v", err)
	}
	if !bytes.Equal(svgs[brandIconsDir+"favicon.svg"], lg.lightRaw) {
		t.Error("favicon.svg 应取浅色源 logo")
	}
	if !bytes.Equal(svgs[brandIconsDir+"favicon-dark.svg"], lg.darkRaw) {
		t.Error("favicon-dark.svg 应取暗色源 logo")
	}
	if !bytes.Equal(svgs[brandIconsDir+"icon.svg"], lg.lightRaw) {
		t.Error("icon.svg 应取浅色源 logo")
	}
}

// 普通图标：透明圆角外、白色方块底、彩色标记。
func TestIconAny(t *testing.T) {
	s := find(t, brandIconsDir+"icon-192.png")
	img := Render(s)
	if b := img.Bounds(); b.Dx() != 192 || b.Dy() != 192 {
		t.Fatalf("尺寸 %v", b)
	}
	if c := img.NRGBAAt(0, 0); c.A != 0 {
		t.Errorf("角落应透明：%v", c)
	}
	// 方块左侧中段在标记之外：白色底
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	if c := img.NRGBAAt(8, 96); c != white {
		t.Errorf("方块底应为白色：%v", c)
	}
	// 中央区域应出现饱和的彩色标记（不是白/黑/灰）
	colored := false
	for y := 40; y < 152 && !colored; y++ {
		for x := 40; x < 152; x++ {
			c := img.NRGBAAt(x, y)
			mx, mn := max(c.R, c.G, c.B), min(c.R, c.G, c.B)
			if c.A == 255 && int(mx)-int(mn) > 60 {
				colored = true
				break
			}
		}
	}
	if !colored {
		t.Error("图标中央应包含彩色标记")
	}
}

// maskable 与 apple-touch-icon：满版不透明（方块底铺满），maskable 的标记留在中心 80% 安全圆内。
func TestMaskableAndAppleIconsAreOpaqueFullBleed(t *testing.T) {
	lg := mustLogos()
	for _, p := range []string{brandIconsDir + "maskable-512.png", brandIconsDir + "apple-touch-icon.png"} {
		s := find(t, p)
		img := Render(s)
		for y := 0; y < s.H; y++ {
			for x := 0; x < s.W; x++ {
				if c := img.NRGBAAt(x, y); c.A != 255 {
					t.Fatalf("%s (%d,%d) 应不透明：%v", p, x, y, c)
				}
			}
		}
		if c := img.NRGBAAt(0, 0); c != lg.lightTile {
			t.Errorf("%s 角落应为满版底色：%v", p, c)
		}
		nonBg := false
		for y := 0; y < s.H; y++ {
			for x := 0; x < s.W; x++ {
				if img.NRGBAAt(x, y) != lg.lightTile {
					nonBg = true
				}
			}
		}
		if !nonBg {
			t.Errorf("%s 中央应有标记", p)
		}
	}
	if s := find(t, brandIconsDir+"apple-touch-icon.png"); s.W != 180 || s.H != 180 {
		t.Errorf("apple-touch-icon 尺寸 %dx%d", s.W, s.H)
	}
	// maskable：任何非底色像素都必须落在中心 80% 安全圆内（半径 0.4*W）。
	s := find(t, brandIconsDir+"maskable-512.png")
	img := Render(s)
	cx, cy := float64(s.W)/2, float64(s.H)/2
	maxR := 0.40 * float64(s.W)
	for y := 0; y < s.H; y++ {
		for x := 0; x < s.W; x++ {
			if img.NRGBAAt(x, y) == lg.lightTile {
				continue
			}
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			if r := dx*dx + dy*dy; r > maxR*maxR {
				t.Fatalf("maskable 像素 (%d,%d) 超出安全圆：距离 %.1f > %.1f", x, y, sqrt(r), maxR)
			}
		}
	}
}

func sqrt(v float64) float64 {
	// 小工具：避免测试文件再引入 math 仅为一处开方
	z := v
	for range 20 {
		z = (z + v/z) / 2
	}
	return z
}

// 启动图：浅色用 logo.svg、暗色用 logo-dark.svg；底色分别为 bgLayout 浅/暗，logo 居中略偏上。
func TestSplashLightAndDark(t *testing.T) {
	lg := mustLogos()
	var light, dark int
	for _, s := range Specs() {
		if s.Kind != KindSplash {
			continue
		}
		if s.Dark {
			dark++
		} else {
			light++
		}
		img := Render(s)
		if b := img.Bounds(); b.Dx() != s.W || b.Dy() != s.H || s.W >= s.H {
			t.Fatalf("%s 尺寸 %v", s.Path, b)
		}
		want := splashLight
		if s.Dark {
			want = splashDark
		}
		if c := img.NRGBAAt(0, 0); c != want {
			t.Errorf("%s 底色 %v", s.Path, c)
		}
		tileSize := 112 * s.DPR
		ox, oy := (s.W-tileSize)/2, (s.H-tileSize)/2-s.W/20
		// 方块上沿中段（标记上方）应取对应源 logo 的方块底色
		wantTile := lg.lightTile
		if s.Dark {
			wantTile = lg.darkTile
		}
		if c := img.NRGBAAt(s.W/2, oy+6); c != wantTile {
			t.Errorf("%s 方块底色 %v，期望 %v", s.Path, c, wantTile)
		}
		if c := img.NRGBAAt(ox+tileSize/2, oy+tileSize/2); c.A != 255 || c == want {
			t.Errorf("%s 中央应有标记/方块：%v", s.Path, c)
		}
	}
	if light == 0 || light != dark {
		t.Fatalf("启动图浅色 %d 张、深色 %d 张", light, dark)
	}
}

// 移动端入口页为每张启动图声明 apple-touch-startup-image（按设备尺寸与明暗选择）。
func TestMobileIndexDeclaresEverySplash(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "web/apps/mobile/index.html"))
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, s := range Specs() {
		if s.Kind != KindSplash {
			continue
		}
		tag := StartupLink(s)
		if !strings.Contains(html, tag) {
			t.Errorf("index.html 缺少：%s", tag)
		}
	}
}

// 浏览器扩展 manifest 引用的图标都由生成器产出（构建时复制到 browser-extension/icons/）。
func TestExtensionIconsReferenced(t *testing.T) {
	root := repoRoot(t)
	var mf struct {
		Icons  map[string]string `json:"icons"`
		Action struct {
			DefaultIcon map[string]string `json:"default_icon"`
		} `json:"action"`
	}
	b, err := os.ReadFile(filepath.Join(root, "browser-extension/manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &mf); err != nil {
		t.Fatal(err)
	}
	if len(mf.Icons) == 0 || len(mf.Action.DefaultIcon) == 0 {
		t.Fatal("manifest 缺少 icons / action.default_icon")
	}
	known := map[string]bool{}
	for _, s := range Specs() {
		if strings.HasPrefix(s.Path, extensionIconsDir) {
			known[strings.TrimPrefix(s.Path, extensionIconsDir)] = true
		}
	}
	for _, m := range []map[string]string{mf.Icons, mf.Action.DefaultIcon} {
		for size, rel := range m {
			name := strings.TrimPrefix(rel, "icons/")
			if !known[name] {
				t.Errorf("manifest 图标 %s=%s 不是 brandassets 生成的派生图标", size, rel)
			}
		}
	}
}

// 生成器把所有派生产物写入输出目录（构建目录），不写回品牌源目录。
func TestGenerateToOutDir(t *testing.T) {
	root := repoRoot(t)
	out := t.TempDir()
	if err := generate(filepath.Join(root, filepath.FromSlash(defaultBrandDir)), out); err != nil {
		t.Fatal(err)
	}
	lg := mustLogos()
	svgs, err := derivedSVGs(lg)
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range svgs {
		got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("%s：%v", rel, err)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s 与生成结果不一致", rel)
		}
	}
	for _, s := range Specs() {
		got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(s.Path)))
		if err != nil {
			t.Errorf("%s：%v", s.Path, err)
			continue
		}
		if !bytes.Equal(got, Encode(Render(s))) {
			t.Errorf("%s 与生成结果不一致", s.Path)
		}
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(defaultBrandDir), "logo-mark.svg")); err == nil {
		t.Error("品牌源目录不应写入 logo-mark.svg")
	}
}
