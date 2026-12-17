package platform

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 随连接器提供的技能（第 23.5.3.2 节，ADR-419）：官方技能原样放在 skills/<官方目录>/，平台 skills.yaml 选用、
// platform-overlay.md 附加说明；解析、校验、导入、读取（附加说明在前、官方原文完整在后）、引用文件。

const demoOfficialIM = `---
name: demo-im
version: 1.0.0
description: "演示即时通讯：收发消息。
  发消息时直接发送，不追问。"
metadata:
  requires:
    bins: ["demo-cli"]
---

# im

` + "`demo-cli im send --to x --yes`" + `，详见 references/send.md。
`

const demoSkillsYAML = `source: https://example.com/demo/skills
license: MIT
skills:
  - {name: im, dir: demo-im, title: 演示消息}
`

const demoOverlay = "# 平台附加说明\n\n所有命令都通过 connector_run 执行，对外动作用 connector_send。\n"

func demoFilesWithSkills(version string) map[string]string {
	files := demoConnectorFiles("demo", version)
	files["demo/skills.yaml"] = demoSkillsYAML
	files["demo/platform-overlay.md"] = demoOverlay
	files["demo/skills/demo-im/SKILL.md"] = demoOfficialIM
	files["demo/skills/demo-im/references/send.md"] = "# send\n\n--to 收件人\n"
	files["demo/skills/demo-unused/SKILL.md"] = "---\nname: demo-unused\ndescription: 没选用\n---\n正文\n"
	return files
}

func TestParseOfficialSkill(t *testing.T) {
	name, desc, err := parseOfficialSkill([]byte(demoOfficialIM), "demo-im")
	require.NoError(t, err)
	assert.Equal(t, "demo-im", name)
	assert.Equal(t, "演示即时通讯：收发消息。 发消息时直接发送，不追问。", desc, "官方说明可跨行，未知字段（version、metadata）忽略")
	for _, c := range []struct{ name, body, dir, want string }{
		{"没有头部", "# 只有正文\n", "demo-im", "头部"},
		{"名称与目录不一致", demoOfficialIM, "demo-mail", "目录名"},
		{"缺说明", "---\nname: demo-im\n---\n正文\n", "demo-im", "description"},
		{"正文为空", "---\nname: demo-im\ndescription: x\n---\n\n", "demo-im", "正文"},
	} {
		_, _, err := parseOfficialSkill([]byte(c.body), c.dir)
		require.Error(t, err, c.name)
		assert.Contains(t, err.Error(), c.want, c.name)
	}
}

func TestConnectorSkillKey(t *testing.T) {
	assert.Equal(t, "lark/im", ConnectorSkillKey("lark", "im"))
	c, n, ok := ParseConnectorSkillKey("lark/im")
	assert.True(t, ok)
	assert.Equal(t, "lark", c)
	assert.Equal(t, "im", n)
	for _, bad := range []string{"lark", "personal-abc", "lark/", "/im", "lark/im/x.md", "Lark/im", "lark/../x"} {
		_, _, ok := ParseConnectorSkillKey(bad)
		assert.False(t, ok, bad)
	}
	c, n, ref, ok := ParseConnectorSkillRef("lark/im/references/a-b.md")
	assert.True(t, ok)
	assert.Equal(t, []string{"lark", "im", "references/a-b.md"}, []string{c, n, ref})
	for _, bad := range []string{"lark/im/../x.md", "lark/im/x.sh", "lark/im/.hidden.md", "lark/overview/x.md", "lark/im//x.md"} {
		_, _, _, ok := ParseConnectorSkillRef(bad)
		assert.False(t, ok, bad)
	}
}

