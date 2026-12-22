package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

//go:embed perm.sql
var permSQLText string

var permSQL = parseNamedSQL(permSQLText)

func permQ(name string) string { return namedQ(permSQL, "perm.sql", name) }

// AppRoleSource 是有效角色的一个来源（第 8.3.1 节 role.explain，ADR-239）。
type AppRoleSource struct {
	Type                  string `json:"type"` // user | group | department | implicit
	ID                    string `json:"id,omitempty"`
	Name                  string `json:"name,omitempty"`
	IncludeSubDepartments bool   `json:"includeSubDepartments,omitempty"`
	ScopeDepartmentName   string `json:"scopeDepartmentName,omitempty"`
}

// ExplainedAppRole 是用户在应用中的一个有效角色及其来源。
type ExplainedAppRole struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Title   string          `json:"title"`
	Level   string          `json:"level"` // owner | developer | biz_admin | business
	Sources []AppRoleSource `json:"sources"`
}

// AppRoleExplanation 是用户在应用（正式版）中的有效角色与来源；Test 为测试版（测试环境未就绪时为 nil）。
type AppRoleExplanation struct {
	Roles []ExplainedAppRole `json:"roles"`
	Test  []ExplainedAppRole `json:"test,omitempty"`
}

// AppRoleAdmin 是平台对应用角色的管理入口（platform → authz 注入边，cmd/zeokeel 以 authz.Roles 适配，wire_perm.go）。
// 应用的角色或系统表不存在时返回的错误应包装原始 PG 错误（platform 据此把应用视为未就绪并跳过）。
type AppRoleAdmin interface {
	// Explain 返回用户在应用中的有效角色与来源（platform.user.app_access、platform.me.permissions）。
	Explain(ctx context.Context, app string, userID uuid.UUID) (AppRoleExplanation, error)
	// AssignOwner 把用户直接绑定为应用负责人（幂等，created = false 表示已是），同事务写应用审计（platform.app.assign_owner）。
	AssignOwner(ctx context.Context, app string, userID, actor uuid.UUID, reason, requestID string) (created bool, err error)
	// OwnerCount 返回应用当前负责人人数（与 "最后一个负责人" 同口径）。
	OwnerCount(ctx context.Context, app string) (int, error)
}

func (s *Service) roleAdmin() (AppRoleAdmin, error) {
	if s.d.RoleAdmin == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "应用角色管理服务未启用")
	}
	return s.d.RoleAdmin, nil
}

// explainApp 调用 Explain；应用未就绪时返回 ErrAppNotReady。
func (s *Service) explainApp(ctx context.Context, ra AppRoleAdmin, app string, user uuid.UUID) (AppRoleExplanation, error) {
	ex, err := ra.Explain(ctx, app, user)
	if appMissing(err) || isCodeErr(err, contract.CodeNotFound) {
		// 应用系统表不存在或权限快照未加载（未发布）：视为未就绪，调用方跳过或回退
		return ex, fmt.Errorf("应用 %s: %w", app, ErrAppNotReady)
	}
	if err != nil {
		return ex, fmt.Errorf("解释应用 %s 的角色: %w", app, err)
	}
	return ex, nil
}

// ---- 平台权限集（platform.me.permissions，ADR-232）----

// 计费视图（第 8.11.1 节 ③）。
const (
	BillingViewFull     = "full"
	BillingViewDept     = "dept"
	BillingViewReadonly = "readonly"
	BillingViewSelf     = "self"
)

// MCP 访问限制视图（第 8.11.1 节 ①）。
const (
	MCPAccessAll  = "all"
	MCPAccessExt  = "ext"
	MCPAccessNone = "none"
)

// adminOnlyAbilities 是只给 platform_admin 的界面入口（第 8.11 节 "平台权限集"）。
var adminOnlyAbilities = []string{
	"admin.overview", "admin.apps", "admin.app.takeover",
	"admin.companies", "admin.positions", "admin.handover", "admin.calendars", "admin.idp", "admin.oauth",
	"admin.settings", "admin.system", "admin.announce", "admin.jobs", "admin.assistant", "admin.ai", "admin.runtime", "admin.browser",
	"admin.bots", // 企业机器人（第 23 章 5.7.5，ADR-394）
}

// selfAbilities 是任何已登录用户都有的个人设置入口（ADR-236）。
var selfAbilities = []string{"me.mcp", "me.browser", "me.skills", "me.usage", "me.connections", "me.tokens"}

