package platform

import (
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const testSkillAPIGroup = "paas.example.com"

// TestParseSkillYAMLValid 校验 20.4.4 示例的 Skill YAML 解析结果。
func TestParseSkillYAMLValid(t *testing.T) {
	raw := `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: contract-review
  title:
    zh: 合同审核
    en: Contract Review
  description: 合同审核技能
spec:
  when: "用户要求审核合同、检查条款、对比版本"
  capabilities: [crm.contract.get, crm.contract.update, file.read]
  prompt: |
    你是合同审核专家。检查：金额与付款条件是否匹配、违约责任是否对等。
    发现问题时列出条款编号，不要自行修改，先报告。
  resources: [checklist.pdf, clause-templates.md]
  scope: {departments: [法务部], roles: [contract_reviewer]}
`
	def, cerr := parseAndValidateSkill(testSkillAPIGroup, "contract-review", raw)
	if cerr != nil {
		t.Fatalf("应通过校验: %v", cerr)
	}
	if def.Name != "contract-review" || def.Title != "合同审核" {
		t.Fatalf("Name/Title = %q/%q", def.Name, def.Title)
	}
	if def.When != "用户要求审核合同、检查条款、对比版本" {
		t.Fatalf("When = %q", def.When)
	}
	if !slices.Equal(def.Capabilities, []string{"crm.contract.get", "crm.contract.update", "file.read"}) {
		t.Fatalf("Capabilities = %v", def.Capabilities)
	}
	if !strings.Contains(def.Prompt, "你是合同审核专家") || !strings.HasSuffix(def.Prompt, "先报告。") {
		t.Fatalf("Prompt 应保留正文并去掉首尾空白: %q", def.Prompt)
	}
	if !slices.Equal(def.Resources, []string{"checklist.pdf", "clause-templates.md"}) {
		t.Fatalf("Resources = %v", def.Resources)
	}
	if !slices.Equal(def.ScopeDepartments, []string{"法务部"}) || !slices.Equal(def.ScopeRoles, []string{"contract_reviewer"}) {
		t.Fatalf("Scope = %v / %v", def.ScopeDepartments, def.ScopeRoles)
	}

	// apiVersion 必须匹配部署的 dsl.api_group，而不是硬编码 zeokeel.io。
	other := strings.Replace(raw, "apiVersion: paas.example.com/v1", "apiVersion: corp.example.com/v1", 1)
	if _, cerr := parseAndValidateSkill("corp.example.com", "contract-review", other); cerr != nil {
		t.Fatalf("应接受本部署组名: %v", cerr)
	}
	if _, cerr := parseAndValidateSkill(testSkillAPIGroup, "contract-review", other); cerr == nil {
		t.Fatal("apiVersion 与部署组名不一致时应拒绝")
	}
}

// TestParseSkillTitleVariants 校验 title 的字符串 / 多语言 map 与回退顺序。
func TestParseSkillTitleVariants(t *testing.T) {
	base := func(title string) string {
		return `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: t-skill
` + title + `
spec:
  when: 做某事
  capabilities: [crm.a.get]
  prompt: 提示词
`
	}
	cases := []struct {
		name  string
		title string
		want  string
	}{
		{"字符串 title", "  title: 合同审核\n", "合同审核"},
		{"只有 en", "  title:\n    en: Contract Review\n", "Contract Review"},
		{"zh 优先", "  title:\n    en: Contract Review\n    zh: 合同审核\n", "合同审核"},
		{"zh-CN 优先于 en", "  title:\n    en: Contract Review\n    zh-CN: 合同审核\n", "合同审核"},
		{"其他语言按键排序", "  title:\n    ja: 契約レビュー\n    de: Vertragsprüfung\n", "Vertragsprüfung"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			def, cerr := parseAndValidateSkill(testSkillAPIGroup, "t-skill", base(c.title))
			if cerr != nil {
				t.Fatalf("应通过校验: %v", cerr)
			}
			if def.Title != c.want {
				t.Fatalf("Title = %q，want %q", def.Title, c.want)
			}
		})
	}
}

