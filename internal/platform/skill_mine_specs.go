package platform

import (
	"github.com/zeokeel/zeokeel/internal/contract"
)

// 我的技能能力清单（第 10 章能力表、第 21.3.9 节，ADR-335～338）。

const (
	skillMineExID       = "0193a5c0-0000-7000-8000-00000000e101" // 示例：本人的个人技能（已申请分享）
	skillMineExDeleteID = "0193a5c0-0000-7000-8000-00000000e102" // 示例：可删除的个人技能
	skillMineExShareID  = "0193a5c0-0000-7000-8000-00000000e103" // 示例：待提升的个人技能
)

const (
	skillStepSchema   = `{"type":"object","properties":{"title":{"type":"string","minLength":1,"maxLength":200},"detail":{"type":"string","maxLength":2000},"gate":{"type":"string","enum":["auto","checkpoint","confirm"],"description":"auto=自动；checkpoint=留存检查点；confirm=需人工确认"}},"required":["title"],"additionalProperties":false}`
	skillInputSchema  = `{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":60},"description":{"type":"string","maxLength":300},"required":{"type":"boolean"}},"required":["name"],"additionalProperties":false}`
	skillOutputSchema = `{"type":"object","properties":{"kind":{"type":"string","enum":["file","record","message"]},"description":{"type":"string","minLength":1,"maxLength":300}},"required":["kind","description"],"additionalProperties":false}`
	skillFileSchema   = `{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":120},"content":{"type":"string","maxLength":65536}},"required":["name","content"],"additionalProperties":false}`
	skillNoteSchema   = `{"type":"object","properties":{"text":{"type":"string","minLength":1,"maxLength":300},"verified":{"type":"string","description":"已验证年月 YYYY-MM"}},"required":["text"],"additionalProperties":false}`
	skillStatusSchema = `{"type":"string","enum":["enabled","trial","disabled"],"description":"enabled=启用；trial=试用中；disabled=已停用"}`
)

func skillMineItemProps() string {
	return prop("id", uuidType) + "," + prop("name", `{"type":"string","description":"技能标识（引用技能用，界面不显示）"}`) + "," + prop("title", `{"type":"string"}`) + "," + prop("description", `{"type":"string"}`) + "," +
		prop("when", `{"type":"string"}`) + "," + prop("source", `{"type":"string","enum":["mine","team"]}`) + "," +
		prop("scopeLevel", `{"type":"string"}`) + "," + prop("ownerDeptId", `{"type":["string","null"]}`) + "," +
		prop("status", skillStatusSchema) + "," + prop("shareRequested", `{"type":"boolean"}`) + "," +
		prop("fileCount", `{"type":"integer"}`) + "," + prop("noteCount", `{"type":"integer"}`) + "," + prop("stepCount", `{"type":"integer"}`) + "," +
		prop("lastSuccessAt", nullDateStr) + "," + prop("stale", `{"type":"boolean","description":"超过 90 天没有成功使用"}`) + "," +
		prop("createdAt", dateTime) + "," + prop("updatedAt", dateTime)
}

var skillMineItemRequired = []string{"id", "name", "title", "when", "source", "status", "shareRequested", "stale", "updatedAt"}

func skillMineDetailSchema() string {
	return outSchema(skillMineItemProps()+","+prop("instructions", `{"type":"string"}`)+","+
		prop("steps", `{"type":"array","items":`+skillStepSchema+`}`)+","+prop("inputs", `{"type":"array","items":`+skillInputSchema+`}`)+","+
		prop("outputs", `{"type":"array","items":`+skillOutputSchema+`}`)+","+prop("files", `{"type":"array","items":`+skillFileSchema+`}`)+","+
		prop("notes", `{"type":"array","items":`+skillNoteSchema+`}`)+","+prop("capabilities", `{"type":"array","items":{"type":"string"}}`)+","+
		prop("sourceConversationIds", `{"type":"array","items":{"type":"string"}}`)+","+prop("sourceTaskIds", `{"type":"array","items":{"type":"string"}}`),
		append(append([]string{}, skillMineItemRequired...), "steps", "inputs", "outputs", "files", "notes")...)
}

