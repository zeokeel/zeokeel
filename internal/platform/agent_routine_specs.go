package platform

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 定时任务能力（第 21.13.4 节、第 10 章，ADR-252）。
//   - list / get / create / update / delete / pause / resume：界面 + 助理（Expose.MCP 只为进入助理工具目录，Authorize 拒绝外部 MCP / API / 流程）；
//   - create / update / delete 为 Risk high、Confirm none：界面里员工亲手操作不弹确认；助理调用按第 20.4.5 节一律弹确认卡（DryRun 预览）；
//   - preview / run_now / admin_list / admin_pause：仅界面（Tier hidden）；admin_* 未在 authz 登记 = 仅 platform_admin。

const (
	routineExampleID       = "0193a5c0-0000-7000-8000-00000000fa01"
	routineExampleDeleteID = "0193a5c0-0000-7000-8000-00000000fa02"
)

const (
	routineScheduleSchema = `{"type":"object","properties":{` +
		`"kind":{"type":"string","enum":["daily","workdays","weekly","monthly","interval"],"description":"频率：每天 / 每个工作日（按平台工作日历）/ 每周几 / 每月几号 / 每隔一段时间"},` +
		`"time":{"type":"string","pattern":"^[0-9]{1,2}:[0-9]{2}$","description":"运行时间 HH:MM（interval 不需要）"},` +
		`"weekdays":{"type":"array","minItems":1,"maxItems":7,"items":{"type":"integer","minimum":1,"maximum":7},"description":"weekly：1 = 周一 … 7 = 周日"},` +
		`"monthDay":{"type":"integer","minimum":1,"maximum":31,"description":"monthly：每月几号"},` +
		`"everyMinutes":{"type":"integer","minimum":1,"maximum":1440,"description":"interval：间隔分钟数（60 的约数，或 60 的倍数且整除 1440）"}` +
		`},"required":["kind"],"additionalProperties":false}`
	// routineTriggerSchema 是触发方式（第 21.13.2 节）：缺省 / schedule 按时间；record / date / todo 为 "当发生某事时"。
	routineTriggerSchema = `{"type":"object","title":"触发方式","properties":{` +
		`"kind":{"type":"string","enum":["schedule","record","date","todo"],"description":"schedule 按时间（缺省）；record 记录新建或变化；date 日期字段到期前 N 天；todo 收到新待办"},` +
		`"app":{"type":"string","maxLength":24,"description":"record / date：应用 key；todo：只看某应用的待办（可省略）"},` +
		`"object":{"type":"string","maxLength":63,"description":"record / date：对象名"},` +
		`"events":{"type":"array","items":{"type":"string","enum":["created","updated","transitioned"]},"description":"record：新建 / 修改 / 状态流转，至少一个"},` +
		`"fields":{"type":"array","maxItems":10,"items":{"type":"string"},"description":"record：只在这些字段变化时触发（仅对 updated）"},` +
		`"filter":{"type":"object","description":"条件：与 <app>.<object>.query 的 filter 相同（第 7.2.1 节），最多 10 个条件"},` +
		`"field":{"type":"string","description":"date：日期或日期时间字段名"},` +
		`"fieldType":{"type":"string","enum":["date","datetime"]},` +
		`"daysBefore":{"type":"integer","minimum":0,"maximum":365,"description":"date：提前几天（0 = 当天）"},` +
		`"source":{"type":"string","enum":["approval","cc","external"],"description":"todo：只看某类待办（可省略）"},` +
		`"labels":{"type":"object","description":"界面用的显示名（应用、对象、字段、条件的中文描述），只用于描述"}` +
		`},"required":["kind"]}`
	routineRunSchema = `{"type":"object","properties":{"id":` + uuidType + `,"trigger":{"type":"string","enum":["schedule","manual","event"]},"subjectTitle":{"type":"string"},` +
		`"status":{"type":"string","enum":["running","waiting","blocked","done","failed","cancelled","skipped"]},"at":` + dateTime +
		`,"scheduledAt":` + dateTime + `,"taskId":` + uuidType + `,"conversationId":` + uuidType +
		`,"summary":{"type":"string"},"error":{"type":"string"},"finishedAt":` + dateTime + `},"required":["id","status","at"]}`
)

