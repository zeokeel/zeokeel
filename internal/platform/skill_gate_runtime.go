package platform

import (
	"regexp"
	"strings"
)

// 个人技能步骤门的运行时降级（ADR-372，fix5 N2）。
//
// fix2（ADR-365）只在生成草稿时把"交付报告 / 提交文件"这类步骤降为自动，已经保存的旧技能不受影响，
// 走查里加载旧技能后交付这一步仍弹确认卡。这里在加载技能、生成步骤说明时按步骤内容重新判定（不改存储的技能）：
//   - 涉及不可逆或对外操作（转账付款、删除、对外发送 / 发布）或修改数据（修改、更新、审批、导入、分配……）→ 保持确认；
//   - 只是把结果交给员工本人（交付、提交文件、放到交付区、发给我）→ 自动；
//   - 其余（整理、汇总、生成文件等只影响员工自己工作区的步骤）→ 留存检查点（做完先向员工汇报，不弹确认卡）。
// 只用于员工本人的个人技能；团队技能由管理员维护，按其设置执行。选运行时而不是迁移：不改员工保存的内容，
// 判定规则以后调整也不必再写迁移；员工在编辑页看到的仍是原设置。

// skillMutationRe 识别修改数据类的步骤（修改他人或业务数据，需要员工确认）。
var skillMutationRe = regexp.MustCompile(`修改|更新|变更|编辑|改为|改成|调整|审批|批准|驳回|录入|导入|覆盖|停用|禁用|授权|分配|转交|指派|撤销|取消|(?i)\bupdate\b|\bedit\b|\bapprove\b`)

// skillEffectiveGate 返回步骤运行时的门控（只降级 confirm，不升级其他门控）。
func skillEffectiveGate(st skillStep) string {
	if st.Gate != "confirm" {
		return st.Gate
	}
	text := skillGateText(st)
	rest := skillDeliveryRe.ReplaceAllString(text, " ")
	if skillIrreversibleRe.MatchString(rest) || skillMutationRe.MatchString(rest) {
		return "confirm"
	}
	if skillDeliveryRe.MatchString(text) {
		return "auto"
	}
	return "checkpoint"
}

// skillCondMarkerRe 识别条件说明的开头（若 / 如果 / 如需 / 如员工要求……），只认句首或逗号、顿号、空格之后。
var skillCondMarkerRe = regexp.MustCompile(`(?:^|[，,、\s])(若|如果|假如|倘若|要是|万一|如需|如要|如有|如(?:员工|用户|客户|对方|领导))`)

// skillCondEndRe 标出条件部分的结束：逗号，或"请 / 需 / 须 / 则 / 就"开头的结果部分。
var skillCondEndRe = regexp.MustCompile(`[，,]|请|需|须|则|就`)

// skillSentenceSplitRe 按句末标点和换行切句（保留标点，方便还原）。
var skillSentenceSplitRe = regexp.MustCompile(`[^。；;！!？?\n]*[。；;！!？?\n]?`)

// skillGateText 返回用于判定门控的步骤文字：去掉"真要对外发送 / 修改时另行确认"这类条件说明（fix8 N2）。
// 例如"若员工要求同时对外发送报告，需单独确认后再发送""如需发送给客户请先确认"：说的是假设情况下另行确认，
// 不是这一步本身的动作。只有条件部分本身提到不可逆、对外或修改操作，且这一句要求确认时才去掉，
// 从条件开头到句末；"如果数据无误，确认后再发送给客户""如果金额大于 1 万，则转账前先确认"这类条件与动作无关的句子保留。
func skillGateText(st skillStep) string {
	return stripSkillConditionalNotes(st.Title) + " " + stripSkillConditionalNotes(st.Detail)
}

func stripSkillConditionalNotes(text string) string {
	if text == "" {
		return text
	}
	var b strings.Builder
	for _, sent := range skillSentenceSplitRe.FindAllString(text, -1) {
		b.WriteString(stripSkillConditionalSentence(sent))
	}
	return b.String()
}

func stripSkillConditionalSentence(sent string) string {
	if !strings.Contains(sent, "确认") {
		return sent
	}
	for _, loc := range skillCondMarkerRe.FindAllStringSubmatchIndex(sent, -1) {
		start, condStart := loc[0], loc[3]
		cond := sent[condStart:]
		if end := skillCondEndRe.FindStringIndex(cond); end != nil {
			cond = cond[:end[0]]
		}
		if !skillIrreversibleRe.MatchString(cond) && !skillMutationRe.MatchString(cond) {
			continue
		}
		if !strings.Contains(sent[condStart:], "确认") {
			continue
		}
		return sent[:start] + " "
	}
	return sent
}
