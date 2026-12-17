package dsl

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/invopop/jsonschema"
)

// Branding 是 Application.spec.branding：应用站点外观（第 5.4 节、第 12.12 节）。全部可选；
// 默认值由 Application.ResolveBranding 填入。
type Branding struct {
	Title        string `json:"title,omitempty" jsonschema_description:"站点标题与浏览器标签名；默认 metadata.title"`
	Logo         string `json:"logo,omitempty" jsonschema_description:"data URI（image/png、image/webp、image/svg+xml），解码后 ≤ 48 KB；只以 <img> 显示，同时用作 favicon"`
	PrimaryColor string `json:"primaryColor,omitempty" jsonschema_description:"主题色；默认设计系统主色 #3358D4"`
	NavLayout    string `json:"navLayout,omitempty" jsonschema_description:"sidebar（左侧菜单）| top（顶部菜单）"`
	Home         string `json:"home,omitempty" jsonschema_description:"站点首页：auto（Navigation 第一项）| todo（我的待办）| 本应用的 View 名"`
	Density      string `json:"density,omitempty" jsonschema_description:"comfortable | compact；用户个人偏好优先"`
	Footer       string `json:"footer,omitempty" jsonschema_description:"页脚纯文本，不解析链接与 HTML"`
}

// branding 各键的取值约束（第 5.4 节的规范性 JSON Schema 摘录）。
const (
	BrandingLogoPattern   = `^data:image/(png|webp|svg\+xml);base64,[A-Za-z0-9+/]+={0,2}$`
	BrandingLogoMaxLength = 70000
	// BrandingLogoMaxBytes 是 Logo base64 解码后的最大字节数（48 KB）。
	BrandingLogoMaxBytes = 48 * 1024
	BrandingHomePattern  = `^(auto|todo|[a-z][a-z0-9]*(_[a-z0-9]+)*)$`
	BrandingColorPattern = `^#[0-9A-Fa-f]{6}$`
	// DefaultPrimaryColor 是设计系统主色 colorPrimary（第 12.10.1 节）。
	DefaultPrimaryColor = "#3358D4"
	// BrandingMinContrast 是主色与白色的最低对比度；低于它时校验给出警告（第 5.4 节）。
	BrandingMinContrast = 3.0
)

// JSONSchemaExtend 写入 struct tag 无法表达的约束（pattern 中含逗号与竖线）。
func (Branding) JSONSchemaExtend(s *jsonschema.Schema) {
	set := func(name string, f func(p *jsonschema.Schema)) {
		if p, ok := s.Properties.Get(name); ok {
			f(p)
		}
	}
	one, forty, twoHundred, logoMax := uint64(1), uint64(40), uint64(200), uint64(BrandingLogoMaxLength)
	set("title", func(p *jsonschema.Schema) { p.MinLength, p.MaxLength = &one, &forty })
	set("logo", func(p *jsonschema.Schema) { p.MaxLength, p.Pattern = &logoMax, BrandingLogoPattern })
	set("primaryColor", func(p *jsonschema.Schema) { p.Pattern = BrandingColorPattern })
	set("navLayout", func(p *jsonschema.Schema) { p.Enum, p.Default = []any{"sidebar", "top"}, "sidebar" })
	set("home", func(p *jsonschema.Schema) { p.Pattern, p.Default = BrandingHomePattern, "auto" })
	set("density", func(p *jsonschema.Schema) { p.Enum, p.Default = []any{"comfortable", "compact"}, "comfortable" })
	set("footer", func(p *jsonschema.Schema) { p.MaxLength = &twoHundred })
}

