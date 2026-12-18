package deploy

import (
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// 配置示例与性能/CI 配置一致性（S8）：
// 三份配置示例（完整示例、compose、Helm values 的 config）在能对齐的键上必须一致，避免改一处漏一处；
// 夜间性能测试的 zeokeel.yaml 模板、init.sh 与 ci.yml 调用点也必须保持单源（不再在 CI 里复制 SQL/配置）。

// configShape 是三份配置示例与 test/perf/zeokeel.yaml 共同覆盖的键（只取用于一致性断言的字段）。
type configShape struct {
	Server struct {
		Listen         string   `yaml:"listen"`
		PublicURL      string   `yaml:"public_url"`
		Roles          []string `yaml:"roles"`
		TrustedProxies []string `yaml:"trusted_proxies"`
		Timezone       string   `yaml:"timezone"`
	} `yaml:"server"`
	Database struct {
		URL                  string `yaml:"url"`
		RuntimePasswordFile  string `yaml:"runtime_password_file"`
		MigratorURL          string `yaml:"migrator_url"`
		MigratorPasswordFile string `yaml:"migrator_password_file"`
	} `yaml:"database"`
	Security struct {
		KekFile string `yaml:"kek_file"`
	} `yaml:"security"`
	Files struct {
		Backend string `yaml:"backend"`
		Local   struct {
			Dir string `yaml:"dir"`
		} `yaml:"local"`
	} `yaml:"files"`
	Observability struct {
		LogLevel      string  `yaml:"log_level"`
		LogFormat     string  `yaml:"log_format"`
		MetricsListen *string `yaml:"metrics_listen"`
	} `yaml:"observability"`
}

func metricsListen(c configShape) string {
	if c.Observability.MetricsListen == nil {
		return ""
	}
	return *c.Observability.MetricsListen
}

func TestConfigExamplesConsistency(t *testing.T) {
	example := configShape{}
	readYAML(t, "config/zeokeel.example.yaml", &example)
	compose := configShape{}
	readYAML(t, "compose/zeokeel.yaml", &compose)
	var helm struct {
		Config  configShape `yaml:"config"`
		Service struct {
			MetricsPort int `yaml:"metricsPort"`
		} `yaml:"service"`
	}
	readYAML(t, "helm/zeokeel/values.yaml", &helm)
	all := map[string]configShape{"示例": example, "compose": compose, "helm": helm.Config}

	// server.listen 三处统一为 :8080；compose 的端口映射与 .env.example 的默认值须与之对齐。
	for name, c := range all {
		if c.Server.Listen != ":8080" {
			t.Errorf("%s 的 server.listen = %q，应为 \":8080\"", name, c.Server.Listen)
		}
		if !slices.Contains(c.Server.Roles, "api") || !slices.Contains(c.Server.Roles, "worker") {
			t.Errorf("%s 的 server.roles 应同时包含 api 与 worker：%v", name, c.Server.Roles)
		}
		if len(c.Server.TrustedProxies) == 0 {
			t.Errorf("%s 的 server.trusted_proxies 不能为空", name)
		}
		for _, p := range c.Server.TrustedProxies {
			if _, _, err := net.ParseCIDR(p); err != nil {
				t.Errorf("%s 的 trusted_proxies 含非法 CIDR %q：%v", name, p, err)
			}
		}
		if c.Server.Timezone != "Asia/Shanghai" {
			t.Errorf("%s 的 server.timezone = %q，应与其它示例一致为 Asia/Shanghai", name, c.Server.Timezone)
		}
	}

	// public_url：示例与 Helm 都用占位域名 https://zeokeel.example.com；compose 是本地 http://localhost:8080
	// （docker-compose.yaml 用 ZEOKEEL_SERVER__PUBLIC_URL 覆盖，.env.example 的 PUBLIC_URL 默认值相同）。
	if example.Server.PublicURL != "https://zeokeel.example.com" || helm.Config.Server.PublicURL != example.Server.PublicURL {
		t.Errorf("示例与 Helm 的 server.public_url 应同为占位 https://zeokeel.example.com：示例 %q，Helm %q", example.Server.PublicURL, helm.Config.Server.PublicURL)
	}
	if compose.Server.PublicURL != "http://localhost:8080" {
		t.Errorf("compose 的 server.public_url = %q，应为本地默认 http://localhost:8080", compose.Server.PublicURL)
	}
	for name, c := range all {
		u, err := url.Parse(c.Server.PublicURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			t.Errorf("%s 的 server.public_url 不是合法站点地址：%q（%v）", name, c.Server.PublicURL, err)
		}
	}
	env := string(read(t, "compose/.env.example"))
	for _, want := range []string{"PUBLIC_URL=" + compose.Server.PublicURL, "LISTEN_PORT=8080"} {
		if !strings.Contains(env, want) {
			t.Errorf("compose/.env.example 缺少 %q（须与 compose/zeokeel.yaml 对齐）", want)
		}
	}
	composeYAML := string(read(t, "compose/docker-compose.yaml"))
	for _, want := range []string{
		"ZEOKEEL_SERVER__PUBLIC_URL: ${PUBLIC_URL:-" + compose.Server.PublicURL + "}",
		"${LISTEN_PORT:-8080}:8080",
		"./zeokeel.yaml:/etc/zeokeel/zeokeel.yaml:ro",
		"files:/var/lib/zeokeel/files",
	} {
		if !strings.Contains(composeYAML, want) {
			t.Errorf("docker-compose.yaml 缺少 %q（须与 compose/zeokeel.yaml 对齐）", want)
		}
	}

	// database：运行时/迁移两个角色分开，密码只走 *_password_file；示例与 Helm 强制 TLS，compose 内网禁用 TLS。
	for name, c := range all {
		if !strings.Contains(c.Database.URL, "zeokeel_runtime@") {
			t.Errorf("%s 的 database.url 应使用 zeokeel_runtime 角色：%q", name, c.Database.URL)
		}
		if !strings.Contains(c.Database.MigratorURL, "zeokeel_migrator@") {
			t.Errorf("%s 的 database.migrator_url 应使用 zeokeel_migrator 角色：%q", name, c.Database.MigratorURL)
		}
		if filepath.Base(c.Database.RuntimePasswordFile) != "runtime_pw" {
			t.Errorf("%s 的 runtime_password_file 应指向 runtime_pw：%q", name, c.Database.RuntimePasswordFile)
		}
		if filepath.Base(c.Database.MigratorPasswordFile) != "migrator_pw" {
			t.Errorf("%s 的 migrator_password_file 应指向 migrator_pw：%q", name, c.Database.MigratorPasswordFile)
		}
		if filepath.Base(c.Security.KekFile) != "kek" {
			t.Errorf("%s 的 security.kek_file 应指向 kek 文件：%q", name, c.Security.KekFile)
		}
	}
	for name, c := range map[string]configShape{"示例": example, "helm": helm.Config} {
		for _, u := range []string{c.Database.URL, c.Database.MigratorURL} {
			if !strings.Contains(u, "sslmode=verify-full") {
				t.Errorf("%s 的数据库连接串应使用 sslmode=verify-full：%q", name, u)
			}
		}
	}
	for _, u := range []string{compose.Database.URL, compose.Database.MigratorURL} {
		if !strings.Contains(u, "sslmode=disable") {
			t.Errorf("compose 的数据库连接串应使用 sslmode=disable（compose 内网）：%q", u)
		}
	}
	if !strings.HasPrefix(helm.Config.Security.KekFile, "/run/secrets/zeokeel/") {
		t.Errorf("Helm 的 security.kek_file 应在 Secret 挂载目录 /run/secrets/zeokeel/ 下：%q", helm.Config.Security.KekFile)
	}

	// files：三处默认本地存储目录一致（/var/lib/zeokeel/files，与 compose 卷、Helm PVC 挂载一致）。
	for name, c := range all {
		if c.Files.Backend != "local" {
			t.Errorf("%s 的 files.backend = %q，默认应为 local", name, c.Files.Backend)
		}
		if c.Files.Local.Dir != "/var/lib/zeokeel/files" {
			t.Errorf("%s 的 files.local.dir = %q，应为 /var/lib/zeokeel/files", name, c.Files.Local.Dir)
		}
	}

	// observability：日志默认 info + json；metrics_listen 示例与 compose 为空（挂在主端口），
	// Helm 用独立端口且必须等于 service.metricsPort（另见 TestHelmMetricsListenMatchesMetricsPort）。
	for name, c := range all {
		if c.Observability.LogLevel != "info" {
			t.Errorf("%s 的 observability.log_level = %q，默认应为 info", name, c.Observability.LogLevel)
		}
		if c.Observability.LogFormat != "json" {
			t.Errorf("%s 的 observability.log_format = %q，默认应为 json", name, c.Observability.LogFormat)
		}
	}
	for name, c := range map[string]configShape{"示例": example, "compose": compose} {
		if got := metricsListen(c); got != "" {
			t.Errorf("%s 的 observability.metrics_listen 应为空（默认挂在主端口）：%q", name, got)
		}
	}
	if want := ":" + strconv.Itoa(helm.Service.MetricsPort); metricsListen(helm.Config) != want {
		t.Errorf("Helm 的 observability.metrics_listen = %q，应等于 service.metricsPort（%q）", metricsListen(helm.Config), want)
	}
}

// TestPerfConfigTemplate：夜间性能测试的配置模板渲染后必须是合法配置，端口/连接串/日志级别与 test/perf/init.sh、ci.yml 对齐。
func TestPerfConfigTemplate(t *testing.T) {
	raw := string(read(t, "../test/perf/zeokeel.yaml"))
	for _, want := range []string{"@PERF_DIR@", "@PG_PORT@"} {
		if !strings.Contains(raw, want) {
			t.Errorf("test/perf/zeokeel.yaml 缺少占位符 %s（应由 test/perf/init.sh 渲染）", want)
		}
	}
	rendered := strings.NewReplacer("@PERF_DIR@", "/var/tmp/zeokeel-perf", "@PG_PORT@", "5432").Replace(raw)
	var c configShape
	if err := yaml.Unmarshal([]byte(rendered), &c); err != nil {
		t.Fatalf("test/perf/zeokeel.yaml 渲染后解析失败：%v", err)
	}
	if c.Server.Listen != "127.0.0.1:8080" || c.Server.PublicURL != "http://localhost:8080" {
		t.Errorf("性能配置应监听 127.0.0.1:8080（与 datagen -base、startup.sh 默认地址一致）：listen=%q public_url=%q", c.Server.Listen, c.Server.PublicURL)
	}
	if !slices.Contains(c.Server.TrustedProxies, "127.0.0.1/32") {
		t.Errorf("性能配置的 trusted_proxies 应包含 127.0.0.1/32：%v", c.Server.TrustedProxies)
	}
	if c.Database.URL != "postgres://zeokeel_runtime@127.0.0.1:5432/zeokeel?sslmode=disable" ||
		c.Database.MigratorURL != "postgres://zeokeel_migrator@127.0.0.1:5432/zeokeel?sslmode=disable" {
		t.Errorf("性能配置的数据库连接串不对：%q / %q", c.Database.URL, c.Database.MigratorURL)
	}
	if c.Security.KekFile != "/var/tmp/zeokeel-perf/kek" || c.Files.Local.Dir != "/var/tmp/zeokeel-perf/files" {
		t.Errorf("性能配置的 KEK/文件目录未按 @PERF_DIR@ 渲染：%q / %q", c.Security.KekFile, c.Files.Local.Dir)
	}
	if c.Files.Backend != "local" || c.Observability.LogLevel != "warn" {
		t.Errorf("性能配置应为 files.backend=local、log_level=warn：%q %q", c.Files.Backend, c.Observability.LogLevel)
	}
	// 与三份部署示例走同一配置校验：加载后必须合法。
	p := filepath.Join(t.TempDir(), "zeokeel.yaml")
	if err := os.WriteFile(p, []byte(rendered), 0o600); err != nil {
		t.Fatal(err)
	}
	loadConfig(t, p)
}

// TestPerfInitScriptReusesComposeInitdb：init.sh 复用 compose 的 initdb 脚本（SQL 单源，不复制建角色/建库语句），
// 并固化 postgres 镜像/参数、随机密码生成与 zeokeel init 参数。
func TestPerfInitScriptReusesComposeInitdb(t *testing.T) {
	rel := "../test/perf/init.sh"
	assertShellSyntax(t, rel)
	if sh, err := exec.LookPath("sh"); err == nil {
		if out, err := exec.Command(sh, "-n", rel).CombinedOutput(); err != nil {
			t.Errorf("%s POSIX sh 语法错误：%v\n%s", rel, err, out)
		}
	}
	s := string(read(t, rel))
	for _, want := range []string{
		"deploy/compose/initdb/10-zeokeel-admin.sh", "test/perf/zeokeel.yaml", "../lib/common.sh",
		"postgres:19.0", "password_encryption=scram-sha-256", "max_connections=300", "pg_isready",
		"openssl rand -hex 16", "openssl rand -base64 32",
		"admin_db_password", "platform_admin_password", "migrator_pw", "runtime_pw",
		"--api-group perf.example.com", "--admin-username admin", "--admin-db-password-file",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("%s 缺少 %q", rel, want)
		}
	}
	if strings.Contains(s, "CREATE ROLE") || strings.Contains(s, "CREATE DATABASE") {
		t.Error("test/perf/init.sh 不应复制建角色/建库 SQL：应复用 deploy/compose/initdb/10-zeokeel-admin.sh")
	}
}