func TestImportConnectorsWithOfficialSkills(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "connectors")
	_, err := ImportConnectors(t.Context(), ConnectorImportOptions{Dir: dir, TarPath: writeConnectorTar(t, demoFilesWithSkills("1.0.0")), Now: func() time.Time { return time.Unix(1, 0) }})
	require.NoError(t, err)
	cur, err := CurrentConnectors(dir)
	require.NoError(t, err)
	p := cur["demo"]
	skills := p.SkillIndex()
	require.Len(t, skills, 2, "总览 + skills.yaml 选用的官方技能（没选用的不出现）")
	assert.Equal(t, "overview", skills[0].Name)
	assert.Equal(t, "im", skills[1].Name)
	assert.Equal(t, "演示消息", skills[1].Title, "中文名来自平台的 skills.yaml")
	assert.Contains(t, skills[1].Description, "演示即时通讯", "说明来自官方原文")
	assert.Equal(t, "MIT", skills[1].License)
	assert.Equal(t, "https://example.com/demo/skills", skills[1].Source)

	body, _, err := p.ReadSkill("overview")
	require.NoError(t, err)
	assert.Contains(t, body, "演示连接器使用说明", "总览就是 guide.md")
	body, sk, err := p.ReadSkill("im")
	require.NoError(t, err)
	assert.Equal(t, "演示消息", sk.Title)
	assert.True(t, strings.HasPrefix(body, strings.TrimSpace(demoOverlay)), "平台附加说明在前")
	assert.True(t, strings.HasSuffix(body, demoOfficialIM), "官方原文完整、未改动")
	ref, _, err := p.ReadSkillRef("im", "references/send.md")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(ref, strings.TrimSpace(demoOverlay)))
	assert.Contains(t, ref, "--to 收件人")
	_, _, err = p.ReadSkillRef("im", "references/nope.md")
	require.Error(t, err)
	_, _, err = p.ReadSkill("unused")
	require.Error(t, err, "没选用的官方技能不能加载")

	// 升级：skills.yaml 选用的技能随版本切换
	files2 := demoFilesWithSkills("1.1.0")
	files2["demo/skills.yaml"] = strings.Replace(demoSkillsYAML, "{name: im, dir: demo-im, title: 演示消息}", "{name: other, dir: demo-unused, title: 演示其他}", 1)
	_, err = ImportConnectors(t.Context(), ConnectorImportOptions{Dir: dir, TarPath: writeConnectorTar(t, files2)})
	require.NoError(t, err)
	cur, err = CurrentConnectors(dir)
	require.NoError(t, err)
	var names []string
	for _, s := range cur["demo"].SkillIndex() {
		names = append(names, s.Name)
	}
	assert.Equal(t, []string{"overview", "other"}, names)
}

func TestImportConnectorsRejectsBadSkills(t *testing.T) {
	cases := []struct {
		name string
		edit func(map[string]string)
		want string
	}{
		{"选用的目录不存在", func(f map[string]string) { delete(f, "demo/skills/demo-im/SKILL.md") }, "缺少 skills/demo-im/SKILL.md"},
		{"缺附加说明", func(f map[string]string) { delete(f, "demo/platform-overlay.md") }, "platform-overlay.md"},
		{"保留名称", func(f map[string]string) {
			f["demo/skills.yaml"] = strings.Replace(demoSkillsYAML, "name: im,", "name: overview,", 1)
		}, "overview"},
		{"缺中文名", func(f map[string]string) {
			f["demo/skills.yaml"] = strings.Replace(demoSkillsYAML, ", title: 演示消息", "", 1)
		}, "title"},
		{"官方头部与目录不一致", func(f map[string]string) {
			f["demo/skills/demo-im/SKILL.md"] = strings.Replace(demoOfficialIM, "name: demo-im", "name: demo-x", 1)
		}, "目录名"},
		{"skills.yaml 未知字段", func(f map[string]string) { f["demo/skills.yaml"] = demoSkillsYAML + "extra: 1\n" }, "skills.yaml"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := demoFilesWithSkills("1.0.0")
			c.edit(files)
			_, err := ImportConnectors(t.Context(), ConnectorImportOptions{Dir: filepath.Join(t.TempDir(), "connectors"), TarPath: writeConnectorTar(t, files)})
			require.ErrorIs(t, err, ErrConnectorPackageInvalid)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

func TestConnectorWithoutSkillsStillHasOverview(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "connectors")
	_, err := ImportConnectors(t.Context(), ConnectorImportOptions{Dir: dir, TarPath: writeConnectorTar(t, demoConnectorFiles("demo", "1.0.0"))})
	require.NoError(t, err)
	cur, err := CurrentConnectors(dir)
	require.NoError(t, err)
	skills := cur["demo"].SkillIndex()
	require.Len(t, skills, 1)
	assert.Equal(t, "overview", skills[0].Name)
}
