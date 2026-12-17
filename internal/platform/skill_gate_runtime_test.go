package platform

import (
	"strings"
	"testing"
)

// fix5 N2（ADR-372）：已保存的旧个人技能里，"交付 / 提交文件"等不涉及不可逆或对外操作的步骤标了 confirm，
// 运行时降级：交付给员工本人 → 自动；其他不涉及不可逆、对外、改他人数据的 → 留存检查点。
// 转账、删除、对外发送、修改数据仍需人工确认；团队技能（管理员维护）不变。
func TestSkillEffectiveGate(t *testing.T) {
	cases := []struct {
		title, detail, want string
	}{
		{"交付报告", "用 present_files 把报告提交到交付区", "auto"},
		{"提交文件", "把生成的 Word 文件交给员工", "auto"},
		{"汇总统计结果", "整理成表格", "checkpoint"},
		{"把报告发邮件给客户", "", "confirm"},
		{"删除过期的草稿", "", "confirm"},
		{"给供应商付款", "", "confirm"},
		{"修改客户等级", "改为 VIP", "confirm"},
		{"把结果推送到群里", "", "confirm"},
	}
	for _, c := range cases {
		if got := skillEffectiveGate(skillStep{Title: c.title, Detail: c.detail, Gate: "confirm"}); got != c.want {
			t.Errorf("%s / %s：想要 %s，得到 %s", c.title, c.detail, c.want, got)
		}
	}
	// 不是 confirm 的不动
	for _, g := range []string{"auto", "checkpoint"} {
		if got := skillEffectiveGate(skillStep{Title: "删除过期的草稿", Gate: g}); got != g {
			t.Errorf("%s 不应被改动: %s", g, got)
		}
	}
}

func TestSkillLoadedTextDowngradesStaleConfirm(t *testing.T) {
	steps := []skillStep{
		{Title: "统计质数", Gate: "auto"},
		{Title: "交付报告", Detail: "用 present_files 提交", Gate: "confirm"},
		{Title: "把报告发给财务邮箱", Gate: "confirm"},
	}
	def := &SkillDefinition{Name: "personal-1", Title: "质数报告", Version: 1, Personal: true, Steps: steps}
	text := skillLoadedText(def)
	if strings.Contains(text, "step=2") {
		t.Fatalf("交付步骤不应再要求确认:\n%s", text)
	}
	if !strings.Contains(text, "step=3") {
		t.Fatalf("对外发送仍需确认:\n%s", text)
	}
	team := &SkillDefinition{Name: "team", Title: "团队", Version: 1, Steps: steps}
	if tt := skillLoadedText(team); !strings.Contains(tt, "step=2") {
		t.Fatalf("团队技能按管理员设置不变:\n%s", tt)
	}
}

// fix8 N2：步骤说明里的条件句（"若员工要求对外发送，需单独确认后再发送""如需发送给客户请先确认"）
// 只是说明"真要对外发送时另行确认"，不是这一步本身的动作；判定前先去掉。真正要对外发送的步骤仍判确认。
func TestSkillEffectiveGateIgnoresConditionalNote(t *testing.T) {
	cases := []struct {
		title, detail, want string
	}{
		// 复验 2 原文（fix2 草稿习惯加的这句话）
		{"交付报告并给出结论摘要", "用 present_files 把报告提交到交付区，并给出结论摘要。若员工要求同时对外发送报告，需单独确认后再发送。", "auto"},
		{"交付报告并给出结论摘要", "若员工要求同时对外发送报告，需单独确认后再发送", "auto"},
		{"交付报告", "如需发送给客户请先确认", "auto"},
		{"汇总统计结果", "整理成表格；如果要推送到群里，请先确认", "checkpoint"},
		{"交付报告", "如员工要求发邮件给财务，另行确认后再发送", "auto"},
		// 真正要对外发送 / 不可逆的步骤仍需确认
		{"把报告邮件发送给客户", "", "confirm"},
		{"把报告邮件发送给客户", "如需修改请先确认", "confirm"},
		{"核对报告", "如果数据无误，确认后再发送给客户", "confirm"},
		{"整理付款清单", "如果金额大于 1 万，则转账前先确认", "confirm"},
		{"交付报告", "把报告提交到交付区，同时发送给客户", "confirm"},
	}
	for _, c := range cases {
		if got := skillEffectiveGate(skillStep{Title: c.title, Detail: c.detail, Gate: "confirm"}); got != c.want {
			t.Errorf("%s / %s：想要 %s，得到 %s", c.title, c.detail, c.want, got)
		}
	}
}

// 生成草稿时的兜底标记用同一规则：条件说明不会把交付步骤标成确认。
func TestMarkIrreversibleStepsIgnoresConditionalNote(t *testing.T) {
	out := markIrreversibleSteps([]skillStep{
		{Title: "交付报告", Detail: "若员工要求同时对外发送报告，需单独确认后再发送", Gate: "confirm"},
		{Title: "把报告邮件发送给客户", Gate: "auto"},
	})
	if out[0].Gate != "auto" {
		t.Fatalf("交付步骤应为 auto，得到 %s", out[0].Gate)
	}
	if out[1].Gate != "confirm" {
		t.Fatalf("对外发送应为 confirm，得到 %s", out[1].Gate)
	}
}