// ResolveBranding 返回填入默认值的 branding（第 5.4 节）：title 默认 metadata.title（为空时取应用 key），
// primaryColor 默认 DefaultPrimaryColor，navLayout 默认 sidebar，home 默认 auto，density 默认 comfortable；
// logo、footer 未设置时保持为空。
func (a *Application) ResolveBranding() Branding {
	var b Branding
	if a.Spec.Branding != nil {
		b = *a.Spec.Branding
	}
	if b.Title == "" {
		b.Title = a.Metadata.Title
		if b.Title == "" {
			b.Title = a.Metadata.Name
		}
	}
	if b.PrimaryColor == "" {
		b.PrimaryColor = DefaultPrimaryColor
	}
	if b.NavLayout == "" {
		b.NavLayout = "sidebar"
	}
	if b.Home == "" {
		b.Home = "auto"
	}
	if b.Density == "" {
		b.Density = "comfortable"
	}
	return b
}

// DecodeLogo 解码 Logo data URI，返回媒体类型与内容；类型或编码不合法、解码后超过 48 KB 时返回错误。
func DecodeLogo(uri string) (mediaType string, data []byte, err error) {
	if !logoRE.MatchString(uri) {
		return "", nil, errors.New("Logo 必须是 image/png、image/webp 或 image/svg+xml 的 base64 data URI")
	}
	head, b64, _ := strings.Cut(uri, ",")
	mediaType = strings.TrimSuffix(strings.TrimPrefix(head, "data:"), ";base64")
	data, err = base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", nil, fmt.Errorf("Logo 的 base64 编码不合法: %w", err)
	}
	if len(data) > BrandingLogoMaxBytes {
		return "", nil, fmt.Errorf("Logo 解码后为 %d 字节，超过 48 KB", len(data))
	}
	return mediaType, data, nil
}

var (
	logoRE  = regexp.MustCompile(BrandingLogoPattern)
	colorRE = regexp.MustCompile(BrandingColorPattern)
)

// ContrastRatio 按 WCAG 2.x 计算两个 #RRGGBB 颜色的对比度（1–21）。
func ContrastRatio(a, b string) (float64, error) {
	la, err := luminance(a)
	if err != nil {
		return 0, err
	}
	lb, err := luminance(b)
	if err != nil {
		return 0, err
	}
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05), nil
}

func luminance(hex string) (float64, error) {
	if !colorRE.MatchString(hex) {
		return 0, fmt.Errorf("颜色 %q 不是 #RRGGBB", hex)
	}
	var c [3]float64
	for i := range c {
		v, _ := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		s := float64(v) / 255
		if s <= 0.04045 {
			c[i] = s / 12.92
		} else {
			c[i] = math.Pow((s+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2], nil
}

// checkBrandingStructure 是第 2 步中 JSON Schema 之外的结构检查：Logo 解码后的大小与编码。
func (v *validator) checkBrandingStructure(app *Application) {
	b := app.Spec.Branding
	if b == nil || b.Logo == "" {
		return
	}
	if _, _, err := DecodeLogo(b.Logo); err != nil {
		v.errorf(CodeStructure, v.doc(app), "/spec/branding/logo", "%v", err)
	}
}

// checkBrandingRefs 是第 5 步：home 引用的视图必须存在；主色与白色对比度不足时警告。
func (v *validator) checkBrandingRefs(app *Application) {
	b := app.Spec.Branding
	if b == nil {
		return
	}
	d := v.doc(app)
	if h := b.Home; h != "" && h != "auto" && h != "todo" && !hasView(v.app, h) {
		v.refErr(d, "/spec/branding/home", "branding.home 引用的视图 %q 不存在", h)
	}
	if b.PrimaryColor != "" {
		if r, err := ContrastRatio(b.PrimaryColor, "#FFFFFF"); err == nil && r < BrandingMinContrast {
			v.warnf(CodeSemantic, d, "/spec/branding/primaryColor",
				"主题色 %s 与白色的对比度为 %.2f:1，低于 3:1：站点上主色按钮的文字将改用深色", b.PrimaryColor, r)
		}
	}
}

func hasView(a *App, name string) bool {
	for _, vw := range a.Views {
		if vw.Metadata.Name == name {
			return true
		}
	}
	return false
}
