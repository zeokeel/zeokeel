package platform

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 平台业务角色（第 8.3 节；不是 PG 角色）。
const (
	RolePlatformAdmin = "platform_admin"
	RoleAuditor       = "auditor"
	// RoleAppCreator 是应用构建者（v2，第 8.3 节、ADR-023）：可新建应用并成为其应用 admin，可丢弃自己的构建中应用。
	RoleAppCreator = "app_creator"
	// RoleOrgAdmin 是分级管理员（ADR-096）：绑定带管理范围（部门子树），只能维护范围内的人员、部门、用户组与分级管理员。
	RoleOrgAdmin = "org_admin"
)

// Requirement 是第 8.11 节中平台能力的授权要求（registry 第 ⑤ 步）。
type Requirement int

const (
	// RequirePlatformAdmin：仅 platform_admin（未列出的平台能力的默认值，默认拒绝）。
	RequirePlatformAdmin Requirement = iota
	// RequireLoggedIn：任何 active 用户（含服务账号）；"本人" 的数据范围由 handler 判定。
	RequireLoggedIn
	// RequireAdminOrAuditor：platform_admin 或 auditor。
	RequireAdminOrAuditor
	// RequireAdminOrAppDeveloper：platform_admin 或任一应用的负责人 / 开发者（platform.app.import，按参数再判定，ADR-227）。
	RequireAdminOrAppDeveloper
	// RequireAdminOrSystem：platform_admin 或 system 用户。
	RequireAdminOrSystem
	// RequireLoggedInNotSystem：任何 active 用户，system 用户除外（platform.ext.*，第 8.11 节）。
	RequireLoggedInNotSystem
	// RequireAdminOrCreator：platform_admin 或 app_creator（platform.app.create，v2）。
	RequireAdminOrCreator
	// RequireAdminOrCreatorOrAppDeveloper：platform_admin、app_creator 或任一应用的负责人 / 开发者（platform.position.list，ADR-229）。
	RequireAdminOrCreatorOrAppDeveloper
	// RequireAdminOrOrgAdmin：platform_admin 或 org_admin（ADR-096）；org_admin 的管理范围由 handler 判定（adminScope）。
	RequireAdminOrOrgAdmin
	// RequireAdminOrAuditorOrOrgAdmin：platform_admin、auditor 或 org_admin（platform.audit.query；org_admin 只看范围内用户）。
	RequireAdminOrAuditorOrOrgAdmin
	// RequireAdminOrAppManagerOrOrgAdmin：platform_admin、任一应用的负责人 / 业务管理员或 org_admin（platform.group.list / get，ADR-229）。
	RequireAdminOrAppManagerOrOrgAdmin
)

func (r Requirement) String() string {
	switch r {
	case RequirePlatformAdmin:
		return "platform_admin"
	case RequireLoggedIn:
		return "logged_in"
	case RequireAdminOrAuditor:
		return "platform_admin|auditor"
	case RequireAdminOrAppDeveloper:
		return "platform_admin|app_developer"
	case RequireAdminOrSystem:
		return "platform_admin|system"
	case RequireLoggedInNotSystem:
		return "logged_in_not_system"
	case RequireAdminOrCreator:
		return "platform_admin|app_creator"
	case RequireAdminOrCreatorOrAppDeveloper:
		return "platform_admin|app_creator|app_developer"
	case RequireAdminOrOrgAdmin:
		return "platform_admin|org_admin"
	case RequireAdminOrAuditorOrOrgAdmin:
		return "platform_admin|auditor|org_admin"
	case RequireAdminOrAppManagerOrOrgAdmin:
		return "platform_admin|app_manager|org_admin"
	}
	return "unknown"
}

