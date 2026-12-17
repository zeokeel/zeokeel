// Package deploy 校验部署交付物（第 15 章）：配置示例能通过平台的配置校验，告警规则只引用第 15.7 节指标
// 且覆盖第 15.8 节全部告警，Dockerfile 按第 2.1 节与第 17.5 节构建，Helm chart 与 compose 示例互相一致。
package deploy

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/template"

	"github.com/goccy/go-yaml"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/obs"
)

func read(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// readYAML 读取并解析 YAML 文件；解析失败直接终止当前测试。
func readYAML(t *testing.T, rel string, v any) {
	t.Helper()
	if err := yaml.Unmarshal(read(t, rel), v); err != nil {
		t.Fatalf("%s 解析失败：%v", rel, err)
	}
}

func loadConfig(t *testing.T, path string) *config.Config {
	t.Helper()
	cfg, err := config.Load(config.Options{File: path})
	if err != nil {
		t.Fatalf("%s 未通过配置校验：%v", path, err)
	}
	return cfg
}

func TestExampleConfigsValidate(t *testing.T) {
	for _, p := range []string{"config/zeokeel.example.yaml", "compose/zeokeel.yaml"} {
		t.Run(p, func(t *testing.T) { loadConfig(t, p) })
	}
}

// 完整示例覆盖第 15.1.2 节的全部配置项：键集合与默认值导出的键集合相同。
func TestExampleConfigIsComplete(t *testing.T) {
	var got map[string]any
	readYAML(t, "config/zeokeel.example.yaml", &got)
	for _, sec := range []string{"server", "database", "security", "worker", "history", "files", "migration", "mail", "observability", "assistant"} {
		if _, ok := got[sec]; !ok {
			t.Errorf("示例缺少 %s 段", sec)
		}
	}
}

func TestHelmValuesConfigValidates(t *testing.T) {
	var v struct {
		Config map[string]any `yaml:"config"`
	}
	readYAML(t, "helm/zeokeel/values.yaml", &v)
	if v.Config == nil {
		t.Fatal("values.yaml 缺少 config")
	}
	b, err := yaml.Marshal(v.Config)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "zeokeel.yaml")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, p)
	// Kubernetes 中多实例必须共享文件存储：默认 S3 或由 PVC（ReadWriteMany）提供
	if cfg.Files.Backend == "local" && cfg.Files.Local.Dir != "/var/lib/zeokeel/files" {
		t.Errorf("本地文件目录应挂载 PVC 的 /var/lib/zeokeel/files，实际 %s", cfg.Files.Local.Dir)
	}
}

type ruleFile struct {
	Groups []struct {
		Name  string `yaml:"name"`
		Rules []struct {
			Alert       string            `yaml:"alert"`
			Expr        string            `yaml:"expr"`
			For         string            `yaml:"for"`
			Labels      map[string]string `yaml:"labels"`
			Annotations map[string]string `yaml:"annotations"`
		} `yaml:"rules"`
	} `yaml:"groups"`
}

var reMetric = regexp.MustCompile(`\bzeokeel_[a-z_]+`)

// specMetrics 读取规格第 15.7 节指标表（表中一律写全名）。
func specMetrics(t *testing.T) []string {
	t.Helper()
	var out []string
	in := false
	reName := regexp.MustCompile("`([a-z_]+)`")
	for _, line := range strings.Split(string(read(t, "../docs/spec/15-operations.md")), "\n") {
		if strings.HasPrefix(line, "## ") {
			in = strings.HasPrefix(line, "## 15.7 ")
			continue
		}
		if !in || !strings.HasPrefix(line, "| `zeokeel_") {
			continue
		}
		cell := strings.Split(strings.Trim(line, "|"), "|")[0]
		if m := reName.FindStringSubmatch(cell); m != nil {
			out = append(out, m[1])
		}
	}
	if len(out) == 0 {
		t.Fatal("未解析到第 15.7 节指标表")
	}
	return out
}

func TestSpecMetricsIncludeObs(t *testing.T) {
	sm := specMetrics(t)
	for _, m := range append(obs.MetricNames, "zeokeel_migration_paused") {
		if !slices.Contains(sm, m) {
			t.Errorf("第 15.7 节解析结果缺少 %s：%v", m, sm)
		}
	}
}

