package authz

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// CapabilityAllowed 判定应用能力的能力级授权（registry 第 ⑤ 步，第 8.11 节 "应用能力" 表）。
// 对象能力按第 8.4 节动作对照表要求存在授予对应动作的条目；行级、字段级、when 以及 "本人"
// 一类的数据范围由 handler 判定。内置角色按第 8.3.1 节能力矩阵；未列出的应用能力仅应用负责人可调用（默认拒绝）。
func (p *Policy) CapabilityAllowed(s Subject, capabilityID string) bool {
	segs := strings.SplitN(capabilityID, ".", 3)
	if len(segs) < 2 || segs[0] != p.AppKey {
		return false
	}
	admin := s.IsOwner()
	if len(segs) == 2 {
		switch name := segs[1]; {
		case p.appActions[name]:
			return p.AppActionAllowed(s, name)
		case name == "search":
			return p.anyRole(s)
		}
		return false
	}
	if o, ok := p.objects[segs[1]]; ok {
		return p.verbAllowed(s, o, segs[2])
	}
	verb := segs[2]
	switch segs[1] {
	case "dsl", "migration", "trash", "secret", "sql", "inbound", "testenv":
		// 修改应用结构（含外部连接、入站接口）与测试版：负责人、开发者（第 8.3.1 节）
		return s.CanDevelop()
	case "role":
		switch verb {
		case "list", "members", "explain", "impact":
			return s.CanDevelop() || s.CanManage()
		case "bind", "unbind":
			return s.CanManage() // 业务管理员只能动业务角色，由 handler 判定
		}
	case "flow":
		switch verb {
		case "list", "get":
			return s.CanDevelop() || s.CanManage()
		case "cancel":
			return s.CanManage()
		}
	case "bi":
		if verb == "credentials.reset" {
			return s.CanManage()
		}
	case "ui":
		if verb == "manifest" {
			return p.anyRole(s)
		}
	case "catalog":
		return p.anyRole(s)
	case "assistant":
		// chat、status 与本人会话（conversation.*，handler 只返回本人的会话）：任一有效角色（第 14.5.1 节）
		switch verb {
		case "chat", "status", "conversation.list", "conversation.get", "conversation.delete":
			return p.anyRole(s)
		}
	case "approval":
		switch verb {
		case "list_tasks", "list_instances", "get", "decide", "withdraw", "transfer", "add_signer", "return_to":
			return true // 已登录用户；审批人 / 发起人 / "全部" 范围由 handler 判定
		case "reassign":
			return s.CanManage()
		}
	case "sla":
		if verb == "get" {
			return p.anyReadGrant(s) // 记录的服务时限：具体记录可读由 handler 经 <object>.get 判定（ADR-091）
		}
	case "file":
		switch verb {
		case "upload":
			return p.anyWriteGrant(s)
		case "get", "extract_text":
			return true // 第 13.1.4 节，handler 判定
		}
	case "job":
		if verb == "get" || verb == "cancel" {
			return true // 本人创建的任务或负责人、业务管理员，handler 判定
		}
	case "comment":
		switch verb {
		case "list", "create", "delete":
			return true // 对关联记录可读 / 评论作者，handler 判定
		}
	case "view":
		if verb == "save" || verb == "delete" {
			return p.anyReadGrant(s) // 本人、具体对象可读由 handler 判定
		}
	}
	return admin
}

// verbAllowed 实现第 8.4 节动作对照表（第 10.4.1 节的生成动词）。
func (p *Policy) verbAllowed(s Subject, o *Object, verb string) bool {
	has := func(a string) bool { return len(o.grantsFor(s, a)) > 0 }
	switch verb {
	case "query", "get", "aggregate", "print": // print：打印模板（ADR-087），按读权限
		return has(ActionRead)
	case "create":
		return has(ActionCreate)
	case "update", "bulk_update":
		return has(ActionUpdate)
	case "delete", "bulk_delete":
		return has(ActionDelete)
	case "restore":
		return has(ActionRestore)
	case "assign":
		return has(ActionAssign)
	case "import":
		return has(ActionCreate) || has(ActionUpdate)
	case "export":
		return has(ActionExport) && has(ActionRead)
	case "history":
		return has(ActionHistory) && has(ActionRead)
	case "share", "unshare", "shares":
		return has(ActionShare) && has(ActionUpdate) // 第 8.9 节：另需通过角色条目的 update
	case "bulk_transition":
		for t := range o.transitions {
			if has(t) {
				return true
			}
		}
		return false
	}
	if o.IsTransition(verb) || o.IsAction(verb) {
		return has(verb)
	}
	return s.IsOwner()
}

