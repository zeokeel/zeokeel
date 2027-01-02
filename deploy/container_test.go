package deploy

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// 单一容器交付（2026-12 架构）：Release 只发 docker-compose.yaml；本体镜像在 GHCR（含 sandbox.img）；
// postgres/caddy 用官方镜像；无 cgroup-init / overlay / 环境变量功能开关；rootfs 不落宿主机。

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return string(b)
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return b
}

func readCompose(t *testing.T) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(readText(t, "compose/docker-compose.yaml")), &doc); err != nil {
		t.Fatalf("解析 compose 失败: %v", err)
	}
	return doc
}

func TestSingleComposeDelivery(t *testing.T) {
	doc := readCompose(t)
	services, _ := doc["services"].(map[string]any)
	if len(services) != 3 {
		t.Fatalf("compose 必须有且仅有 3 个服务（db/zeokeel/caddy），实际: %v", keys(services))
	}
	for _, name := range []string{"db", "zeokeel", "caddy"} {
		if _, ok := services[name]; !ok {
			t.Fatalf("compose 缺少服务 %s", name)
		}
	}
	svc := func(name string) map[string]any {
		v, _ := services[name].(map[string]any)
		return v
	}
	if got := svc("db")["image"]; got != "postgres:19.0" {
		t.Errorf("db 镜像应为官方 postgres:19.0，实际 %v", got)
	}
	// PG 参数（ADR-538，第 15.3.4 节）：短查询为主关掉 JIT、SSD 的随机读代价、加载 pg_stat_statements
	if cmd := strings.Join(flatten(svc("db")["command"]), " "); !strings.Contains(cmd, "jit=off") ||
		!strings.Contains(cmd, "random_page_cost=1.1") || !strings.Contains(cmd, "shared_preload_libraries=pg_stat_statements") ||
		!strings.Contains(cmd, "password_encryption=scram-sha-256") {
		t.Errorf("db 启动参数缺少推荐的 PG 参数：%s", cmd)
	}
	if got := svc("zeokeel")["image"]; got != "ghcr.io/zeokeel/zeokeel:v1.1.0" {
		t.Errorf("zeokeel 镜像应为 ghcr.io/zeokeel/zeokeel:v1.1.0，实际 %v", got)
	}
	if got := svc("caddy")["image"]; got != "caddy:2.11.9-alpine" {
		t.Errorf("caddy 镜像应为官方 caddy:2.11.9-alpine，实际 %v", got)
	}
	// 本体不在 compose 里 build；不在 compose 里覆盖固定启动命令；没有 cgroup-init 辅助服务。
	for _, name := range []string{"zeokeel", "db", "caddy"} {
		s := svc(name)
		if _, ok := s["build"]; ok {
			t.Errorf("%s 不应在 compose 里 build（镜像从仓库拉取）", name)
		}
	}
	for _, bad := range []string{"cgroup-init", "init", "upgrade", "bootstrap", "sandbox"} {
		if _, ok := services[bad]; ok {
			t.Errorf("compose 不应有 %s 服务", bad)
		}
	}
	app := svc("zeokeel")
	if _, ok := app["command"]; ok {
		t.Error("zeokeel 不应覆盖容器固定 CMD（启动路径固定在镜像入口）")
	}
	if _, ok := app["entrypoint"]; ok {
		t.Error("zeokeel 不应覆盖容器固定 ENTRYPOINT")
	}
	if _, ok := app["ports"]; ok {
		t.Error("zeokeel 不应发布宿主端口（只有 caddy 对外）")
	}
	if _, ok := svc("db")["ports"]; ok {
		t.Error("db 不应发布宿主端口")
	}
	if got := svc("caddy")["ports"]; len(got.([]any)) != 2 {
		t.Errorf("caddy 应只发布 80/443 两个端口，实际 %v", got)
	}
	if app["read_only"] != true {
		t.Error("zeokeel 根文件系统必须 read_only")
	}
	if app["cgroup"] != "private" {
		t.Error("zeokeel 必须 cgroup: private（沙箱 cgroup 嵌套在容器 cgroup 内，ADR-457）")
	}
	caps := strings.Join(flatten(app["cap_add"]), " ")
	for _, c := range []string{"SYS_ADMIN", "MKNOD", "SETUID", "SETGID", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "NET_ADMIN", "SYS_RESOURCE"} {
		if !strings.Contains(" "+caps+" ", " "+c+" ") {
			t.Errorf("zeokeel cap_add 缺少 %s（第 20.2.3 节；SYS_RESOURCE 用于在线 resize2fs，ADR-461），实际: %s", c, caps)
		}
	}
	if app["privileged"] == true {
		t.Error("zeokeel 禁止 privileged")
	}
	env, _ := app["environment"].(map[string]any)
	for _, bad := range []string{"ZEOKEEL_RUNTIME__ENABLED", "ZEOKEEL_ASSISTANT__ENABLED", "ZEOKEEL_SANDBOX_IMAGE", "AIPAAS_RUNTIME__ENABLED", "AIPAAS_ASSISTANT__ENABLED"} {
		if _, ok := env[bad]; ok {
			t.Errorf("compose 不应暴露功能开关 %s（功能默认开启/自动降级）", bad)
		}
	}
	for _, need := range []string{"PUBLIC_URL", "DB_ADMIN_PASSWORD"} {
		if _, ok := env[need]; !ok {
			t.Errorf("zeokeel 环境缺少配置值 %s", need)
		}
	}
	// 挂载：只有数据卷；不挂宿主 cgroup 树（ADR-457）；不得挂 rootfs 数据目录；必须放行 loop-control。
	vols := flatten(app["volumes"])
	joined := strings.Join(vols, "\n")
	for _, want := range []string{"./data/secrets:/var/lib/zeokeel/secrets", "./data/users:/var/lib/zeokeel/users"} {
		if !strings.Contains(joined, want) {
			t.Errorf("zeokeel 卷缺少 %q，实际: %s", want, joined)
		}
	}
	if strings.Contains(joined, "/var/lib/zeokeel/rootfs") || strings.Contains(joined, "./data/rootfs") {
		t.Error("沙箱基础镜像必须来自镜像内 sandbox.img 的只读 loop 挂载，不得挂宿主机 rootfs 目录")
	}
	if strings.Contains(joined, "/sys/fs/cgroup") || strings.Contains(joined, "host-cgroup") {
		t.Error("zeokeel 不得挂载宿主 cgroup 树（ADR-457）")
	}
	rules := strings.Join(flatten(app["device_cgroup_rules"]), "\n")
	if !strings.Contains(rules, "c 10:237") || !strings.Contains(rules, "b 7:*") {
		t.Error("zeokeel 必须放行 loop 设备（c 10:237 与 b 7:*）；缺节点时由启动代码 mknod /dev/loop-control")
	}
	// 任意访问地址（ADR-521）：Caddy 用内联 Caddyfile，主地址取 x-site-url，另有 http:// 兜底块接受任意主机，
	// 并信任内网前置代理的转发头。
	caddy := svc("caddy")
	if env, _ := caddy["environment"].(map[string]any); env["SITE_URL"] == nil {
		t.Error("caddy 需要环境变量 SITE_URL（取 x-site-url）")
	}
	if cmd := strings.Join(flatten(caddy["command"]), " "); !strings.Contains(cmd, "/etc/caddy/Caddyfile") {
		t.Errorf("caddy 应按 /etc/caddy/Caddyfile 启动，实际 %s", cmd)
	}
	caddyCfgs, _ := doc["configs"].(map[string]any)
	cf, _ := caddyCfgs["caddyfile"].(map[string]any)
	content, _ := cf["content"].(string)
	for _, want := range []string{"{$$SITE_URL} {", "http:// {", "reverse_proxy zeokeel:8080", "trusted_proxies static private_ranges 100.64.0.0/10"} {
		if !strings.Contains(content, want) {
			t.Errorf("caddyfile 缺少 %q", want)
		}
	}
	// DB 首次初始化仍只建 zeokeel_admin/zeokeel；不再依赖外部 initdb 文件。
	configs, _ := doc["configs"].(map[string]any)
	initdb := strings.Join(flatten(configs), "\n")
	for _, want := range []string{"zeokeel_admin", "zeokeel", "pg_read_all_stats", "scram-sha-256", "CREATE ROLE", "CREATE DATABASE"} {
		if !strings.Contains(initdb, want) {
			t.Errorf("compose 内联 initdb 缺少 %q", want)
		}
	}
}