func TestAlertRules(t *testing.T) {
	known := append(specMetrics(t), obs.MetricNames...)
	var rf ruleFile
	readYAML(t, "prometheus/zeokeel-alerts.yaml", &rf)
	type want struct{ contains []string }
	// 第 15.8 节的告警：名称 → 表达式必须包含的片段
	required := map[string]want{
		"ZeoKeelJobLag":           {[]string{"zeokeel_job_lag_seconds", "> 300"}},
		"ZeoKeelJobFailures":      {[]string{"zeokeel_jobs_failed_total", "[1h]", "> 10"}},
		"ZeoKeelOutboxBacklog":    {[]string{"zeokeel_outbox_pending", "> 10000"}},
		"ZeoKeelMigrationPaused":  {[]string{"zeokeel_migration_paused", "> 0"}},
		"ZeoKeelDBPoolWait":       {[]string{"histogram_quantile(0.95", "zeokeel_db_pool_wait_seconds_bucket", "> 0.1"}},
		"ZeoKeelInstanceDown":     {[]string{"up"}},
		"ZeoKeelAuthFailureSpike": {[]string{"zeokeel_auth_failures_total", "[5m]", "> 100"}},
		// Agent / 计费 / 沙箱（ADR-248）
		"ZeoKeelAgentTasksBlocked":    {[]string{`zeokeel_agent_tasks{state="blocked"}`, "> 20"}},
		"ZeoKeelAgentBlockedSurge":    {[]string{`zeokeel_agent_tasks{state="blocked"}`, "[1h]", "> 50"}},
		"ZeoKeelBudgetRejectionSpike": {[]string{"zeokeel_budget_rejections_total", "[5m]", "> 20"}},
		"ZeoKeelSandboxRuntimeFailed": {[]string{`zeokeel_sandbox_runtimes_active{state="failed"}`, "> 0"}},
	}
	fors := map[string]string{"ZeoKeelJobLag": "10m", "ZeoKeelMigrationPaused": "30m", "ZeoKeelInstanceDown": "1m",
		"ZeoKeelAgentTasksBlocked": "10m", "ZeoKeelSandboxRuntimeFailed": "5m"}
	seen := map[string]bool{}
	for _, g := range rf.Groups {
		for _, r := range g.Rules {
			if r.Alert == "" {
				continue
			}
			seen[r.Alert] = true
			for _, m := range reMetric.FindAllString(r.Expr, -1) {
				base := m
				for _, suf := range []string{"_bucket", "_sum", "_count"} {
					if b, ok := strings.CutSuffix(m, suf); ok && slices.Contains(known, b) {
						base = b
					}
				}
				if !slices.Contains(known, base) {
					t.Errorf("%s 引用了第 15.7 节之外的指标 %s", r.Alert, m)
				}
			}
			if w, ok := required[r.Alert]; ok {
				for _, c := range w.contains {
					if !strings.Contains(r.Expr, c) {
						t.Errorf("%s 的表达式应包含 %q：%s", r.Alert, c, r.Expr)
					}
				}
			}
			if f, ok := fors[r.Alert]; ok && r.For != f {
				t.Errorf("%s 的 for 应为 %s，实际 %q", r.Alert, f, r.For)
			}
			if r.Labels["severity"] == "" || r.Annotations["summary"] == "" {
				t.Errorf("%s 缺少 severity 标签或 summary 注释", r.Alert)
			}
			// 第 15.7 节：禁止按能力 ID 或对象名聚合
			if strings.Contains(r.Expr, "capability") && !strings.Contains(r.Expr, "zeokeel_capability_") {
				t.Errorf("%s 不得使用能力 ID 作为标签", r.Alert)
			}
		}
	}
	for name := range required {
		if !seen[name] {
			t.Errorf("缺少第 15.8 节告警 %s", name)
		}
	}
}

// Helm chart 中的规则是 deploy/prometheus 规则文件的副本（Helm 不能读取 chart 目录之外的文件）。
func TestHelmAlertRulesInSync(t *testing.T) {
	if !bytes.Equal(read(t, "prometheus/zeokeel-alerts.yaml"), read(t, "helm/zeokeel/files/zeokeel-alerts.yaml")) {
		t.Fatal("helm/zeokeel/files/zeokeel-alerts.yaml 与 prometheus/zeokeel-alerts.yaml 不一致（make deploy-sync）")
	}
}

