package deploy

import (
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// 上线准备与开箱备份（ADR-298；规格 15.3.3、15.5、18 MV3 安全门）：
// 沙箱真实部署验收脚本、CI root 沙箱 job、磁盘硬限制（e2fsprogs + loop 设备）、compose 备份叠加与恢复演练。
// 这些都是文件类交付，只做静态断言；脚本本身由验收人在 CI 或用户环境执行。

// 验收与备份脚本只使用事先准备好的镜像：任何形式的构建都不允许出现。
func assertNoBuild(t *testing.T, rel string) {
	t.Helper()
	if s := string(read(t, rel)); strings.Contains(strings.ToLower(s), "build") {
		t.Errorf("%s 不得包含构建（build）：镜像由使用者事先准备", rel)
	}
}

func assertContainsAll(t *testing.T, rel string, wants ...string) {
	t.Helper()
	s := string(read(t, rel))
	for _, w := range wants {
		if !strings.Contains(s, w) {
			t.Errorf("%s 缺少 %q", rel, w)
		}
	}
}

// 所有交付的 shell 脚本必须能通过语法检查（bash -n）。
func assertShellSyntax(t *testing.T, rel string) {
	t.Helper()
	b := read(t, rel)
	if !strings.HasPrefix(string(b), "#!") {
		t.Errorf("%s 缺少 shebang", rel)
	}
	if fi, err := os.Stat(rel); err == nil && fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("%s 应可执行（chmod +x）", rel)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Logf("本机没有 bash，跳过 %s 的语法检查", rel)
		return
	}
	if out, err := exec.Command(bash, "-n", rel).CombinedOutput(); err != nil {
		t.Errorf("%s 语法错误：%v\n%s", rel, err, out)
	}
}

func TestSandboxAcceptanceScripts(t *testing.T) {
	for _, rel := range []string{"acceptance/sandbox-compose.sh", "acceptance/sandbox-kind.sh", "acceptance/escape-cases.sh"} {
		assertShellSyntax(t, rel)
	}
	assertNoBuild(t, "acceptance/sandbox-compose.sh")
	assertNoBuild(t, "acceptance/sandbox-kind.sh")
	assertContainsAll(t, "acceptance/sandbox-compose.sh",
		"docker-compose.sandbox.yaml", "ZEOKEEL_SANDBOX_IMAGE", "runtime doctor", "run --rm", "escape-cases.sh",
		"/dev/loop-control", "cgroup2", "PASS", "FAIL", "exit")
	assertContainsAll(t, "acceptance/sandbox-kind.sh",
		"helm", "runtime.sandbox.enabled=true", "kubectl", "exec", "runtime doctor", "escape-cases.sh", "1.30", "PASS", "FAIL")
	// 负向用例覆盖缺口 P0-4 要求的全部逃逸面，每项都有期望
	assertContainsAll(t, "acceptance/escape-cases.sh",
		"127.0.0.1", "169.254.169.254", "PLATFORM_PORT", "DB_HOST", "OTHER_SANDBOX_GW",
		"/proc/sys", "mount", "/etc/shadow", "unshare", "NoNewPrivs", "CapEff",
		"pids", "OOM", "ENOSPC", "free", "nproc", "df", "期望", "PASS", "FAIL", "SKIP")
}

func TestSandboxAcceptanceDoc(t *testing.T) {
	rel := "../docs/user/sandbox-acceptance.md"
	assertContainsAll(t, rel,
		"sandbox-compose.sh", "sandbox-kind.sh", "escape-cases.sh", "zeokeel runtime doctor",
		"arm64", "1.30", "cgroup: private", "非作者验收人", "日期", "结果", "试点不开助理电脑", "ADR-298")
	for _, idx := range []string{"../docs/user/README.md", "../docs/user/install.md"} {
		assertContainsAll(t, idx, "sandbox-acceptance.md", "restore.md")
	}
}

