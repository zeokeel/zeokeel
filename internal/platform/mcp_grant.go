package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// MCP 访问限制（原称 "MCP 按人授权"，第 8.11.1 节、第 20.4.1 节，ADR-160、ADR-233）。

//
// platform.mcp_grant 按用户 / 用户组 / 部门授予某应用（或全部应用、外部服务 ext:<prefix>）的最高接入阶段。
// 用户生效值 = min(应用 stage, 客户端策略 stage, 所有匹配 grant 的 max_stage)。授权只用于收紧（决策 P2、ADR-198）：
// 没有任何匹配 grant 时不收紧（按 write 参与合并，即生效值取应用 stage / 外部服务默认可用），升级不会让既有调用变 forbidden。
// 多条匹配时取最严（与第 8.3 节角色并集语义相反）：stage 取最小值，tool_filter 取交集式最严
// （allow 取交集、任一条缺省为不限；deny 取并集）。
//
// grant.app IS NULL 表示「全部应用与外部服务」的收紧规则，覆盖之后新建的目标（ADR-198 起不再按创建时间截止：
// 授权不能放宽，覆盖新目标只会更严）。
//
// 同一 (subject_type, subject_id, app) 重复 set 是管理员显式替换：maxStage / toolFilter /
// includeSubDepartments 按本次输入保存（允许放宽，也允许清空 toolFilter）；id、createdBy、createdAt 保留。

const (
	GrantSubjectUser       = "user"
	GrantSubjectGroup      = "group"
	GrantSubjectDepartment = "department"
)

// grantTargetExt 用于外部服务授权目标（grant.app = ext:<prefix>，对应能力 platform.ext.<prefix>.*）。
const grantTargetExt = "ext:"

