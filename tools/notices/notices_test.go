package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseGoList(t *testing.T) {
	data := `{"ImportPath":"fmt","Standard":true}
{"ImportPath":"example.com/me/cmd","Module":{"Path":"example.com/me","Main":true,"Dir":"/src"}}
{"ImportPath":"github.com/b/x/sub","Module":{"Path":"github.com/b/x","Version":"v1.0.0","Dir":"/mod/b"}}
{"ImportPath":"github.com/b/x","Module":{"Path":"github.com/b/x","Version":"v1.0.0","Dir":"/mod/b"}}
{"ImportPath":"github.com/a/y","Module":{"Path":"github.com/a/y","Version":"v0.2.0","Dir":"/mod/a","Replace":{"Path":"github.com/a/y","Version":"v0.2.1","Dir":"/mod/a2"}}}
`
	ms, err := ParseGoList([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 {
		t.Fatalf("got %+v", ms)
	}
	if ms[0].Path != "github.com/a/y" || ms[0].Version != "v0.2.1" || ms[0].Dir != "/mod/a2" {
		t.Fatalf("replace 应取替换后的模块：%+v", ms[0])
	}
	if ms[1].Path != "github.com/b/x" || ms[1].Dir != "/mod/b" {
		t.Fatalf("%+v", ms[1])
	}
}

func TestLicenseFiles(t *testing.T) {
	d := t.TempDir()
	for _, n := range []string{"LICENSE", "NOTICE.txt", "COPYING", "license-MIT", "README.md", "licensecheck.go"} {
		write(t, filepath.Join(d, n), n)
	}
	write(t, filepath.Join(d, "sub", "LICENSE"), "nested")
	got, err := LicenseFiles(d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "COPYING,LICENSE,NOTICE.txt,license-MIT" {
		t.Fatalf("got %v", got)
	}
}

const lock = `---
lockfileVersion: '9.0'

importers:

  .:
    packageManagerDependencies:
      pnpm:
        specifier: 12.28.0
        version: 12.28.0

---
lockfileVersion: '9.0'

importers:

  .:
    devDependencies:
      typescript:
        specifier: 7.0.2
        version: 7.0.2

  apps/console:
    dependencies:
      '@zeokeel/ui':
        specifier: workspace:*
        version: link:../../packages/ui
      antd:
        specifier: 6.7.3
        version: 6.7.3(react@19.3.1)
      react:
        specifier: 19.3.1
        version: 19.3.1
    devDependencies:
      vite:
        specifier: 8.4.2
        version: 8.4.2

  packages/ui:
    dependencies:
      '@scope/icons':
        specifier: 1.0.0
        version: 1.0.0
    devDependencies:
      vitest:
        specifier: 5.1.2
        version: 5.1.2

packages:

  antd@6.7.3:
    resolution: {integrity: sha512-a}

snapshots:

  '@scope/icons@1.0.0':
    dependencies:
      clsx: 2.1.1

  antd@6.7.3(react@19.3.1):
    dependencies:
      clsx: 2.1.1
      react: 19.3.1
    optionalDependencies:
      fsevents: 2.3.3

  clsx@2.1.1: {}

  react@19.3.1: {}

  vite@8.4.2:
    dependencies:
      rolldown: 1.4.0

  rolldown@1.4.0: {}
`

func TestWebRuntimeDeps(t *testing.T) {
	ps, err := WebRuntimeDeps([]byte(lock), "apps/console")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range ps {
		got = append(got, p.Name+"@"+p.Version)
	}
	if strings.Join(got, " ") != "@scope/icons@1.0.0 antd@6.7.3 clsx@2.1.1 react@19.3.1" {
		t.Fatalf("got %v", got)
	}
}

func TestWebRuntimeDepsUnknownImporter(t *testing.T) {
	if _, err := WebRuntimeDeps([]byte(lock), "apps/none"); err == nil {
		t.Fatal("未知工作区应报错")
	}
}

func TestPnpmPackageDir(t *testing.T) {
	nm := t.TempDir()
	write(t, filepath.Join(nm, ".pnpm", "antd@6.7.3_react@19.3.1", "node_modules", "antd", "package.json"), `{"license":"MIT"}`)
	write(t, filepath.Join(nm, ".pnpm", "antd@6.7.30", "node_modules", "antd", "package.json"), `{}`)
	write(t, filepath.Join(nm, ".pnpm", "@scope+icons@1.0.0", "node_modules", "@scope", "icons", "package.json"), `{"license":"Apache-2.0"}`)
	d, err := PnpmPackageDir(nm, "antd", "6.7.3")
	if err != nil || !strings.HasSuffix(d, filepath.Join("antd@6.7.3_react@19.3.1", "node_modules", "antd")) {
		t.Fatalf("d=%s err=%v", d, err)
	}
	d, err = PnpmPackageDir(nm, "@scope/icons", "1.0.0")
	if err != nil || !strings.HasSuffix(d, filepath.Join("node_modules", "@scope", "icons")) {
		t.Fatalf("d=%s err=%v", d, err)
	}
	if _, err := PnpmPackageDir(nm, "react", "19.3.1"); err == nil {
		t.Fatal("未安装时应报错")
	}
}

func TestBuildAndRender(t *testing.T) {
	root := t.TempDir()
	modDir := filepath.Join(root, "mod")
	write(t, filepath.Join(modDir, "LICENSE"), "MIT License\nCopyright (c) Go Author\n")
	write(t, filepath.Join(modDir, "NOTICE"), "Apache notice\n")
	nm := filepath.Join(root, "web", "node_modules")
	for _, p := range []string{"react@19.3.1", "clsx@2.1.1", "antd@6.7.3_react@19.3.1", "@scope+icons@1.0.0"} {
		name := strings.Split(strings.ReplaceAll(p, "+", "/"), "@")[0]
		if strings.HasPrefix(p, "@") {
			name = "@scope/icons"
		}
		dir := filepath.Join(nm, ".pnpm", p, "node_modules", name)
		write(t, filepath.Join(dir, "package.json"), `{"license":"MIT"}`)
		write(t, filepath.Join(dir, "LICENSE"), "license of "+name+"\n")
	}
	write(t, filepath.Join(root, "web", "pnpm-lock.yaml"), lock)
	write(t, filepath.Join(root, "dict", "LICENSE"), "The MIT License (MIT)\n\nCopyright (c) 2013 Sun Junyi\n")

	goList := []byte(`{"ImportPath":"github.com/b/x","Module":{"Path":"github.com/b/x","Version":"v1.0.0","Dir":"` + modDir + `"}}`)
	ns, err := Build(root, goList)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := Render(&buf, ns); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"github.com/b/x v1.0.0", "Copyright (c) Go Author", "Apache notice",
		"antd 6.7.3", "license of antd", "许可证：MIT",
		"jieba", "Copyright (c) 2013 Sun Junyi",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q", want)
		}
	}
	if strings.Contains(out, "typescript") || strings.Contains(out, "vite") || strings.Contains(out, "rolldown") {
		t.Error("开发依赖不应进入 THIRD_PARTY_NOTICES")
	}
	// 同样的输入生成完全相同的输出（可复现构建）
	var again bytes.Buffer
	ns2, _ := Build(root, goList)
	_ = Render(&again, ns2)
	if again.String() != out {
		t.Error("输出不确定")
	}
}

func TestBuildFailsWithoutLicense(t *testing.T) {
	root := t.TempDir()
	modDir := filepath.Join(root, "mod")
	write(t, filepath.Join(modDir, "go.mod"), "module x\n")
	write(t, filepath.Join(root, "web", "pnpm-lock.yaml"), "importers:\n  apps/console: {}\n")
	write(t, filepath.Join(root, "dict", "LICENSE"), "MIT")
	goList := []byte(`{"ImportPath":"github.com/b/x","Module":{"Path":"github.com/b/x","Version":"v1.0.0","Dir":"` + modDir + `"}}`)
	_, err := Build(root, goList)
	if err == nil || !strings.Contains(err.Error(), "github.com/b/x") {
		t.Fatalf("缺少许可证文件时应报错并指出模块：%v", err)
	}
}
