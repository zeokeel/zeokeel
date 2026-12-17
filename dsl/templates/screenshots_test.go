package templates

import (
	"errors"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// shotsDir 是截图的前端静态资源目录（第 14.8.1 节、第 19 章 ADR-026）。
const shotsDir = "../../web/apps/console/public/template-shots"

// 截图规格（第 14.8.1 节）：PNG、1280×800（16:10）、单张不超过 200 KiB。
const (
	shotWidth, shotHeight = 1280, 800
	shotMaxBytes          = 200 << 10
)

// TestScreenshotPages：每个截图位写了 page，且 page 指向模板 DSL 中存在的视图 / 对象，approvals 要求模板有审批。
func TestScreenshotPages(t *testing.T) {
	for _, n := range Names() {
		t.Run(n, func(t *testing.T) {
			m, err := MetaOf(n)
			if err != nil {
				t.Fatal(err)
			}
			app := mustApp(t, n)
			for _, s := range m.Screenshots {
				if !strings.HasSuffix(s.File, ".png") {
					t.Errorf("截图 %s 应为 .png", s.File)
				}
				kind, target := SplitShotPage(s.Page)
				switch kind {
				case "view":
					if !viewNamed(app, target) {
						t.Errorf("截图 %s 的 page %q：视图不存在", s.File, s.Page)
					}
				case "list", "new", "record":
					if app.Object(target) == nil {
						t.Errorf("截图 %s 的 page %q：对象不存在", s.File, s.Page)
					}
				case "approvals":
					if len(app.Approvals) == 0 {
						t.Errorf("截图 %s 的 page %q：模板没有审批", s.File, s.Page)
					}
				default:
					t.Errorf("截图 %s 缺少 page 或格式不对：%q", s.File, s.Page)
				}
			}
		})
	}
}

// TestScreenshotFiles：template.yaml 引用的截图文件都存在于前端静态资源目录，是 1280×800 的 PNG 且不超过 200 KiB；
// 目录中没有未被引用的文件（第 14.8.1 节）。截图由 test/e2e/playwright 的 shots 项目生成。
func TestScreenshotFiles(t *testing.T) {
	if _, err := os.Stat(shotsDir); err != nil {
		t.Skip("模板截图未生成（生成物不入库；在 test/e2e/playwright 运行 ZEOKEEL_E2E_BIN=<zeokeel> pnpm shots 后生成到忽略目录）")
	}
	for _, n := range Names() {
		t.Run(n, func(t *testing.T) {
			m, err := MetaOf(n)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{}
			for _, s := range m.Screenshots {
				want[s.File] = true
				p := filepath.Join(shotsDir, n, s.File)
				fi, err := os.Stat(p)
				if err != nil {
					t.Errorf("缺少截图 %s（运行 test/e2e/playwright 的 pnpm shots 生成）", p)
					continue
				}
				if fi.Size() > shotMaxBytes {
					t.Errorf("截图 %s 有 %d 字节，超过 %d", p, fi.Size(), shotMaxBytes)
				}
				f, err := os.Open(p)
				if err != nil {
					t.Fatal(err)
				}
				cfg, err := png.DecodeConfig(f)
				_ = f.Close()
				if err != nil {
					t.Errorf("截图 %s 不是 PNG：%v", p, err)
					continue
				}
				if cfg.Width != shotWidth || cfg.Height != shotHeight {
					t.Errorf("截图 %s 为 %d×%d，应为 %d×%d", p, cfg.Width, cfg.Height, shotWidth, shotHeight)
				}
			}
			ents, err := os.ReadDir(filepath.Join(shotsDir, n))
			if err != nil {
				return // 目录缺失已在上面逐个报告
			}
			for _, e := range ents {
				if !want[e.Name()] {
					t.Errorf("%s/%s 未被 template.yaml 引用", n, e.Name())
				}
			}
		})
	}
}

// TestReadMetaShotPage：page 只能是 views/<视图>、objects/<对象>[/new|/:first]、approvals 之一。
func TestReadMetaShotPage(t *testing.T) {
	src, err := fs.ReadFile(FS(), "crm/template.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		page string
		ok   bool
	}{
		{"views/opportunity_pipeline", true},
		{"objects/customer", true},
		{"objects/customer/new", true},
		{"objects/customer/:first", true},
		{"approvals", true},
		{"", true}, // 省略时只是没有截图生成入口
		{"views/", false},
		{"views/Bad", false},
		{"objects/customer/123", false},
		{"/views/x", false},
		{"approvals/x", false},
		{"studio", false},
	} {
		y := strings.Replace(string(src), "page: views/opportunity_pipeline", "page: '"+c.page+"'", 1)
		fsys := fstest.MapFS{"crm/template.yaml": {Data: []byte(y)}}
		_, err := ReadMeta(fsys, "crm")
		if (err == nil) != c.ok {
			t.Errorf("page %q：err = %v，期望 ok = %v", c.page, err, c.ok)
		}
		if err != nil && errors.Is(err, ErrNoMeta) {
			t.Errorf("page %q：不应是 ErrNoMeta", c.page)
		}
	}
}

func TestSplitShotPage(t *testing.T) {
	for page, want := range map[string][2]string{
		"views/task_board":      {"view", "task_board"},
		"objects/ticket":        {"list", "ticket"},
		"objects/ticket/new":    {"new", "ticket"},
		"objects/ticket/:first": {"record", "ticket"},
		"approvals":             {"approvals", ""},
		"":                      {"", ""},
		"objects/ticket/x":      {"", ""},
		"views/a/b":             {"", ""},
	} {
		k, tg := SplitShotPage(page)
		if k != want[0] || tg != want[1] {
			t.Errorf("SplitShotPage(%q) = %q, %q，期望 %q, %q", page, k, tg, want[0], want[1])
		}
	}
}
