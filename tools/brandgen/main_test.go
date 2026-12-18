package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validBrand = `{
  "id": "zeokeel",
  "name": "ZeoKeel",
  "apiGroup": "zeokeel.com",
  "shortName": "ZeoKeel",
  "description": "d",
  "tagline": "t",
  "subTagline": "s",
  "mailFrom": "ZeoKeel <noreply@example.com>",
  "totpIssuer": "ZeoKeel",
  "oauthClientName": "ZeoKeel",
  "i18n": {
    "zh-CN": {"product":"ZeoKeel","tagline":"t","subTagline":"s","assistantName":"a","poweredBy":"p","extensionName":"e","extensionPin":"pin","extensionDetect":"d"},
    "en-US": {"product":"ZeoKeel","tagline":"t","subTagline":"s","assistantName":"a","poweredBy":"p","extensionName":"e","extensionPin":"pin","extensionDetect":"d"}
  }
}`

func writeBrand(t *testing.T, root, name, body string) {
	t.Helper()
	p := filepath.Join(root, name, "brand.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGenerate(t *testing.T) {
	brands := t.TempDir()
	writeBrand(t, brands, "official", validBrand)
	goOut := filepath.Join(t.TempDir(), "branddata.gen.go")
	webOut := filepath.Join(t.TempDir(), "brand.gen.json")
	if err := run(brands, "official", goOut, webOut, false); err != nil {
		t.Fatalf("run: %v", err)
	}
	goSrc, err := os.ReadFile(goOut)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), goOut, goSrc, 0); err != nil {
		t.Fatalf("生成的 Go 文件无法解析: %v", err)
	}
	if !strings.Contains(string(goSrc), `const brandJSON = "`) {
		t.Fatalf("生成的 Go 文件缺少 brandJSON：%s", goSrc)
	}
	webSrc, err := os.ReadFile(webOut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(webSrc), `"brand": {`) || !strings.Contains(string(webSrc), `"i18n": {`) {
		t.Fatalf("前端生成物应拆分为 brand 与 i18n：%s", webSrc)
	}
	// 幂等且 -check 通过
	if err := run(brands, "official", goOut, webOut, true); err != nil {
		t.Fatalf("check: %v", err)
	}
	// 源变更后 -check 应失败
	writeBrand(t, brands, "official", strings.Replace(validBrand, `"name": "ZeoKeel"`, `"name": "Acme"`, 1))
	if err := run(brands, "official", goOut, webOut, true); err == nil {
		t.Fatal("源变化后 -check 应报错")
	}
}

func TestRejectsInvalidBrand(t *testing.T) {
	brands := t.TempDir()
	writeBrand(t, brands, "official", `{"id":"x","name":"X","apiGroup":"x.example.com","shortName":"X","description":"d","tagline":"t","subTagline":"s","mailFrom":"m"}`)
	goOut := filepath.Join(t.TempDir(), "g.go")
	webOut := filepath.Join(t.TempDir(), "w.json")
	if err := run(brands, "official", goOut, webOut, false); err == nil || !strings.Contains(err.Error(), "i18n") {
		t.Fatalf("缺少 i18n 应报错，got %v", err)
	}
	writeBrand(t, brands, "official", strings.Replace(validBrand, `"product":"ZeoKeel"`, `"product":"Other"`, 1))
	if err := run(brands, "official", goOut, webOut, false); err == nil || !strings.Contains(err.Error(), "product") {
		t.Fatalf("product 与 name 不一致应报错，got %v", err)
	}
	if err := run(brands, "missing", goOut, webOut, false); err == nil {
		t.Fatal("缺少品牌目录应报错")
	}
}

// ADR-456：apiGroup 必填，必须是合法 DNS 名且至少含一个点。
func TestRejectsInvalidAPIGroup(t *testing.T) {
	brands := t.TempDir()
	goOut := filepath.Join(t.TempDir(), "g.go")
	webOut := filepath.Join(t.TempDir(), "w.json")
	for _, bad := range []string{"", "zeokeel", "Zeokeel.com", "zeo_keel.com", "-zeokeel.com", "zeokeel.com.", strings.Repeat("a", 60) + ".com"} {
		body := strings.Replace(validBrand, `"apiGroup": "zeokeel.com"`, `"apiGroup": "`+bad+`"`, 1)
		writeBrand(t, brands, "official", body)
		if err := run(brands, "official", goOut, webOut, false); err == nil || !strings.Contains(err.Error(), "apiGroup") {
			t.Errorf("apiGroup=%q 应被拒绝，got %v", bad, err)
		}
	}
	writeBrand(t, brands, "official", validBrand)
	if err := run(brands, "official", goOut, webOut, false); err != nil {
		t.Fatalf("合法 apiGroup 应通过: %v", err)
	}
}