var (
	grantAppKeyRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,23}$`)
	grantExtRe    = regexp.MustCompile(`^ext:[a-z][a-z0-9]{1,15}$`)
	grantToolRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// GrantToolFilter 是 tool_filter 列的结构：{"allow":[...],"deny":[...]}。
// Allow 为 nil 表示不做白名单限制；非 nil（含空切片）表示只允许其中的条目（空 = 全部不允许）。
// Deny 中的条目一律拒绝。条目可以是能力 ID、MCP 工具名，或外部服务工具键。
type GrantToolFilter struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// MarshalJSON 区分 Allow 为 nil（不限制，省略字段）与非 nil 空切片（允许列表为空，输出 []），
// 避免把「两条 grant 的 allow 交集为空」误显示为「不限制」。
func (f GrantToolFilter) MarshalJSON() ([]byte, error) {
	type wire struct {
		Allow *[]string `json:"allow,omitempty"`
		Deny  []string  `json:"deny,omitempty"`
	}
	w := wire{Deny: f.Deny}
	if f.Allow != nil {
		a := f.Allow
		w.Allow = &a
	}
	return json.Marshal(w)
}

// GrantLimitInfo 是按人授权对某用户访问某个目标（应用 key 或 ext:<prefix>）的合并限制，与 registry.GrantLimit 同构。
type GrantLimitInfo struct {
	// Stage 为所有匹配 grant 的 max_stage 最小值；没有匹配 grant 时为 write（授权只收紧，ADR-198）。
	Stage string
	// Allow 为 nil 表示不限；非 nil（含空）表示白名单。
	Allow []string
	Deny  []string
}

type mcpGrantOut struct {
	ID                    uuid.UUID        `json:"id"`
	SubjectType           string           `json:"subjectType"`
	SubjectID             uuid.UUID        `json:"subjectId"`
	SubjectName           string           `json:"subjectName"`
	IncludeSubDepartments bool             `json:"includeSubDepartments"`
	App                   *string          `json:"app"`
	MaxStage              string           `json:"maxStage"`
	ToolFilter            *GrantToolFilter `json:"toolFilter"`
	CreatedBy             uuid.UUID        `json:"createdBy"`
	CreatedAt             time.Time        `json:"createdAt"`
}

const (
	mcpGrantToolFilterSchema = `{"type":["object","null"],"properties":{"allow":{"type":"array","maxItems":200,"items":{"type":"string","minLength":1,"maxLength":128}},"deny":{"type":"array","maxItems":200,"items":{"type":"string","minLength":1,"maxLength":128}}},"additionalProperties":false}`
	mcpGrantToolFilterProps  = `{"type":["object","null"],"properties":{"allow":{"type":"array","items":{"type":"string"}},"deny":{"type":"array","items":{"type":"string"}}},"additionalProperties":false}`
	mcpGrantItemSchema       = `"id":{"type":"string","format":"uuid"},"subjectType":{"type":"string","enum":["user","group","department"]},` +
		`"subjectId":{"type":"string","format":"uuid"},"subjectName":{"type":"string"},"includeSubDepartments":{"type":"boolean"},` +
		`"app":{"type":["string","null"]},"maxStage":{"type":"string","enum":["off","readonly","write_confirm","write"]},` +
		`"toolFilter":` + mcpGrantToolFilterProps + `,"createdBy":{"type":"string","format":"uuid"},"createdAt":` + dateTime
)

var mcpGrantItemOut = outSchema(mcpGrantItemSchema, "id", "subjectType", "subjectId", "subjectName", "includeSubDepartments",
	"app", "maxStage", "toolFilter", "createdBy", "createdAt")

// mcpGrantAppIn 是 set 的 app 字段：应用 key 或 ext:<外部服务前缀>；省略或 null 为全部应用。
const mcpGrantAppIn = `{"type":["string","null"],"minLength":1,"maxLength":32,"pattern":"^([a-z][a-z0-9]{1,23}|ext:[a-z][a-z0-9]{1,15})$","description":"应用 key 或 ext:<外部服务前缀>（外部服务指 platform.ext.<前缀>.* 能力）；省略或 null 表示全部应用（不自动覆盖之后新建的应用）"}`

func (s *Service) mcpGrantSpecs() []contract.CapabilitySpec {
	idIn := prop("id", `{"type":"string","format":"uuid"}`)
	subjectIn := prop("subjectType", `{"type":"string","enum":["user","group","department"]}`) + "," + prop("subjectId", uuidType)
	list := querySpec("platform.mcp.grant.list", "MCP 访问限制列表",
		"列出 MCP 访问限制（platform.mcp_grant，只收紧、不授予任何权限）：某主体（用户/用户组/部门）对某应用、外部服务或全部目标的最高接入阶段与工具过滤。"+
			"可按主体类型、主体 ID、应用精确过滤；分级管理员（org_admin）只能看到管理范围内主体的 ext:<server> 限制，应用与全局限制仅平台管理员可见。",
		prop("subjectType", `{"type":"string","enum":["user","group","department"]}`)+","+prop("subjectId", uuidType)+","+
			prop("app", `{"type":"string","maxLength":64,"description":"按 grant.app 精确过滤（含 ext:<前缀>；不含 app 为 null 的全局限制）"}`),
		outSchema(`"items":{"type":"array","items":`+mcpGrantItemOut+`}`, "items"), s.mcpGrantList,
		ex("全部限制", `{}`, `{"items":[{"id":"`+exMCPGrant+`","subjectType":"user","subjectId":"`+exUserZhang+`","subjectName":"张三","includeSubDepartments":false,"app":"crm","maxStage":"readonly","toolFilter":null,"createdBy":"`+exAdminUser+`","createdAt":"2026-12-14T08:00:00Z"}]}`),
		ex("某用户对 CRM 的限制", `{"subjectType":"user","subjectId":"`+exUserZhang+`","app":"crm"}`, ""))
	get := querySpec("platform.mcp.grant.get", "MCP 访问限制详情", "按 ID 读取一条 MCP 访问限制；分级管理员（org_admin）只能读取管理范围内主体的 ext:<server> 限制，应用与全局限制仅平台管理员可读。",
		idIn, mcpGrantItemOut, s.mcpGrantGet,
		ex("读取限制", `{"id":"`+exMCPGrant+`"}`, `{"id":"`+exMCPGrant+`","subjectType":"user","subjectId":"`+exUserZhang+`","subjectName":"张三","includeSubDepartments":false,"app":"crm","maxStage":"readonly","toolFilter":null,"createdBy":"`+exAdminUser+`","createdAt":"2026-12-14T08:00:00Z"}`))
	get.Input = json.RawMessage(objSchema(idIn, "id"))

	// set：同一主体+应用已存在时按输入显式替换（允许放宽、清空 toolFilter）；生效值在多条匹配时取最严（第 8.11.1 节）。
	set := mutationSpec("platform.mcp.grant.set", "设置 MCP 访问限制",
		"为主体（用户/用户组/部门）设置对某应用、外部服务或全部目标的 MCP 最高接入阶段（off/readonly/write_confirm/write），并可带 tool_filter（allow/deny，只能收窄、不能放宽 stage）。"+
			"这是限制，不授予任何权限：实际生效阶段 = min(应用阶段, 客户端策略阶段, 该用户所有匹配限制的 max_stage 最小值)；没有任何匹配限制时按应用阶段生效。"+
			"app 省略表示全部应用与外部服务（含之后新建的）。限制对所有匹配的人一视同仁，包括设置者本人。"+
			"同一主体与同一应用重复 set 时按本次输入替换 maxStage、toolFilter 与 includeSubDepartments（允许显式放宽）；id/createdBy/createdAt 保留。"+
			"tool_filter 条目可以是能力 ID、MCP 工具名或外部工具键；allow:[] 表示全部不允许，缺省/null 表示不限。分级管理员（org_admin）只能管理管理范围内主体的 ext:<server> 限制，应用与全局限制由平台管理员管理，且不能修改平台管理员设置的限制。",
		contract.RiskHigh, true,
		subjectIn+","+prop("app", mcpGrantAppIn)+","+prop("maxStage", `{"type":"string","enum":["off","readonly","write_confirm","write"]}`)+","+
			prop("toolFilter", mcpGrantToolFilterSchema)+","+
			prop("includeSubDepartments", `{"type":"boolean","default":false,"description":"仅 department 主体可为 true：该部门及其全部下级部门的用户都匹配"}`),
		mcpGrantItemOut, []string{"subjectType", "subjectId", "maxStage"}, s.mcpGrantSet,
		ex("限制张三对 CRM 只读", `{"subjectType":"user","subjectId":"`+exUserZhang+`","app":"crm","maxStage":"readonly"}`, ""),
		ex("按部门（含下级部门）限制，禁止删除工具", `{"subjectType":"department","subjectId":"`+exDeptSales+`","app":"crm","maxStage":"write","includeSubDepartments":true,"toolFilter":{"deny":["crm.opportunity.delete"]}}`, ""))
	deleteSpec := mutationSpec("platform.mcp.grant.delete", "删除 MCP 访问限制",
		"删除一条 MCP 访问限制并返回被删除的项；删除后该主体不再受这条限制约束（其他匹配限制仍然生效；无匹配限制时按应用阶段生效）。分级管理员（org_admin）只能删除管理范围内主体的 ext:<server> 限制，不能删除平台管理员设置的限制。",
		contract.RiskHigh, true, idIn, mcpGrantItemOut, []string{"id"}, s.mcpGrantDelete,
		ex("删除限制", `{"id":"`+exMCPGrantDel+`"}`, `{"id":"`+exMCPGrantDel+`","subjectType":"user","subjectId":"`+exUserZhao+`","subjectName":"赵六","includeSubDepartments":false,"app":"oa","maxStage":"readonly","toolFilter":null,"createdBy":"`+exAdminUser+`","createdAt":"2026-12-14T08:00:00Z"}`))
	return []contract.CapabilitySpec{list, get, set, deleteSpec, s.mcpGrantEffectiveSpec()}
}

const mcpGrantCols = `g.id, g.subject_type, g.subject_id,
       coalesce(CASE g.subject_type WHEN 'user' THEN coalesce(nullif(u.display_name, ''), u.username)
                                   WHEN 'group' THEN gr.name
                                   ELSE d.name END, ''),
       g.include_sub_departments, g.app, g.max_stage, g.tool_filter, g.created_by, g.created_at`

const mcpGrantJoins = `
LEFT JOIN platform.users u ON g.subject_type = 'user' AND u.id = g.subject_id
LEFT JOIN platform.groups gr ON g.subject_type = 'group' AND gr.id = g.subject_id
LEFT JOIN platform.department d ON g.subject_type = 'department' AND d.id = g.subject_id`

func scanMCPGrant(row pgx.Row) (*mcpGrantOut, error) {
	var g mcpGrantOut
	var raw []byte
	if err := row.Scan(&g.ID, &g.SubjectType, &g.SubjectID, &g.SubjectName, &g.IncludeSubDepartments, &g.App, &g.MaxStage,
		&raw, &g.CreatedBy, &g.CreatedAt); err != nil {
		return nil, err
	}
	if len(raw) > 0 && string(raw) != "null" {
		var f GrantToolFilter
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, fmt.Errorf("解析 tool_filter: %w", err)
		}
		g.ToolFilter = &f
	}
	return &g, nil
}

func loadMCPGrant(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*mcpGrantOut, error) {
	q := `SELECT ` + mcpGrantCols + ` FROM platform.mcp_grant g` + mcpGrantJoins + ` WHERE g.id = $1`
	if lock {
		q += ` FOR UPDATE OF g`
	}
	g, err := scanMCPGrant(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("MCP 访问限制")
	}
	return g, err
}

func validGrantSubjectType(s string) bool {
	return s == GrantSubjectUser || s == GrantSubjectGroup || s == GrantSubjectDepartment
}

func (s *Service) mcpGrantList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		SubjectType string     `json:"subjectType"`
		SubjectID   *uuid.UUID `json:"subjectId"`
		App         *string    `json:"app"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.SubjectType != "" && !validGrantSubjectType(in.SubjectType) {
		return nil, validation("subjectType", reasonInvalid, "subjectType 必须是 user、group 或 department")
	}
	items := []*mcpGrantOut{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
		if err != nil {
			return err
		}
		if !admin && sc == nil {
			return errOutOfScope()
		}
		where := []string{"($1 = '' OR g.subject_type = $1)", "($2::uuid IS NULL OR g.subject_id = $2)", "($3::text IS NULL OR g.app = $3)"}
		args := []any{in.SubjectType, in.SubjectID, in.App}
		if sc != nil {
			args = append(args, sc.ids())
			n := len(args)
			// 分级管理员（org_admin）仅管理 ext:<server> 的按人授权；应用 / 全局授权由 platform_admin 管理。
			where = append(where, fmt.Sprintf(`g.app IS NOT NULL AND g.app LIKE 'ext:%%' AND (CASE g.subject_type
  WHEN 'user' THEN %s
  WHEN 'group' THEN EXISTS (SELECT 1 FROM platform.groups sg WHERE sg.id = g.subject_id AND sg.owner_dept_id = ANY($%d::uuid[]))
        AND NOT EXISTS (SELECT 1 FROM platform.group_member gm LEFT JOIN platform.user_department ud ON ud.user_id = gm.user_id
                        WHERE gm.group_id = g.subject_id AND (ud.user_id IS NULL OR NOT (ud.dept_id = ANY($%d::uuid[]))))
  ELSE g.subject_id = ANY($%d::uuid[]) END)`, scopeUserFilter("g.subject_id", n), n, n, n))
		}
		rows, err := tx.Query(ctx, `SELECT `+mcpGrantCols+` FROM platform.mcp_grant g`+mcpGrantJoins+`
WHERE `+strings.Join(where, " AND ")+` ORDER BY g.created_at DESC, g.id LIMIT 1000`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			g, err := scanMCPGrant(rows)
			if err != nil {
				return err
			}
			items = append(items, g)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

// checkGrantSubjectScope 校验主体在分级管理员的管理范围内（platform_admin 的 sc 为 nil 时不限）。
func checkGrantSubjectScope(ctx context.Context, tx pgx.Tx, sc *orgScope, subjectType string, subjectID uuid.UUID) error {
	if sc == nil {
		return nil
	}
	switch subjectType {
	case GrantSubjectUser:
		return sc.checkUserVisible(ctx, tx, subjectID)
	case GrantSubjectGroup:
		return checkGrantGroupScope(ctx, tx, sc, subjectID)
	case GrantSubjectDepartment:
		if !sc.has(subjectID) {
			return errOutOfScope()
		}
		return nil
	}
	return nil
}

// checkGrantGroupScope 校验用户组归属部门在范围内，且组内全部成员的所有部门都在范围内
// （与 Skill 分发的组校验一致，避免混合组成员被越权授权）。
func checkGrantGroupScope(ctx context.Context, tx pgx.Tx, sc *orgScope, groupID uuid.UUID) error {
	if sc == nil {
		return nil
	}
	var owner *uuid.UUID
	err := tx.QueryRow(ctx, `SELECT owner_dept_id FROM platform.groups WHERE id = $1`, groupID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound("用户组")
	}
	if err != nil {
		return err
	}
	if owner == nil || !sc.has(*owner) {
		return errOutOfScope()
	}
	rows, err := tx.Query(ctx, `SELECT user_id FROM platform.group_member WHERE group_id = $1`, groupID)
	if err != nil {
		return err
	}
	members, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, m := range members {
		ds, err := userDeptIDs(ctx, tx, m)
		if err != nil {
			return err
		}
		if len(ds) == 0 {
			return errOutOfScope()
		}
		for _, d := range ds {
			if !sc.has(d) {
				return errOutOfScope()
			}
		}
	}
	return nil
}

// grantAdminScope 返回调用者的管理范围；非 platform_admin 且没有 org_admin 范围时视为越权。
func grantAdminScope(ctx context.Context, tx pgx.Tx, c *contract.Call) (*orgScope, bool, error) {
	sc, admin, err := loadAdminScope(ctx, tx, c.Principal.UserID)
	if err != nil {
		return nil, false, err
	}
	if !admin && sc == nil {
		return nil, false, errOutOfScope()
	}
	return sc, admin, nil
}

// orgAdminGrantTargetAllowed 报告 org_admin 是否可以管理某目标（应用/全局）的 grant：
// 仅允许 ext:<server>（第 20.4.3 节第 2 层：分级管理员收紧外部服务），应用与全局限制由 platform_admin 管理。
func orgAdminGrantTargetAllowed(app *string) bool {
	return app != nil && strings.HasPrefix(*app, grantTargetExt)
}

// errAdminCreatedGrant 是分级管理员试图修改 / 删除平台管理员设置的限制时的错误（ADR-233）。
func errAdminCreatedGrant() *contract.Error {
	e := contract.Errorf(contract.CodeForbidden, "这条限制由平台管理员设置，你不能修改")
	e.Hint = "请联系平台管理员调整"
	return e
}

// checkGrantNotAdminCreated 拒绝非平台管理员修改或删除 created_by 当前为平台管理员的限制（ADR-233），
// 防止分级管理员放宽平台管理员对其部门（含自己）设的限制。
func checkGrantNotAdminCreated(ctx context.Context, tx pgx.Tx, createdBy uuid.UUID) error {
	var isAdmin bool
	if err := tx.QueryRow(ctx, permQ("has_platform_role"), createdBy, RolePlatformAdmin).Scan(&isAdmin); err != nil {
		return err
	}
	if isAdmin {
		return errAdminCreatedGrant()
	}
	return nil
}

func (s *Service) mcpGrantGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	if id == uuid.Nil {
		return nil, validation("id", reasonRequired, "缺少 id")
	}
	var out *mcpGrantOut
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		g, err := loadMCPGrant(ctx, tx, id, false)
		if err != nil {
			return err
		}
		sc, admin, err := grantAdminScope(ctx, tx, c)
		if err != nil {
			return err
		}
		if !admin && !orgAdminGrantTargetAllowed(g.App) {
			return errOutOfScope()
		}
		if err := checkGrantSubjectScope(ctx, tx, sc, g.SubjectType, g.SubjectID); err != nil {
			return err
		}
		out = g
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result(out), nil
}

// normalizeGrantToolNames 校验并规范化 tool_filter 的条目：去空白、去重、排序。
// nil 表示未给出（不限）；非 nil 空切片保留为 []string{}（白名单为空 = 全部不允许），不能与 nil 混同。
func normalizeGrantToolNames(names []string) ([]string, error) {
	if names == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, raw := range names {
		n := strings.TrimSpace(raw)
		if n == "" || len(n) > 128 || !grantToolRe.MatchString(n) {
			return nil, validation("toolFilter", reasonInvalid, "toolFilter 条目只能是能力 ID、MCP 工具名或外部工具键（字母数字与 _ . -，≤128 字符）")
		}
		if seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

// normalizeGrantToolFilter 规范化 set 输入的 toolFilter：
//   - nil / 空对象 / 仅 deny:[] 视为未给出（不限，存 null）；
//   - allow:[] 保留为非 nil 空白名单（全部不允许），避免误配放大为「不限」；
//   - allow 缺省 + 非空 deny 保存 deny（Allow 保持 nil = 白名单不限）。
func normalizeGrantToolFilter(in *GrantToolFilter) (*GrantToolFilter, error) {
	if in == nil {
		return nil, nil
	}
	allow, err := normalizeGrantToolNames(in.Allow)
	if err != nil {
		return nil, err
	}
	deny, err := normalizeGrantToolNames(in.Deny)
	if err != nil {
		return nil, err
	}
	if allow == nil && len(deny) == 0 {
		return nil, nil
	}
	if deny == nil {
		deny = []string{}
	}
	return &GrantToolFilter{Allow: allow, Deny: deny}, nil
}

// checkGrantTargetExists 校验 app 字段：应用 key（未删除）或已登记的 ext:<prefix> 外部服务。
func checkGrantTargetExists(ctx context.Context, tx pgx.Tx, app string) error {
	if strings.HasPrefix(app, grantTargetExt) {
		prefix := strings.TrimPrefix(app, grantTargetExt)
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.fed_server WHERE prefix = $1)`, prefix).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return validation("app", reasonNotFound, "外部服务不存在")
		}
		return nil
	}
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.app WHERE key = $1 AND status <> 'deleted')`, app).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return validation("app", reasonNotFound, "应用不存在")
	}
	return nil
}

// checkGrantSubjectExists 校验主体存在（用户、用户组或部门）。
func checkGrantSubjectExists(ctx context.Context, tx pgx.Tx, subjectType string, subjectID uuid.UUID) error {
	var q string
	switch subjectType {
	case GrantSubjectUser:
		q = `SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1)`
	case GrantSubjectGroup:
		q = `SELECT EXISTS (SELECT 1 FROM platform.groups WHERE id = $1)`
	case GrantSubjectDepartment:
		q = `SELECT EXISTS (SELECT 1 FROM platform.department WHERE id = $1)`
	default:
		return validation("subjectType", reasonInvalid, "subjectType 必须是 user、group 或 department")
	}
	var ok bool
	if err := tx.QueryRow(ctx, q, subjectID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return validation("subjectId", reasonNotFound, "主体不存在")
	}
	return nil
}

func (s *Service) mcpGrantSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		SubjectType           string           `json:"subjectType"`
		SubjectID             uuid.UUID        `json:"subjectId"`
		App                   *string          `json:"app"`
		MaxStage              string           `json:"maxStage"`
		ToolFilter            *GrantToolFilter `json:"toolFilter"`
		IncludeSubDepartments *bool            `json:"includeSubDepartments"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if !validGrantSubjectType(in.SubjectType) {
		return nil, validation("subjectType", reasonInvalid, "subjectType 必须是 user、group 或 department")
	}
	if in.SubjectID == uuid.Nil {
		return nil, validation("subjectId", reasonRequired, "缺少 subjectId")
	}
	if _, ok := stageRank[in.MaxStage]; !ok {
		return nil, validation("maxStage", reasonInvalid, "maxStage 必须是 off、readonly、write_confirm 或 write")
	}
	includeSub := in.IncludeSubDepartments != nil && *in.IncludeSubDepartments
	if includeSub && in.SubjectType != GrantSubjectDepartment {
		return nil, validation("includeSubDepartments", reasonInvalid, "只有部门主体可以包含下级部门")
	}
	appName := ""
	if in.App != nil {
		appName = *in.App
		if appName == "" {
			return nil, validation("app", reasonInvalid, "app 不能为空字符串；全部应用请省略或传 null")
		}
		if !grantAppKeyRe.MatchString(appName) && !grantExtRe.MatchString(appName) {
			return nil, validation("app", reasonInvalid, "app 必须是应用 key（小写字母数字）或 ext:<外部服务前缀>")
		}
	}
	filter, err := normalizeGrantToolFilter(in.ToolFilter)
	if err != nil {
		return nil, err
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := checkGrantSubjectExists(ctx, tx, in.SubjectType, in.SubjectID); err != nil {
			return nil, err
		}
		if appName != "" {
			if err := checkGrantTargetExists(ctx, tx, appName); err != nil {
				return nil, err
			}
		}
		sc, admin, err := grantAdminScope(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		if !admin {
			var appPtr *string
			if appName != "" {
				appPtr = &appName
			}
			if !orgAdminGrantTargetAllowed(appPtr) {
				return nil, errOutOfScope()
			}
		}
		if err := checkGrantSubjectScope(ctx, tx, sc, in.SubjectType, in.SubjectID); err != nil {
			return nil, err
		}
		var filterRaw any
		if filter != nil {
			b, err := json.Marshal(filter)
			if err != nil {
				return nil, fmt.Errorf("编码 tool_filter: %w", err)
			}
			filterRaw = b
		}
		var existingID, existingBy uuid.UUID
		err = tx.QueryRow(ctx, `SELECT id, created_by FROM platform.mcp_grant
WHERE subject_type = $1 AND subject_id = $2 AND coalesce(app, '') = $3 FOR UPDATE`, in.SubjectType, in.SubjectID, appName).Scan(&existingID, &existingBy)
		switch {
		case err == nil:
			if !admin {
				if err := checkGrantNotAdminCreated(ctx, tx, existingBy); err != nil {
					return nil, err
				}
			}
			// 管理员显式 upsert 替换：允许放宽；保留 id / created_by / created_at。
			if _, err := tx.Exec(ctx, `UPDATE platform.mcp_grant SET max_stage = $2, include_sub_departments = $3, tool_filter = $4 WHERE id = $1`,
				existingID, in.MaxStage, includeSub, filterRaw); err != nil {
				return nil, fmt.Errorf("更新 MCP 授权: %w", err)
			}
		case errors.Is(err, pgx.ErrNoRows):
			var appArg any
			if appName != "" {
				appArg = appName
			}
			if _, err := tx.Exec(ctx, `INSERT INTO platform.mcp_grant
(id, subject_type, subject_id, include_sub_departments, app, max_stage, tool_filter, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, s.d.NewID(), in.SubjectType, in.SubjectID, includeSub, appArg,
				in.MaxStage, filterRaw, c.Principal.UserID, s.d.Now()); err != nil {
				return nil, fmt.Errorf("创建 MCP 授权: %w", err)
			}
		default:
			return nil, fmt.Errorf("查询 MCP 授权: %w", err)
		}
		var appArg any
		if appName != "" {
			appArg = appName
		}
		g, err := scanMCPGrant(tx.QueryRow(ctx, `SELECT `+mcpGrantCols+` FROM platform.mcp_grant g`+mcpGrantJoins+`
WHERE g.subject_type = $1 AND g.subject_id = $2 AND coalesce(g.app, '') = coalesce($3::text, '')`, in.SubjectType, in.SubjectID, appArg))
		if err != nil {
			return nil, err
		}
		return &outcome{Value: g}, nil
	})
	return res, err
}

