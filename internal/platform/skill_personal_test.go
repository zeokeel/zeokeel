package platform

import (
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 个人技能的纯逻辑（ADR-335～338）：YAML 可选字段、表单生成 YAML、经验笔记、索引小节、加载全文、草稿解析。

func TestParseSkillOptionalStructuredFields(t *testing.T) {
	raw := `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: monthly-report
  title: 月度报销汇总
spec:
  when: 每月初整理报销
  steps:
    - title: 导出上月报销单
      gate: auto
    - title: 汇总并核对
      detail: 金额对不上时停下来
      gate: checkpoint
    - title: 发邮件给财务
      gate: confirm
  inputs:
    - {name: 月份, description: 例如 2026-11, required: true}
  outputs:
    - {kind: file, description: 汇总表 xlsx}
`
	ps, cerr := parseAndValidateSkill(testSkillAPIGroup, "monthly-report", raw)
	if cerr != nil {
		t.Fatalf("可选字段应合法（capabilities 与 prompt 可省略，有 steps 即可）: %v", cerr)
	}
	if len(ps.Steps) != 3 || ps.Steps[2].Gate != "confirm" || ps.Steps[1].Detail != "金额对不上时停下来" {
		t.Fatalf("steps = %+v", ps.Steps)
	}
	if len(ps.Inputs) != 1 || !ps.Inputs[0].Required || len(ps.Outputs) != 1 || ps.Outputs[0].Kind != "file" {
		t.Fatalf("inputs/outputs = %+v %+v", ps.Inputs, ps.Outputs)
	}
	if len(ps.Capabilities) != 0 {
		t.Fatalf("capabilities 应为空: %v", ps.Capabilities)
	}
	for _, bad := range []struct{ name, from, to, msg string }{
		{"门控非法", "gate: checkpoint", "gate: maybe", "gate"},
		{"产出类型非法", "kind: file", "kind: video", "outputs"},
		{"输入名为空", "name: 月份", "name: \"\"", "inputs"},
		{"步骤标题为空", "title: 导出上月报销单", "title: \"\"", "steps"},
	} {
		t.Run(bad.name, func(t *testing.T) {
			_, cerr := parseAndValidateSkill(testSkillAPIGroup, "monthly-report", strings.Replace(raw, bad.from, bad.to, 1))
			if cerr == nil || !strings.Contains(cerr.Message, bad.msg) {
				t.Fatalf("应校验失败并提到 %q: %v", bad.msg, cerr)
			}
		})
	}
}

func TestPersonalSkillYAMLRoundTrip(t *testing.T) {
	f := personalSkillForm{
		Title: "月度报销: 汇总", Description: "整理报销", When: "每月初 \"整理\" 报销",
		Instructions: "注意：\n- 先核对金额\n",
		Steps:        []skillStep{{Title: "导出", Gate: "auto"}, {Title: "发邮件给财务", Gate: "confirm"}},
		Inputs:       []skillInput{{Name: "月份", Required: true}}, Outputs: []skillOutput{{Kind: "file", Description: "汇总表"}},
		Files: []skillFile{{Name: "sum.py", Content: "print(1)\n"}},
	}
	raw := buildPersonalSkillYAML(testSkillAPIGroup, "personal-0123456789ab", f)
	ps, cerr := parseAndValidateSkill(testSkillAPIGroup, "personal-0123456789ab", raw)
	if cerr != nil {
		t.Fatalf("生成的 YAML 应合法: %v\n%s", cerr, raw)
	}
	if ps.Title != f.Title || ps.When != f.When || !strings.Contains(ps.Prompt, "先核对金额") {
		t.Fatalf("往返不一致: %+v", ps)
	}
	if len(ps.Resources) != 1 || ps.Resources[0] != "sum.py" {
		t.Fatalf("附件名应列入 resources: %v", ps.Resources)
	}
	// 有需人工确认的步骤 → 自动声明确认能力
	if len(ps.Capabilities) != 1 || ps.Capabilities[0] != SkillStepConfirmCap {
		t.Fatalf("capabilities = %v", ps.Capabilities)
	}
	f.Steps[1].Gate = "checkpoint"
	ps2, _ := parseAndValidateSkill(testSkillAPIGroup, "personal-0123456789ab", buildPersonalSkillYAML(testSkillAPIGroup, "personal-0123456789ab", f))
	if len(ps2.Capabilities) != 0 {
		t.Fatalf("无需确认步骤时不声明能力: %v", ps2.Capabilities)
	}
}

func TestValidatePersonalSkillForm(t *testing.T) {
	ok := personalSkillForm{Title: "a", When: "b", Instructions: "c"}
	if err := ok.validate(); err != nil {
		t.Fatalf("应合法: %v", err)
	}
	cases := []struct {
		name string
		mod  func(f *personalSkillForm)
	}{
		{"标题为空", func(f *personalSkillForm) { f.Title = " " }},
		{"标题过长", func(f *personalSkillForm) { f.Title = strings.Repeat("长", 61) }},
		{"何时使用为空", func(f *personalSkillForm) { f.When = "" }},
		{"无步骤也无指引", func(f *personalSkillForm) { f.Instructions = "" }},
		{"附件名含路径", func(f *personalSkillForm) { f.Files = []skillFile{{Name: "a/b.py", Content: "x"}} }},
		{"附件重名", func(f *personalSkillForm) {
			f.Files = []skillFile{{Name: "a", Content: "x"}, {Name: "a", Content: "y"}}
		}},
		{"附件过大", func(f *personalSkillForm) {
			f.Files = []skillFile{{Name: "a", Content: strings.Repeat("x", 64*1024+1)}}
		}},
		{"附件过多", func(f *personalSkillForm) {
			for i := 0; i < 11; i++ {
				f.Files = append(f.Files, skillFile{Name: string(rune('a' + i)), Content: "x"})
			}
		}},
		{"门控非法", func(f *personalSkillForm) { f.Steps = []skillStep{{Title: "x", Gate: "?"}} }},
		{"笔记过多", func(f *personalSkillForm) {
			for i := 0; i < 21; i++ {
				f.Notes = append(f.Notes, skillNote{Text: "n" + string(rune('a'+i))})
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := ok
			c.mod(&f)
			err := f.validate()
			if err == nil || err.Code != contract.CodeValidationFailed {
				t.Fatalf("应 validation_failed: %v", err)
			}
		})
	}
	// 空门控按自动处理
	f := ok
	f.Steps = []skillStep{{Title: "x"}}
	if err := f.validate(); err != nil || f.Steps[0].Gate != "auto" {
		t.Fatalf("空门控应规范为 auto: %v %+v", err, f.Steps)
	}
}

func TestSanitizeSkillNote(t *testing.T) {
	in := "导出前先在 /mnt/workspace/reports/张三/a.xlsx 核对，token=sk-abcdefghijklmnopqrstuv 用完即删；2026-12-03T10:22:01Z 验证过"
	got := sanitizeSkillNote(in)
	for _, bad := range []string{"/mnt/workspace", "sk-abcdefghijklmnopqrstuv", "10:22:01"} {
		if strings.Contains(got, bad) {
			t.Fatalf("应去掉 %q: %q", bad, got)
		}
	}
	if !strings.Contains(got, "核对") {
		t.Fatalf("正文应保留: %q", got)
	}
	long := strings.Repeat("一行内容很长很长。", 10) + "\n第二行\n第三行\n第四行"
	if n := strings.Count(sanitizeSkillNote(long), "\n"); n > 2 {
		t.Fatalf("最多 3 行: %d", n+1)
	}
}

func TestMergeSkillNote(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	notes := []skillNote{{Text: "导出前先刷新报表", Verified: "2026-10"}}
	// 去重：同一条只更新验证日期
	got := mergeSkillNote(notes, "导出前先刷新报表", -1, now)
	if len(got) != 1 || got[0].Verified != "2026-12" {
		t.Fatalf("重复条目应只更新日期: %+v", got)
	}
	got = mergeSkillNote(got, "金额四舍五入到分", -1, now)
	if len(got) != 2 || got[1].Text != "金额四舍五入到分" {
		t.Fatalf("追加: %+v", got)
	}
	// 更新指定条目
	got = mergeSkillNote(got, "导出前先刷新报表并等 1 分钟", 0, now)
	if got[0].Text != "导出前先刷新报表并等 1 分钟" || len(got) != 2 {
		t.Fatalf("更新: %+v", got)
	}
	// 超过上限：合并最旧两条
	var many []skillNote
	for i := 0; i < skillNotesSoftMax; i++ {
		many = append(many, skillNote{Text: "条目" + string(rune('A'+i)), Verified: "2026-01"})
	}
	got = mergeSkillNote(many, "新经验", -1, now)
	if len(got) != skillNotesSoftMax {
		t.Fatalf("应保持 %d 条: %d", skillNotesSoftMax, len(got))
	}
	if !strings.Contains(got[0].Text, "条目A") || !strings.Contains(got[0].Text, "条目B") || got[len(got)-1].Text != "新经验" {
		t.Fatalf("应合并最旧两条: %+v", got)
	}
}

func TestAgentIndexSection(t *testing.T) {
	if agentIndexSection("我的技能", "需要时调用 load_skill(名称) 读取完整步骤再照做", nil, 50) != "" {
		t.Fatal("没有条目时不输出小节")
	}
	items := []agentIndexItem{
		{Key: "personal-abc", Name: "月度报销汇总", Desc: "每月初整理报销", Note: "我的"},
		{Key: "contract-review", Name: "合同审核", Desc: "审核合同"},
		{Key: "x", Name: "x", Desc: ""},
	}
	got := agentIndexSection("我的技能", "需要时调用 load_skill(名称) 读取完整步骤再照做", items, 2)
	want := "\n【我的技能】（共 3 项；只列名称和一句描述，需要时调用 load_skill(名称) 读取完整步骤再照做）\n" +
		"- personal-abc：月度报销汇总 —— 每月初整理报销（我的）\n" +
		"- contract-review：合同审核 —— 审核合同\n" +
		"- …另有 1 项未列出\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestSkillLoadedText(t *testing.T) {
	def := &SkillDefinition{
		Name: "personal-abc", Title: "月度报销汇总", Version: 2, Personal: true, When: "每月初",
		Prompt:  "先核对金额",
		Steps:   []skillStep{{Title: "导出", Gate: "auto"}, {Title: "核对", Gate: "checkpoint"}, {Title: "发邮件给财务", Gate: "confirm"}},
		Inputs:  []skillInput{{Name: "月份", Description: "如 2026-11", Required: true}},
		Outputs: []skillOutput{{Kind: "file", Description: "汇总表"}},
		Notes:   []skillNote{{Text: "导出前先刷新", Verified: "2026-11"}},
		Files:   []skillFile{{Name: "sum.py", Content: "print(1)"}},
	}
	text := skillLoadedText(def)
	for _, want := range []string{
		"员工本人保存的技能「月度报销汇总」", "先核对金额", "1. 导出", "2. 核对【留存检查点", "3. 发邮件给财务【需人工确认",
		"platform_skill_step_confirm", "月份（必填）", "如 2026-11", "文件：汇总表", "导出前先刷新（已验证：2026-11）",
		"save_skill_note", "sum.py", "print(1)", "present_form",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("全文缺少 %q:\n%s", want, text)
		}
	}
	team := &SkillDefinition{Name: "contract-review", Title: "合同审核", Version: 1, Prompt: "审核"}
	tt := skillLoadedText(team)
	if !strings.Contains(tt, "外部资料（Skill：contract-review v1") || strings.Contains(tt, "save_skill_note") {
		t.Fatalf("团队技能文案: %s", tt)
	}
	// 附件总量上限
	big := &SkillDefinition{Name: "p", Title: "p", Personal: true, Prompt: "x",
		Files: []skillFile{{Name: "a", Content: strings.Repeat("a", 40000)}, {Name: "b", Content: strings.Repeat("b", 40000)}}}
	if bt := skillLoadedText(big); len(bt) > skillLoadedFilesMax+4000 || !strings.Contains(bt, "附件过长") {
		t.Fatalf("附件应截断: %d", len(bt))
	}
}

func TestParseSkillDraftReply(t *testing.T) {
	reply := "好的，草稿如下：\n```json\n{\"title\":\"月度报销汇总\",\"description\":\"整理报销\",\"when\":\"每月初\",\"instructions\":\"注意金额\"," +
		"\"steps\":[{\"title\":\"导出报销单\",\"gate\":\"auto\"},{\"title\":\"删除临时文件\",\"gate\":\"auto\"},{\"title\":\"把汇总表发送给财务\"}]," +
		"\"inputs\":[{\"name\":\"月份\",\"required\":true}],\"outputs\":[{\"kind\":\"file\",\"description\":\"汇总表\"}]," +
		"\"files\":[{\"name\":\"sum.py\",\"content\":\"print(1)\"},{\"name\":\"../x\",\"content\":\"bad\"}]}\n```"
	d, ok := parseSkillDraftReply(reply)
	if !ok {
		t.Fatal("应能解析")
	}
	if d.Title != "月度报销汇总" || d.When != "每月初" || len(d.Steps) != 3 || len(d.Inputs) != 1 || len(d.Outputs) != 1 {
		t.Fatalf("draft = %+v", d)
	}
	// 不可逆步骤兜底标为需人工确认
	if d.Steps[0].Gate != "auto" || d.Steps[1].Gate != "confirm" || d.Steps[2].Gate != "confirm" {
		t.Fatalf("门控 = %+v", d.Steps)
	}
	if len(d.Files) != 1 || d.Files[0].Name != "sum.py" {
		t.Fatalf("非法附件应丢弃: %+v", d.Files)
	}
	if _, ok := parseSkillDraftReply("抱歉，我做不到"); ok {
		t.Fatal("非 JSON 应失败")
	}
}

func TestBasicSkillDraft(t *testing.T) {
	tr := skillTranscript{
		Titles:   []string{"整理上月报销"},
		Requests: []string{"帮我把上月报销整理成表", "再发给财务"},
		Commands: []string{"python3 sum.py --month 2026-11", "rm -f tmp.csv"},
	}
	d := basicSkillDraft(tr)
	if d.Title != "整理上月报销" || d.Generated != "basic" || !strings.Contains(d.When, "整理上月报销") {
		t.Fatalf("draft = %+v", d)
	}
	if len(d.Steps) != 2 || d.Steps[1].Gate != "confirm" {
		t.Fatalf("员工请求应成为步骤，发送类标为需确认: %+v", d.Steps)
	}
	if len(d.Files) != 1 || d.Files[0].Name != "steps.sh" || !strings.Contains(d.Files[0].Content, "python3 sum.py") {
		t.Fatalf("命令应合成 steps.sh: %+v", d.Files)
	}
}

func TestSystemPromptSkillIndexUnifiedFormat(t *testing.T) {
	task := &Task{Goal: "整理报销"}
	sk := &agentSkillRuntime{UnloadedIndex: []SkillIndex{
		{Name: "personal-abc", Title: "月度报销汇总", When: "每月初整理报销", Personal: true},
		{Name: "trial-one", Title: "试用技能", When: "试试", Personal: true, Trial: true},
		{Name: "contract-review", Title: "合同审核", When: "审核合同"},
	}}
	sys := buildAgentSystemPrompt(task, sk, false, false)
	want := agentIndexSection("我的技能", "需要时先调用 load_skill(名称) 读取完整步骤再照做", []agentIndexItem{
		{Key: "personal-abc", Name: "月度报销汇总", Desc: "每月初整理报销", Note: "我的"},
		{Key: "trial-one", Name: "试用技能", Desc: "试试", Note: "我的，试用中"},
		{Key: "contract-review", Name: "合同审核", Desc: "审核合同", Note: "团队"},
	}, MaxSkillIndex)
	if !strings.Contains(sys, want) {
		t.Fatalf("系统提示应包含统一格式的技能索引:\n%s", sys)
	}
	if strings.Contains(sys, "可加载的 Skill 索引") {
		t.Fatal("旧格式应移除")
	}
}

func TestSkillExternalMessagesUseLoadedText(t *testing.T) {
	def := &SkillDefinition{Name: "personal-abc", Title: "月度报销汇总", Version: 1, Personal: true, Prompt: "先核对",
		Steps: []skillStep{{Title: "发邮件", Gate: "confirm"}}}
	msgs := agentSkillExternalMessages(&agentSkillRuntime{LoadedOrder: []string{"personal-abc"}, LoadedDefs: map[string]*SkillDefinition{"personal-abc": def}})
	if len(msgs) != 1 || msgs[0].Role != AgentRoleExternal || msgs[0].Content[0].Text != skillLoadedText(def) {
		t.Fatalf("已加载技能的外部资料消息应为技能全文: %+v", msgs)
	}
	// 只有步骤、没有 prompt 的技能也要提供
	def.Prompt = ""
	if msgs := agentSkillExternalMessages(&agentSkillRuntime{LoadedOrder: []string{"personal-abc"}, LoadedDefs: map[string]*SkillDefinition{"personal-abc": def}}); len(msgs) != 1 {
		t.Fatal("无 prompt 但有步骤时也应提供")
	}
}

// U10（ADR-365）：交付报告 / 提交文件给员工这类非不可逆步骤不标需要确认（模型标了也降为自动）；
// 转账、删除、对外发送仍然要确认；有默认值的输入不是必填。
func TestParseSkillDraftReplyGatesAndDefaults(t *testing.T) {
	reply := `{"title":"质数统计报告","instructions":"x","steps":[` +
		`{"title":"计算质数","gate":"auto"},` +
		`{"title":"生成 Markdown 报告","detail":"写到交付区","gate":"checkpoint"},` +
		`{"title":"交付报告","detail":"把报告文件提交给员工","gate":"confirm"},` +
		`{"title":"提交文件","detail":"用 present_files 交给我","gate":"confirm"},` +
		`{"title":"把报告发给我","gate":"auto"},` +
		`{"title":"付款给供应商","gate":"auto"},` +
		`{"title":"邮件发送给客户","gate":"confirm"},` +
		`{"title":"更新合同状态","gate":"confirm"}],` +
		`"inputs":[{"name":"统计范围","required":true},` +
		`{"name":"报告文件名与输出位置","description":"默认 outputs/质数报告.md","required":true},` +
		`{"name":"分布表跨度","description":"可选，不填则按 10 一档","required":true},` +
		`{"name":"范围上限","description":"例如 100","required":true}]}`
	d, ok := parseSkillDraftReply(reply)
	if !ok {
		t.Fatal("应能解析")
	}
	want := []string{"auto", "checkpoint", "auto", "auto", "auto", "confirm", "confirm", "confirm"}
	for i, w := range want {
		if d.Steps[i].Gate != w {
			t.Errorf("步骤 %q 门控 = %s，want %s", d.Steps[i].Title, d.Steps[i].Gate, w)
		}
	}
	req := map[string]bool{"统计范围": true, "报告文件名与输出位置": false, "分布表跨度": false, "范围上限": true}
	for _, in := range d.Inputs {
		if in.Required != req[in.Name] {
			t.Errorf("输入 %q required = %v，want %v", in.Name, in.Required, req[in.Name])
		}
	}
	if !strings.Contains(skillDraftSystem, "默认值") || !strings.Contains(skillDraftSystem, "交付") {
		t.Fatal("生成提示词应说明默认值输入不必填、交付类步骤不需要确认")
	}
}
