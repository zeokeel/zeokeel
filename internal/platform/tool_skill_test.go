package platform

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeToolSkillRootfs 在 <dir>/<sha>/usr/share/zeokeel/skills/officecli 下放入仓库里的 skills.yaml 与
// platform-overlay.md，以及每个官方技能目录的最小 SKILL.md（模拟构建 rootfs 时复制的官方原文）。
func writeToolSkillRootfs(t *testing.T, dir, sha string) string {
	t.Helper()
	root := filepath.Join(dir, sha, filepath.FromSlash(toolSkillsRel), "officecli")
	require.NoError(t, os.MkdirAll(root, 0o755))
	for _, f := range []string{"skills.yaml", "platform-overlay.md"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "rootfs", "skills", "officecli", f))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, f), b, 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "LICENSE"), []byte("Apache License 2.0"), 0o644))
	for _, d := range []string{"officecli", "officecli-docx", "officecli-xlsx", "officecli-pptx", "officecli-word-form",
		"officecli-data-dashboard", "officecli-financial-model", "officecli-pitch-deck", "officecli-academic-paper"} {
		sd := filepath.Join(root, "skills", d)
		require.NoError(t, os.MkdirAll(filepath.Join(sd, "reference"), 0o755))
		body := "---\nname: " + d + "\ndescription: \"Use this skill for " + d + " files.\"\n---\n\n# " + d + "\n\nofficial body of " + d + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(sd, "SKILL.md"), []byte(body), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(sd, "reference", "tips.md"), []byte("tips of "+d), 0o644))
	}
	return filepath.Join(dir, sha)
}

// TestToolSkillPackagesFromRootfs（ADR-459）：从基础镜像只读挂载点读取工具技能；名称沿用官方路由表（word/excel/pptx…）。
func TestToolSkillPackagesFromRootfs(t *testing.T) {
	base := writeToolSkillRootfs(t, t.TempDir(), strings.Repeat("a", 64))
	pkgs, err := loadToolSkillPackages(base)
	require.NoError(t, err)
	require.Len(t, pkgs, 1)
	p := pkgs[0]
	assert.Equal(t, "officecli", p.Name)
	assert.Equal(t, "OfficeCLI", p.Title)
	assert.Equal(t, "Apache-2.0", p.License)
	var names []string
	for _, sk := range p.Skills {
		names = append(names, sk.Name)
	}
	assert.Equal(t, []string{"general", "word", "excel", "pptx", "word-form", "data-dashboard", "financial-model", "pitch-deck", "academic-paper"}, names)

	body, sk, err := p.ReadSkillRef("word", "")
	require.NoError(t, err)
	assert.Equal(t, "Word 文档", sk.Title)
	assert.True(t, strings.HasPrefix(body, "# 平台附加说明（助理电脑里的 OfficeCLI）"), "附加说明在前")
	assert.Contains(t, body, "office2pdf")
	assert.Contains(t, body, "以下是OfficeCLI官方技能 officecli-docx 的原文")
	assert.Contains(t, body, "official body of officecli-docx")

	ref, _, err := p.ReadSkillRef("word", "reference/tips.md")
	require.NoError(t, err)
	assert.Contains(t, ref, "tips of officecli-docx")
	_, _, err = p.ReadSkillRef("word", "../skills.yaml")
	require.Error(t, err)
	_, _, err = p.ReadSkillRef("morph-ppt", "")
	require.Error(t, err)
}

// 没有工具技能目录（旧镜像）时返回空，不报错；目录里的包不合法时整包跳过并报告。
func TestToolSkillPackagesMissingAndInvalid(t *testing.T) {
	pkgs, err := loadToolSkillPackages(t.TempDir())
	require.NoError(t, err)
	assert.Empty(t, pkgs)

	base := writeToolSkillRootfs(t, t.TempDir(), strings.Repeat("b", 64))
	bad := filepath.Join(base, filepath.FromSlash(toolSkillsRel), "broken")
	require.NoError(t, os.MkdirAll(bad, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bad, "skills.yaml"), []byte("skills: [{name: x, dir: nope, title: X}]\n"), 0o644))
	pkgs, err = loadToolSkillPackages(base)
	require.Error(t, err, "不合法的包应报告")
	require.Len(t, pkgs, 1, "合法的包照常可用")
	assert.Equal(t, "officecli", pkgs[0].Name)
}

// seedToolSkillExamples 让契约测试里的 platform.toolskill.* 示例可执行：把 fake 引擎的 rootfs 指到临时目录并放入工具技能。
func (e *testEnv) seedToolSkillExamples(t *testing.T) {
	t.Helper()
	eng, ok := e.svc.runtimeEngine().(*fakeRuntimeEngine)
	if !ok {
		t.Fatal("契约测试应注入 fake 运行时引擎")
	}
	dir := t.TempDir()
	writeToolSkillRootfs(t, dir, runtimeFakeBaseImage)
	eng.withSettings(func(s *RuntimeSettings) { s.RootfsDir = dir })
}

// 部分工具技能加载失败时不缓存（ADR-481）：修好后下一次读取能看到；全部成功时才缓存。
func TestToolSkillCacheSkipsPartialFailure(t *testing.T) {
	base := writeToolSkillRootfs(t, t.TempDir(), strings.Repeat("c", 64))
	bad := filepath.Join(base, filepath.FromSlash(toolSkillsRel), "broken")
	require.NoError(t, os.MkdirAll(bad, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bad, "skills.yaml"), []byte("skills: [{name: x, dir: nope, title: X}]\n"), 0o644))
	t.Cleanup(func() { toolSkillCache.Delete(base) })

	pkgs, err := cachedToolSkillPackages(base)
	require.Error(t, err)
	assert.Len(t, pkgs, 1, "其余包照常可用")
	_, cached := toolSkillCache.Load(base)
	assert.False(t, cached, "部分失败的结果不缓存")

	require.NoError(t, os.RemoveAll(bad))
	pkgs, err = cachedToolSkillPackages(base)
	require.NoError(t, err)
	assert.Len(t, pkgs, 1)
	_, cached = toolSkillCache.Load(base)
	assert.True(t, cached, "全部成功时缓存")
}