func routineViewProps() string {
	return `"id":` + uuidType + `,"user":{"type":"object","properties":{"id":` + uuidType + `,"displayName":{"type":"string"}}},` +
		`"name":{"type":"string"},"instruction":{"type":"string"},"schedule":{"type":"object"},"trigger":{"type":"object"},"perRecordDaily":{"type":"integer"},"description":{"type":"string"},` +
		`"timezone":{"type":"string"},"enabled":{"type":"boolean"},"adminPaused":{"type":"boolean"},"adminPauseReason":{"type":"string"},` +
		`"conversationId":` + uuidType + `,"nextRunAt":` + nullDateStr + `,"lastRun":` + routineRunSchema + `,` +
		`"createdAt":` + dateTime + `,"updatedAt":` + dateTime + `,"runs":{"type":"array","items":` + routineRunSchema + `}`
}

func routineViewOut() string {
	return outSchema(routineViewProps(), "id", "name", "instruction", "schedule", "description", "timezone", "enabled", "adminPaused", "nextRunAt", "createdAt", "updatedAt")
}

// routineAgentOrUI 只接受界面与 Agent 通道：助理可以替员工建定时任务（确认卡），外部 MCP / API / 流程不行。
func routineAgentOrUI(_ context.Context, p *contract.Principal, _ json.RawMessage) error {
	if p != nil && (p.Channel == contract.ChannelUI || p.Channel == contract.ChannelAgent) {
		return nil
	}
	return contract.Errorf(contract.CodeForbidden, "定时任务只能在 AI 工作台或由你的助理管理")
}

func routineUIOnly(sp contract.CapabilitySpec) contract.CapabilitySpec {
	sp.Tier = contract.TierHidden
	sp.Expose = contract.Exposure{UI: true, MCP: false}
	return sp
}