// TestParseSkillYAMLErrors 校验 YAML / 资源头 / spec 的各类校验失败。
func TestParseSkillYAMLErrors(t *testing.T) {
	const head = `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: contract-review
  title:
    zh: 合同审核
`
	const specOK = `spec:
  when: 审核合同
  capabilities: [crm.contract.get]
  prompt: 你是合同审核专家
`
	// 以合法文档为基线，按需替换片段构造非法文档。
	valid := head + specOK
	if _, cerr := parseAndValidateSkill(testSkillAPIGroup, "contract-review", valid); cerr != nil {
		t.Fatalf("基线应合法: %v", cerr)
	}
	cases := []struct {
		name string
		raw  string
		msg  string
	}{
		{"空白", "   \n", "spec 不能为空"},
		{"YAML 语法错误", "kind: [unclosed\n", "spec"},
		{"未知顶层字段", valid + "extra: 1\n", "spec"},
		{"缺少 kind", "apiVersion: paas.example.com/v1\nmetadata:\n  name: contract-review\n  title: 合同审核\n" + specOK, "kind 必须是 Skill"},
		{"kind 错误", strings.Replace(valid, "kind: Skill", "kind: Workflow", 1), "kind 必须是 Skill"},
		{"kind 大小写错误", strings.Replace(valid, "kind: Skill", "kind: skill", 1), "kind 必须是 Skill"},
		{"缺少 apiVersion", strings.Replace(valid, "apiVersion: paas.example.com/v1\n", "", 1), "apiVersion"},
		{"apiVersion 硬编码 zeokeel.io", strings.Replace(valid, "paas.example.com/v1", "zeokeel.io/v1", 1), "apiVersion"},
		{"apiVersion 版本号错误", strings.Replace(valid, "paas.example.com/v1", "paas.example.com/v2", 1), "apiVersion"},
		{"缺少 metadata.name", strings.Replace(valid, "  name: contract-review\n", "", 1), "metadata.name"},
		{"metadata.name 与输入不一致", valid, "metadata.name"},
		{"缺少 metadata.title", strings.Replace(valid, "  title:\n    zh: 合同审核\n", "", 1), "metadata.title"},
		{"metadata.title 空对象", strings.Replace(valid, "  title:\n    zh: 合同审核\n", "  title: {}\n", 1), "metadata.title"},
		{"metadata.title 非字符串", strings.Replace(valid, "  title:\n    zh: 合同审核\n", "  title: 3\n", 1), "metadata.title"},
		{"metadata.title 值非字符串", strings.Replace(valid, "  title:\n    zh: 合同审核\n", "  title:\n    zh: {a: b}\n", 1), "metadata.title"},
		{"metadata.id 由平台生成", strings.Replace(valid, "  title:\n    zh: 合同审核\n", "  id: 0193a5c0-0000-7000-8000-00000000e001\n  title:\n    zh: 合同审核\n", 1), "metadata.id"},
		{"未知 metadata 字段", strings.Replace(valid, "  title:\n    zh: 合同审核\n", "  title:\n    zh: 合同审核\n  owner: x\n", 1), "spec"},
		{"缺少 spec.when", strings.Replace(valid, "  when: 审核合同\n", "", 1), "spec.when"},
		{"spec.when 为空白", strings.Replace(valid, "  when: 审核合同\n", "  when: \"   \"\n", 1), "spec.when"},
		{"缺少 spec.prompt", strings.Replace(valid, "  prompt: 你是合同审核专家\n", "", 1), "spec.prompt"},
		{"spec.prompt 为空白", strings.Replace(valid, "  prompt: 你是合同审核专家\n", "  prompt: \"  \"\n", 1), "spec.prompt"},
		{"spec.capabilities 空元素", strings.Replace(valid, "  capabilities: [crm.contract.get]\n", "  capabilities: [crm.contract.get, \"\"]\n", 1), "spec.capabilities"},
		{"spec.capabilities 重复", strings.Replace(valid, "  capabilities: [crm.contract.get]\n", "  capabilities: [crm.contract.get, crm.contract.get]\n", 1), "重复"},
		{"spec.capabilities 含空白", strings.Replace(valid, "  capabilities: [crm.contract.get]\n", "  capabilities: [\"crm.contract get\"]\n", 1), "spec.capabilities"},
		{"spec.capabilities 类型错误", strings.Replace(valid, "  capabilities: [crm.contract.get]\n", "  capabilities: crm.contract.get\n", 1), "spec"},
		{"spec.resources 空元素", strings.Replace(valid, "  prompt: 你是合同审核专家\n", "  prompt: 你是合同审核专家\n  resources: [\"\"]\n", 1), "spec.resources"},
		{"spec.resources 路径穿越", strings.Replace(valid, "  prompt: 你是合同审核专家\n", "  prompt: 你是合同审核专家\n  resources: [../secret.txt]\n", 1), "spec.resources"},
		{"spec.resources 重复", strings.Replace(valid, "  prompt: 你是合同审核专家\n", "  prompt: 你是合同审核专家\n  resources: [a.pdf, a.pdf]\n", 1), "spec.resources"},
		{"spec.scope 未知字段", strings.Replace(valid, "  prompt: 你是合同审核专家\n", "  prompt: 你是合同审核专家\n  scope: {depts: [法务部]}\n", 1), "spec"},
		{"spec.scope 部门为空", strings.Replace(valid, "  prompt: 你是合同审核专家\n", "  prompt: 你是合同审核专家\n  scope: {departments: [\"\"]}\n", 1), "spec.scope"},
		{"spec 未知字段", strings.Replace(valid, "  prompt: 你是合同审核专家\n", "  prompt: 你是合同审核专家\n  extra: 1\n", 1), "spec"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wantName := "contract-review"
			if c.name == "metadata.name 与输入不一致" {
				wantName = "other-skill"
			}
			_, cerr := parseAndValidateSkill(testSkillAPIGroup, wantName, c.raw)
			if cerr == nil {
				t.Fatal("应校验失败")
			}
			if cerr.Code != contract.CodeValidationFailed {
				t.Fatalf("错误码 = %s，want validation_failed（%s）", cerr.Code, cerr.Message)
			}
			if !strings.Contains(cerr.Message, c.msg) {
				t.Fatalf("错误消息 %q 应包含 %q", cerr.Message, c.msg)
			}
		})
	}
}

