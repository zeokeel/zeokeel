package authz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 内置角色的授予规则、影响说明（role.impact，ADR-230）、有效角色解释（role.explain，ADR-239）
// 与接管应用（AssignOwner，ADR-235）。

// manyOwners 是 "负责人过多" 的阈值（与 doctor app_owner_hygiene 一致，第 15.2.1 节）。
const manyOwners = 3

// guardBuiltin 实现内置角色的授予规则（第 8.3.1 节）：测试版不能邀请内置角色（bind）；只有应用负责人可以授予 /
// 解除内置角色，业务管理员只能动业务角色（forbidden）。roleRef 无法解析时交给 checkBinding 报错。
func (r *Roles) guardBuiltin(ctx context.Context, app string, pol *Policy, c *contract.Call, roleRef string, binding bool) error {
	role, err := resolveRole(pol, roleRef)
	if err != nil || !role.Builtin {
		return nil
	}
	if _, env := store.SplitAppRef(app); env.IsTest() && binding {
		return fieldError("role", "builtin_not_allowed", "测试版的负责人与开发者来自正式版，不能单独邀请")
	}
	p := c.Principal
	if p == nil {
		return contract.Errorf(contract.CodeUnauthenticated, "缺少调用者")
	}
	if p.IsSystem() || r.o.Subjects == nil {
		return nil
	}
	sub, err := r.o.Subjects.Subject(ctx, app, p.UserID)
	if err != nil {
		return err
	}
	if !sub.IsOwner() {
		return contract.Errorf(contract.CodeForbidden, "只有应用负责人可以调整负责人、开发者与业务管理员")
	}
	return nil
}

// Impact 是 role.impact 的结果（ADR-230）。
type Impact struct {
	RoleID        string   `json:"roleId"`
	Level         string   `json:"level"`
	High          bool     `json:"high"`
	Summary       string   `json:"summary"`
	AffectedUsers int      `json:"affectedUsers"`
	Warnings      []string `json:"warnings"`
}

const impactOut = `{"type":"object","properties":{"roleId":{"type":"string"},"level":{"type":"string","enum":["owner","developer","biz_admin","business"]},` +
	`"high":{"type":"boolean"},"summary":{"type":"string"},"affectedUsers":{"type":"integer"},"warnings":{"type":"array","items":{"type":"string"}}},` +
	`"required":["roleId","level","high","summary","affectedUsers","warnings"]}`

func (r *Roles) impactSpec(app, key string) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: key + ".role.impact", Scope: contract.ScopeApp, App: key, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: "授予角色的影响", Description: "授予前查看影响：输入与 role.bind 相同，返回一句中文影响说明（summary）、本次覆盖的在职人数（affectedUsers）、" +
			"是否高权限（high，目标为内置角色）与警告。不做任何修改。",
		Input: objectSchema(roleProp+","+subjectTypeProp+","+subjectIDProp+","+includeSubProp+","+scopeDeptProp+","+scopeChildProp,
			[]string{"role", "subjectType", "subjectId"}, true),
		Output:      json.RawMessage(impactOut),
		Examples:    []contract.Example{{Title: "授予销售角色前查看影响", Input: json.RawMessage(`{"role":"sales","subjectType":"user","subjectId":"` + exampleRoleUserID + `"}`)}},
		Annotations: contract.Annotations{ReadOnly: true, Idempotent: true}, Risk: contract.RiskLow, Confirm: contract.ConfirmNone,
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			im, err := r.impact(ctx, app, c)
			if err != nil {
				return nil, err
			}
			return &contract.Result{Value: im}, nil
		},
	}
}

