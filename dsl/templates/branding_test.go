package templates

import (
	"encoding/base64"
	"encoding/xml"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// categoryColor 是第 14.8.1 节的分类主题色：同一分类的模板用同一主题色，template.yaml 的 color 与
// Application.spec.branding.primaryColor 都取它（与白色对比度 ≥ 4.5:1，不触发第 5.4 节的对比度警告）。
var categoryColor = map[string]string{
	"sales": "#3358D4", "admin": "#6E56CF", "finance": "#1A7F4B", "procurement": "#B54708",
	"hr": "#C2255C", "it": "#0E7C86", "project": "#7C6A0A", "quality": "#4B6478",
}

var (
	numberInWhen = regexp.MustCompile(`[0-9]+\.[0-9]+|[0-9]{3,}`)
	svgColorRe   = regexp.MustCompile(`#[0-9A-Fa-f]{3,8}\b|rgba?\(`)
)

// TestBranding：每个模板都有 branding（第 5.4 节）——主题色与分类一致、导航布局与菜单项数相符、首页、
// 单色 SVG Logo（data URI、≤ 48 KB、无脚本）、站点标题与页脚。
func TestBranding(t *testing.T) {
	seen := map[string]bool{}
	for c, col := range categoryColor {
		if seen[col] {
			t.Errorf("分类 %s 的主题色与其他分类重复", c)
		}
		seen[col] = true
	}
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			app := mustApp(t, name)
			m, err := MetaOf(name)
			if err != nil {
				t.Fatal(err)
			}
			b := app.Application.Spec.Branding
			if b == nil {
				t.Fatal("缺少 spec.branding")
			}
			want := categoryColor[m.Category]
			if b.PrimaryColor != want || m.Color != want {
				t.Errorf("branding.primaryColor %s、template.yaml color %s 应为分类 %s 的主题色 %s", b.PrimaryColor, m.Color, m.Category, want)
			}
			top := len(app.Navigation.Spec.Items)
			switch b.NavLayout {
			case "top":
				if top > 7 {
					t.Errorf("顶部菜单只适合 ≤ 7 个一级菜单项，实有 %d", top)
				}
			case "sidebar":
			default:
				t.Errorf("navLayout 应显式写 sidebar 或 top，得到 %q", b.NavLayout)
			}
			if b.Home == "" || b.Home == "auto" {
				t.Errorf("应指定首页（todo 或视图名），得到 %q", b.Home)
			} else if b.Home != "todo" && !viewNamed(app, b.Home) {
				t.Errorf("首页视图 %s 不存在", b.Home)
			}
			if b.Title == "" || utf8.RuneCountInString(b.Title) > 40 || b.Footer == "" {
				t.Errorf("应有站点标题（≤ 40 字）与页脚：%+v", b)
			}
			checkLogo(t, b.Logo, want)
			// 自定的金额 / 天数阈值写进说明（可在流程中修改）。
			for _, ap := range app.Approvals {
				for _, s := range ap.Spec.Steps {
					if numberInWhen.MatchString(s.When) && !strings.Contains(m.Description, "可在流程中修改") {
						t.Errorf("审批 %s 有阈值条件 %q，template.yaml 的说明应写明阈值并注明 \"可在流程中修改\"", ap.Metadata.Name, s.When)
					}
				}
			}
		})
	}
}

// checkLogo：data:image/svg+xml;base64，解码后 ≤ 48 KB、根元素 svg、无脚本与事件属性、只用一种颜色。
func checkLogo(t *testing.T, logo, color string) {
	t.Helper()
	const prefix = "data:image/svg+xml;base64,"
	if !strings.HasPrefix(logo, prefix) {
		t.Errorf("logo 应为 SVG data URI")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(logo, prefix))
	if err != nil || len(raw) > dsl.BrandingLogoMaxBytes {
		t.Errorf("logo 解码失败或超过 48 KB：%v", err)
		return
	}
	var root struct{ XMLName xml.Name }
	if err := xml.Unmarshal(raw, &root); err != nil || root.XMLName.Local != "svg" {
		t.Errorf("logo 不是 SVG：%v", err)
	}
	s := strings.ToLower(string(raw))
	if strings.Contains(s, "<script") || regexp.MustCompile(`\son[a-z]+=`).MatchString(s) || strings.Contains(s, "href=\"http") {
		t.Errorf("logo 不得含脚本、事件属性或外部引用")
	}
	for _, c := range svgColorRe.FindAllString(string(raw), -1) {
		if !strings.EqualFold(c, color) {
			t.Errorf("logo 应为单色 %s，出现了 %s", color, c)
		}
	}
	if !strings.Contains(strings.ToLower(string(raw)), strings.ToLower(color)) {
		t.Errorf("logo 应使用主题色 %s", color)
	}
}

func viewNamed(app *dsl.App, name string) bool {
	for _, v := range app.Views {
		if v.Metadata.Name == name {
			return true
		}
	}
	return false
}