// TestCINightlyPerfUsesScripts：ci.yml 的 nightly-perf 通过脚本/共用库准备环境与就绪等待，不再内联复制 SQL、zeokeel.yaml 与 readyz 轮询。
func TestCINightlyPerfUsesScripts(t *testing.T) {
	var ci struct {
		Jobs map[string]struct {
			Env   map[string]string `yaml:"env"`
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	readYAML(t, "../.github/workflows/ci.yml", &ci)
	job, ok := ci.Jobs["nightly-perf"]
	if !ok {
		t.Fatal("ci.yml 缺少 nightly-perf")
	}
	var all strings.Builder
	for _, s := range job.Steps {
		all.WriteString(s.Name)
		all.WriteString("\n")
		all.WriteString(s.Run)
		all.WriteString("\n")
	}
	runs := all.String() + "\n" + string(read(t, "../cmake/Dist.cmake"))
	for _, want := range []string{
		"sh test/perf/init.sh", ". test/lib/common.sh", "wait_ready http://127.0.0.1:8080/readyz 120",
		"sh test/perf/startup.sh", "cmake --build build --target perf", "cmake --build build --target perf-datagen", "test/perf/zeokeel.yaml",
		"-base http://127.0.0.1:8080 -origin http://localhost:8080",
	} {
		if !strings.Contains(runs, want) {
			t.Errorf("nightly-perf 步骤缺少 %q", want)
		}
	}
	for _, bad := range []string{"CREATE ROLE", "cat > \"$PERF_DIR/zeokeel.yaml\"", "pg_isready", "seq 1 120"} {
		if strings.Contains(runs, bad) {
			t.Errorf("nightly-perf 不应再内联 %q（应调用 test/perf/init.sh 或 test/lib/common.sh 的 wait_ready）", bad)
		}
	}
	for _, k := range []string{"PERF_DIR", "RESULT_DIR", "MANIFEST", "PG_SUPERUSER_PASSWORD"} {
		if job.Env[k] == "" {
			t.Errorf("nightly-perf 缺少环境变量 %s", k)
		}
	}
}

// TestCMakeImagePlatforms：CMake（cmake/Dist.cmake）与 ci.yml 的多架构镜像构建入口保持单源（image-oci），release.yml 保留自身发布流程。
func TestMakefileImagePlatforms(t *testing.T) {
	dist := string(read(t, "../cmake/Dist.cmake"))
	for _, want := range []string{
		"ZEOKEEL_DIST_ARCHS \"amd64\"",
		"ZEOKEEL_IMAGE_PLATFORMS \"linux/amd64\"",
		"set(_tag \"zeokeel_${ZEOKEEL_VERSION}_linux_${_arch}\")",
		"add_custom_target(image-oci",
		"${ZEOKEEL_IMAGE_PLATFORMS}",
		"type=oci,dest=${ZEOKEEL_DIST_DIR}/zeokeel-image.oci.tar,rewrite-timestamp=true",
	} {
		if !strings.Contains(dist, want) {
			t.Errorf("cmake/Dist.cmake 缺少 %q", want)
		}
	}
	ci := string(read(t, "../.github/workflows/ci.yml"))
	if !strings.Contains(ci, "run: cmake --build build --target image-oci") {
		t.Error("ci.yml build job 应调用 cmake --build build --target image-oci（与 CMake 共用多架构参数）")
	}
	if strings.Contains(ci, "docker buildx build -f deploy/Dockerfile") {
		t.Error("ci.yml 不应再内联 docker buildx build（已抽到 cmake/Dist.cmake 的 image / image-oci）")
	}
}

// TestReleaseAmd64Only：v1.0.0 起发布/夜间产物只构建 linux/amd64，离线包与镜像不再编译 arm64（ADR-453）。
func TestReleaseAmd64Only(t *testing.T) {
	rel := string(read(t, "../.github/workflows/release.yml"))
	for _, want := range []string{"--platform linux/amd64", "for arch in amd64; do"} {
		if !strings.Contains(rel, want) {
			t.Errorf("release.yml 缺少 %q", want)
		}
	}
	for _, want := range []string{
		"生成离线综合包（二进制 + 镜像 tar）",
		"zeokeel_${GITHUB_REF_NAME}_offline_linux_${arch}",
		"sha256sum zeokeel_*_offline_linux_*.tar.gz > SHA256SUMS",
		"zeokeel_*_offline_linux_*.tar.gz SHA256SUMS THIRD_PARTY_NOTICES",
	} {
		if !strings.Contains(rel, want) {
			t.Errorf("release.yml 缺少离线综合包步骤 %q", want)
		}
	}
	if strings.Contains(rel, "sha256sum zeokeel_*_image_linux_*.tar.gz >> SHA256SUMS") {
		t.Error("release.yml 不应再把单独镜像包写入 SHA256SUMS（只发布离线综合包）")
	}
	for _, bad := range []string{"linux/arm64", "for arch in amd64 arm64"} {
		if strings.Contains(rel, bad) {
			t.Errorf("release.yml 不应再包含 %q（v1.0.0 只发布 amd64）", bad)
		}
	}
	ci := string(read(t, "../.github/workflows/ci.yml"))
	if strings.Contains(ci, "linux/amd64,linux/arm64") {
		t.Error("ci.yml 不应再构建 linux/arm64 产物")
	}
}
