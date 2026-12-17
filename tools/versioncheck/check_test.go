package main

import (
	"strings"
	"testing"
)

const specMD = "# 02 技术基线\n\n" +
	"## 2.1 运行环境\n\n" +
	"| 组件 | 版本 | 说明 |\n|---|---|---|\n" +
	"| Go | **1.27.5**（`go.mod`：`go 1.27`，`toolchain go1.27.5`） | x |\n" +
	"| PostgreSQL | **19.0**（最低 19.0） | x |\n" +
	"| Node.js | **26.15.0 LTS**（构建前端用） | x |\n" +
	"| pnpm | **12.28.0**（`latest` 标签；12.29.0 为 `next`） | |\n" +
	"| 容器基础镜像 | `gcr.io/distroless/static-debian13:nonroot` | x |\n\n" +
	"### 2.1.2 PostgreSQL 扩展\n\n| 扩展 | 版本 | 是否必须 | 说明 |\n|---|---|---|---|\n| `pgvector` | 1.0.0 | 否 | x |\n\n" +
	"## 2.2 后端依赖（Go）\n\n### 2.2.1 核心\n\n" +
	"| 用途 | 模块 | 版本 | 许可证 |\n|---|---|---|---|\n" +
	"| 驱动 | `github.com/jackc/pgx/v5` | v5.13.0 | MIT |\n" +
	"| 错误码 | `github.com/jackc/pgerrcode` | v0.0.0-20250907135507-afb5586c32a6 | MIT |\n" +
	"| 路由 | 标准库 `net/http.ServeMux`（Go 1.22+） | — | BSD-3 |\n" +
	"| MCP | `github.com/modelcontextprotocol/go-sdk`（`go.mod` 要求 Go ≥ 1.25） | v1.9.1 | Apache-2.0 |\n" +
	"| 限流 | `golang.org/x/time/rate` | v0.16.0 | BSD-3 |\n" +
	"| 分词 | `github.com/go-ego/gse`，**以 `-tags ne` 构建** | v1.3.3 | Apache-2.0 |\n" +
	"| S3 | `github.com/aws/aws-sdk-go-v2` + `service/s3` | v1.49.1 + v1.118.0 | Apache-2.0 |\n" +
	"| 文本提取 | 自研：标准库 `archive/zip` | — | — |\n" +
	"| 语义检索向量（P2） | `github.com/pgvector/pgvector-go` | v0.4.1 | MIT |\n" +
	"| 追踪 | `go.opentelemetry.io/otel` | v1.48.0 | Apache-2.0 |\n" +
	"| 许可证扫描 | `github.com/google/go-licenses/v2` | v2.0.1 | Apache-2.0 |\n" +
	"| 静态检查 | `go vet`、`staticcheck`（版本在 CI 配置中固定） | — | — |\n" +
	"| 性能测试 | `k6`（外部程序，只在 CI 夜间任务中运行） | 2.4.0 | AGPL-3.0 |\n" +
	"| 集成测试 | `github.com/testcontainers/testcontainers-go` + `modules/postgres` | v0.45.0 | MIT |\n\n" +
	"## 2.3 前端依赖\n\n" +
	"| 用途 | 包 | 版本 | 许可证 |\n|---|---|---|---|\n" +
	"| 框架 | `react`、`react-dom` | 19.3.1 | MIT |\n" +
	"| 语言 | `typescript` | 7.0.2（Go 原生编译器） | Apache-2.0 |\n" +
	"| 国际化 | `i18next`、`react-i18next` | 27.2.11、18.0.3 | MIT |\n" +
	"| 校验 | `ajv`（使用 `ajv/dist/2020`） | 8.20.0 | MIT |\n" +
	"| AI 对话界面（P1） | `@assistant-ui/react` | 0.15.38 | MIT |\n\n" +
	"### 2.3.1 前端不采用的包\n\n| 包 | 原因 |\n|---|---|\n| `@formily/*` | x |\n\n" +
	"## 2.4 后端不采用的依赖\n\n| 依赖 | 原因 |\n|---|---|\n| `github.com/ory/fosite` | 2024-12 |\n"