// PermissionView 是平台角色决定的界面可见性（abilities、billing、mcpAccess），纯函数，前后端共用一张表。
type PermissionView struct {
	Abilities []string
	Billing   string
	MCPAccess string
}

// PermissionViewFor 按平台角色计算第 8.11 节 "平台权限集"。
func PermissionViewFor(platformRoles []string) PermissionView {
	admin := slices.Contains(platformRoles, RolePlatformAdmin)
	org := slices.Contains(platformRoles, RoleOrgAdmin)
	aud := slices.Contains(platformRoles, RoleAuditor)
	creator := slices.Contains(platformRoles, RoleAppCreator)
	var ab []string
	if admin || creator {
		ab = append(ab, "build", "app.create")
	}
	if admin {
		ab = append(ab, adminOnlyAbilities...)
	}
	if admin || org {
		ab = append(ab, "admin.users", "admin.departments", "admin.groups", "admin.roles", "admin.mcp", "admin.skills", "admin.usage")
	}
	if admin || org || aud {
		ab = append(ab, "admin.billing", "admin.audit")
	}
	ab = append(ab, selfAbilities...)
	slices.Sort(ab)
	v := PermissionView{Abilities: ab, Billing: BillingViewSelf, MCPAccess: MCPAccessNone}
	switch {
	case admin:
		v.Billing, v.MCPAccess = BillingViewFull, MCPAccessAll
	case org:
		v.Billing, v.MCPAccess = BillingViewDept, MCPAccessExt
	case aud:
		v.Billing = BillingViewReadonly
	}
	return v
}

// appRoleBrief 是 platform.me.permissions 中的角色摘要（不含来源）。
type appRoleBrief struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Title string `json:"title"`
	Level string `json:"level"`
}

type permApp struct {
	Key     string         `json:"key"`
	Name    string         `json:"name"`
	Roles   []appRoleBrief `json:"roles"`
	Use     bool           `json:"use"`
	Test    bool           `json:"test"`
	Owner   bool           `json:"owner"`
	Develop bool           `json:"develop"`
	Manage  bool           `json:"manage"`
	AllData bool           `json:"allData"`
}

type idName struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// builtinRoleBriefs 是内置角色的固定摘要（RoleAdmin 未注入时的回退，第 8.3.1 节）。
// bounded: 只读常量表，初始化后不再写入。
var builtinRoleBriefs = map[string]appRoleBrief{
	store.RoleAdminID:     {ID: store.RoleAdminID, Name: "admin", Title: "应用负责人", Level: "owner"},
	store.RoleDeveloperID: {ID: store.RoleDeveloperID, Name: "developer", Title: "应用开发者", Level: "developer"},
	store.RoleBizAdminID:  {ID: store.RoleBizAdminID, Name: "biz_admin", Title: "业务管理员", Level: "biz_admin"},
}

// bounded: 只读常量表，初始化后不再写入。
var builtinRoleOrder = map[string]int{store.RoleAdminID: 0, store.RoleDeveloperID: 1, store.RoleBizAdminID: 2}

// sortRoleBriefs：内置角色在前（负责人、开发者、业务管理员），其余保持原顺序。
func sortRoleBriefs(rs []appRoleBrief) {
	slices.SortStableFunc(rs, func(a, b appRoleBrief) int {
		ra, oka := builtinRoleOrder[a.ID]
		rb, okb := builtinRoleOrder[b.ID]
		switch {
		case oka && okb:
			return ra - rb
		case oka:
			return -1
		case okb:
			return 1
		}
		return 0
	})
}