// anyRole 报告 Subject 在本应用中是否有任一（仍然存在的）有效角色。
func (p *Policy) anyRole(s Subject) bool {
	for _, id := range s.RoleIDs {
		if _, ok := p.roles[id]; ok {
			return true
		}
	}
	return false
}

// anyReadGrant 报告 Subject 是否在任一对象上有授予 read 的条目（view.save / delete 的能力级判定，第 8.11 节）。
func (p *Policy) anyReadGrant(s Subject) bool {
	for _, o := range p.objects {
		if len(o.grantsFor(s, ActionRead)) > 0 {
			return true
		}
	}
	return false
}

// anyWriteGrant 报告 Subject 是否在任一对象上有授予 create 或 update 的条目（file.upload 的能力级判定；
// 目标对象与字段由 handler 用 FieldUploadAllowed 判定）。
func (p *Policy) anyWriteGrant(s Subject) bool {
	for _, o := range p.objects {
		if len(o.grantsFor(s, ActionCreate)) > 0 || len(o.grantsFor(s, ActionUpdate)) > 0 {
			return true
		}
	}
	return false
}

// PolicySource 按应用 key 返回当前快照的权限编译产物（由 cmd/zeokeel 以快照实现）。
type PolicySource interface {
	Policy(app string) (*Policy, bool)
}

// SubjectSource 返回用户在应用中的判定事实（有效角色、部门）。Subjects 实现了它。
type SubjectSource interface {
	Subject(ctx context.Context, app string, userID uuid.UUID) (Subject, error)
}

// PlatformAuthorizer 判定平台能力（第 8.11 节 "平台能力" 表），由 internal/platform 的 Authorizer 实现、
// cmd/zeokeel 注入。
type PlatformAuthorizer interface {
	CanInvoke(ctx context.Context, p *contract.Principal, capabilityID string) (bool, error)
}

// Decider 实现 registry 第 ⑤ 步的能力级授权（registry.Decider）：平台能力交给 PlatformAuthorizer，
// 应用能力按 Policy.CapabilityAllowed。
type Decider struct {
	policies PolicySource
	subjects SubjectSource
	platform PlatformAuthorizer
}

// NewDecider 创建 Decider。
func NewDecider(policies PolicySource, subjects SubjectSource, platform PlatformAuthorizer) *Decider {
	return &Decider{policies: policies, subjects: subjects, platform: platform}
}

// CanInvoke 判定调用者能否调用能力。
func (d *Decider) CanInvoke(ctx context.Context, pr *contract.Principal, capabilityID string) (bool, error) {
	if pr == nil {
		return false, nil
	}
	if strings.HasPrefix(capabilityID, "platform.") {
		if d.platform == nil {
			return false, errors.New("未注入平台能力授权器")
		}
		return d.platform.CanInvoke(ctx, pr, capabilityID)
	}
	app, _, _ := strings.Cut(capabilityID, ".")
	// system 的隐式 rol_admin 只在 Principal.App 内有效（第 8.3 节、第 10.5 节第 ⑤ 步）
	if pr.IsSystem() && pr.App != app {
		return false, nil
	}
	ref := store.AppRef(app, pr.Env) // v2：按 Principal.Env 选择环境的权限快照与有效角色（第 6.20.6 节）
	pol, ok := d.policies.Policy(ref)
	if !ok {
		return false, nil
	}
	s, err := d.subjects.Subject(ctx, ref, pr.UserID)
	if err != nil {
		return false, fmt.Errorf("读取用户 %s 在应用 %s 的角色: %w", pr.UserID, ref, err)
	}
	if pr.ActAs != "" {
		if s, err = ActAs(s, pr, pol); err != nil {
			return false, err
		}
	}
	return pol.CapabilityAllowed(s, capabilityID), nil
}

// FileUploadAllowed 报告 Subject 能否向 object.field 上传附件（第 8.11 节、第 13.1.3 节）：存在授予 create
// 或 update 的条目，且该字段在其中至少一个条目中可写。
func (p *Policy) FileUploadAllowed(s Subject, object, field string) bool {
	o, ok := p.objects[object]
	if !ok || !o.HasField(field) || o.readOnly[field] {
		return false
	}
	for _, a := range []string{ActionCreate, ActionUpdate} {
		for _, g := range o.grantsFor(s, a) {
			if !g.Deny[field] && !g.ReadOnly[field] {
				return true
			}
		}
	}
	return false
}