func (s *Service) agentRoutineSpecs() []contract.CapabilitySpec {
	idProp := prop("routineId", uuidType)
	exRoutineOut := `{"id":"` + routineExampleID + `","name":"每日待办汇总","instruction":"汇总我今天的待办，按紧急程度排序后发给我",` +
		`"schedule":{"kind":"workdays","time":"09:00"},"description":"每个工作日 09:00","timezone":"Asia/Shanghai","enabled":true,"adminPaused":false,` +
		`"nextRunAt":"2026-12-16T01:00:00Z","createdAt":"2026-12-15T08:00:00Z","updatedAt":"2026-12-15T08:00:00Z"}`
	// title 供确认卡的参数表显示业务字段名
	editProps := prop("name", `{"type":"string","title":"名称","minLength":1,"maxLength":60,"description":"定时任务名称，如「每日待办汇总」"}`) + "," +
		prop("instruction", `{"type":"string","title":"要做的事","minLength":1,"maxLength":2000,"description":"到点后要做的事（会作为助理任务的目标）"}`) + "," +
		prop("schedule", `{"title":"时间规则",`+strings.TrimPrefix(routineScheduleSchema, "{")) + "," +
		prop("trigger", routineTriggerSchema) + "," +
		prop("perRecordDaily", `{"type":"integer","title":"同一条记录每天最多触发","minimum":1,"maximum":10,"default":1}`) + "," +
		prop("timezone", `{"type":"string","title":"时区","maxLength":64,"description":"IANA 时区，省略时用员工时区"}`)

	list := querySpec("platform.agent.routine.list", "我的定时任务",
		"列出本人的定时任务（名称、时间规则的中文描述、下次运行时间、最近一次运行结果），并给出数量上限、最短间隔与默认时区。",
		"", outSchema(`"items":{"type":"array","items":`+routineViewOut()+`},"limits":{"type":"object","properties":{"maxPerUser":{"type":"integer"},"minIntervalMinutes":{"type":"integer"},"used":{"type":"integer"}}},"timezone":{"type":"string"}`, "items", "limits", "timezone"),
		s.routineList, ex("我的定时任务", `{}`, ""))
	list.Authorize = routineAgentOrUI

	get := querySpec("platform.agent.routine.get", "定时任务详情",
		"读取本人的一个定时任务与最近 20 次运行记录（状态、时间、结果摘要或失败原因、对应对话）。",
		idProp, routineViewOut(), s.routineGet, ex("查看定时任务", `{"routineId":"`+routineExampleID+`"}`, ""))
	get.Input = json.RawMessage(objSchema(idProp, "routineId"))
	get.Authorize = routineAgentOrUI

	preview := routineUIOnly(querySpec("platform.agent.routine.preview", "预览定时任务时间",
		"按时间规则给出中文描述与接下来 3 次运行时间（用于新建 / 编辑表单）。",
		prop("schedule", routineScheduleSchema)+","+prop("timezone", `{"type":"string","maxLength":64}`),
		outSchema(`"description":{"type":"string"},"cron":{"type":"string"},"timezone":{"type":"string"},"nextRuns":{"type":"array","items":`+dateTime+`}`, "description", "nextRuns"),
		s.routinePreview, ex("每个工作日 9 点", `{"schedule":{"kind":"workdays","time":"09:00"}}`, "")))
	preview.Input = json.RawMessage(objSchema(prop("schedule", routineScheduleSchema)+","+prop("timezone", `{"type":"string","maxLength":64}`), "schedule"))

	create := mutationSpec("platform.agent.routine.create", "新建定时任务",
		"为本人新建一个定时任务：到点后助理以你的身份执行 instruction（写操作每次都会先请你确认）。"+
			"schedule 用业务化规则：{kind:\"daily\"|\"workdays\"|\"weekly\"|\"monthly\", time:\"09:00\"}，weekly 另给 weekdays（1=周一…7=周日），monthly 另给 monthDay；"+
			"或 {kind:\"interval\", everyMinutes:30}。也可以 \"当发生某事时\" 触发：trigger={kind:\"record\", app, object, events:[\"created\"], filter?} 在记录新建或变化且满足条件时触发；"+
			"trigger={kind:\"date\", app, object, field, fieldType:\"date\", daysBefore:7} 在日期字段到期前 N 天触发（schedule 只取每天检查时间）；trigger={kind:\"todo\"} 在收到新待办时触发。"+
			"助理代为新建时会先给员工看确认卡。",
		contract.RiskHigh, false, editProps, routineViewOut(), []string{"name", "instruction"}, s.routineCreate,
		ex("每个工作日 9 点汇总待办", `{"name":"每日待办汇总","instruction":"汇总我今天的待办，按紧急程度排序后发给我","schedule":{"kind":"workdays","time":"09:00"}}`, exRoutineOut))
	create.Confirm = contract.ConfirmNone // 界面亲手操作不确认；Agent 通道按 Risk high 一律确认（ADR-252）
	create.Scopes = []string{"platform:write"}
	create.Authorize = routineAgentOrUI
	create.DryRun = s.routineDryRun("新建")

	update := mutationSpec("platform.agent.routine.update", "修改定时任务",
		"修改本人定时任务的名称、要做的事、时间规则或时区（省略的保持不变）；改时间规则后重新计算下次运行时间。",
		contract.RiskHigh, true, idProp+","+editProps, routineViewOut(), []string{"routineId"}, s.routineUpdate,
		ex("改到 8 点半", `{"routineId":"`+routineExampleID+`","schedule":{"kind":"workdays","time":"08:30"}}`, ""))
	update.Confirm = contract.ConfirmNone
	update.Scopes = []string{"platform:write"}
	update.Authorize = routineAgentOrUI
	update.DryRun = s.routineDryRun("修改")

	pause := mutationSpec("platform.agent.routine.pause", "暂停定时任务", "暂停本人的定时任务（不再按时运行，可随时恢复）。",
		contract.RiskLow, false, idProp, routineViewOut(), []string{"routineId"}, s.routineSetEnabled(false),
		ex("暂停", `{"routineId":"`+routineExampleID+`"}`, ""))
	pause.Scopes = []string{"platform:write"}
	pause.Authorize = routineAgentOrUI

	resume := mutationSpec("platform.agent.routine.resume", "恢复定时任务", "恢复本人已暂停的定时任务；管理员暂停的定时任务不能自行恢复（conflict）。",
		contract.RiskLow, false, idProp, routineViewOut(), []string{"routineId"}, s.routineSetEnabled(true),
		ex("恢复", `{"routineId":"`+routineExampleID+`"}`, ""))
	resume.Scopes = []string{"platform:write"}
	resume.Authorize = routineAgentOrUI

	runNow := routineUIOnly(mutationSpec("platform.agent.routine.run_now", "立即运行定时任务",
		"马上运行一次本人的定时任务（不影响按时运行）；上一次运行还没结束时返回 conflict。日期触发的定时任务为 \"立即检查一次\"（返回 checked、fired）；记录 / 待办触发的不能手动运行（conflict）。",
		contract.RiskMedium, false, idProp, outSchema(`"runId":`+uuidType+`,"taskId":`+uuidType+`,"conversationId":`+uuidType+`,"checked":{"type":"boolean"},"fired":{"type":"integer"}`),
		[]string{"routineId"}, s.routineRunNow, ex("立即运行", `{"routineId":"`+routineExampleID+`"}`, "")))
	runNow.Scopes = []string{"platform:write"}

	adminList := routineUIOnly(querySpec("platform.agent.routine.admin_list", "全员定时任务概况",
		"平台管理员查看全员的定时任务（员工、名称、时间规则、状态、下次运行、最近一次结果）与近 7 天运行概况；可按员工与状态筛选。",
		prop("userId", uuidType)+","+prop("status", `{"type":"string","enum":["active","paused","admin_paused"]}`)+","+
			prop("limit", `{"type":"integer","minimum":1,"maximum":100,"default":50}`)+","+prop("cursor", `{"type":"string","maxLength":20}`),
		outSchema(`"items":{"type":"array","items":`+routineViewOut()+`},"nextCursor":{"type":"string"},"summary":{"type":"object","properties":{"total":{"type":"integer"},"active":{"type":"integer"},"paused":{"type":"integer"},"adminPaused":{"type":"integer"},"runs7d":{"type":"integer"},"failed7d":{"type":"integer"}}}`, "items", "summary"),
		s.routineAdminList, ex("全员定时任务", `{}`, ""), ex("已被暂停的", `{"status":"admin_paused"}`, "")))

	adminPause := routineUIOnly(mutationSpec("platform.agent.routine.admin_pause", "暂停 / 恢复员工的定时任务",
		"平台管理员暂停或恢复某位员工的定时任务（例如调用量异常）；暂停后员工不能自行恢复。写审计并给员工发站内通知。",
		contract.RiskMedium, false, idProp+","+prop("paused", `{"type":"boolean"}`)+","+prop("reason", `{"type":"string","maxLength":200}`),
		routineViewOut(), []string{"routineId", "paused"}, s.routineAdminPause,
		ex("暂停", `{"routineId":"`+routineExampleID+`","paused":true,"reason":"调用量异常"}`, ""),
		ex("恢复", `{"routineId":"`+routineExampleID+`","paused":false}`, "")))

	del := mutationSpec("platform.agent.routine.delete", "删除定时任务", "删除本人的定时任务与其运行记录；已产生的对话与任务保留。",
		contract.RiskHigh, true, idProp, outSchema(`"id":`+uuidType+`,"deleted":{"type":"boolean"}`, "id", "deleted"), []string{"routineId"}, s.routineDelete,
		ex("删除", `{"routineId":"`+routineExampleDeleteID+`"}`, ""))
	del.Confirm = contract.ConfirmNone
	del.Scopes = []string{"platform:write"}
	del.Authorize = routineAgentOrUI
	del.DryRun = s.routineDryRun("删除")

	return []contract.CapabilitySpec{list, get, preview, create, update, pause, resume, runNow, adminList, adminPause, del}
}