// requirements 是第 8.11 节平台能力表中不是 "仅 platform_admin" 的条目（精确 ID）。
// bounded: 只读常量表，初始化后不再写入。
var requirements = map[string]Requirement{
	"platform.user.me":          RequireLoggedIn,
	"platform.runtime.mine":     RequireLoggedIn, // 本人运行环境与工作区用量（ADR-188）；handler 只读本人
	"platform.user.lookup":      RequireLoggedIn,
	"platform.org.tree":         RequireLoggedIn,
	"platform.delegate.list":    RequireLoggedIn, // 本人；他人需 platform_admin：handler 判定（ADR-075）
	"platform.delegate.set":     RequireLoggedIn,
	"platform.delegate.revoke":  RequireLoggedIn,
	"platform.delegate.apply":   RequireLoggedIn,
	"platform.token.list":       RequireLoggedIn, // 本人；userId / clientId 需 platform_admin：handler 判定（ADR-080）
	"platform.token.create":     RequireLoggedIn, // 个人访问令牌：scope 为本人有权的子集
	"platform.token.revoke":     RequireLoggedIn, // 本人的个人令牌；平台管理员任何令牌
	"platform.org.search":       RequireLoggedIn,
	"platform.group.list":       RequireAdminOrAppManagerOrOrgAdmin,  // 选角色成员（ADR-229）
	"platform.position.list":    RequireAdminOrCreatorOrAppDeveloper, // 设计审批流程时按岗位选择审批人（ADR-070、ADR-229）
	"platform.group.get":        RequireAdminOrAppManagerOrOrgAdmin,  // 应用负责人 / 业务管理员只得到组名与人数（handler 判定）
	"platform.app.list":         RequireLoggedIn,
	"platform.app.get":          RequireLoggedIn,
	"platform.app.create":       RequireAdminOrCreator,
	"platform.app.import":       RequireAdminOrAppDeveloper,
	"platform.me.permissions":   RequireLoggedIn,        // 本人的界面权限集（ADR-232）
	"platform.user.app_access":  RequireAdminOrOrgAdmin, // 某人在各应用的有效角色与来源（ADR-239）；org_admin 只限可见人员（handler 判定）
	"platform.app.discard":      RequireLoggedIn,        // 创建者本人或 platform_admin：handler 判定（第 6.20.8 节）
	"platform.assistant.status": RequireLoggedIn,        // 平台级助手状态（工作台入口，v2）
	"platform.template.list":    RequireAdminOrCreator,  // 全局构建入口（ADR-229）
	"platform.template.get":     RequireAdminOrCreator,
	"platform.consent.list":     RequireLoggedIn,
	"platform.consent.revoke":   RequireLoggedIn,
	"platform.consent.get":      RequireLoggedIn,
	"platform.consent.decide":   RequireLoggedIn,
	"platform.audit.query":      RequireAdminOrAuditorOrOrgAdmin, // org_admin 只看范围内用户的平台审计（ADR-096）
	// 工作日历（ADR-090）：查看对已登录用户开放（设计应用、查看服务时限）；修改仅 platform_admin
	"platform.calendar.list":          RequireLoggedIn,
	"platform.calendar.get":           RequireLoggedIn,
	"platform.notification.list":      RequireLoggedIn,
	"platform.notification.mark_read": RequireLoggedIn,
	"platform.notification.send":      RequireAdminOrSystem,
	// 待办、通知中心与全局搜索（ADR-092、093、094）：本人数据；todo.push 由 handler 判定平台管理员或服务账号
	"platform.notification.count":           RequireLoggedIn,
	"platform.notification.mark_all_read":   RequireLoggedIn,
	"platform.notification.preferences.get": RequireLoggedIn,
	"platform.notification.preferences.set": RequireLoggedIn,
	"platform.search":                       RequireLoggedIn,
	"platform.todo.count":                   RequireLoggedIn,
	"platform.todo.dismiss":                 RequireLoggedIn,
	"platform.todo.list":                    RequireLoggedIn,
	"platform.todo.push":                    RequireLoggedIn,
	"platform.job.list":                     RequireLoggedIn,
	"platform.job.get":                      RequireLoggedIn,
	"platform.job.cancel":                   RequireLoggedIn,
	"platform.job.retry":                    RequireLoggedIn,
	"platform.confirmation.get":             RequireLoggedIn,
	"platform.confirmation.view":            RequireLoggedIn,
	"platform.confirmation.decide":          RequireLoggedIn,
	"platform.confirmation.retry_failed":    RequireLoggedIn, // 批量确认重试失败项（本人，ADR-387）
	"platform.confirmation.list":            RequireLoggedIn, // 本人待确认（ADR-246）
	"platform.me.pending":                   RequireLoggedIn, // 本人待我处理汇总（ADR-246）
	"platform.me.session.list":              RequireLoggedIn, // 本人登录设备（ADR-292）
	"platform.me.session.revoke":            RequireLoggedIn,
	"platform.me.session.revoke_others":     RequireLoggedIn,
	"platform.app.usage":                    RequireLoggedIn, // 应用运营视图：handler 按应用内置角色裁剪分区（ADR-291）
	"platform.ui.preferences.get":           RequireLoggedIn,
	"platform.ui.preferences.set":           RequireLoggedIn,
	"platform.ui.background.get":            RequireLoggedIn, // 本人或全站背景图（ADR-437）
	"platform.ui.background.set":            RequireLoggedIn, // scope=site 由 handler 要求 platform_admin
	// platform.ui.appearance.default.set 为 platform_admin（默认，ADR-438）
	"platform.deployment.info": RequireLoggedIn, // 部署环境标识（顶栏显示，ADR-097）
	// 联邦（P2，第 10.14.4 节）：本人的外部授权连接；其余 platform.federation.* 为 platform_admin（默认）
	"platform.federation.connections":    RequireLoggedIn,
	"platform.federation.connect":        RequireLoggedIn,
	"platform.federation.connect_finish": RequireLoggedIn,
	"platform.federation.disconnect":     RequireLoggedIn,
	"platform.federation.set_api_key":    RequireLoggedIn,
	// 个人 MCP 连接（第 10.14.10 节，ADR-339）：本人自助，handler 以 owner_id = 调用者 过滤；personal.get / set 为 platform_admin（默认）
	"platform.federation.mine.list":        RequireLoggedIn,
	"platform.federation.mine.add":         RequireLoggedIn,
	"platform.federation.mine.update":      RequireLoggedIn,
	"platform.federation.mine.test":        RequireLoggedIn,
	"platform.federation.mine.refresh":     RequireLoggedIn,
	"platform.federation.mine.delete":      RequireLoggedIn,
	"platform.federation.mine.session.set": RequireLoggedIn,
	// 自定义连接的登录授权（第 23.5.6.1 节，ADR-377～380）：本人自助，handler 以 owner_id = 调用者 过滤
	"platform.federation.mine.connect":     RequireLoggedIn,
	"platform.federation.mine.reauthorize": RequireLoggedIn,
	"platform.federation.mine.auth.finish": RequireLoggedIn,
	"platform.federation.mine.auth.status": RequireLoggedIn,
	"platform.federation.mine.auth.cancel": RequireLoggedIn,
	// 在电脑环境里运行的自定义连接（第 23.5.8 节，ADR-413～416）：本人自助，handler 以 owner_id = 调用者 过滤
	"platform.federation.mine.stdio.parse":     RequireLoggedIn,
	"platform.federation.mine.stdio.add":       RequireLoggedIn,
	"platform.federation.mine.stdio.update":    RequireLoggedIn,
	"platform.federation.mine.stdio.reinstall": RequireLoggedIn,
	"platform.federation.mine.stdio.restart":   RequireLoggedIn,
	"platform.federation.mine.stdio.logs":      RequireLoggedIn,
	// 组织内多公司与分级管理员（ADR-095、096）：org_admin 的管理范围由 handler 判定（adminscope.go）
	"platform.company.list":         RequireLoggedIn,
	"platform.user.list":            RequireAdminOrOrgAdmin,
	"platform.user.get":             RequireAdminOrOrgAdmin,
	"platform.user.create":          RequireAdminOrOrgAdmin,
	"platform.user.update":          RequireAdminOrOrgAdmin,
	"platform.user.disable":         RequireAdminOrOrgAdmin,
	"platform.user.enable":          RequireAdminOrOrgAdmin,
	"platform.user.reset_password":  RequireAdminOrOrgAdmin,
	"platform.user.revoke_sessions": RequireAdminOrOrgAdmin,
	"platform.user.session.list":    RequireAdminOrOrgAdmin, // 登录设备（ADR-292）
	"platform.user.session.revoke":  RequireAdminOrOrgAdmin,
	"platform.department.create":    RequireAdminOrOrgAdmin,
	"platform.department.update":    RequireAdminOrOrgAdmin,
	"platform.department.move":      RequireAdminOrOrgAdmin,
	"platform.department.archive":   RequireAdminOrOrgAdmin,
	"platform.group.create":         RequireAdminOrOrgAdmin,
	"platform.group.update":         RequireAdminOrOrgAdmin,
	"platform.group.delete":         RequireAdminOrOrgAdmin,
	"platform.group.add_member":     RequireAdminOrOrgAdmin,
	"platform.group.remove_member":  RequireAdminOrOrgAdmin,
	"platform.role.list":            RequireAdminOrOrgAdmin,
	"platform.role.bind":            RequireAdminOrOrgAdmin,
	"platform.role.unbind":          RequireAdminOrOrgAdmin,
	// 计费（第 20.5.5 节）：用量查询与账户读取按 handler 收窄到本人/本部门；预算设置允许分级管理员（handler 再校验部门范围）
	"platform.billing.usage.query":   RequireLoggedIn,
	"platform.billing.usage.summary": RequireLoggedIn, // ADR-211：范围同 usage.query，由 handler 收窄
	// 助理暂停名单（ADR-213）：分级管理员仅管辖部门内员工（handler 校验）；platform.agent.readiness 未登记 = 仅 platform_admin
	"platform.assistant.suspension.list":  RequireAdminOrOrgAdmin,
	"platform.assistant.suspension.set":   RequireAdminOrOrgAdmin,
	"platform.billing.account.list":       RequireLoggedIn,
	"platform.billing.account.get":        RequireLoggedIn,
	"platform.billing.account.set_budget": RequireAdminOrOrgAdmin,
	// MCP 按人授权（第 8.11.1 节、第 20.4.1 节）：平台管理员管理全部；分级管理员只能管理范围内主体（handler 按 adminScope 校验）
	"platform.mcp.grant.list":      RequireAdminOrOrgAdmin,
	"platform.mcp.grant.get":       RequireAdminOrOrgAdmin,
	"platform.mcp.grant.set":       RequireAdminOrOrgAdmin,
	"platform.mcp.grant.delete":    RequireAdminOrOrgAdmin,
	"platform.mcp.grant.effective": RequireAdminOrOrgAdmin,
	// Skill 体系（第 8.11.1 节、第 20.4.4 节）：读取已登录用户可见（按分发范围裁剪）；管理仅平台管理员或分级管理员（handler 按 adminScope 校验）
	"platform.skill.list":    RequireLoggedIn,
	"platform.skill.get":     RequireLoggedIn,
	"platform.skill.create":  RequireAdminOrOrgAdmin,
	"platform.skill.update":  RequireAdminOrOrgAdmin,
	"platform.skill.enable":  RequireAdminOrOrgAdmin,
	"platform.skill.disable": RequireAdminOrOrgAdmin,
	"platform.skill.delete":  RequireAdminOrOrgAdmin,
	"platform.skill.grant":   RequireAdminOrOrgAdmin,
	"platform.skill.revoke":  RequireAdminOrOrgAdmin,
	// 我的技能（ADR-335～338）：本人范围由 handler 校验 owner_user_id；需人工确认的步骤对登录用户开放（Confirm=human）。
	"platform.skill.step.confirm": RequireLoggedInNotSystem,
	// Agent 任务卡（第 20.3 节、第 10.13 节）：已登录用户（含 system）；读取/取消/继续由 handler 按本人或平台管理员收窄
	"platform.agent.task.list":               RequireLoggedIn,
	"platform.agent.task.get":                RequireLoggedIn,
	"platform.agent.task.cancel":             RequireLoggedIn,
	"platform.agent.task.resume":             RequireLoggedIn,
	"platform.agent.task.resolve_effect":     RequireLoggedIn,
	"platform.assistant.conversation.delete": RequireLoggedIn,
	"platform.agent.task.answer":             RequireLoggedIn,
	// SSE 任务事件（20.6.4）：仅登录用户；本人/管理员范围由 handler 收窄。
	"platform.agent.task.events": RequireLoggedIn,
	// 个人助理对话入口（14.11、20.6.4）：仅界面、登录用户；任务创建/归属在 handler 内校验。
	"platform.assistant.personal.chat": RequireLoggedIn,
	// 定时任务（第 21.13 节，ADR-252）：只能操作本人的（handler 校验归属）；admin_list / admin_pause 未登记 = 仅 platform_admin
	"platform.agent.routine.list":    RequireLoggedIn,
	"platform.agent.routine.get":     RequireLoggedIn,
	"platform.agent.routine.preview": RequireLoggedIn,
	"platform.agent.routine.create":  RequireLoggedIn,
	"platform.agent.routine.update":  RequireLoggedIn,
	"platform.agent.routine.delete":  RequireLoggedIn,
	"platform.agent.routine.pause":   RequireLoggedIn,
	"platform.agent.routine.resume":  RequireLoggedIn,
	"platform.agent.routine.run_now": RequireLoggedIn,
	// 个人助理工作台（workbench）：会话恢复与工作区文件，仅界面、仅本人（handler 内校验归属）。
	"platform.assistant.conversation.list":   RequireLoggedIn,
	"platform.assistant.conversation.get":    RequireLoggedIn,
	"platform.assistant.conversation.rename": RequireLoggedIn,
	// 回答评价（ADR-331）：仅界面、仅本人任务 / 会话（handler 校验归属）；feedback.stats 未登记 = 仅 platform_admin
	"platform.assistant.feedback.set":  RequireLoggedIn,
	"platform.assistant.feedback.list": RequireLoggedIn,
	// 撤销本人对话内"本次对话内都允许"的命令许可（ADR-242）；服务端仍校验对话归属本人
	"platform.assistant.command_rule.revoke": RequireLoggedIn,
	// "总是允许" 规则（ADR-265）：仅界面、仅本人（handler 校验确认与规则归属）；policy.get / set 未登记 = 仅 platform_admin
	"platform.assistant.auto_rule.options": RequireLoggedIn,
	"platform.assistant.auto_rule.create":  RequireLoggedIn,
	"platform.assistant.auto_rule.list":    RequireLoggedIn,
	"platform.assistant.auto_rule.revoke":  RequireLoggedIn,
	"platform.agent.grant.revoke":          RequireLoggedIn,
	"platform.agent.activity.query":        RequireLoggedIn, // handler：本人；平台管理员 / 审计员看全部（ADR-476）
	"platform.assistant.auto_rule.hits":    RequireLoggedIn,
	// 微信 ClawBot（ADR-306）：仅界面、仅本人绑定；admin.get / admin.set 未登记 = 仅 platform_admin
	"platform.assistant.wechat.get":    RequireLoggedIn,
	"platform.assistant.wechat.bind":   RequireLoggedIn,
	"platform.assistant.wechat.update": RequireLoggedIn,
	"platform.assistant.wechat.unbind": RequireLoggedIn,
	// 连接器（ADR-384）：仅界面、仅本人（handler 只读写本人的连接状态）；catalog / grant.set / options.set / check 与企业应用未登记 = 仅 platform_admin
	"platform.connector.mine":              RequireLoggedIn,
	"platform.connector.get":               RequireLoggedIn,
	"platform.connector.set_enabled":       RequireLoggedIn,
	"platform.connector.disconnect":        RequireLoggedIn,
	"platform.connector.auth.start":        RequireLoggedIn,
	"platform.connector.auth.poll":         RequireLoggedIn,
	"platform.connector.auth.cancel":       RequireLoggedIn,
	"platform.connector.auth.notify_admin": RequireLoggedIn,
	"platform.connector.session.set":       RequireLoggedIn,
	"platform.connector.skill.get":         RequireLoggedIn,
	"platform.assistant.file.list":         RequireLoggedIn,
	"platform.assistant.file.get":          RequireLoggedIn,
	"platform.assistant.file.upload":       RequireLoggedIn,
	"platform.assistant.file.delete":       RequireLoggedIn,
	"platform.assistant.file.download":     RequireLoggedIn,
	"platform.assistant.file.attach":       RequireLoggedIn,
	"platform.assistant.file.preview":      RequireLoggedIn,
	"platform.assistant.file.diff":         RequireLoggedIn,
	"platform.assistant.file.versions":     RequireLoggedIn,
	"platform.assistant.file.restore":      RequireLoggedIn,
	"platform.assistant.file.export":       RequireLoggedIn,
	"platform.assistant.file.mkdir":        RequireLoggedIn, // 工作区整理（ADR-477）
	"platform.assistant.file.rename":       RequireLoggedIn,
	"platform.assistant.file.move":         RequireLoggedIn,
	"platform.assistant.file.upload.begin": RequireLoggedIn, // 分片上传（ADR-477）
	// 浏览器插件桥（第 20.6.5 节）：会话启停、活动、只读策略与确认中心对登录用户开放（本人范围由 handler 收窄）；policy.set 仅 platform_admin。
	"platform.browser.session.start":       RequireLoggedIn,
	"platform.browser.session.stop":        RequireLoggedIn,
	"platform.browser.activity":            RequireLoggedIn,
	"platform.browser.policy.get":          RequireLoggedIn, // 只读黑名单：/me/browser 展示给已登录用户；policy.set 仍默认仅 platform_admin
	"platform.browser.confirmation.list":   RequireLoggedIn,
	"platform.browser.confirmation.decide": RequireLoggedIn,
	// 浏览器长期配对（ADR-191、194）：本人范围由 handler 收窄；管理员概况仅 platform_admin / auditor。
	"platform.browser.pair.start":     RequireLoggedInNotSystem,
	"platform.browser.device.list":    RequireLoggedIn,
	"platform.browser.device.revoke":  RequireLoggedIn,
	"platform.browser.admin.overview": RequireAdminOrAuditor,
}