func skillFormProps() string {
	return prop("title", `{"type":"string","minLength":1,"maxLength":60}`) + "," + prop("description", `{"type":"string","maxLength":200}`) + "," +
		prop("when", `{"type":"string","minLength":1,"maxLength":300}`) + "," + prop("instructions", `{"type":"string","maxLength":20000}`) + "," +
		prop("steps", `{"type":"array","maxItems":30,"items":`+skillStepSchema+`}`) + "," + prop("inputs", `{"type":"array","maxItems":20,"items":`+skillInputSchema+`}`) + "," +
		prop("outputs", `{"type":"array","maxItems":20,"items":`+skillOutputSchema+`}`) + "," + prop("files", `{"type":"array","maxItems":10,"items":`+skillFileSchema+`}`) + "," +
		prop("notes", `{"type":"array","maxItems":20,"items":`+skillNoteSchema+`}`)
}

func (s *Service) skillMineSpecs() []contract.CapabilitySpec {
	itemSchema := outSchema(skillMineItemProps(), skillMineItemRequired...)
	detail := skillMineDetailSchema()

	list := querySpec("platform.skill.mine.list", "我的技能",
		"列出本人可用的全部技能：自己创建的个人技能（含停用）与团队分发给本人的技能，标明来源、对本人的状态、最近一次成功使用与是否久未使用。",
		"", outSchema(`"items":{"type":"array","items":`+itemSchema+`},"mineCount":{"type":"integer"},"mineLimit":{"type":"integer"}`, "items", "mineCount", "mineLimit"),
		s.skillMineList, ex("我的技能", `{}`, ""))
	uiOnly(&list)

	get := querySpec("platform.skill.mine.get", "技能详情",
		"读取本人可用的一个技能：个人技能返回全部内容（步骤指引、步骤与门控、输入、产出、附件、经验笔记）；团队技能返回业务说明与会用到的能力。",
		prop("id", uuidType), detail, s.skillMineGet, ex("读取个人技能", `{"id":"`+skillMineExID+`"}`, ""))
	uiOnly(&get)

	save := mutationSpec("platform.skill.mine.save", "保存我的技能",
		"新建（不带 id）或修改（带 id）本人的个人技能。平台把表单生成为与平台技能同构的定义；只对本人可见可用。每人最多 100 个。",
		contract.RiskLow, false, prop("id", uuidType)+","+skillFormProps()+","+prop("status", skillStatusSchema)+","+
			prop("sourceConversationIds", `{"type":"array","maxItems":5,"items":{"type":"string","format":"uuid"}}`)+","+
			prop("sourceTaskIds", `{"type":"array","maxItems":10,"items":{"type":"string","format":"uuid"}}`),
		detail, []string{"title", "when"}, s.skillMineSave,
		ex("新建月度报销汇总", `{"title":"月度报销汇总","when":"每月初整理上月报销","steps":[{"title":"导出上月报销单","gate":"auto"},{"title":"把汇总表发给财务","gate":"confirm"}],"outputs":[{"kind":"file","description":"汇总表"}]}`, ""),
		ex("修改个人技能", `{"id":"`+skillMineExID+`","title":"周报整理","when":"每周五写周报","instructions":"先汇总本周完成的事项"}`, ""))
	uiOnly(&save)
	save.Scopes = []string{"platform:write"}

	setStatus := mutationSpec("platform.skill.mine.set_status", "启用或停用技能",
		"个人技能：设为启用 / 试用中 / 已停用；团队分发的技能：只对本人启用或停用（不影响他人）。",
		contract.RiskLow, false, prop("id", uuidType)+","+prop("status", skillStatusSchema), detail, []string{"id", "status"}, s.skillMineSetStatus,
		ex("设为试用中", `{"id":"`+skillMineExID+`","status":"trial"}`, ""))
	uiOnly(&setStatus)
	setStatus.Scopes = []string{"platform:write"}

	del := mutationSpec("platform.skill.mine.delete", "删除我的技能",
		"删除本人的一个个人技能；团队分发的技能不能删除，可以停用。",
		contract.RiskLow, true, prop("id", uuidType), outSchema(`"id":`+uuidType+`,"deleted":{"type":"boolean"}`, "id", "deleted"),
		[]string{"id"}, s.skillMineDelete, ex("删除", `{"id":"`+skillMineExDeleteID+`"}`, `{"id":"`+skillMineExDeleteID+`","deleted":true}`))
	uiOnly(&del)
	del.Scopes = []string{"platform:write"}

	share := mutationSpec("platform.skill.mine.share", "申请分享给团队",
		"把本人的个人技能申请分享给团队（cancel=true 撤回申请）；管理员可把它提升为组织技能后分发。",
		contract.RiskLow, false, prop("id", uuidType)+","+prop("cancel", `{"type":"boolean"}`), detail, []string{"id"}, s.skillMineShare,
		ex("申请分享", `{"id":"`+skillMineExID+`"}`, ""))
	uiOnly(&share)
	share.Scopes = []string{"platform:write"}

	draft := querySpec("platform.skill.mine.draft", "从对话生成技能草稿",
		"汇总本人选中的 1–5 个对话（或 1–10 个任务）的请求、回答与执行过的步骤，由 AI 提炼出技能草稿（名称、何时使用、步骤与门控、输入输出、可复用脚本）；不保存，员工确认后再保存。模型不可用时返回基础草稿。",
		prop("conversationIds", `{"type":"array","maxItems":5,"items":{"type":"string","format":"uuid"}}`)+","+
			prop("taskIds", `{"type":"array","maxItems":10,"items":{"type":"string","format":"uuid"}}`),
		outSchema(skillFormProps()+","+prop("generated", `{"type":"string","enum":["model","basic"]}`)+","+
			prop("sourceConversationIds", `{"type":"array","items":{"type":"string"}}`)+","+prop("sourceTaskIds", `{"type":"array","items":{"type":"string"}}`),
			"title", "when", "steps", "generated"),
		s.skillMineDraft, ex("从示例会话生成", `{"conversationIds":["`+agentTaskExampleConversation+`"]}`, ""))
	uiOnly(&draft)

	overview := querySpec("platform.skill.personal.overview", "员工个人技能概况",
		"平台管理员查看员工个人技能的总数、人数与分享申请（不查看未申请分享的个人技能内容）。",
		"", outSchema(`"total":{"type":"integer"},"owners":{"type":"integer"},"shareRequests":{"type":"array","items":{"type":"object","properties":{`+
			prop("id", uuidType)+","+prop("title", `{"type":"string"}`)+","+prop("when", `{"type":"string"}`)+","+prop("ownerId", uuidType)+","+
			prop("ownerName", `{"type":"string"}`)+","+prop("requestedAt", dateTime)+`}}}`, "total", "owners", "shareRequests"),
		s.skillPersonalOverview, ex("概况", `{}`, ""))
	uiOnly(&overview)

	promote := mutationSpec("platform.skill.promote", "提升为组织技能",
		"把员工申请分享的个人技能复制为组织级技能（停用、无分发，附件与经验笔记一并复制），清除申请标记；之后按既有流程编辑、启用与分发。员工原有的个人技能保持不变。",
		contract.RiskMedium, false, prop("id", uuidType)+","+prop("name", `{"type":"string","minLength":1,"maxLength":64,"description":"组织技能的内部名：小写字母、数字、- 与 _，以字母开头"}`),
		getSkillOutSchema(), []string{"id", "name"}, s.skillPromote,
		ex("提升", `{"id":"`+skillMineExShareID+`","name":"example-promoted"}`, ""))
	uiOnly(&promote)
	promote.Confirm = contract.ConfirmNone

	confirm := mutationSpec("platform.skill.step.confirm", "确认技能中的关键步骤",
		"执行技能里标为“需人工确认”的步骤之前调用：员工在确认卡上同意后才返回 confirmed=true，再执行该步骤；被拒绝则不要执行该步骤。",
		contract.RiskMedium, false, prop("skill", `{"type":"string","maxLength":100,"description":"技能标识"}`)+","+
			prop("step", `{"type":"integer","minimum":1,"maximum":30,"description":"第几步"}`)+","+
			prop("summary", `{"type":"string","minLength":1,"maxLength":500,"description":"用业务语言说明将要做什么（员工在确认卡上看到）"}`),
		outSchema(prop("confirmed", `{"type":"boolean"}`)+","+prop("skill", `{"type":"string"}`)+","+prop("step", `{"type":"integer"}`)+","+prop("summary", `{"type":"string"}`), "confirmed"),
		[]string{"step", "summary"}, s.skillStepConfirm,
		ex("确认发邮件", `{"skill":"personal-0123456789ab","step":3,"summary":"把 11 月报销汇总表发邮件给财务"}`, `{"confirmed":true,"skill":"personal-0123456789ab","step":3,"summary":"把 11 月报销汇总表发邮件给财务"}`))
	confirm.Confirm = contract.ConfirmHuman // 永远本人确认（P4）；不适用“总是允许”
	return []contract.CapabilitySpec{list, get, save, setStatus, del, share, draft, overview, promote, confirm}
}

// getSkillOutSchema 复用 platform.skill.get 的输出 schema。
func getSkillOutSchema() string {
	for _, sp := range (&Service{}).skillSpecs() {
		if sp.ID == "platform.skill.get" {
			return string(sp.Output)
		}
	}
	return `{"type":"object"}`
}