// withDryRun 为 role.bind 加上确认页预览：第一段与 role.impact 的 summary 相同，其后是警告。
// withBuiltinGuard 在 registry 第 ⑤ 步（确认之前）拒绝不能调整的内置角色：业务管理员授予 / 解除内置角色、
// 测试版邀请内置角色（ADR-230、231）。DryRun 的错误只会被记录，不能代替这里的拒绝。
func (r *Roles) withBuiltinGuard(app string, binding bool, s contract.CapabilitySpec) contract.CapabilitySpec {
	s.Authorize = func(ctx context.Context, p *contract.Principal, args json.RawMessage) error {
		pol, _, err := r.appCtx(app)
		if err != nil {
			return err
		}
		var in struct {
			Role string `json:"role"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil // 参数错误由 schema 校验报告
		}
		return r.guardBuiltin(ctx, app, pol, &contract.Call{Principal: p}, in.Role, binding)
	}
	return s
}

func (r *Roles) withDryRun(app string, s contract.CapabilitySpec) contract.CapabilitySpec {
	s.DryRun = func(ctx context.Context, c *contract.Call) (string, error) {
		// 不能授予的（业务管理员授予内置角色、测试版邀请内置角色）在确认之前就拒绝
		pol, _, err := r.appCtx(app)
		if err != nil {
			return "", err
		}
		var in bindArgs
		if err := decodeCall(c, &in); err != nil {
			return "", err
		}
		if err := r.guardBuiltin(ctx, app, pol, c, in.Role, true); err != nil {
			return "", err
		}
		im, err := r.impact(ctx, app, c)
		if err != nil {
			return "", err
		}
		out := im.Summary
		if len(im.Warnings) > 0 {
			out += "\n\n" + strings.Join(im.Warnings, "\n")
		}
		return out, nil
	}
	return s
}

// impact 计算授予的影响说明（无副作用）。
func (r *Roles) impact(ctx context.Context, app string, c *contract.Call) (*Impact, error) {
	pol, n, err := r.appCtx(app)
	if err != nil {
		return nil, err
	}
	var in bindArgs
	if err := decodeCall(c, &in); err != nil {
		return nil, err
	}
	role, id, err := r.checkBinding(ctx, pol, c, in, true)
	if err != nil {
		return nil, err
	}
	if role.Builtin && n.Env.IsTest() {
		return nil, fieldError("role", "builtin_not_allowed", "测试版的负责人与开发者来自正式版，不能单独邀请")
	}
	scope, err := r.checkScope(ctx, c, role, in, true)
	if err != nil {
		return nil, err
	}
	var affected int
	var name, scopeName string
	err = store.InTx(ctx, r.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true, Session: platformSession(c)},
		func(ctx context.Context, tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, rolesSQL["affected_users"], in.SubjectType, id, in.IncludeSubDepartments).Scan(&affected); err != nil {
				return err
			}
			ids := map[string][]uuid.UUID{"user": {}, "group": {}, "department": {}}
			ids[in.SubjectType] = append(ids[in.SubjectType], id)
			if scope != nil {
				ids["department"] = append(ids["department"], *scope)
			}
			rows, err := tx.Query(ctx, rolesSQL["subject_names"], ids["user"], ids["group"], ids["department"])
			if err != nil {
				return err
			}
			var typ, nm string
			var sid uuid.UUID
			_, err = pgx.ForEachRow(rows, []any{&typ, &sid, &nm}, func() error {
				switch {
				case typ == in.SubjectType && sid == id:
					name = nm
				case scope != nil && typ == "department" && sid == *scope:
					scopeName = nm
				}
				return nil
			})
			return err
		})
	if err != nil {
		return nil, fmt.Errorf("计算授予影响: %w", err)
	}
	im := &Impact{RoleID: role.ID, Level: role.Level, High: role.Builtin, AffectedUsers: affected, Warnings: []string{}}
	who, pron := name, "他"
	switch in.SubjectType {
	case "group":
		who, pron = fmt.Sprintf("用户组 %s（约 %d 人）", name, affected), "他们"
	case "department":
		sub := ""
		if in.IncludeSubDepartments {
			sub = "含下级部门，"
		}
		who, pron = fmt.Sprintf("%s（%s约 %d 人）", name, sub, affected), "他们"
	}
	title := RoleTitle(role)
	where := ""
	if scope != nil {
		where = "（适用于 " + scopeName + "）"
	}
	im.Summary = fmt.Sprintf("授予 %s「%s」%s：%s%s", who, title, where, pron, pol.levelEffect(role))
	if role.Builtin && in.SubjectType != "user" {
		join := map[string]string{"group": "将来加入该用户组的人", "department": "将来调入该部门的人"}[in.SubjectType]
		by := map[string]string{"group": "按用户组", "department": "按部门"}[in.SubjectType]
		im.Warnings = append(im.Warnings, fmt.Sprintf("%s授予「%s」：%s也会自动成为%s", by, title, join, title))
	}
	if in.SubjectType != "user" && affected == 0 {
		im.Warnings = append(im.Warnings, "该用户组或部门目前没有在职成员")
	}
	if role.ID == AdminRoleID && !n.Env.IsTest() {
		cnt, err := r.ownerCount(ctx, n)
		if err != nil {
			return nil, err
		}
		if cnt >= manyOwners {
			im.Warnings = append(im.Warnings, fmt.Sprintf("该应用已有 %d 位应用负责人，建议改用应用开发者或业务管理员", cnt))
		}
	}
	return im, nil
}

// RoleSource 是有效角色的一个来源（ADR-239）。
type RoleSource struct {
	Type                  string `json:"type"` // user | group | department | implicit
	ID                    string `json:"id,omitempty"`
	Name                  string `json:"name,omitempty"`
	IncludeSubDepartments bool   `json:"includeSubDepartments,omitempty"`
	ScopeDepartmentName   string `json:"scopeDepartmentName,omitempty"`
}

// ExplainedRole 是一个有效角色及其来源。
type ExplainedRole struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Title   string       `json:"title"`
	Level   string       `json:"level"` // owner | developer | biz_admin | business
	Sources []RoleSource `json:"sources"`
}

// Explanation 是某用户在应用中的有效角色与来源：Roles 为正式版；Test 为测试版（测试环境未就绪时为 nil）。
type Explanation struct {
	Roles []ExplainedRole `json:"roles"`
	Test  []ExplainedRole `json:"test,omitempty"`
}

// Explain 返回用户在应用（正式版 key）中的有效角色与来源；<app>.role.explain 与 platform.user.app_access 共用。
// 测试环境就绪（有测试环境的权限快照）时另给出测试版的有效角色，其中由正式版负责人 / 开发者隐式获得的
// rol_admin 来源为 implicit。
func (r *Roles) Explain(ctx context.Context, app string, userID uuid.UUID) (Explanation, error) {
	key, _ := store.SplitAppRef(app)
	pol, n, err := r.appCtx(key)
	if err != nil {
		return Explanation{}, err
	}
	out := Explanation{Roles: []ExplainedRole{}}
	if out.Roles, err = r.explainEnv(ctx, pol, n, userID); err != nil {
		return Explanation{}, err
	}
	tref := store.AppRef(key, contract.EnvTest)
	if r.o.Policies == nil {
		return out, nil
	}
	tpol, ok := r.o.Policies.Policy(tref)
	if !ok || tpol == nil {
		return out, nil
	}
	tn, err := store.AppNamesFor(tref)
	if err != nil {
		return Explanation{}, err
	}
	test, err := r.explainEnv(ctx, tpol, tn, userID)
	if err != nil {
		return Explanation{}, err
	}
	// 隐式 rol_admin：正式版负责人或开发者（第 6.20.6 节）
	var implicit []RoleSource
	for _, er := range out.Roles {
		if er.ID == AdminRoleID || er.ID == DeveloperRoleID {
			implicit = append(implicit, RoleSource{Type: "implicit", ID: er.ID, Name: "正式版" + er.Title})
		}
	}
	if len(implicit) > 0 {
		merged := false
		for i := range test {
			if test[i].ID == AdminRoleID {
				test[i].Sources = append(test[i].Sources, implicit...)
				merged = true
			}
		}
		if !merged {
			adm, _ := tpol.Role(AdminRoleID)
			test = append([]ExplainedRole{{ID: AdminRoleID, Name: adm.Name, Title: adm.Title, Level: adm.Level, Sources: implicit}}, test...)
		}
	}
	out.Test = test
	return out, nil
}

// explainEnv 读取一个环境中用户的绑定，按策略中的角色顺序组织；已不在 DSL 中的角色忽略。
func (r *Roles) explainEnv(ctx context.Context, pol *Policy, n store.AppNames, userID uuid.UUID) ([]ExplainedRole, error) {
	type binding struct {
		role, typ string
		subject   uuid.UUID
		sub       bool
		scope     *uuid.UUID
	}
	var bs []binding
	err := store.InTx(ctx, r.o.DB, store.TxOptions{Role: n.RWRole, ReadOnly: true, Session: store.SystemSession("")},
		func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, sqlFor("explain_bindings", n), userID)
			if err != nil {
				return err
			}
			var b binding
			_, err = pgx.ForEachRow(rows, []any{&b.role, &b.typ, &b.subject, &b.sub, &b.scope}, func() error {
				x := b
				if b.scope != nil {
					s := *b.scope
					x.scope = &s
				}
				bs = append(bs, x)
				return nil
			})
			return err
		})
	if err != nil {
		return nil, fmt.Errorf("读取用户 %s 在应用 %s 的角色来源: %w", userID, n.Ref, err)
	}
	ms := make([]roleMember, 0, len(bs))
	for _, b := range bs {
		m := roleMember{SubjectType: b.typ, SubjectID: b.subject, IncludeSubDepartments: b.sub, ScopeDepartmentID: b.scope}
		ms = append(ms, m)
	}
	if err := r.fillNames(ctx, &contract.Call{}, ms); err != nil {
		return nil, err
	}
	byRole := map[string][]RoleSource{}
	for i, b := range bs {
		src := RoleSource{Type: b.typ, ID: b.subject.String(), Name: ms[i].DisplayName, IncludeSubDepartments: b.sub}
		if ms[i].ScopeDepartmentName != nil {
			src.ScopeDepartmentName = *ms[i].ScopeDepartmentName
		}
		byRole[b.role] = append(byRole[b.role], src)
	}
	out := []ExplainedRole{}
	for _, role := range pol.Roles() {
		if srcs, ok := byRole[role.ID]; ok {
			out = append(out, ExplainedRole{ID: role.ID, Name: role.Name, Title: RoleTitle(role), Level: role.Level, Sources: srcs})
		}
	}
	return out, nil
}

const explainOut = `{"type":"object","properties":{"user":{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"displayName":{"type":"string"}},"required":["id","displayName"]},` +
	`"roles":{"type":"array","items":` + explainedRoleSchema + `},"test":{"type":"array","items":` + explainedRoleSchema + `},` +
	`"canUse":{"type":"boolean"},"reason":{"type":"string"}},"required":["user","roles","canUse"]}`

const explainedRoleSchema = `{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"title":{"type":"string"},` +
	`"level":{"type":"string","enum":["owner","developer","biz_admin","business"]},"sources":{"type":"array","items":{"type":"object","properties":{` +
	`"type":{"type":"string","enum":["user","group","department","implicit"]},"id":{"type":"string"},"name":{"type":"string"},` +
	`"includeSubDepartments":{"type":"boolean"},"scopeDepartmentName":{"type":"string"}},"required":["type"]}}},"required":["id","name","title","level","sources"]}`

func (r *Roles) explainSpec(app, key string) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: key + ".role.explain", Scope: contract.ScopeApp, App: key, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: "查看某人的应用角色", Description: "回答 \"他为什么能 / 不能用这个应用\"：返回某人在本应用的有效角色与来源（直接授予、经用户组、经部门，" +
			"测试版中由正式版负责人 / 开发者隐式获得）；没有任何角色时 canUse 为 false 并给出原因。",
		Input:       objectSchema(`"userId":{"type":"string","format":"uuid","description":"要查看的用户 ID"}`, []string{"userId"}, true),
		Output:      json.RawMessage(explainOut),
		Examples:    []contract.Example{{Title: "查看张三的角色", Input: json.RawMessage(`{"userId":"` + exampleRoleUserID + `"}`)}},
		Annotations: contract.Annotations{ReadOnly: true, Idempotent: true}, Risk: contract.RiskLow, Confirm: contract.ConfirmNone,
		Tier: contract.TierExtended, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return r.explain(ctx, app, c) },
	}
}

func (r *Roles) explain(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID string `json:"userId"`
	}
	if err := decodeCall(c, &in); err != nil {
		return nil, err
	}
	uid, err := uuid.Parse(in.UserID)
	if err != nil {
		return nil, fieldError("userId", "format", "用户 ID 必须是 uuid")
	}
	if _, _, err := r.appCtx(app); err != nil {
		return nil, err
	}
	var name string
	err = store.InTx(ctx, r.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true, Session: platformSession(c)},
		func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT display_name FROM platform.users WHERE id = $1`, uid).Scan(&name)
		})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fieldError("userId", "not_found", "用户不存在")
	}
	if err != nil {
		return nil, fmt.Errorf("读取用户: %w", err)
	}
	ex, err := r.Explain(ctx, app, uid)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"user": map[string]any{"id": uid.String(), "displayName": name}, "roles": ex.Roles, "canUse": len(ex.Roles) > 0}
	if ex.Test != nil {
		out["test"] = ex.Test
	}
	if len(ex.Roles) == 0 {
		out["reason"] = "他不在本应用的任何角色中"
	}
	return &contract.Result{Value: out}, nil
}