// prefixRequirements 是按前缀登记的条目（`platform.auth.webauthn.*`、`platform.catalog.*`）。
// bounded: 只读常量表，初始化后不再写入。
var prefixRequirements = map[string]Requirement{
	"platform.auth.webauthn.": RequireLoggedIn,
	"platform.catalog.":       RequireLoggedIn,
	"platform.ext.":           RequireLoggedInNotSystem, // 外部服务工具（P2，第 10.14 节）
	// 助理人设与记忆（ADR-256～259）：只操作本人数据；platform.agent.admin.persona.* 未登记 = 仅 platform_admin
	"platform.agent.profile.": RequireLoggedInNotSystem,
	"platform.agent.memory.":  RequireLoggedInNotSystem,
	"platform.kb.":            RequireLoggedInNotSystem, // 知识库（第 22 章）：按库在处理器内校验平台管理员 / 库管理员 / 授权
	"platform.skill.mine.":    RequireLoggedInNotSystem,
}

// RequirementFor 返回平台能力的授权要求；未列出的平台能力仅 platform_admin 可调用（第 8.11 节默认拒绝）。
func RequirementFor(capabilityID string) Requirement {
	if r, ok := requirements[capabilityID]; ok {
		return r
	}
	for p, r := range prefixRequirements {
		if strings.HasPrefix(capabilityID, p) {
			return r
		}
	}
	return RequirePlatformAdmin
}