func (s *Service) mePermissions(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if c.Principal == nil {
		return nil, contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	me := c.Principal.UserID
	sub, err := s.Subject(ctx, me)
	if err != nil {
		return nil, err
	}
	roles := sub.PlatformRoles
	if roles == nil {
		roles = []string{}
	}
	view := PermissionViewFor(roles)
	scope := []idName{}
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		sc, _, err := loadAdminScope(ctx, tx, me)
		if err != nil {
			return err
		}
		if sc != nil {
			rows, err := tx.Query(ctx, permQ("org_scope_roots"), sc.roots)
			if err != nil {
				return err
			}
			if scope, err = pgx.CollectRows(rows, pgx.RowToStructByPos[idName]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out, err := s.myPermApps(ctx, me)
	if err != nil {
		return nil, err
	}
	return result(map[string]any{
		"platformRoles": roles, "abilities": view.Abilities, "orgScope": scope,
		"billing": view.Billing, "mcpAccess": view.MCPAccess, "apps": out,
	}), nil
}

// myPermApps 返回本人有正式版或测试版权限的应用及其角色（"我的权限" 与助理的【当前信息】共用）。
func (s *Service) myPermApps(ctx context.Context, me uuid.UUID) ([]permApp, error) {
	var apps []*AppRecord
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+appCols+` FROM platform.app WHERE status = 'active' ORDER BY key`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanApp(rows)
			if err != nil {
				return err
			}
			apps = append(apps, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := []permApp{}
	for _, a := range apps {
		acc, err := s.appAccess(ctx, a, me)
		if err != nil {
			return nil, err
		}
		if !acc.Prod && !acc.Test {
			continue
		}
		briefs, err := s.roleBriefs(ctx, a.Key, me)
		if err != nil {
			return nil, err
		}
		out = append(out, permApp{Key: a.Key, Name: a.Name, Roles: briefs, Use: acc.Prod, Test: acc.Test,
			Owner: acc.Owner, Develop: acc.Develop, Manage: acc.Manage, AllData: acc.Manage})
	}
	return out, nil
}

// roleBriefs 返回用户在应用正式版中的角色摘要：有 RoleAdmin 时取 Explain（含业务角色名称），否则只给内置角色。
func (s *Service) roleBriefs(ctx context.Context, app string, user uuid.UUID) ([]appRoleBrief, error) {
	out := []appRoleBrief{}
	if ra := s.d.RoleAdmin; ra != nil {
		ex, err := s.explainApp(ctx, ra, app, user)
		if err != nil && !errors.Is(err, ErrAppNotReady) {
			return nil, err
		}
		if err == nil {
			for _, r := range ex.Roles {
				out = append(out, appRoleBrief{ID: r.ID, Name: r.Name, Title: r.Title, Level: r.Level})
			}
			sortRoleBriefs(out)
			return out, nil
		}
		// 权限快照未加载：回退为只按角色 ID 给出（内置角色有固定名称）
	}
	ids, err := s.appRoleIDs(ctx, app, user)
	if errors.Is(err, ErrAppNotReady) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		b, ok := builtinRoleBriefs[id]
		if !ok {
			b = appRoleBrief{ID: id, Name: id, Title: id, Level: "business"}
		}
		out = append(out, b)
	}
	sortRoleBriefs(out)
	return out, nil
}

// ---- platform.user.app_access（ADR-239）----

type userAppAccess struct {
	Key   string             `json:"key"`
	Name  string             `json:"name"`
	Roles []ExplainedAppRole `json:"roles"`
	Test  []ExplainedAppRole `json:"test,omitempty"`
}

func (s *Service) userAppAccess(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID uuid.UUID `json:"userId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.UserID == uuid.Nil {
		return nil, validation("userId", reasonRequired, "缺少 userId")
	}
	ra, err := s.roleAdmin()
	if err != nil {
		return nil, err
	}
	var apps [][2]string
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, permQ("user_exists"), in.UserID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return notFound("用户")
		}
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return err
		}
		if !admin && sc == nil {
			return errOutOfScope()
		}
		if err := sc.checkUserVisible(ctx, tx, in.UserID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, permQ("apps_with_roles"))
		if err != nil {
			return err
		}
		apps, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]string, error) {
			var a [2]string
			err := r.Scan(&a[0], &a[1])
			return a, err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	out := []userAppAccess{}
	for _, a := range apps {
		ex, err := s.explainApp(ctx, ra, a[0], in.UserID)
		if errors.Is(err, ErrAppNotReady) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(ex.Roles) == 0 && len(ex.Test) == 0 {
			continue
		}
		roles := ex.Roles
		if roles == nil {
			roles = []ExplainedAppRole{}
		}
		out = append(out, userAppAccess{Key: a[0], Name: a[1], Roles: roles, Test: ex.Test})
	}
	return result(map[string]any{"apps": out}), nil
}

// ---- platform.app.assign_owner（接管应用，ADR-235）----

type assignOwnerArgs struct {
	App    string    `json:"app"`
	UserID uuid.UUID `json:"userId"`
	Reason string    `json:"reason"`
}

func decodeAssignOwner(c *contract.Call) (assignOwnerArgs, error) {
	var in assignOwnerArgs
	if err := decodeArgs(c, &in); err != nil {
		return in, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.App == "" {
		return in, validation("app", reasonRequired, "缺少应用")
	}
	if in.UserID == uuid.Nil {
		return in, validation("userId", reasonRequired, "缺少要设为负责人的用户")
	}
	if n := utf8.RuneCountInString(in.Reason); n < 1 || n > 200 {
		return in, validation("reason", reasonInvalid, "请填写接管原因（1–200 字）")
	}
	return in, nil
}

// assignOwnerTarget 校验应用与用户：应用为 active 或 disabled；用户存在、active、不是服务账号。返回应用名与用户显示名。
func assignOwnerTarget(ctx context.Context, tx pgx.Tx, in assignOwnerArgs) (*AppRecord, string, error) {
	a, err := loadApp(ctx, tx, in.App, false)
	if err != nil {
		return nil, "", err
	}
	if a.Status != AppActive && a.Status != AppDisabled {
		return nil, "", validation("app", reasonInvalid, "应用当前状态为 "+a.Status+"，不能接管")
	}
	var name, status string
	var service bool
	err = tx.QueryRow(ctx, permQ("user_display"), in.UserID).Scan(&name, &status, &service)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", validation("userId", reasonNotFound, "用户不存在")
	}
	if err != nil {
		return nil, "", err
	}
	if status != UserActive || service {
		return nil, "", validation("userId", reasonInvalid, "只能把在职的普通用户设为应用负责人")
	}
	return a, name, nil
}

// requireAssignOwner：接管应用只限平台管理员（Authorize 与 handler 共用）。
func (s *Service) requireAssignOwner(ctx context.Context, p *contract.Principal) error {
	if p == nil {
		return contract.Errorf(contract.CodeForbidden, "需要登录")
	}
	return s.requirePlatformAdmin(ctx, p.UserID, "只有平台管理员可以接管应用")
}

func (s *Service) appAssignOwnerDryRun(ctx context.Context, c *contract.Call) (string, error) {
	in, err := decodeAssignOwner(c)
	if err != nil {
		return "", err
	}
	ra, err := s.roleAdmin()
	if err != nil {
		return "", err
	}
	var a *AppRecord
	var name string
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		a, name, err = assignOwnerTarget(ctx, tx, in)
		return err
	})
	if err != nil {
		return "", err
	}
	n, err := ra.OwnerCount(ctx, a.Key)
	if err != nil {
		return "", fmt.Errorf("读取负责人人数: %w", err)
	}
	return fmt.Sprintf("把 %s 设为「%s」的应用负责人：他将能修改应用结构、管理全部成员、查看和修改全部数据。该应用当前有 %d 位负责人。\n\n原因：%s",
		name, a.Name, n, in.Reason), nil
}

func (s *Service) appAssignOwner(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.requireAssignOwner(ctx, c.Principal); err != nil {
		return nil, err
	}
	in, err := decodeAssignOwner(c)
	if err != nil {
		return nil, err
	}
	ra, err := s.roleAdmin()
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		a, _, err := assignOwnerTarget(ctx, tx, in)
		if err != nil {
			return nil, err
		}
		// 应用绑定与应用审计在 authz 的应用事务中完成（幂等）；本事务只记平台审计。
		created, err := ra.AssignOwner(ctx, a.Key, in.UserID, c.Principal.UserID, in.Reason, c.RequestID)
		if err != nil {
			return nil, fmt.Errorf("设为应用负责人: %w", err)
		}
		return &outcome{Value: map[string]any{"app": a.Key, "userId": in.UserID, "created": created}}, nil
	})
}

func (s *Service) permSpecs() []contract.CapabilitySpec {
	roleBrief := `{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"title":{"type":"string"},"level":{"type":"string","enum":["owner","developer","biz_admin","business"]}},"required":["id","name","title","level"]}`
	permOut := outSchema(`"platformRoles":{"type":"array","items":{"type":"string"}},`+
		`"abilities":{"type":"array","items":{"type":"string"},"description":"界面入口开关（第 8.11 节 平台权限集）"},`+
		`"orgScope":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"name":{"type":"string"}},"required":["id","name"]}},`+
		`"billing":{"type":"string","enum":["full","dept","readonly","self"]},"mcpAccess":{"type":"string","enum":["all","ext","none"]},`+
		`"apps":{"type":"array","items":{"type":"object","properties":{"key":{"type":"string"},"name":{"type":"string"},"roles":{"type":"array","items":`+roleBrief+`},`+
		`"use":{"type":"boolean"},"test":{"type":"boolean"},"owner":{"type":"boolean"},"develop":{"type":"boolean"},"manage":{"type":"boolean"},"allData":{"type":"boolean"}},`+
		`"required":["key","name","roles","use","test","owner","develop","manage","allData"]}}`,
		"platformRoles", "abilities", "orgScope", "billing", "mcpAccess", "apps")
	me := querySpec("platform.me.permissions", "我的权限",
		"返回本人在界面上可见的入口与应用权限：platformRoles（我的身份）、abilities（平台入口开关）、orgScope（分级管理员的管理范围）、"+
			"billing（用量与计费视图：full 全部 / dept 所辖部门 / readonly 只读 / self 本人）、mcpAccess（MCP 访问限制：all / ext 仅外部服务 / none）、"+
			"apps（本人有角色的应用：use 正式版、test 测试版、owner 负责人、develop 负责人或开发者、manage 负责人或业务管理员、allData 可看全部数据）。只用于决定界面可见性，授权以服务端为准。",
		"", permOut, s.mePermissions,
		ex("业务管理员", `{}`, `{"platformRoles":[],"abilities":["me.browser","me.connections","me.mcp","me.skills","me.tokens","me.usage"],"orgScope":[],"billing":"self","mcpAccess":"none","apps":[{"key":"asset","name":"固定资产","roles":[{"id":"rol_biz_admin","name":"biz_admin","title":"业务管理员","level":"biz_admin"}],"use":true,"test":false,"owner":false,"develop":false,"manage":true,"allData":true}]}`))

	srcS := `{"type":"object","properties":{"type":{"type":"string","enum":["user","group","department","implicit"]},"id":{"type":"string"},"name":{"type":"string"},"includeSubDepartments":{"type":"boolean"},"scopeDepartmentName":{"type":"string"}},"required":["type"]}`
	explained := `{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"title":{"type":"string"},"level":{"type":"string"},"sources":{"type":"array","items":` + srcS + `}},"required":["id","name","title","level","sources"]}`
	access := querySpec("platform.user.app_access", "人员的应用与角色",
		"列出某人在各应用中的有效角色与来源（直接授予、经用户组、经部门、测试版中由正式版负责人 / 开发者隐式获得），用于回答 \"他为什么能 / 不能用某应用\"。"+
			"只列出有角色的应用；平台管理员可查任何人，分级管理员只能查管理范围内的人员。",
		prop("userId", uuidType),
		outSchema(`"apps":{"type":"array","items":{"type":"object","properties":{"key":{"type":"string"},"name":{"type":"string"},"roles":{"type":"array","items":`+explained+`},"test":{"type":"array","items":`+explained+`}},"required":["key","name","roles"]}}`, "apps"),
		s.userAppAccess,
		ex("查看张三的应用", `{"userId":"`+exUserZhang+`"}`, `{"apps":[{"key":"crm","name":"客户管理","roles":[{"id":"rol_developer","name":"developer","title":"应用开发者","level":"developer","sources":[{"type":"group","id":"`+exGroupProj+`","name":"信息化组"}]}]}]}`))
	access.Input = json.RawMessage(objSchema(prop("userId", uuidType), "userId"))

	assign := mutationSpec("platform.app.assign_owner", "接管应用",
		"把指定用户（可以是自己）直接设为应用负责人（已是负责人时不变）：负责人可以修改应用结构、管理全部成员、查看和修改全部数据。"+
			"用于原负责人全部离职、长期不在或紧急处置；仅平台管理员，需要重新认证与人工确认，原因必填，平台审计与应用审计各记一条。",
		contract.RiskCritical, false,
		prop("app", `{"type":"string","minLength":1,"maxLength":63}`)+","+prop("userId", uuidType)+","+
			prop("reason", `{"type":"string","minLength":1,"maxLength":200,"description":"接管原因（1–200 字），写入审计"}`),
		outSchema(`"app":{"type":"string"},"userId":{"type":"string","format":"uuid"},"created":{"type":"boolean","description":"false 表示他已是负责人"}`, "app", "userId", "created"),
		[]string{"app", "userId", "reason"}, s.appAssignOwner,
		ex("原负责人离职，由张三接管", `{"app":"crm","userId":"`+exUserZhang+`","reason":"原负责人离职"}`, `{"app":"crm","userId":"`+exUserZhang+`","created":true}`))
	assign.DryRun = s.appAssignOwnerDryRun
	assign.Authorize = func(ctx context.Context, p *contract.Principal, _ json.RawMessage) error {
		return s.requireAssignOwner(ctx, p)
	}
	return []contract.CapabilitySpec{me, access, assign}
}

// isCodeErr 报告 err 链中是否有给定错误码的 contract.Error。
func isCodeErr(err error, code contract.Code) bool {
	var ce *contract.Error
	return errors.As(err, &ce) && ce.Code == code
}
