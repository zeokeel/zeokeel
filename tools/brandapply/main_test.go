package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewReplacer(t *testing.T) {
	rep := newReplacer(identity{ID: "zeokeel", Name: "ZeoKeel"}, identity{ID: "acme", Name: "Acme"})
	in := `@zeokeel/ui ZEOKEEL_EVAL_URL ZeoKeel-Env X-ZeoKeel-Signature zeokeel_admin x-zeokeel-type zeokeel:1.0.0@default .zeokeel/runs`
	got := rep.Replace(in)
	want := `@acme/ui ACME_EVAL_URL Acme-Env X-Acme-Signature acme_admin x-acme-type acme:1.0.0@default .acme/runs`
	if got != want {
		t.Fatalf("替换结果:\n got %s\nwant %s", got, want)
	}
}

// ADR-456：apiGroup（含反转形式）优先于 id 替换，OEM 品牌可以选与 id 无关的组名。
func TestNewReplacerAPIGroup(t *testing.T) {
	rep := newReplacer(identity{ID: "zeokeel", Name: "ZeoKeel", APIGroup: "zeokeel.com"}, identity{ID: "acme", Name: "Acme", APIGroup: "apps.acme.io"})
	in := `apiVersion: zeokeel.com/v1 type: com.zeokeel.record.created zeokeel.com/run-as zeokeel_admin`
	got := rep.Replace(in)
	want := `apiVersion: apps.acme.io/v1 type: io.acme.apps.record.created apps.acme.io/run-as acme_admin`
	if got != want {
		t.Fatalf("替换结果:\n got %s\nwant %s", got, want)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestApplyRewritesFilesPathsAndChecksums(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "brands/official/brand.json"), `{"id":"acme","name":"Acme","shortName":"Acme","description":"d","tagline":"Acme 平台","subTagline":"s","i18n":{"zh-CN":{"product":"Acme","tagline":"Acme 平台","subTagline":"s","assistantName":"Acme 助理","poweredBy":"由 Acme 提供","extensionName":"Acme 浏览器助手","extensionPin":"p","extensionDetect":"d"}}}`)
	writeFile(t, filepath.Join(root, "brand.applied.json"), `{"id":"zeokeel","name":"ZeoKeel"}`)
	writeFile(t, filepath.Join(root, "cmd/zeokeel/main.go"), "package main\n// zeokeel CLI\nconst pkg = \"@zeokeel/ui\"\nconst header = \"ZeoKeel-Env\"\nconst scope = \"ZEOKEEL_\"\n")
	writeFile(t, filepath.Join(root, "go.mod"), "module github.com/zeokeel/zeokeel\n\ngo 1.27\n")
	writeFile(t, filepath.Join(root, "migrations/platform/0001_init.up.sql"), "GRANT SELECT ON platform.t TO zeokeel_platform_rw; -- zeokeel\n")
	mig, _ := os.ReadFile(filepath.Join(root, "migrations/platform/0001_init.up.sql"))
	sum := sha256.Sum256(mig)
	oldChecksum := hex.EncodeToString(sum[:])
	writeFile(t, filepath.Join(root, "internal/store/migrate_legacy.go"), "package store\n\nvar legacyMigrationChecksums = map[int]string{}\n")
	writeFile(t, filepath.Join(root, "web/apps/console/package.json"), `{"name":"@zeokeel/console"}`)
	writeFile(t, filepath.Join(root, "deploy/helm/zeokeel/Chart.yaml"), "name: zeokeel\n")
	writeFile(t, filepath.Join(root, "deploy/systemd/zeokeel.service"), "Description=ZeoKeel\n")
	writeFile(t, filepath.Join(root, "docs/ZeoKeel产品方案.md"), "# ZeoKeel 产品方案\n")

	// dry-run 不写任何文件
	if err := run(options{Root: root, BrandDir: "brands/official", DryRun: true, NoGen: true, NoInstall: true}); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "cmd/zeokeel/main.go")); err != nil {
		t.Fatalf("dry-run 不应移动文件: %v", err)
	}

	if err := run(options{Root: root, BrandDir: "brands/official", NoGen: true, NoInstall: true}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// 路径改名
	for _, p := range []string{"cmd/acme/main.go", "deploy/helm/acme/Chart.yaml", "deploy/systemd/acme.service", "docs/Acme产品方案.md"} {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Errorf("缺少改名后的路径 %s: %v", p, err)
		}
	}
	for _, p := range []string{"cmd/zeokeel", "deploy/helm/zeokeel", "deploy/systemd/zeokeel.service", "docs/ZeoKeel产品方案.md"} {
		if _, err := os.Stat(filepath.Join(root, p)); err == nil {
			t.Errorf("旧路径仍存在: %s", p)
		}
	}
	// 文件内容
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	mainGo := read("cmd/acme/main.go")
	for _, want := range []string{"// acme CLI", "@acme/ui", "Acme-Env", "ACME_"} {
		if !strings.Contains(mainGo, want) {
			t.Errorf("cmd/acme/main.go 缺少 %q：%s", want, mainGo)
		}
	}
	if !strings.Contains(read("go.mod"), "github.com/acme/acme") {
		t.Errorf("go.mod 未替换模块路径：%s", read("go.mod"))
	}
	if !strings.Contains(read("brands/official/brand.json"), `"product":"Acme"`) {
		t.Errorf("brand.json 未替换：%s", read("brands/official/brand.json"))
	}
	if !strings.Contains(read("web/apps/console/package.json"), `"@acme/console"`) {
		t.Errorf("包作用域未替换：%s", read("web/apps/console/package.json"))
	}
	var ap identity
	b, _ := os.ReadFile(filepath.Join(root, "brand.applied.json"))
	if err := json.Unmarshal(b, &ap); err != nil || ap.ID != "acme" || ap.Name != "Acme" {
		t.Fatalf("applied.json = %s err=%v", b, err)
	}
	// 迁移校验和兼容表记录改名前的哈希，迁移文件本身已替换
	legacy := read("internal/store/migrate_legacy.go")
	if !strings.Contains(legacy, `1: "`+oldChecksum+`"`) {
		t.Errorf("migrate_legacy.go 未记录旧校验和：%s", legacy)
	}
	if !strings.Contains(read("migrations/platform/0001_init.up.sql"), "acme_platform_rw") {
		t.Errorf("迁移文件未替换")
	}
	// 再次运行应提示未变化（幂等）
	if err := run(options{Root: root, BrandDir: "brands/official", NoGen: true, NoInstall: true}); err != nil {
		t.Fatalf("第二次运行: %v", err)
	}
}

func TestRunRejectsInvalidIdentity(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "brands/official/brand.json"), `{"id":"Bad Name","name":"x y"}`)
	writeFile(t, filepath.Join(root, "brand.applied.json"), `{"id":"zeokeel","name":"ZeoKeel"}`)
	if err := run(options{Root: root, BrandDir: "brands/official", NoGen: true, NoInstall: true}); err == nil || !strings.Contains(err.Error(), "id") {
		t.Fatalf("非法 id 应报错，got %v", err)
	}
}