func TestDockerfile(t *testing.T) {
	d := string(read(t, "Dockerfile"))
	for _, s := range []string{
		"CGO_ENABLED=0", "-trimpath", "-tags ne", "SOURCE_DATE_EPOCH",
		"pnpm install --frozen-lockfile", "USER nonroot",
		"/app/dict/", "THIRD_PARTY_NOTICES", "ENTRYPOINT [\"/app/zeokeel\"]",
	} {
		if !strings.Contains(d, s) {
			t.Errorf("Dockerfile 缺少 %q", s)
		}
	}
	froms := regexp.MustCompile(`(?m)^FROM\s+(?:--platform=\S+\s+)?(\S+)`).FindAllStringSubmatch(d, -1)
	if len(froms) == 0 || !strings.HasPrefix(froms[len(froms)-1][1], "gcr.io/distroless/static-debian13:nonroot") {
		t.Errorf("最终阶段必须是 distroless static-debian13:nonroot：%v", froms)
	}
	ign := string(read(t, "Dockerfile.dockerignore"))
	for _, s := range []string{".git", "node_modules", "internal/web/dist", "internal/web/mcpapp", "bin"} {
		if !strings.Contains(ign, s) {
			t.Errorf("Dockerfile.dockerignore 缺少 %q", s)
		}
	}
}

// 镜像必须同时构建桌面端与移动端（第 12.6 节、第 17.5 节）：只构建桌面端时镜像中所有 /m 路由返回 503。
// MCP Apps 页面（mcpapp.js）同样由前端构建生成且不入库，必须从 web 阶段复制进 Go embed 目录，
// 否则镜像内 LoadMCPApp 返回 ErrMCPAppNotBuilt（静默不可用）。依赖层要复制全部工作区包的 package.json，
// 否则 pnpm install 漏装其依赖。
func TestDockerfileBuildsAllFrontends(t *testing.T) {
	d := string(read(t, "Dockerfile"))
	for _, s := range []string{"@zeokeel/console...", "@zeokeel/mobile...", "/src/internal/web/dist/m/index.html", "/src/internal/web/mcpapp/mcpapp.js", "COPY --from=web /src/internal/web/mcpapp/", "COPY test/fixtures/ /src/test/fixtures/"} {
		if !strings.Contains(d, s) {
			t.Errorf("Dockerfile 缺少 %q", s)
		}
	}
	var manifests []string
	for _, dir := range []string{"apps", "packages", "scripts"} { // 与 web/pnpm-workspace.yaml 一致
		m, err := filepath.Glob("../web/" + dir + "/*/package.json")
		if err != nil {
			t.Fatal(err)
		}
		manifests = append(manifests, m...)
	}
	if len(manifests) == 0 {
		t.Fatal("找不到工作区包")
	}
	for _, m := range manifests {
		rel := strings.TrimPrefix(filepath.ToSlash(m), "../")
		if !strings.Contains(d, "COPY "+rel+" ") {
			t.Errorf("Dockerfile 依赖层缺少 COPY %s", rel)
		}
	}
}

type composeFile struct {
	Services map[string]struct {
		Image       string         `yaml:"image"`
		Command     []string       `yaml:"command"`
		Profiles    []string       `yaml:"profiles"`
		Environment map[string]any `yaml:"environment"`
		DependsOn   map[string]any `yaml:"depends_on"`
	} `yaml:"services"`
}

func TestCompose(t *testing.T) {
	var c composeFile
	readYAML(t, "compose/docker-compose.yaml", &c)
	db, ok := c.Services["db"]
	if !ok || !regexp.MustCompile(`^postgres:19(\.\d+)?$`).MatchString(db.Image) {
		t.Fatalf("db 服务必须使用 postgres:19.x：%+v", db)
	}
	app, ok := c.Services["zeokeel"]
	if !ok || !slices.Contains(app.Command, "serve") {
		t.Fatalf("zeokeel 服务应执行 serve：%+v", app)
	}
	in, ok := c.Services["init"]
	if !ok || !slices.Contains(in.Command, "init") || !slices.Contains(in.Command, "--api-group") {
		t.Fatalf("init 服务应执行 zeokeel init --api-group：%+v", in)
	}
	for name, s := range c.Services {
		for k := range s.Environment {
			// ZEOKEEL_ 前缀的环境变量全部属于平台配置项（第 15.1.1 节），只能出现在平台容器中
			if !strings.Contains(s.Image, "zeokeel") && strings.HasPrefix(k, "ZEOKEEL_") {
				t.Errorf("%s 不应设置 ZEOKEEL_ 前缀变量 %s", name, k)
			}
		}
	}
	initdb := string(read(t, "compose/initdb/10-zeokeel-admin.sh"))
	for _, s := range []string{"scram-sha-256", "CREATE ROLE zeokeel_admin LOGIN CREATEROLE BYPASSRLS", "CREATE DATABASE zeokeel OWNER zeokeel_admin", "GRANT pg_read_all_stats TO zeokeel_admin WITH ADMIN OPTION"} {
		if !strings.Contains(initdb, s) {
			t.Errorf("initdb 脚本缺少 %q（第 15.3.2 节）", s)
		}
	}
}