// AssignOwnerCapability 是 AssignOwner 写入应用审计时的能力 ID（平台能力，ADR-235）。
const AssignOwnerCapability = "platform.app.assign_owner"

// AssignOwner 把 userID 直接绑定为应用负责人（rol_admin，幂等：created = false 表示已是），同事务 NOTIFY roles_changed
// 与应用审计（操作人 actor、原因 reason）。app 为正式版 key；用户不存在为 validation_failed，应用不存在为 not_found。
func (r *Roles) AssignOwner(ctx context.Context, app string, userID, actor uuid.UUID, reason, requestID string) (bool, error) {
	key, _ := store.SplitAppRef(app)
	_, n, err := r.appCtx(key)
	if err != nil {
		return false, err
	}
	args, _ := json.Marshal(map[string]any{"app": key, "userId": userID.String(), "reason": reason})
	c := &contract.Call{CapabilityID: AssignOwnerCapability, Principal: &contract.Principal{UserID: actor}, Args: args, RequestID: requestID}
	var exists bool
	if err := store.InTx(ctx, r.o.DB, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true, Session: platformSession(c)},
		func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, rolesSQL["user_exists"], userID).Scan(&exists)
		}); err != nil {
		return false, fmt.Errorf("检查用户是否存在: %w", err)
	}
	if !exists {
		return false, fieldError("userId", "not_found", "用户不存在")
	}
	res, err := r.mutate(ctx, key, n, c, func(ctx context.Context, tx pgx.Tx, now time.Time) (any, error) {
		var created bool
		if err := tx.QueryRow(ctx, sqlFor("bind", n), AdminRoleID, "user", userID, false, actor, now, nil, false).Scan(&created); err != nil {
			return nil, fmt.Errorf("写 role_binding: %w", err)
		}
		return map[string]any{"app": key, "userId": userID.String(), "created": created}, nil
	})
	if err != nil {
		return false, err
	}
	m, _ := res.Value.(map[string]any)
	created, _ := m["created"].(bool)
	return created, nil
}