// TestValidateSkillName 校验 Skill 名称格式（进入 SQL 与 load_skill 的标识）。
func TestValidateSkillName(t *testing.T) {
	for _, ok := range []string{"contract-review", "a", "skill_1", "x-y-z", strings.Repeat("a", 64)} {
		if err := validateSkillName(ok); err != nil {
			t.Errorf("validateSkillName(%q) 应通过: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "   ", "Contract-Review", "-lead", "has space", "a.b", "中文名", strings.Repeat("a", 65)} {
		err := validateSkillName(bad)
		if err == nil {
			t.Errorf("validateSkillName(%q) 应失败", bad)
			continue
		}
		if err.Code != contract.CodeValidationFailed || len(err.FieldErrors) == 0 || err.FieldErrors[0].Field != "name" {
			t.Errorf("validateSkillName(%q) 错误结构: %+v", bad, err)
		}
	}
}

// TestIntersectSkillCaps 校验加载时三方求交（20.4.4、8.11.1）。
func TestIntersectSkillCaps(t *testing.T) {
	cases := []struct {
		name                             string
		skill, receiver, allowed, expect []string
	}{
		{"三者交集按 Skill 声明顺序", []string{"a", "b", "c", "d"}, []string{"d", "b", "a"}, []string{"b", "c", "a"}, []string{"a", "b"}},
		{"Skill 内重复去重", []string{"a", "b", "a"}, []string{"a", "b"}, []string{"a", "b"}, []string{"a", "b"}},
		{"接收者缺少能力", []string{"a", "b"}, []string{"a"}, []string{"a", "b"}, []string{"a"}},
		{"任务卡收窄", []string{"a", "b", "c"}, []string{"a", "b", "c"}, []string{"c"}, []string{"c"}},
		{"allowedCaps 为空表示无授权而非不限制", []string{"a"}, []string{"a"}, nil, []string{}},
		{"接收者可调为空", []string{"a"}, []string{}, []string{"a"}, []string{}},
		{"接收者可调为 nil", []string{"a"}, nil, []string{"a"}, []string{}},
		{"Skill 能力为空", nil, []string{"a"}, []string{"a"}, []string{}},
		{"互不相交", []string{"a"}, []string{"b"}, []string{"a"}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := IntersectSkillCaps(c.skill, c.receiver, c.allowed)
			if !slices.Equal(got, c.expect) {
				t.Fatalf("IntersectSkillCaps = %v，want %v", got, c.expect)
			}
		})
	}
	if MaxSkillIndex != 50 || MaxSkillsPerTask != 3 {
		t.Fatalf("索引 / 单任务上限常量 = %d / %d", MaxSkillIndex, MaxSkillsPerTask)
	}
}