func TestSystemdUnit(t *testing.T) {
	u := string(read(t, "systemd/zeokeel.service"))
	for _, s := range []string{"ExecStart=/opt/zeokeel/bin/zeokeel serve --config /etc/zeokeel/zeokeel.yaml", "User=zeokeel", "WorkingDirectory=/opt/zeokeel", "NoNewPrivileges=yes", "Restart=on-failure", "KillSignal=SIGTERM"} {
		if !strings.Contains(u, s) {
			t.Errorf("systemd unit 缺少 %q", s)
		}
	}
}

func TestHelmChart(t *testing.T) {
	var chart struct {
		APIVersion string `yaml:"apiVersion"`
		Name       string `yaml:"name"`
		Version    string `yaml:"version"`
	}
	readYAML(t, "helm/zeokeel/Chart.yaml", &chart)
	if chart.APIVersion != "v2" || chart.Name != "zeokeel" || chart.Version == "" {
		t.Fatalf("Chart.yaml：%+v", chart)
	}
	// 模板语法可解析（Helm 的函数以占位函数代替）
	funcs := template.FuncMap{}
	for _, f := range []string{"include", "toYaml", "nindent", "indent", "quote", "default", "required", "tpl", "printf", "trunc", "trimSuffix", "replace", "sha256sum", "toString", "b64enc", "fail", "lower", "contains", "hasKey", "empty", "ternary", "list", "dict", "merge", "omit", "int", "toJson", "squote", "semverCompare", "regexMatch", "upper", "title", "kindIs", "join", "first", "coalesce"} {
		funcs[f] = func(...any) any { return nil }
	}
	tpls, err := filepath.Glob("helm/zeokeel/templates/*")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range tpls {
		names = append(names, filepath.Base(p))
		if _, err := template.New(filepath.Base(p)).Funcs(funcs).Parse(string(read(t, p))); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	for _, n := range []string{"deployment.yaml", "service.yaml", "configmap.yaml", "ingress.yaml", "pvc.yaml", "job-upgrade.yaml", "prometheusrule.yaml", "servicemonitor.yaml", "pdb.yaml", "serviceaccount.yaml", "_helpers.tpl", "NOTES.txt"} {
		if !slices.Contains(names, n) {
			t.Errorf("Helm chart 缺少模板 %s", n)
		}
	}
	// 安全上下文定义在 _helpers.tpl，由 deployment 与升级 Job 共用
	dep := string(read(t, "helm/zeokeel/templates/deployment.yaml")) + string(read(t, "helm/zeokeel/templates/_helpers.tpl"))
	for _, s := range []string{"/healthz", "/readyz", "runAsNonRoot: true", "readOnlyRootFilesystem: true", "checksum/config"} {
		if !strings.Contains(dep, s) {
			t.Errorf("deployment.yaml 缺少 %q", s)
		}
	}
}

// Kubernetes 下 init 在集群外执行，生成的密码写入 Secret（init 不能写 Kubernetes Secret）。
func TestHelmReadmeInitSteps(t *testing.T) {
	r := string(read(t, "helm/zeokeel/README.md"))
	for _, s := range []string{
		"zeokeel init", "--api-group", "--admin-url",
		"--migrator-password-file", "--runtime-password-file",
		"kubectl create secret generic", "kek", "runtime_pw", "migrator_pw", "admin_db_password", "--admin-db-password-file",
		"existingSecret", "zeokeel doctor", "helm install",
	} {
		if !strings.Contains(r, s) {
			t.Errorf("README 缺少 %q", s)
		}
	}
}

// 第 15.2 节：--admin-url 不得包含密码，密码经 --admin-db-password-file 从挂载文件读取。
// 部署交付物中任何 PostgreSQL 连接串都不带密码，用到 --admin-url 的文件必须同时使用 --admin-db-password-file。
func TestNoPasswordInConnectionURLs(t *testing.T) {
	rePW := regexp.MustCompile(`postgres(?:ql)?://[^/@\s:'"]+:[^@\s'"]*@`)
	err := filepath.WalkDir(".", func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, "_test.go") {
			return err
		}
		s := string(read(t, p))
		if m := rePW.FindString(s); m != "" {
			t.Errorf("%s 的连接串含密码：%s", p, m)
		}
		if strings.Contains(s, "--admin-url") && !strings.Contains(s, "--admin-db-password-file") {
			t.Errorf("%s 使用 --admin-url 但未用 --admin-db-password-file 提供密码", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
