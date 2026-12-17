package deploy

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// 沙箱交付闭合（ADR-189）：Dockerfile 提供 sandbox 变体阶段（默认目标仍是 distroless nonroot），
// compose 叠加文件与 Helm 开关授予所需 capability，默认均不启用沙箱。

func TestDockerfileSandboxVariant(t *testing.T) {
	d := string(read(t, "Dockerfile"))
	froms := regexp.MustCompile(`(?m)^FROM\s+(?:--platform=\S+\s+)?(\S+)(?:\s+AS\s+(\S+))?`).FindAllStringSubmatch(d, -1)
	found := false
	for i, f := range froms {
		if f[2] == "sandbox" {
			found = true
			if i == len(froms)-1 {
				t.Error("sandbox 阶段不能是最后一个阶段（默认构建目标必须仍是 distroless nonroot）")
			}
		}
	}
	if !found {
		t.Fatalf("Dockerfile 缺少 sandbox 阶段：%v", froms)
	}
	i := strings.Index(d, " AS sandbox")
	j := strings.Index(d[i:], "\nFROM ")
	if j < 0 {
		t.Fatal("sandbox 阶段之后应还有默认运行时阶段")
	}
	stage := d[i : i+j]
	for _, s := range []string{"iproute2", "nftables", "ROOTFS_TAR", "/app/rootfs.tar", "USER 0", "ENTRYPOINT [\"/app/zeokeel\"]", "/var/lib/zeokeel/users"} {
		if !strings.Contains(stage, s) {
			t.Errorf("sandbox 阶段缺少 %q", s)
		}
	}
}

var sandboxCaps = []string{"SYS_ADMIN", "MKNOD", "SETUID", "SETGID", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "NET_ADMIN"}

func TestComposeSandboxOverlay(t *testing.T) {
	var c struct {
		Services map[string]struct {
			Image       string         `yaml:"image"`
			CapAdd      []string       `yaml:"cap_add"`
			SecurityOpt []string       `yaml:"security_opt"`
			Privileged  bool           `yaml:"privileged"`
			ReadOnly    *bool          `yaml:"read_only"`
			Volumes     []string       `yaml:"volumes"`
			Environment map[string]any `yaml:"environment"`
		} `yaml:"services"`
	}
	readYAML(t, "compose/docker-compose.sandbox.yaml", &c)
	app, ok := c.Services["zeokeel"]
	if !ok {
		t.Fatal("叠加文件应覆盖 zeokeel 服务")
	}
	if !strings.Contains(app.Image, "-sandbox") {
		t.Errorf("应使用 sandbox 镜像：%q", app.Image)
	}
	for _, cp := range sandboxCaps {
		if !slices.Contains(app.CapAdd, cp) {
			t.Errorf("cap_add 缺少 %s", cp)
		}
	}
	if app.Privileged {
		t.Error("禁止 privileged（15.3.3）")
	}
	for _, s := range []string{"seccomp=unconfined", "apparmor=unconfined"} {
		if !slices.Contains(app.SecurityOpt, s) {
			t.Errorf("security_opt 缺少 %s", s)
		}
	}
	if !strings.Contains(strings.Join(app.Volumes, " "), ":/var/lib/zeokeel/users") {
		t.Error("应挂载可写 users 卷")
	}
	if _, ok := app.Environment["ZEOKEEL_RUNTIME__ENABLED"]; !ok {
		t.Error("应通过环境变量打开 runtime.enabled")
	}
	// 默认 compose 不授予任何沙箱权限
	base := string(read(t, "compose/docker-compose.yaml"))
	if strings.Contains(base, "SYS_ADMIN") || strings.Contains(base, "unconfined") {
		t.Error("默认 compose 不得授予沙箱权限")
	}
}

func TestHelmSandboxToggle(t *testing.T) {
	var v struct {
		Runtime struct {
			Sandbox struct {
				Enabled bool   `yaml:"enabled"`
				Tag     string `yaml:"tagSuffix"`
			} `yaml:"sandbox"`
		} `yaml:"runtime"`
	}
	readYAML(t, "helm/zeokeel/values.yaml", &v)
	if v.Runtime.Sandbox.Enabled {
		t.Error("Helm 默认必须关闭沙箱")
	}
	if v.Runtime.Sandbox.Tag != "-sandbox" {
		t.Errorf("tagSuffix 应为 -sandbox：%q", v.Runtime.Sandbox.Tag)
	}
	h := string(read(t, "helm/zeokeel/templates/_helpers.tpl"))
	for _, s := range append([]string{".Values.runtime.sandbox.enabled", "runAsNonRoot: true", "Unconfined", "users"}, sandboxCaps...) {
		if !strings.Contains(h, s) {
			t.Errorf("_helpers.tpl 缺少 %q", s)
		}
	}
}