func TestDockerfileSingleImage(t *testing.T) {
	s := readText(t, "Dockerfile")
	for _, want := range []string{
		"FROM debian:trixie-slim AS runtime",
		"COPY --from=sandbox-img sandbox.img /app/sandbox.img",
		"COPY --from=connectors connectors.tar /app/connectors.tar", // 内置连接器包（ADR-492）
		"ENTRYPOINT [\"/app/zeokeel-entrypoint\"]",
		"CMD [\"serve\"]",
		"iproute2 nftables e2fsprogs", "curl", "openssl",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("Dockerfile 缺少 %q", want)
		}
	}
	for _, bad := range []string{"distroless", "AS sandbox", "ROOTFS_TAR", "/app/rootfs.tar", "FROM gcr.io", "USER nonroot", "rootfs.img", "host-cgroup"} {
		if strings.Contains(s, bad) {
			t.Errorf("Dockerfile 仍含旧交付方式 %q（应删除）", bad)
		}
	}
	if strings.Contains(s, "postgres") || strings.Contains(s, "caddy") {
		t.Error("本体镜像不得内置数据库/Caddy")
	}
}

func TestEntrypointFixedStartup(t *testing.T) {
	p := "entrypoint.sh"
	bash := requireBashLinux(t)
	if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
		t.Fatalf("entrypoint 语法错误: %v\n%s", err, out)
	}
	s := readText(t, p)
	for _, want := range []string{"runtime cgroup-setup", "runtime sandbox-mount", "/app/sandbox.img", "/run/zeokeel/sandbox", "runtime doctor", " init ", " upgrade ", "exec \"$BIN\" serve"} {
		if !strings.Contains(s, want) {
			t.Errorf("entrypoint 缺少 %q", want)
		}
	}
	for _, bad := range []string{"AIPAAS_", "ZEOKEEL_RUNTIME__ENABLED", "ZEOKEEL_ASSISTANT__ENABLED", "runtime rootfs import", "host-cgroup", "rootfs-mount", "rootfs.img"} {
		if strings.Contains(s, bad) {
			t.Errorf("entrypoint 仍含旧方式/开关 %q", bad)
		}
	}
}