func mustSpec(t *testing.T) Spec {
	t.Helper()
	s, err := ParseSpec(specMD)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func find(es []Entry, name string) (Entry, bool) {
	for _, e := range es {
		if e.Name == name {
			return e, true
		}
	}
	return Entry{}, false
}

func TestParseSpecRuntime(t *testing.T) {
	s := mustSpec(t)
	want := map[string]string{"Go": "1.27.5", "PostgreSQL": "19.0", "Node.js": "26.15.0", "pnpm": "12.28.0", "容器基础镜像": "gcr.io/distroless/static-debian13:nonroot"}
	for k, v := range want {
		if s.Runtime[k] != v {
			t.Errorf("Runtime[%s] = %q, want %q", k, s.Runtime[k], v)
		}
	}
}

func TestParseSpecGoModules(t *testing.T) {
	s := mustSpec(t)
	cases := map[string]string{
		"github.com/jackc/pgx/v5":                                      "v5.13.0",
		"github.com/jackc/pgerrcode":                                   "v0.0.0-20250907135507-afb5586c32a6",
		"github.com/modelcontextprotocol/go-sdk":                       "v1.9.1",
		"golang.org/x/time/rate":                                       "v0.16.0",
		"github.com/go-ego/gse":                                        "v1.3.3",
		"github.com/aws/aws-sdk-go-v2":                                 "v1.49.1",
		"github.com/aws/aws-sdk-go-v2/service/s3":                      "v1.118.0",
		"github.com/testcontainers/testcontainers-go":                  "v0.45.0",
		"github.com/testcontainers/testcontainers-go/modules/postgres": "v0.45.0",
	}
	for name, v := range cases {
		e, ok := find(s.Go, name)
		if !ok || e.Version != v {
			t.Errorf("%s: got %+v ok=%v, want %s", name, e, ok, v)
		}
	}
	// 括号与说明中的反引号（go.mod、-tags ne、pkg/op）不是模块
	for _, bad := range []string{"go.mod", "-tags ne", "net/http.ServeMux", "archive/zip", "go vet", "staticcheck", "github.com/ory/fosite", "pgvector"} {
		if _, ok := find(s.Go, bad); ok {
			t.Errorf("不应解析出 %q", bad)
		}
	}
	if e, _ := find(s.Go, "github.com/pgvector/pgvector-go"); !e.Optional {
		t.Errorf("P2 依赖应标记为 Optional")
	}
	if e, _ := find(s.Go, "github.com/jackc/pgx/v5"); e.Optional {
		t.Errorf("核心依赖不应 Optional")
	}
}

func TestParseSpecWebPackages(t *testing.T) {
	s := mustSpec(t)
	cases := map[string]string{"react": "19.3.1", "react-dom": "19.3.1", "typescript": "7.0.2", "i18next": "27.2.11", "react-i18next": "18.0.3", "ajv": "8.20.0", "@assistant-ui/react": "0.15.38"}
	for name, v := range cases {
		e, ok := find(s.Web, name)
		if !ok || e.Version != v {
			t.Errorf("%s: got %+v ok=%v, want %s", name, e, ok, v)
		}
	}
	if _, ok := find(s.Web, "ajv/dist/2020"); ok {
		t.Error("括号内的路径不是包")
	}
	if _, ok := find(s.Web, "@formily/*"); ok {
		t.Error("不采用的包不应解析")
	}
	if e, _ := find(s.Web, "@assistant-ui/react"); !e.Optional {
		t.Error("P1 包应 Optional")
	}
}

func TestParseSpecRejectsMissingTables(t *testing.T) {
	if _, err := ParseSpec("# 空\n"); err == nil {
		t.Fatal("缺少表格时应报错")
	}
}

const goModText = `module example.com/x

go 1.27

toolchain go1.27.5

require (
	github.com/jackc/pgx/v5 v5.13.0
	github.com/jackc/pgerrcode v0.0.0-20250907135507-afb5586c32a6
	github.com/modelcontextprotocol/go-sdk v1.9.1
	golang.org/x/time v0.16.0
	github.com/go-ego/gse v1.3.3
	github.com/aws/aws-sdk-go-v2 v1.49.1
	github.com/aws/aws-sdk-go-v2/service/s3 v1.118.0
	go.opentelemetry.io/otel v1.48.0
	go.opentelemetry.io/otel/trace v1.48.0
	github.com/testcontainers/testcontainers-go/modules/postgres v0.45.0
)

require github.com/testcontainers/testcontainers-go v0.45.0 // indirect

require (
	github.com/foo/bar v1.0.0 // indirect
)
`

func TestParseGoMod(t *testing.T) {
	m, err := ParseGoMod(goModText)
	if err != nil {
		t.Fatal(err)
	}
	if m.Go != "1.27" || m.Toolchain != "go1.27.5" {
		t.Fatalf("go=%q toolchain=%q", m.Go, m.Toolchain)
	}
	if len(m.Require) != 12 {
		t.Fatalf("require 数量 %d", len(m.Require))
	}
	r := m.Require[10]
	if r.Path != "github.com/testcontainers/testcontainers-go" || r.Version != "v0.45.0" || !r.Indirect {
		t.Fatalf("单行 require 解析错误：%+v", r)
	}
	if m.Require[0].Indirect {
		t.Fatal("直接依赖不应 indirect")
	}
}

const ciYAML = "      - run: go run github.com/google/go-licenses/v2@v2.0.1 check ./...\n"

func baseInputs(t *testing.T) Inputs {
	t.Helper()
	m, err := ParseGoMod(goModText)
	if err != nil {
		t.Fatal(err)
	}
	return Inputs{Spec: mustSpec(t), GoMod: m, CI: map[string]string{"ci.yml": ciYAML}}
}

func TestGoConsistent(t *testing.T) {
	if v := CheckGo(baseInputs(t)); len(v) != 0 {
		t.Fatalf("不应有违规：%v", v)
	}
}

func TestGoVersionMismatch(t *testing.T) {
	in := baseInputs(t)
	in.GoMod.Require[0].Version = "v5.12.0"
	v := CheckGo(in)
	if len(v) != 1 || !strings.Contains(v[0], "github.com/jackc/pgx/v5") || !strings.Contains(v[0], "v5.12.0") {
		t.Fatalf("got %v", v)
	}
}

func TestGoPackagePathResolvesToModule(t *testing.T) {
	in := baseInputs(t)
	for i, r := range in.GoMod.Require {
		if r.Path == "golang.org/x/time" {
			in.GoMod.Require[i].Version = "v0.15.0"
		}
	}
	v := CheckGo(in)
	if len(v) != 1 || !strings.Contains(v[0], "golang.org/x/time") {
		t.Fatalf("got %v", v)
	}
}

func TestGoMissingModule(t *testing.T) {
	in := baseInputs(t)
	in.GoMod.Require = in.GoMod.Require[1:] // 去掉 pgx
	v := CheckGo(in)
	if len(v) != 1 || !strings.Contains(v[0], "github.com/jackc/pgx/v5") || !strings.Contains(v[0], "go.mod") {
		t.Fatalf("got %v", v)
	}
}

func TestGoOptionalMissingAllowedButCheckedWhenPresent(t *testing.T) {
	in := baseInputs(t)
	if v := CheckGo(in); len(v) != 0 {
		t.Fatalf("P2 未引入时不应报错：%v", v)
	}
	in.GoMod.Require = append(in.GoMod.Require, Require{Path: "github.com/pgvector/pgvector-go", Version: "v0.3.0"})
	v := CheckGo(in)
	if len(v) != 1 || !strings.Contains(v[0], "pgvector-go") {
		t.Fatalf("got %v", v)
	}
}

func TestGoToolPinnedInCI(t *testing.T) {
	in := baseInputs(t)
	in.CI = map[string]string{"ci.yml": "go run github.com/google/go-licenses/v2@v2.0.0 check"}
	v := CheckGo(in)
	if len(v) != 1 || !strings.Contains(v[0], "go-licenses") || !strings.Contains(v[0], "ci.yml") {
		t.Fatalf("got %v", v)
	}
	in.CI = map[string]string{}
	if v := CheckGo(in); len(v) != 1 || !strings.Contains(v[0], "go-licenses") {
		t.Fatalf("工具未在 go.mod 与 CI 中固定时应报错：%v", v)
	}
}

func TestGoUnregisteredDirectDependency(t *testing.T) {
	in := baseInputs(t)
	in.GoMod.Require = append(in.GoMod.Require, Require{Path: "golang.org/x/text", Version: "v0.45.0"})
	v := CheckGo(in)
	if len(v) != 1 || !strings.Contains(v[0], "golang.org/x/text") || !strings.Contains(v[0], "未登记") {
		t.Fatalf("got %v", v)
	}
}

func TestGoIndirectNotRequiredInTable(t *testing.T) {
	in := baseInputs(t)
	in.GoMod.Require = append(in.GoMod.Require, Require{Path: "golang.org/x/text", Version: "v0.45.0", Indirect: true})
	if v := CheckGo(in); len(v) != 0 {
		t.Fatalf("indirect 依赖不需要登记：%v", v)
	}
}

func TestGoToolchain(t *testing.T) {
	in := baseInputs(t)
	in.GoMod.Toolchain = "go1.27.4"
	in.GoMod.Go = "1.26"
	v := CheckGo(in)
	if len(v) != 2 {
		t.Fatalf("got %v", v)
	}
}

const lockText = `---
lockfileVersion: '9.0'

importers:

  .:
    configDependencies: {}
    packageManagerDependencies:
      pnpm:
        specifier: 12.28.0
        version: 12.28.0

packages:

  '@pnpm/exe@12.28.0':
    resolution: {integrity: sha512-x}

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
      react:
        specifier: 19.3.1
        version: 19.3.1
      react-dom:
        specifier: 19.3.1
        version: 19.3.1(react@19.3.1)
      i18next:
        specifier: 27.2.11
        version: 27.2.11(typescript@7.0.2)

  packages/ui:
    devDependencies:
      typescript:
        specifier: 7.0.2
        version: 7.0.2

packages:

  react@19.3.1:
    resolution: {integrity: sha512-y}
`

func webInputs(t *testing.T) Inputs {
	t.Helper()
	l, err := ParseLock([]byte(lockText))
	if err != nil {
		t.Fatal(err)
	}
	return Inputs{
		Spec:        mustSpec(t),
		Lock:        l,
		PackageJSON: []byte(`{"packageManager":"pnpm@12.28.0","engines":{"node":">=26.15.0","pnpm":">=12.28.0"}}`),
	}
}

func TestParseLock(t *testing.T) {
	l, err := ParseLock([]byte(lockText))
	if err != nil {
		t.Fatal(err)
	}
	if l.Pnpm != "12.28.0" {
		t.Fatalf("pnpm %q", l.Pnpm)
	}
	d := l.Importers["apps/console"]["react-dom"]
	if d.Specifier != "19.3.1" || d.Version != "19.3.1(react@19.3.1)" {
		t.Fatalf("%+v", d)
	}
	if !l.Importers["packages/ui"]["typescript"].Dev {
		t.Fatal("devDependencies 应标记 Dev")
	}
}

func TestWebConsistent(t *testing.T) {
	if v := CheckWeb(webInputs(t)); len(v) != 0 {
		t.Fatalf("不应有违规：%v", v)
	}
}

func TestWebSpecifierMismatch(t *testing.T) {
	in := webInputs(t)
	d := in.Lock.Importers["apps/console"]["react"]
	d.Specifier = "^19.3.1"
	in.Lock.Importers["apps/console"]["react"] = d
	v := CheckWeb(in)
	if len(v) != 1 || !strings.Contains(v[0], "apps/console") || !strings.Contains(v[0], "react") {
		t.Fatalf("got %v", v)
	}
}

func TestWebResolvedMismatch(t *testing.T) {
	in := webInputs(t)
	in.Lock.Importers["packages/ui"]["typescript"] = LockDep{Specifier: "7.0.2", Version: "7.0.1", Dev: true}
	v := CheckWeb(in)
	if len(v) != 1 || !strings.Contains(v[0], "7.0.1") {
		t.Fatalf("got %v", v)
	}
}

func TestWebUnregisteredPackage(t *testing.T) {
	in := webInputs(t)
	in.Lock.Importers["apps/console"]["lodash"] = LockDep{Specifier: "4.17.21", Version: "4.17.21"}
	v := CheckWeb(in)
	if len(v) != 1 || !strings.Contains(v[0], "lodash") || !strings.Contains(v[0], "未登记") {
		t.Fatalf("got %v", v)
	}
}

func TestWebPnpmAndNode(t *testing.T) {
	in := webInputs(t)
	in.Lock.Pnpm = "12.29.0"
	in.PackageJSON = []byte(`{"packageManager":"pnpm@12.27.0","engines":{"node":">=26.14.0"}}`)
	v := CheckWeb(in)
	if len(v) != 3 {
		t.Fatalf("got %v", v)
	}
}

func TestDockerfileVersions(t *testing.T) {
	in := webInputs(t)
	in.Dockerfile = "FROM node:26.15.0-trixie AS web\nFROM golang:1.27.5-trixie AS go\nFROM gcr.io/distroless/static-debian13:nonroot\n"
	if v := CheckDocker(in); len(v) != 0 {
		t.Fatalf("got %v", v)
	}
	in.Dockerfile = "FROM node:26.14.0 AS web\nFROM golang:1.27.4 AS go\nFROM gcr.io/distroless/static-debian12:nonroot\n"
	if v := CheckDocker(in); len(v) != 3 {
		t.Fatalf("got %v", v)
	}
	in.Dockerfile = "FROM node:26.15.0@sha256:abc AS web\nFROM golang:1.27.5@sha256:def AS go\nFROM gcr.io/distroless/static-debian13:nonroot@sha256:123\n"
	if v := CheckDocker(in); len(v) != 0 {
		t.Fatalf("带摘要的镜像引用也应通过：%v", v)
	}
}

func TestCINodeVersion(t *testing.T) {
	in := webInputs(t)
	in.CI = map[string]string{"ci.yml": "      - uses: actions/setup-node@v4\n        with: { node-version: 26.15.0 }\n"}
	if v := CheckCI(in); len(v) != 0 {
		t.Fatalf("got %v", v)
	}
	in.CI = map[string]string{"ci.yml": "        with:\n          node-version: '24'\n"}
	if v := CheckCI(in); len(v) != 1 {
		t.Fatalf("got %v", v)
	}
}

func TestParseSpecCITools(t *testing.T) {
	s := mustSpec(t)
	if s.Tools["k6"] != "2.4.0" {
		t.Fatalf("Tools = %v", s.Tools)
	}
	if _, ok := find(s.Go, "k6"); ok {
		t.Fatal("k6 不是 Go 模块")
	}
}

func TestCIToolVersion(t *testing.T) {
	in := webInputs(t)
	in.CI = map[string]string{"ci.yml": "        with:\n          k6-version: '2.4.0'\n"}
	if v := CheckCI(in); len(v) != 0 {
		t.Fatalf("got %v", v)
	}
	in.CI = map[string]string{"ci.yml": "        with: { k6-version: v2.3.0 }\n"}
	if v := CheckCI(in); len(v) != 1 || !strings.Contains(v[0], "k6") {
		t.Fatalf("got %v", v)
	}
}