func (s *Service) mcpGrantDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	if id == uuid.Nil {
		return nil, validation("id", reasonRequired, "缺少 id")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		g, err := loadMCPGrant(ctx, tx, id, true)
		if err != nil {
			return nil, err
		}
		sc, admin, err := grantAdminScope(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		if !admin && !orgAdminGrantTargetAllowed(g.App) {
			return nil, errOutOfScope()
		}
		if err := checkGrantSubjectScope(ctx, tx, sc, g.SubjectType, g.SubjectID); err != nil {
			return nil, err
		}
		if !admin {
			if err := checkGrantNotAdminCreated(ctx, tx, g.CreatedBy); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM platform.mcp_grant WHERE id = $1`, id); err != nil {
			return nil, fmt.Errorf("删除 MCP 授权: %w", err)
		}
		return &outcome{Value: g}, nil
	})
}

// ---- 生效阶段与 tool_filter 合并（第 8.11.1 节）----

// GrantLimit 计算按人授权的合并限制（第 8.11.1 节）：返回 target（应用 key 或 ext:<prefix>）的生效最高阶段
// 与合并后的 tool_filter。没有匹配 grant 时不收紧：Stage = write、Allow/Deny 为 nil（ADR-198）。
// 合并取最严：stage 取最小值；tool_filter 的 allow 取交集（任一条缺省视为不限）、deny 取并集。
// app 为 NULL 的 grant 覆盖全部目标（含之后新建的应用/外部服务）。
func (s *Service) GrantLimit(ctx context.Context, userID uuid.UUID, target string) (GrantLimitInfo, error) {
	if target == "" || userID == uuid.Nil {
		// 无法识别的调用者/目标：失败关闭（registry 不会以空目标或空用户调用）。
		return GrantLimitInfo{Stage: StageOff}, nil
	}
	var matches []*mcpGrantOut
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		matches, err = queryMatchingGrants(ctx, tx, userID, target)
		return err
	})
	if err != nil {
		return GrantLimitInfo{}, fmt.Errorf("读取 MCP 按人授权: %w", err)
	}
	return mergeGrantLimits(matches)
}

// queryMatchingGrants 返回对用户 userID 与目标 target（应用 key 或 ext:<prefix>）生效的全部授权：
// 主体匹配（用户/组/部门含下级闭包）与目标匹配（精确 app 或全局 NULL 限制）；不论创建者是谁一律计入（ADR-233）。
// 供 GrantLimit 与 platform.mcp.grant.effective 共用，保证两处匹配语义与顺序一致。
func queryMatchingGrants(ctx context.Context, tx pgx.Tx, userID uuid.UUID, target string) ([]*mcpGrantOut, error) {
	q := `SELECT ` + mcpGrantCols + ` FROM platform.mcp_grant g` + mcpGrantJoins + `
WHERE (
    (g.subject_type = 'user' AND g.subject_id = $1)
    OR (g.subject_type = 'group' AND EXISTS (SELECT 1 FROM platform.group_member gm WHERE gm.group_id = g.subject_id AND gm.user_id = $1))
    OR (g.subject_type = 'department' AND (
          (NOT g.include_sub_departments AND EXISTS (SELECT 1 FROM platform.user_department ud WHERE ud.user_id = $1 AND ud.dept_id = g.subject_id))
       OR (g.include_sub_departments AND (
             EXISTS (SELECT 1 FROM platform.user_department ud WHERE ud.user_id = $1 AND ud.dept_id = g.subject_id)
          OR EXISTS (SELECT 1 FROM platform.user_department ud JOIN platform.department_closure dc ON dc.descendant_id = ud.dept_id
                      WHERE ud.user_id = $1 AND dc.ancestor_id = g.subject_id)))
    ))
  )
  AND (
    g.app = $2
    -- 全局 grant 是收紧规则：覆盖全部目标（含之后新建的；ADR-198 起不再按创建时间截止）
    OR g.app IS NULL
  )
  -- 限制只收紧（ADR-198）：本人创建的限制同样约束本人（ADR-233，不再忽略）
ORDER BY g.id`
	rows, err := tx.Query(ctx, q, userID, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*mcpGrantOut{}
	for rows.Next() {
		g, err := scanMCPGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// mergeGrantLimits 把匹配的 grant 合并为生效值（第 8.11.1 节）：stage 取最小值；
// tool_filter 的 allow 取交集（任一条缺省视为不限）、deny 取并集，deny 优先；无匹配不收紧（write，ADR-198）。
func mergeGrantLimits(matches []*mcpGrantOut) (GrantLimitInfo, error) {
	out := GrantLimitInfo{Stage: StageWrite}
	if len(matches) == 0 {
		return out, nil
	}
	stage := ""
	hasAllow := false
	var allow []string
	denySet := map[string]bool{}
	for _, g := range matches {
		if _, ok := stageRank[g.MaxStage]; !ok {
			return GrantLimitInfo{}, fmt.Errorf("platform.mcp_grant 中的 max_stage 非法：%q", g.MaxStage)
		}
		if stage == "" {
			stage = g.MaxStage
		} else {
			stage = MinStage(stage, g.MaxStage)
		}
		if g.ToolFilter == nil {
			continue
		}
		f := *g.ToolFilter
		if f.Allow != nil {
			if !hasAllow {
				allow = append([]string{}, f.Allow...)
				hasAllow = true
			} else {
				allow = intersectGrantNames(allow, f.Allow)
			}
		}
		for _, d := range f.Deny {
			denySet[d] = true
		}
	}
	out.Stage = stage
	if hasAllow {
		if allow == nil {
			allow = []string{}
		}
		sort.Strings(allow)
		out.Allow = allow
	}
	if len(denySet) > 0 {
		deny := make([]string, 0, len(denySet))
		for d := range denySet {
			deny = append(deny, d)
		}
		sort.Strings(deny)
		out.Deny = deny
	}
	return out, nil
}

// intersectGrantNames 返回 a、b 的交集（保持非 nil，空交集返回 []string{}，表示白名单为空 = 全部不允许）。
func intersectGrantNames(a, b []string) []string {
	inB := make(map[string]bool, len(b))
	for _, x := range b {
		inB[x] = true
	}
	out := []string{}
	for _, x := range a {
		if inB[x] {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

// GrantToolAllowed 报告合并后的 tool_filter 是否允许给定名称集合（能力 ID / MCP 工具名 / 外部工具键）。
// 供 registry 与 MCP 适配器共用；deny 优先，Allow 为 nil 表示不限，非 nil 空表示全部不允许。
func GrantToolAllowed(allow, deny []string, names ...string) bool {
	for _, d := range deny {
		if slices.Contains(names, d) {
			return false
		}
	}
	if allow == nil {
		return true
	}
	for _, a := range allow {
		if slices.Contains(names, a) {
			return true
		}
	}
	return false
}

// GrantLimit 返回用户对目标（应用 key 或 ext:<prefix>）的合并授权限制；不缓存，授权变更立即生效。
func (a *AppStates) GrantLimit(ctx context.Context, userID uuid.UUID, target string) (GrantLimitInfo, error) {
	return a.s.GrantLimit(ctx, userID, target)
}