// Subject 是授权判定需要的调用者事实。
type Subject struct {
	Active        bool     // users.status = 'active'
	System        bool     // system 用户
	PlatformRoles []string // 直接绑定与所在用户组绑定的平台角色
}

// AppBuiltinRoles 报告用户是否在任一 active 应用（正式版）中持有各内置角色（第 8.3.1 节，ADR-227）。
type AppBuiltinRoles struct {
	Owner     bool // 应用负责人 rol_admin
	Developer bool // 应用开发者 rol_developer
	BizAdmin  bool // 业务管理员 rol_biz_admin
}

// SubjectSource 提供调用者事实（Service 以平台库实现）。
type SubjectSource interface {
	Subject(ctx context.Context, userID uuid.UUID) (Subject, error)
	AnyAppBuiltinRoles(ctx context.Context, userID uuid.UUID) (AppBuiltinRoles, error)
}

// Authorizer 实现第 8.11 节平台能力的能力级授权（registry 第 ⑤ 步）。
// 由 cmd/zeokeel 与 authz 组合为 registry.Decider：platform.* 交给本类型，应用能力交给 authz。
type Authorizer struct {
	src SubjectSource
}

// NewAuthorizer 创建平台能力授权器。
func NewAuthorizer(src SubjectSource) *Authorizer { return &Authorizer{src: src} }

