package authz

import (
	"strings"
)

// 内置角色的能力说明（role.list 的 summary 与 role.impact 的影响说明，第 8.3.1 节、ADR-230）。
const (
	ownerSummary     = "可以修改应用结构、管理全部成员、查看和修改全部数据"
	developerSummary = "可以修改应用结构、发布新版本、管理测试版；不含正式版业务数据（按其业务角色）"
	bizAdminSummary  = "可以管理业务角色的成员、查看全部数据（只读）、处理审批与流程"
	emptySummary     = "没有数据权限"
)

// actionWords 是动作在说明中的中文；未列出的动作（流转、对象级动作）统称 "办理"。
// bounded: 只读常量表，初始化后不再写入。
var actionWords = map[string]string{
	ActionRead: "查看", ActionCreate: "新建", ActionUpdate: "修改", ActionDelete: "删除", ActionRestore: "恢复",
	ActionAssign: "转交", ActionExport: "导出", ActionHistory: "查看历史", ActionShare: "共享",
}

// actionOrder 是说明中动作的顺序。
var actionOrder = []string{ActionRead, ActionCreate, ActionUpdate, ActionDelete, ActionRestore, ActionAssign, ActionExport, ActionHistory, ActionShare}

// scopeWords 是数据范围在说明中的修饰语。
// bounded: 只读常量表，初始化后不再写入。
var scopeWords = map[string]string{
	ScopeAll: "全部", ScopeOwner: "本人负责的", ScopeSubordinates: "下属负责的", ScopeDepartment: "本部门的",
	ScopeCreatedByMe: "本人创建的", ScopeField: "与本人相关的", ScopeDepartmentField: "所属部门的", ScopeCompany: "本公司的",
	ScopeFilter: "符合条件的",
}

// maxSummaryParts 是业务角色说明最多列出的条目数，超过时以 "等" 结尾。
const maxSummaryParts = 3

// RoleSummary 返回角色的一句中文能力说明（role.list 的 summary）：内置角色为固定文案；业务角色按条目概括，
// 例如 "可查看、新建、修改本人负责的客户；可查看全部商机"。
func (p *Policy) RoleSummary(r *Role) string {
	if r == nil {
		return ""
	}
	switch r.ID {
	case AdminRoleID:
		return ownerSummary
	case DeveloperRoleID:
		return developerSummary
	case BizAdminRoleID:
		return bizAdminSummary
	}
	// 按 (动作说明, 范围说明) 合并对象：同一条目对多个对象展开为多个 Grant，这里按条目下标聚合。
	type part struct {
		verbs, scope string
		objects      []string
	}
	var parts []*part
	byKey := map[string]*part{}
	for _, name := range p.objNames {
		o := p.objects[name]
		if o.parent != nil {
			continue // 明细随单据
		}
		for _, g := range o.Grants {
			if g.RoleID != r.ID {
				continue
			}
			verbs := grantVerbs(g)
			scope := grantScope(g)
			key := verbs + "|" + scope
			pt := byKey[key]
			if pt == nil {
				pt = &part{verbs: verbs, scope: scope}
				byKey[key] = pt
				parts = append(parts, pt)
			}
			title := o.Title
			if title == "" {
				title = o.Name
			}
			if !containsStr(pt.objects, title) {
				pt.objects = append(pt.objects, title)
			}
		}
	}
	if len(parts) == 0 {
		if r.AllAppActions || len(r.AppActions) > 0 {
			return "可以执行应用级操作；" + emptySummary
		}
		return emptySummary
	}
	var out []string
	for i, pt := range parts {
		if i == maxSummaryParts {
			return strings.Join(out, "；") + " 等"
		}
		out = append(out, "可"+pt.verbs+pt.scope+strings.Join(pt.objects, "、"))
	}
	return strings.Join(out, "；")
}

func grantVerbs(g *Grant) string {
	if g.AllActions {
		return "查看、修改并处理"
	}
	var vs []string
	for _, a := range actionOrder {
		if g.Actions[a] {
			vs = append(vs, actionWords[a])
		}
	}
	for a := range g.Actions {
		if _, known := actionWords[a]; !known && a != "print" {
			vs = append(vs, "办理")
			break
		}
	}
	if len(vs) == 0 {
		return "使用"
	}
	return strings.Join(vs, "、")
}

func grantScope(g *Grant) string {
	if len(g.Rows) == 0 {
		return scopeWords[ScopeAll]
	}
	var ss []string
	for _, r := range g.Rows {
		w := scopeWords[r.Scope]
		if w == "" {
			w = scopeWords[ScopeFilter]
		}
		if !containsStr(ss, w) {
			ss = append(ss, w)
		}
	}
	if len(ss) == 1 {
		return ss[0]
	}
	// 多项之间为 "或"：去掉 "的" 后以 "或" 连接，例如 "本人负责或下属负责的"
	for i := range ss[:len(ss)-1] {
		ss[i] = strings.TrimSuffix(ss[i], "的")
	}
	return strings.Join(ss, "或")
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// levelEffect 返回授予某级别角色后 "他将能……" 的说明。
func (p *Policy) levelEffect(r *Role) string {
	switch r.Level {
	case LevelOwner:
		return "将能修改应用结构、管理全部成员、查看和修改全部数据。"
	case LevelDeveloper:
		return "将能修改应用结构、发布新版本、管理测试版，但看不到正式版业务数据。"
	case LevelBizAdmin:
		return "将能管理业务角色的成员、查看全部数据（只读）、处理审批与流程。"
	}
	s := p.RoleSummary(r)
	if s == emptySummary {
		return "将加入该角色，但该角色目前没有数据权限。"
	}
	return "将能" + strings.TrimPrefix(s, "可") + "。"
}

// RoleTitle 返回角色的显示名：title 为空时用 name。
func RoleTitle(r *Role) string {
	if r.Title != "" {
		return r.Title
	}
	return r.Name
}