// CI 有一个以 root 运行真实沙箱集成测试的 job（缺口 P0-4），现有 job 保持不变。
func TestCISandboxRootJob(t *testing.T) {
	var ci struct {
		Jobs map[string]struct {
			RunsOn string `yaml:"runs-on"`
			If     string `yaml:"if"`
			Steps  []struct {
				Name string            `yaml:"name"`
				If   string            `yaml:"if"`
				Run  string            `yaml:"run"`
				Env  map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	readYAML(t, "../.github/workflows/ci.yml", &ci)
	for _, j := range []string{"check-go", "test-go", "test-go-e2e", "e2e-mock", "e2e-real", "build"} {
		if _, ok := ci.Jobs[j]; !ok {
			t.Errorf("现有 job %s 不应被移除", j)
		}
	}
	job, ok := ci.Jobs["test-sandbox-root"]
	if !ok {
		t.Fatal("ci.yml 缺少 test-sandbox-root（root 沙箱集成 job）")
	}
	if !strings.HasPrefix(job.RunsOn, "ubuntu") {
		t.Errorf("沙箱 job 应运行在 ubuntu runner：%q", job.RunsOn)
	}
	var all strings.Builder
	rootfsOptional := false
	for _, s := range job.Steps {
		all.WriteString(s.Run)
		all.WriteString("\n")
		if strings.Contains(s.Run, "ZEOKEEL_TEST_REAL_ROOTFS") || strings.Contains(s.Name, "rootfs") {
			if s.If != "" {
				rootfsOptional = true
			}
		}
	}
	runs := all.String() + "\n" + string(read(t, "../test/sandbox-root.sh"))
	for _, w := range []string{"sudo", "\"${GO}\" test", "-tags ne", "./internal/sandbox", "./internal/platform", "TestSandboxEngine", "TestRuntime", "TMPDIR", "GOTMPDIR", "0755", "ZEOKEEL_SANDBOX_TESTDIR", "cmake --build build --target test-sandbox-root"} {
		if !strings.Contains(runs, w) {
			t.Errorf("沙箱 job 缺少 %q", w)
		}
	}
	if !rootfsOptional {
		t.Error("真实 rootfs 步骤应带 if: 条件（可选）")
	}
	if regexp.MustCompile(`(?m)docker (buildx )?build`).MatchString(runs) {
		t.Error("沙箱 job 不应构建镜像")
	}
}

// 磁盘硬限制（ADR-269 的容器部署遗留）：sandbox 镜像带 e2fsprogs，compose 放行 loop 设备，Helm 给出可选做法。
func TestSandboxDiskHardLimitDeploy(t *testing.T) {
	d := string(read(t, "Dockerfile"))
	i := strings.Index(d, " AS sandbox")
	j := strings.Index(d[i:], "\nFROM ")
	if i < 0 || j < 0 {
		t.Fatal("找不到 sandbox 阶段")
	}
	if !strings.Contains(d[i:i+j], "e2fsprogs") {
		t.Error("sandbox 阶段应安装 e2fsprogs（mkfs.ext4/resize2fs/e2fsck）")
	}

	var c struct {
		Services map[string]struct {
			DeviceCgroupRules []string `yaml:"device_cgroup_rules"`
			Devices           []string `yaml:"devices"`
			Privileged        bool     `yaml:"privileged"`
		} `yaml:"services"`
	}
	readYAML(t, "compose/docker-compose.sandbox.yaml", &c)
	app := c.Services["zeokeel"]
	for _, r := range []string{"b 7:* rmw", "c 10:237 rmw"} {
		if !slices.Contains(app.DeviceCgroupRules, r) {
			t.Errorf("device_cgroup_rules 缺少 %q", r)
		}
	}
	if !strings.Contains(strings.Join(app.Devices, " "), "/dev/loop-control") {
		t.Error("devices 应映射 /dev/loop-control")
	}
	if app.Privileged {
		t.Error("禁止 privileged")
	}

	var v struct {
		Runtime struct {
			Sandbox struct {
				DiskImage *struct {
					DeviceResource *string `yaml:"deviceResource"`
				} `yaml:"diskImage"`
			} `yaml:"sandbox"`
		} `yaml:"runtime"`
	}
	readYAML(t, "helm/zeokeel/values.yaml", &v)
	if v.Runtime.Sandbox.DiskImage == nil || v.Runtime.Sandbox.DiskImage.DeviceResource == nil {
		t.Fatal("values.yaml 缺少 runtime.sandbox.diskImage.deviceResource")
	}
	if *v.Runtime.Sandbox.DiskImage.DeviceResource != "" {
		t.Error("deviceResource 默认应为空（退回软限制）")
	}
	vals := string(read(t, "helm/zeokeel/values.yaml"))
	for _, w := range []string{"device_cgroup_rules", "软限制", "privileged"} {
		if !strings.Contains(vals, w) {
			t.Errorf("values.yaml 的 diskImage 说明缺少 %q", w)
		}
	}
	dep := string(read(t, "helm/zeokeel/templates/deployment.yaml"))
	if !strings.Contains(dep, ".Values.runtime.sandbox.diskImage.deviceResource") {
		t.Error("deployment.yaml 应在设置 deviceResource 时申请该扩展资源")
	}
}

// compose 开箱备份（缺口 P2-11）：可选叠加 + 备份/恢复脚本 + 恢复演练文档。
func TestComposeBackupOverlay(t *testing.T) {
	rel := "compose/docker-compose.backup.yaml"
	assertNoBuild(t, rel)
	type svc struct {
		Image       string         `yaml:"image"`
		Entrypoint  []string       `yaml:"entrypoint"`
		Command     []string       `yaml:"command"`
		Profiles    []string       `yaml:"profiles"`
		Volumes     []string       `yaml:"volumes"`
		Environment map[string]any `yaml:"environment"`
	}
	var c, base struct {
		Services map[string]svc `yaml:"services"`
	}
	readYAML(t, rel, &c)
	readYAML(t, "compose/docker-compose.yaml", &base)
	if _, ok := base.Services["backup"]; ok {
		t.Error("默认 compose 不应包含备份服务（可选叠加）")
	}
	pg := base.Services["db"].Image
	for _, name := range []string{"backup", "restore"} {
		s, ok := c.Services[name]
		if !ok {
			t.Fatalf("备份叠加缺少 %s 服务", name)
		}
		if s.Image != pg {
			t.Errorf("%s 应复用 compose 已有的 postgres 镜像 %q，实际 %q", name, pg, s.Image)
		}
		vols := strings.Join(s.Volumes, " ")
		for _, w := range []string{"files:/var/lib/zeokeel/files", "users:/var/lib/zeokeel/users", "db-credentials:/var/lib/zeokeel/secrets", ":/backups", "./backup:/opt/zeokeel-backup:ro"} {
			if !strings.Contains(vols, w) {
				t.Errorf("%s 卷缺少 %q", name, w)
			}
		}
	}
	b := c.Services["backup"]
	if !strings.Contains(strings.Join(append(b.Entrypoint, b.Command...), " "), "backup.sh") {
		t.Error("backup 服务应运行 backup.sh")
	}
	for _, k := range []string{"BACKUP_RETENTION_DAYS", "BACKUP_AT", "PGHOST", "PGPASSWORD"} {
		if _, ok := b.Environment[k]; !ok {
			t.Errorf("backup 环境变量缺少 %s", k)
		}
	}
	if !strings.Contains(strings.Join(b.Volumes, " "), "files:/var/lib/zeokeel/files:ro") {
		t.Error("定时备份应只读挂载 files 卷")
	}
	r := c.Services["restore"]
	if !slices.Contains(r.Profiles, "restore") {
		t.Error("restore 服务只能按需运行（profiles: [restore]）")
	}

	for _, s := range []string{"compose/backup/backup.sh", "compose/backup/restore.sh"} {
		assertShellSyntax(t, s)
		assertNoBuild(t, s)
	}
	assertContainsAll(t, "compose/backup/backup.sh",
		"pg_dump", "-Fc", "pg_dumpall", "--globals-only", "BACKUP_RETENTION_DAYS", ".disks", "--with-disks", "--sparse", "db-credentials", "SHA256SUMS")
	assertContainsAll(t, "compose/backup/restore.sh",
		"pg_restore", "--yes", ".disks", "sha256sum", "--after-restore")
	assertContainsAll(t, "../docs/user/restore.md",
		"docker-compose.backup.yaml", "doctor --after-restore", "workspaces", "助理工作区与磁盘镜像完整", "KEK", ".disks",
		"LVM", "ZFS", "btrfs", "ADR-298")
}

// 配置/默认值一致性（S8）：Helm values 的 metrics_listen 端口与 metricsPort 必须一致；
// compose 备份叠加文件与环境变量示例、备份脚本的默认值必须一致（避免改一处漏一处）。
func TestHelmMetricsListenMatchesMetricsPort(t *testing.T) {
	var v struct {
		Config struct {
			Observability struct {
				MetricsListen string `yaml:"metrics_listen"`
			} `yaml:"observability"`
		} `yaml:"config"`
		Service struct {
			MetricsPort int `yaml:"metricsPort"`
		} `yaml:"service"`
	}
	readYAML(t, "helm/zeokeel/values.yaml", &v)
	if v.Config.Observability.MetricsListen == "" || v.Service.MetricsPort <= 0 {
		t.Fatalf("values.yaml 缺少 metrics_listen 或 metricsPort：%+v", v)
	}
	if want := ":" + strconv.Itoa(v.Service.MetricsPort); v.Config.Observability.MetricsListen != want {
		t.Errorf("config.observability.metrics_listen=%q 与 metricsPort=%d 不一致（应为 %q）", v.Config.Observability.MetricsListen, v.Service.MetricsPort, want)
	}
}

func TestBackupDefaultsInSync(t *testing.T) {
	env := string(read(t, "compose/.env.example"))
	overlay := string(read(t, "compose/docker-compose.backup.yaml"))
	script := string(read(t, "compose/backup/backup.sh")) + string(read(t, "compose/backup/common.sh"))
	re := regexp.MustCompile(`(?m)^#\s*(BACKUP_[A-Z_]+)=(.*)$`)
	n := 0
	for _, m := range re.FindAllStringSubmatch(env, -1) {
		n++
		key, val := m[1], strings.TrimSpace(m[2])
		if !strings.Contains(overlay, "${"+key+":-"+val+"}") {
			t.Errorf("docker-compose.backup.yaml 缺少默认值 ${%s:-%s}（与 .env.example 一致）", key, val)
		}
	}
	if n < 5 {
		t.Fatalf(".env.example 中 BACKUP_* 默认值仅找到 %d 项", n)
	}
	for _, pair := range [][2]string{{"BACKUP_AT", "02:30"}, {"BACKUP_RETENTION_DAYS", "14"}, {"BACKUP_DISKS_LIVE", "0"}} {
		if !strings.Contains(script, ":-"+pair[1]) {
			t.Errorf("备份脚本缺少默认值 %s=%s", pair[0], pair[1])
		}
	}
	if !strings.Contains(script, "${BACKUP_ROOT:-/backups}") || !strings.Contains(overlay, "- ${BACKUP_DIR:-./backups}:/backups") {
		t.Error("备份目录默认值（/backups 挂载与 BACKUP_DIR=./backups）不一致")
	}
}
