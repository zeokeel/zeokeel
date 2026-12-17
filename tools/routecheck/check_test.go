package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const capsMD = "# 10\n\n## 10.11 其他\n\n| 路由 | 原因 |\n|---|---|\n| `/not/this` | x |\n\n" +
	"## 10.12 非能力端点与豁免\n\nCI 检查后端只注册以下 HTTP 路由。\n\n" +
	"| 路由 | 原因 |\n|---|---|\n" +
	"| `/api/call/*`、`/api/capabilities`、`/api/openapi.json` | 能力入口 |\n" +
	"| `/mcp/*` | MCP |\n" +
	"| `/oauth/authorize`、`/oauth/token`、`/.well-known/*` | OAuth 协议 |\n" +
	"| `/files/*`（默认同源；配置了 `files.public_url` 时只在独立文件域名上提供） | 二进制 |\n" +
	"| `/healthz`、`/readyz`、`/metrics` | 运维 |\n" +
	"| `/` 及前端静态资源 | 前端 |\n\n" +
	"只在界面暴露的能力：\n\n| 能力 | 理由 |\n|---|---|\n| `platform.ui.preferences.get` / `set` | x |\n\n" +
	"## 10.13 平台能力清单\n\n| 路由 | x |\n|---|---|\n| `/later` | x |\n"

func TestParseWhitelist(t *testing.T) {
	w, err := ParseWhitelist(capsMD)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/api/call/*", "/api/capabilities", "/api/openapi.json", "/mcp/*", "/oauth/authorize", "/oauth/token", "/.well-known/*", "/files/*", "/healthz", "/readyz", "/metrics", "/"}
	if strings.Join(w, " ") != strings.Join(want, " ") {
		t.Fatalf("got %v", w)
	}
}

func TestParseWhitelistMissingSection(t *testing.T) {
	if _, err := ParseWhitelist("# 10\n"); err == nil {
		t.Fatal("缺少第 10.12 节时应报错")
	}
}

func TestAllowed(t *testing.T) {
	w, _ := ParseWhitelist(capsMD)
	ok := []string{
		"POST /api/call/{capability}", "GET /api/capabilities", "/api/openapi.json",
		"/mcp/platform", "/mcp/apps/{app}", "/mcp/",
		"GET /.well-known/oauth-protected-resource/mcp/apps/{app}",
		"PUT /files/{app}/{id}", "GET /healthz", "GET /metrics", "/", "GET /{$}",
		"/api/", // 挂载点：由 /api/ 下的子路由逐条检查
		"GET /oauth/authorize", "/oauth/token",
	}
	for _, p := range ok {
		if err := Allowed(p, w); err != nil {
			t.Errorf("%q 应允许：%v", p, err)
		}
	}
	bad := []string{
		"GET /api/capabilities/x", "POST /api/debug", "/debug/pprof/", "GET /{name}", "GET /oauth/register",
		"GET /healthz/x", "example.com/healthz", "GET /mcpx",
	}
	for _, p := range bad {
		if err := Allowed(p, w); err == nil {
			t.Errorf("%q 应拒绝", p)
		}
	}
}

func TestScan(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/a/a.go", `package a

import "net/http"

func Register(mux *http.ServeMux, w interface{ Handle(string, any) }) {
	mux.HandleFunc("GET /healthz", nil)
	mux.Handle("/debug/pprof/", nil)
	w.Handle(kind, nil) // 任务处理器：非字面量，忽略
	w.Handle("job.kind", nil) // 不是路径，忽略
}

const kind = "x"
`)
	write("internal/a/a_test.go", `package a

import "net/http"

func helper(mux *http.ServeMux) { mux.HandleFunc("/test-only", nil) }
`)
	write("cmd/x/main.go", "package main\n\nimport \"net/http\"\n\nfunc main() { http.HandleFunc(`/admin`, nil) }\n")
	rs, err := Scan(root, "cmd", "internal")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rs {
		got = append(got, r.Pattern+"@"+r.Pos)
	}
	want := "/admin@cmd/x/main.go:5 GET /healthz@internal/a/a.go:6 /debug/pprof/@internal/a/a.go:7"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %v", got)
	}
}

func TestRun(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs/spec"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs/spec/10-capabilities-mcp.md"), []byte(capsMD), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "internal/a"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package a\n\nimport \"net/http\"\n\nfunc R(m *http.ServeMux) {\n\tm.HandleFunc(\"GET /healthz\", nil)\n\tm.HandleFunc(\"GET /secret\", nil)\n}\n"
	if err := os.WriteFile(filepath.Join(root, "internal/a/a.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	v, n, err := Run(root)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 || len(v) != 1 || !strings.Contains(v[0], "internal/a/a.go:7") || !strings.Contains(v[0], "/secret") {
		t.Fatalf("n=%d v=%v", n, v)
	}
}