// OwnerCount 返回应用当前应用负责人（rol_admin）的有效人数（与 "最后一个负责人" 同口径），给 /admin/apps 与 doctor。
func (r *Roles) OwnerCount(ctx context.Context, app string) (int, error) {
	key, _ := store.SplitAppRef(app)
	n, err := store.AppNamesFor(key)
	if err != nil {
		return 0, contract.Wrap(contract.CodeNotFound, err, "应用不存在")
	}
	return r.ownerCount(ctx, n)
}

func (r *Roles) ownerCount(ctx context.Context, n store.AppNames) (int, error) {
	var cnt int
	err := store.InTx(ctx, r.o.DB, store.TxOptions{Role: n.RWRole, ReadOnly: true, Session: store.SystemSession("")},
		func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, sqlFor("owner_count", n)).Scan(&cnt)
		})
	if err != nil {
		return 0, fmt.Errorf("统计应用 %s 的负责人: %w", n.Ref, err)
	}
	return cnt, nil
}

// OwnerStats 是应用负责人的统计（doctor app_owner_hygiene，第 15.2.1 节）。
type OwnerStats struct {
	Count    int // 有效负责人人数（同 OwnerCount）
	Indirect int // 经用户组或部门授予负责人的绑定数
}

// OwnerStats 返回应用负责人的人数与经用户组 / 部门授予的绑定数。
func (r *Roles) OwnerStats(ctx context.Context, app string) (OwnerStats, error) {
	key, _ := store.SplitAppRef(app)
	n, err := store.AppNamesFor(key)
	if err != nil {
		return OwnerStats{}, contract.Wrap(contract.CodeNotFound, err, "应用不存在")
	}
	var st OwnerStats
	err = store.InTx(ctx, r.o.DB, store.TxOptions{Role: n.RWRole, ReadOnly: true, Session: store.SystemSession("")},
		func(ctx context.Context, tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, sqlFor("owner_count", n)).Scan(&st.Count); err != nil {
				return err
			}
			return tx.QueryRow(ctx, sqlFor("owner_indirect", n)).Scan(&st.Indirect)
		})
	if err != nil {
		return OwnerStats{}, fmt.Errorf("统计应用 %s 的负责人: %w", key, err)
	}
	return st, nil
}
