package main

import (
	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
)

// ---- 依赖 wiring 状态的适配器 ----

// policySource 实现 authz.PolicySource（当前快照的权限编译产物）。
type policySource struct{ w *wiring }

func (p policySource) Policy(app string) (*authz.Policy, bool) { return p.w.policy(app) }

// appInfo 实现 platform.AppInfo。
type appInfo struct{ w *wiring }

func (a appInfo) MCPSettings(app string) (string, contract.ConfirmPolicy, bool) {
	d := a.w.dslApp(app)
	if d == nil {
		return "", "", false
	}
	if d.Application == nil || d.Application.Spec.MCP == nil {
		return "", "", true
	}
	m := d.Application.Spec.MCP
	return m.Stage, contract.ConfirmPolicy(m.ApprovalDecideConfirm), true
}

func (a appInfo) RoleID(app, roleName string) (string, bool) {
	p, ok := a.w.policy(app)
	if !ok {
		return "", false
	}
	if id, ok := p.RoleIDByName(roleName); ok {
		return id, true
	}
	// 也接受稳定 ID：内置角色与 DSL 同名时只能按 ID 引用（ADR-228）
	if _, ok := p.Role(roleName); ok {
		return roleName, true
	}
	return "", false
}
