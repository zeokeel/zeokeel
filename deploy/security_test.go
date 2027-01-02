package deploy

import (
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// 仓库级安全（ADR-559）：只用 GitHub 原生能力。依赖审查与 CodeQL 是独立工作流，
// 不进入 ci.yml（避免与快速门禁耦合）；Dependabot 的版本更新配置在 .github/dependabot.yml。

func TestDependencyReviewWorkflow(t *testing.T) {
	path := "../.github/workflows/dependency-review.yml"
	text := readText(t, path)
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("解析 %s 失败: %v", path, err)
	}
	flat := strings.Join(strings.Fields(text), " ")
	for _, want := range []string{
		"pull_request:",
		"branches: [main]",
		"contents: read",
		"actions/dependency-review-action@v5",
		"fail-on-severity: high",
		"fail-on-scopes: runtime, development",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("%s 缺少 %q", path, want)
		}
	}
	// 许可证白名单与 go-licenses 的 --allowed_licenses 保持单一来源，新增 Go 许可时测试会提醒同步。
	checks := readText(t, "../cmake/Checks.cmake")
	m := regexp.MustCompile(`--allowed_licenses=([^\s"]+)`).FindStringSubmatch(checks)
	if len(m) != 2 {
		t.Fatalf("未在 cmake/Checks.cmake 找到 --allowed_licenses")
	}
	for _, lic := range strings.Split(m[1], ",") {
		if lic == "" {
			continue
		}
		if !strings.Contains(flat, lic) {
			t.Errorf("%s 的 allow-licenses 未包含 go-licenses 允许的许可证 %s", path, lic)
		}
	}
}

func TestCodeQLWorkflow(t *testing.T) {
	path := "../.github/workflows/codeql.yml"
	text := readText(t, path)
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("解析 %s 失败: %v", path, err)
	}
	flat := strings.Join(strings.Fields(text), " ")
	for _, want := range []string{
		"pull_request:",
		"branches: [main]",
		"schedule:",
		"workflow_dispatch:",
		"security-events: write",
		"actions/checkout@v7",
		"actions/setup-go@v7",
		"github/codeql-action/init@v4",
		"github/codeql-action/analyze@v4",
		"languages: ${{ matrix.language }}",
		"build-mode: ${{ matrix.build-mode }}",
		"language: go",
		"build-mode: manual",
		"language: javascript-typescript",
		"language: actions",
		"cmake -S . -B build -DZEOKEEL_GO_TEST_PLAN=OFF",
		"CGO_ENABLED=0 go build -tags ne ./...",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("%s 缺少 %q", path, want)
		}
	}
}

func TestDependabotConfig(t *testing.T) {
	path := "../.github/dependabot.yml"
	var cfg struct {
		Version int `yaml:"version"`
		Updates []struct {
			PackageEcosystem string `yaml:"package-ecosystem"`
			Directory        string `yaml:"directory"`
			Schedule         struct {
				Interval string `yaml:"interval"`
			} `yaml:"schedule"`
			CommitMessage struct {
				Prefix string `yaml:"prefix"`
			} `yaml:"commit-message"`
			Groups map[string]any `yaml:"groups"`
		} `yaml:"updates"`
	}
	if err := yaml.Unmarshal([]byte(readText(t, path)), &cfg); err != nil {
		t.Fatalf("解析 %s 失败: %v", path, err)
	}
	if cfg.Version != 2 {
		t.Fatalf("%s 的 version 应为 2，实际 %d", path, cfg.Version)
	}
	want := map[string]bool{
		"gomod /":                  true,
		"npm /web":                 true,
		"npm /test/e2e/playwright": true,
		"github-actions /":         true,
	}
	got := map[string]bool{}
	for _, u := range cfg.Updates {
		key := u.PackageEcosystem + " " + u.Directory
		if !want[key] {
			t.Errorf("%s 出现未预期的更新项 %q", path, key)
		}
		got[key] = true
		if u.Schedule.Interval != "weekly" {
			t.Errorf("%s %s 的 schedule.interval 应为 weekly，实际 %q", path, key, u.Schedule.Interval)
		}
		if u.CommitMessage.Prefix != "chore(deps)" {
			t.Errorf("%s %s 的 commit-message.prefix 应为 chore(deps)，实际 %q", path, key, u.CommitMessage.Prefix)
		}
	}
	for key := range want {
		if !got[key] {
			t.Errorf("%s 缺少更新项 %q", path, key)
		}
	}
}