func TestReleasePublishesOnlyCompose(t *testing.T) {
	s := readText(t, "../.github/workflows/release.yml")
	for _, want := range []string{
		"--build-context sandbox-img=sandbox-img",
		"--build-context connectors=connectors", // 内置连接器包（ADR-492）
		"deploy/connectors/build-connectors.sh --arch amd64 --out \"$PWD/connectors/connectors.tar\"",
		"ghcr.io/",
		"out/docker-compose.yaml",
		"gh release create \"$GITHUB_REF_NAME\" out/docker-compose.yaml",
		"--target sandbox-image",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("release.yml 缺少 %q", want)
		}
	}
	for _, bad := range []string{"offline", "docker save", "zeokeel_*_image", "reproducible", "dist/*.tar.gz", "SBOM（SPDX）", "zeokeel-sandbox:", "-sandbox:", "rootfs.img", "host-cgroup"} {
		if strings.Contains(s, bad) {
			t.Errorf("release.yml 仍含旧发布物 %q（应删除）", bad)
		}
	}
}

func TestLegacyDeploymentAssetsRemoved(t *testing.T) {
	for _, p := range []string{
		"systemd", "helm", "compose/.env.example", "compose/docker-compose.sandbox.yaml",
		"compose/docker-compose.backup.yaml", "compose/zeokeel.yaml", "compose/initdb", "acceptance",
	} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("旧部署资产 %s 仍存在，应删除", p)
		}
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// flatten 把 YAML 值（字符串/列表/映射）压平成字符串切片，便于做包含断言。
func flatten(v any) []string {
	var out []string
	switch x := v.(type) {
	case string:
		out = append(out, x)
	case []any:
		for _, e := range x {
			out = append(out, flatten(e)...)
		}
	case map[string]any:
		for k, e := range x {
			out = append(out, k)
			out = append(out, flatten(e)...)
		}
	}
	return out
}