// CanInvoke 判定调用者能否调用平台能力。capabilityID 必须以 platform. 开头，否则返回错误。
func (a *Authorizer) CanInvoke(ctx context.Context, p *contract.Principal, capabilityID string) (bool, error) {
	if !strings.HasPrefix(capabilityID, "platform.") {
		return false, fmt.Errorf("平台授权器不判定非平台能力 %s", capabilityID)
	}
	if p == nil {
		return false, nil
	}
	sub, err := a.src.Subject(ctx, p.UserID)
	if err != nil {
		return false, fmt.Errorf("读取调用者 %s: %w", p.UserID, err)
	}
	if !sub.Active {
		return false, nil
	}
	isAdmin := slices.Contains(sub.PlatformRoles, RolePlatformAdmin)
	isOrgAdmin := slices.Contains(sub.PlatformRoles, RoleOrgAdmin)
	req := RequirementFor(capabilityID)
	switch req {
	case RequireAdminOrOrgAdmin:
		return isAdmin || isOrgAdmin, nil
	case RequireAdminOrAuditorOrOrgAdmin:
		return isAdmin || isOrgAdmin || slices.Contains(sub.PlatformRoles, RoleAuditor), nil
	case RequireLoggedIn:
		return true, nil
	case RequireLoggedInNotSystem:
		return !sub.System, nil
	case RequireAdminOrAuditor:
		return isAdmin || slices.Contains(sub.PlatformRoles, RoleAuditor), nil
	case RequireAdminOrSystem:
		return isAdmin || sub.System, nil
	case RequireAdminOrCreator:
		return isAdmin || slices.Contains(sub.PlatformRoles, RoleAppCreator), nil
	case RequireAdminOrCreatorOrAppDeveloper, RequireAdminOrAppDeveloper, RequireAdminOrAppManagerOrOrgAdmin:
		if isAdmin || (req == RequireAdminOrAppManagerOrOrgAdmin && isOrgAdmin) {
			return true, nil
		}
		if req == RequireAdminOrCreatorOrAppDeveloper && slices.Contains(sub.PlatformRoles, RoleAppCreator) {
			return true, nil
		}
		b, err := a.src.AnyAppBuiltinRoles(ctx, p.UserID)
		if err != nil {
			return false, fmt.Errorf("判断应用内置角色: %w", err)
		}
		if req == RequireAdminOrAppManagerOrOrgAdmin {
			return b.Owner || b.BizAdmin, nil
		}
		return b.Owner || b.Developer, nil
	default:
		return isAdmin, nil
	}
}
