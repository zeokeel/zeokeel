package platform

import (
	"context"
	"encoding/base64"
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

// userOut 是用户能力的输出（不含密码哈希与 TOTP 种子）。
type userOut struct {
	ID          uuid.UUID  `json:"id"`
	Username    string     `json:"username"`
	DisplayName string     `json:"displayName"`
	Email       *string    `json:"email"`
	Phone       *string    `json:"phone"`
	Status      string     `json:"status"`
	Locale      string     `json:"locale"`
	Timezone    string     `json:"timezone"`
	ManagerID   *uuid.UUID `json:"managerId"`
	IsService   bool       `json:"isService"`
	Departments []userDept `json:"departments"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	LastLoginAt *time.Time `json:"lastLoginAt"`
	// 岗位与职级（ADR-070）、离职时间（ADR-076）
	Level     int            `json:"level"`
	LeftAt    *time.Time     `json:"leftAt"`
	Positions []userPosition `json:"positions"`
	// PlatformRoles 只在 platform.user.me 中输出。
	PlatformRoles []string `json:"platformRoles,omitempty"`
}

type userDept struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	IsPrimary bool      `json:"isPrimary"`
	Title     *string   `json:"title,omitempty"`
}

const userDeptSchema = `{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"name":{"type":"string"},"isPrimary":{"type":"boolean"},"title":{"type":"string"}},"required":["id","name","isPrimary"]}`

const userProps = `"id":{"type":"string","format":"uuid"},"username":{"type":"string"},"displayName":{"type":"string"},` +
	`"email":{"type":["string","null"]},"phone":{"type":["string","null"]},` +
	`"status":{"type":"string","enum":["active","disabled","pending"]},"locale":{"type":"string"},"timezone":{"type":"string"},` +
	`"managerId":{"type":["string","null"],"format":"uuid"},"isService":{"type":"boolean"},` +
	`"departments":{"type":"array","items":` + userDeptSchema + `},` +
	`"createdAt":{"type":"string","format":"date-time"},"updatedAt":{"type":"string","format":"date-time"},` +
	`"lastLoginAt":{"type":["string","null"],"format":"date-time"},` +
	`"level":{"type":"integer"},"leftAt":{"type":["string","null"],"format":"date-time"},"positions":{"type":"array","items":` + userPositionSchema + `}`

var userOutSchema = outSchema(userProps, "id", "username", "displayName", "status", "isService", "departments")

// 输入：部门成员关系（第一个或 isPrimary 的为主部门）。
const deptAssignSchema = `{"type":"array","maxItems":20,"description":"所属部门；只能有一个主部门，未指定时第一个为主部门","items":{"type":"object","properties":{` +
	`"id":{"type":"string","format":"uuid"},"isPrimary":{"type":"boolean"},"title":{"type":"string","maxLength":100,"description":"职务"}},` +
	`"required":["id"],"additionalProperties":false}}`

const (
	usernameSchema = `{"type":"string","pattern":"^[a-z0-9][a-z0-9._-]{1,63}$","description":"登录名，小写字母、数字、. _ -，2–64 个字符"}`
	passwordSchema = `{"type":"string","minLength":10,"maxLength":128,"description":"初始密码（最少 10 位，不得与用户名相同）"}`
	localeSchema   = `{"type":"string","enum":["zh-CN","en-US"]}`
	tzSchema       = `{"type":"string","minLength":1,"maxLength":64,"description":"IANA 时区，例如 Asia/Shanghai"}`
)

const exUserOut = `{"id":"` + exUserZhang + `","username":"zhangsan","displayName":"张三","email":"zhangsan@example.com","phone":null,` +
	`"status":"active","locale":"zh-CN","timezone":"Asia/Shanghai","managerId":"` + exUserWang + `","isService":false,` +
	`"departments":[{"id":"` + exDeptSales + `","name":"销售部","isPrimary":true,"title":"销售经理"}],` +
	`"createdAt":"2026-12-01T08:00:00Z","updatedAt":"2026-12-01T08:00:00Z","lastLoginAt":null}`

func (s *Service) userSpecs() []contract.CapabilitySpec {
	idIn := prop("id", uuidType)
	me := querySpec("platform.user.me", "当前用户", "返回当前调用者本人的用户信息、所属部门与平台角色。",
		"", outSchema(userProps+`,"platformRoles":{"type":"array","items":{"type":"string"}},`+
			`"company":{"type":"string","format":"uuid","description":"主公司（ADR-095）"},"companies":{"type":"array","items":{"type":"string","format":"uuid"}},`+
			`"adminScope":{"type":"array","description":"分级管理员的管理范围（ADR-096）；平台管理员与普通用户不输出","items":{"type":"object","properties":{"id":{"type":"string","format":"uuid"},"name":{"type":"string"}},"required":["id","name"]}}`,
			"id", "username", "platformRoles"),
		s.userMe, ex("查看本人信息", `{}`, ""))
	me.Tier = contract.TierCore
	list := querySpec("platform.user.list", "用户列表",
		"按关键字（用户名、显示名、邮箱）、状态或部门列出用户，按用户名排序，用 nextCursor 翻页。仅平台管理员可用。",
		prop("query", `{"type":"string","maxLength":100}`)+","+prop("status", `{"type":"string","enum":["active","disabled","pending"]}`)+","+
			prop("departmentId", uuidType)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":200,"default":50}`)+","+
			prop("cursor", `{"type":"string","maxLength":200}`),
		outSchema(`"items":{"type":"array","items":`+userOutSchema+`},"nextCursor":{"type":"string"}`, "items"),
		s.userList, ex("按姓名搜索", `{"query":"张","limit":20}`, ""), ex("某部门的在职用户", `{"departmentId":"`+exDeptSales+`","status":"active"}`, ""))
	get := querySpec("platform.user.get", "用户详情", "按 ID 读取用户（不含密码与 TOTP 信息）。仅平台管理员可用。",
		idIn, userOutSchema, s.userGet, ex("读取用户", `{"id":"`+exUserZhang+`"}`, exUserOut))
	get.Input = json.RawMessage(objSchema(idIn, "id"))

	create := mutationSpec("platform.user.create", "新建用户",
		"新建本地用户。可指定初始密码、直属上级与所属部门（含兼职部门与职务）。用户名创建后不可修改；system 为保留名。",
		contract.RiskHigh, false,
		prop("username", usernameSchema)+","+prop("displayName", `{"type":"string","minLength":1,"maxLength":100}`)+","+
			prop("email", `{"type":"string","format":"email","maxLength":254}`)+","+prop("phone", `{"type":"string","maxLength":32}`)+","+
			prop("password", passwordSchema)+","+prop("managerId", uuidType)+","+prop("departments", deptAssignSchema)+","+
			prop("locale", localeSchema)+","+prop("timezone", tzSchema),
		userOutSchema, []string{"username", "displayName"}, s.userCreate,
		ex("新建销售人员", `{"username":"lisi","displayName":"李四","email":"lisi@example.com","password":"Init-pass-2026","managerId":"`+exUserWang+
			`","departments":[{"id":"`+exDeptSales+`","title":"销售代表"}]}`, ""))
	create.Annotations = contract.Annotations{}

	nullable := func(t string) string { return `{"type":["` + t + `","null"]}` }
	update := mutationSpec("platform.user.update", "修改用户",
		"修改用户的显示名、邮箱、电话、直属上级、所属部门、语言与时区。只修改给出的字段；email、phone、managerId 传 null 表示清空；departments 整体替换。",
		contract.RiskHigh, true,
		idIn+","+prop("displayName", `{"type":"string","minLength":1,"maxLength":100}`)+","+
			prop("email", `{"type":["string","null"],"format":"email","maxLength":254}`)+","+prop("phone", nullable("string"))+","+
			prop("managerId", `{"type":["string","null"],"format":"uuid"}`)+","+prop("departments", deptAssignSchema)+","+
			prop("locale", localeSchema)+","+prop("timezone", tzSchema),
		userOutSchema, []string{"id"}, s.userUpdate,
		ex("调整部门与上级", `{"id":"`+exUserZhang+`","managerId":"`+exUserWang+`","departments":[{"id":"`+exDeptSales+`","title":"销售经理"}]}`, ""),
		ex("清空电话", `{"id":"`+exUserZhang+`","phone":null}`, ""))

	statusOut := outSchema(`"id":{"type":"string","format":"uuid"},"status":{"type":"string"},"handoverSuggested":{"type":"boolean"}`, "id", "status")
	disable := mutationSpec("platform.user.disable", "停用用户",
		"停用用户：禁止登录，删除其全部浏览器会话并吊销刷新令牌（已签发的 access token 由用户状态检查拒绝）。",
		contract.RiskHigh, true, idIn, statusOut, []string{"id"}, s.userDisable,
		ex("停用离职员工", `{"id":"`+exUserZhao+`"}`, `{"id":"`+exUserZhao+`","status":"disabled"}`))
	enable := mutationSpec("platform.user.enable", "启用用户", "重新启用已停用的用户。",
		contract.RiskHigh, true, idIn, statusOut, []string{"id"}, s.userEnable,
		ex("重新启用", `{"id":"`+exUserZhao+`"}`, `{"id":"`+exUserZhao+`","status":"active"}`))
	create.SecretInput = []string{"password"}
	reset := mutationSpec("platform.user.reset_password", "重置密码",
		"为本地用户设置新密码（最少 10 位，不得与用户名相同）。服务账号不能设置密码。",
		contract.RiskHigh, true, idIn+","+prop("password", passwordSchema),
		outSchema(`"id":{"type":"string","format":"uuid"}`, "id"), []string{"id", "password"}, s.userResetPassword,
		ex("重置密码", `{"id":"`+exUserZhao+`","password":"Temp-pass-2026"}`, `{"id":"`+exUserZhao+`"}`))
	reset.SecretInput = []string{"password"}
	revoke := mutationSpec("platform.user.revoke_sessions", "强制下线",
		"删除用户的全部浏览器会话并吊销其刷新令牌。",
		contract.RiskHigh, true, idIn,
		outSchema(`"id":{"type":"string","format":"uuid"},"revokedSessions":{"type":"integer","minimum":0}`, "id", "revokedSessions"),
		[]string{"id"}, s.userRevokeSessions, ex("强制下线", `{"id":"`+exUserZhao+`"}`, ""))
	return []contract.CapabilitySpec{me, list, get, create, update, disable, enable, reset, revoke}
}

// ---- 读取 ----

const userCols = `u.id, u.username, u.display_name, u.email, u.phone, u.status, u.locale, u.timezone, u.manager_id, u.is_service,
       u.created_at, u.updated_at, u.last_login_at, u.level, u.left_at`

func scanUser(row pgx.Row) (*userOut, error) {
	var u userOut
	err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Phone, &u.Status, &u.Locale, &u.Timezone, &u.ManagerID,
		&u.IsService, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt, &u.Level, &u.LeftAt)
	if err != nil {
		return nil, err
	}
	u.Departments = []userDept{}
	u.Positions = []userPosition{}
	return &u, nil
}

// loadUsers 读取用户及其部门。
func loadUsers(ctx context.Context, tx pgx.Tx, where string, args ...any) ([]*userOut, error) {
	rows, err := tx.Query(ctx, `SELECT `+userCols+` FROM platform.users u `+where, args...)
	if err != nil {
		return nil, err
	}
	var out []*userOut
	byID := map[uuid.UUID]*userOut{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, u)
		byID[u.ID] = u
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, len(out))
	for _, u := range out {
		ids = append(ids, u.ID)
	}
	drows, err := tx.Query(ctx, `SELECT ud.user_id, d.id, d.name, ud.is_primary, ud.title
FROM platform.user_department ud JOIN platform.department d ON d.id = ud.dept_id
WHERE ud.user_id = ANY($1) ORDER BY ud.user_id, ud.is_primary DESC, d.sort, d.name`, ids)
	if err != nil {
		return nil, err
	}
	defer drows.Close()
	for drows.Next() {
		var uid uuid.UUID
		var d userDept
		if err := drows.Scan(&uid, &d.ID, &d.Name, &d.IsPrimary, &d.Title); err != nil {
			return nil, err
		}
		byID[uid].Departments = append(byID[uid].Departments, d)
	}
	if err := drows.Err(); err != nil {
		return nil, err
	}
	drows.Close()
	ps, err := loadUserPositions(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for uid, list := range ps {
		byID[uid].Positions = list
	}
	return out, nil
}

func loadUser(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*userOut, error) {
	us, err := loadUsers(ctx, tx, `WHERE u.id = $1`, id)
	if err != nil {
		return nil, fmt.Errorf("读取用户: %w", err)
	}
	if len(us) == 0 {
		return nil, notFound("用户")
	}
	return us[0], nil
}

func (s *Service) userMe(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var u *userOut
	var scope []map[string]any
	var company *uuid.UUID
	companies := []uuid.UUID{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if u, err = loadUser(ctx, tx, c.Principal.UserID); err != nil {
			return err
		}
		u.PlatformRoles, err = platformRoles(ctx, tx, u.ID)
		if u.PlatformRoles == nil {
			u.PlatformRoles = []string{}
		}
		if err != nil {
			return err
		}
		if company, companies, err = userCompanies(ctx, tx, u.ID); err != nil {
			return err
		}
		// 分级管理员的管理范围（ADR-096）：控制台按它裁剪平台管理导航与页面
		sc, admin, err := loadAdminScope(ctx, tx, u.ID)
		if err != nil || admin || sc == nil {
			return err
		}
		scope, err = deptRefs(ctx, tx, sc.roots)
		return err
	})
	if err != nil {
		return nil, err
	}
	// platformRoles 为空数组时也要输出：绕过 omitempty
	b, _ := json.Marshal(u)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["platformRoles"] = u.PlatformRoles
	m["companies"] = companies
	if company != nil {
		m["company"] = *company
	}
	if scope != nil {
		m["adminScope"] = scope
	}
	return result(m), nil
}

func (s *Service) userGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var u *userOut
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		sc, err := adminScope(ctx, tx, c)
		if err != nil {
			return err
		}
		if u, err = loadUser(ctx, tx, in.ID); err != nil {
			return err
		}
		return sc.checkUserVisible(ctx, tx, in.ID)
	})
	if err != nil {
		return nil, err
	}
	return result(u), nil
}

func encodeCursor(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func decodeCursor(s string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return "", contract.Errorf(contract.CodeInvalidInput, "cursor 无效")
	}
	return string(b), nil
}

func likePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

func (s *Service) userList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Query        string     `json:"query"`
		Status       string     `json:"status"`
		DepartmentID *uuid.UUID `json:"departmentId"`
		Limit        int        `json:"limit"`
		Cursor       string     `json:"cursor"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 50
	}
	after := ""
	if in.Cursor != "" {
		var err error
		if after, err = decodeCursor(in.Cursor); err != nil {
			return nil, err
		}
	}
	where := []string{"u.username > $1"}
	args := []any{after}
	if in.Query != "" {
		args = append(args, likePattern(in.Query))
		n := len(args)
		where = append(where, fmt.Sprintf("(u.username ILIKE $%d OR u.display_name ILIKE $%d OR u.email ILIKE $%d)", n, n, n))
	}
	if in.Status != "" {
		args = append(args, in.Status)
		where = append(where, fmt.Sprintf("u.status = $%d", len(args)))
	}
	if in.DepartmentID != nil {
		args = append(args, *in.DepartmentID)
		where = append(where, fmt.Sprintf("EXISTS (SELECT 1 FROM platform.user_department ud WHERE ud.user_id = u.id AND ud.dept_id = $%d)", len(args)))
	}
	var users []*userOut
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		sc, err := adminScope(ctx, tx, c)
		if err != nil {
			return err
		}
		where, args := where, args
		if sc != nil { // 分级管理员只看范围内的人员（ADR-096）
			args = append(args, sc.ids())
			where = append(where, scopeUserFilter("u.id", len(args)))
		}
		args = append(args, in.Limit+1)
		q := "WHERE " + strings.Join(where, " AND ") + fmt.Sprintf(" ORDER BY u.username LIMIT $%d", len(args))
		users, err = loadUsers(ctx, tx, q, args...)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if len(users) > in.Limit {
		users = users[:in.Limit]
		out["nextCursor"] = encodeCursor(users[len(users)-1].Username)
	}
	if users == nil {
		users = []*userOut{}
	}
	out["items"] = users
	return result(out), nil
}

// ---- 写入 ----

type deptAssign struct {
	ID        uuid.UUID `json:"id"`
	IsPrimary bool      `json:"isPrimary"`
	Title     *string   `json:"title"`
}

// reservedUsernames 是平台保留用户名（第 00 章 "保留名"）。
// bounded: 只读常量表，初始化后不再写入。
var reservedUsernames = map[string]bool{"system": true}

// checkPassword 按密码策略（第 9.2.1 节：最少 10 位；不得与用户名相同）校验。
func (s *Service) checkPassword(ctx context.Context, tx pgx.Tx, username, password string) error {
	minLen := 10
	if raw, err := store.GetSetting(ctx, tx, "security.password_policy"); err == nil {
		var pol struct {
			MinLength int `json:"minLength"`
		}
		if json.Unmarshal(raw, &pol) == nil && pol.MinLength > minLen {
			minLen = pol.MinLength
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if len([]rune(password)) < minLen {
		return validation("password", reasonInvalid, fmt.Sprintf("密码至少 %d 位", minLen))
	}
	if strings.EqualFold(password, username) {
		return validation("password", reasonInvalid, "密码不得与用户名相同")
	}
	return nil
}

// setDepartments 整体替换用户所属部门。
func setDepartments(ctx context.Context, tx pgx.Tx, userID uuid.UUID, ds []deptAssign) error {
	primaries := 0
	for _, d := range ds {
		if d.IsPrimary {
			primaries++
		}
	}
	if primaries > 1 {
		return validation("departments", reasonInvalid, "只能有一个主部门")
	}
	if primaries == 0 && len(ds) > 0 {
		ds[0].IsPrimary = true
	}
	seen := map[uuid.UUID]bool{}
	for _, d := range ds {
		if seen[d.ID] {
			return validation("departments", reasonDuplicate, "部门重复")
		}
		seen[d.ID] = true
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM platform.department WHERE id = $1`, d.ID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && status != deptActive) {
			return validation("departments", reasonNotFound, fmt.Sprintf("部门 %s 不存在或已归档", d.ID))
		}
		if err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM platform.user_department WHERE user_id = $1`, userID); err != nil {
		return err
	}
	for _, d := range ds {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.user_department (user_id, dept_id, is_primary, title) VALUES ($1, $2, $3, $4)`,
			userID, d.ID, d.IsPrimary, d.Title); err != nil {
			return err
		}
	}
	return nil
}

// setManager 修改直属上级并重算 user_closure（同一事务，拒绝环）。
func setManager(ctx context.Context, tx pgx.Tx, userID uuid.UUID, manager *uuid.UUID) error {
	if manager != nil {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1)`, *manager).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return validation("managerId", reasonNotFound, "直属上级不存在")
		}
	}
	if err := moveInClosure(ctx, tx, userClosure, userID, manager); err != nil {
		if errors.Is(err, errCycle) {
			return validation("managerId", reasonInvalid, "直属上级不能是本人或本人的下级")
		}
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE platform.users SET manager_id = $2 WHERE id = $1`, userID, manager)
	return err
}

// notifyRolesChanged 广播组织成员关系变化：有效角色缓存需要失效（第 8.3 节）。
// 用户组、部门成员、平台角色绑定变化影响全部应用，按第 4.3 节发送不带 app 的 roles_changed（接收方清空全部应用的缓存）。
func notifyRolesChanged(ctx context.Context, tx pgx.Tx) error {
	return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventRolesChanged})
}

func (s *Service) userCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Username    string       `json:"username"`
		DisplayName string       `json:"displayName"`
		Email       *string      `json:"email"`
		Phone       *string      `json:"phone"`
		Password    string       `json:"password"`
		ManagerID   *uuid.UUID   `json:"managerId"`
		Departments []deptAssign `json:"departments"`
		Locale      string       `json:"locale"`
		Timezone    string       `json:"timezone"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if reservedUsernames[in.Username] {
		return nil, validation("username", reasonInvalid, "用户名 "+in.Username+" 为保留名")
	}
	if in.Locale == "" {
		in.Locale = "zh-CN"
	}
	if in.Timezone == "" {
		in.Timezone = "Asia/Shanghai"
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		sc, err := adminScope(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		if err := sc.checkDepts(deptIDsOf(in.Departments)); err != nil { // 分级管理员新建的人员必须落在范围内的部门
			return nil, err
		}
		var hash *string
		if in.Password != "" {
			if err := s.checkPassword(ctx, tx, in.Username, in.Password); err != nil {
				return nil, err
			}
			h, err := s.d.HashPassword(in.Password)
			if err != nil {
				return nil, fmt.Errorf("计算密码哈希: %w", err)
			}
			hash = &h
		}
		id := s.d.NewID()
		now := s.d.Now()
		if _, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, email, phone, status, password_hash, locale, timezone, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, 'active', $6, $7, $8, $9, $9)`, id, in.Username, in.DisplayName, in.Email, in.Phone, hash, in.Locale, in.Timezone, now); err != nil {
			return nil, mapDBError(err)
		}
		if err := setManager(ctx, tx, id, in.ManagerID); err != nil {
			return nil, err
		}
		if len(in.Departments) > 0 {
			if err := setDepartments(ctx, tx, id, in.Departments); err != nil {
				return nil, err
			}
			if err := notifyRolesChanged(ctx, tx); err != nil {
				return nil, err
			}
		}
		u, err := loadUser(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: u, Ident: map[string]any{"id": id}}, nil
	})
}

// lockUser 锁定并读取可管理的用户：不存在 → not_found；system 用户不可修改（第 4.5.2 节）。
func lockUser(ctx context.Context, tx pgx.Tx, id uuid.UUID) (username string, isService bool, err error) {
	if id == contract.SystemUserID {
		return "", false, contract.Errorf(contract.CodeInvalidInput, "system 用户不能修改或停用")
	}
	err = tx.QueryRow(ctx, `SELECT username, is_service FROM platform.users WHERE id = $1 FOR UPDATE`, id).Scan(&username, &isService)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, notFound("用户")
	}
	return username, isService, err
}

func (s *Service) userUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var raw map[string]json.RawMessage
	if err := decodeArgs(c, &raw); err != nil {
		return nil, err
	}
	var id uuid.UUID
	if err := json.Unmarshal(raw["id"], &id); err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "id 无效")
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, _, err := lockUser(ctx, tx, id); err != nil {
			return nil, err
		}
		sc, err := adminScope(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		if err := sc.checkUserManaged(ctx, tx, id); err != nil {
			return nil, err
		}
		cols := map[string]string{"displayName": "display_name", "email": "email", "phone": "phone", "locale": "locale", "timezone": "timezone"}
		for k, col := range cols {
			v, ok := raw[k]
			if !ok {
				continue
			}
			var val *string
			if err := json.Unmarshal(v, &val); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "%s 无效", k)
			}
			if _, err := tx.Exec(ctx, `UPDATE platform.users SET `+col+` = $2 WHERE id = $1`, id, val); err != nil {
				return nil, mapDBError(err)
			}
		}
		if v, ok := raw["managerId"]; ok {
			var m *uuid.UUID
			if err := json.Unmarshal(v, &m); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "managerId 无效")
			}
			if err := setManager(ctx, tx, id, m); err != nil {
				return nil, err
			}
		}
		if v, ok := raw["departments"]; ok {
			var ds []deptAssign
			if err := json.Unmarshal(v, &ds); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "departments 无效")
			}
			if err := sc.checkDepts(deptIDsOf(ds)); err != nil { // 不能把人员移出管理范围
				return nil, err
			}
			if err := setDepartments(ctx, tx, id, ds); err != nil {
				return nil, err
			}
			if err := notifyRolesChanged(ctx, tx); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.users SET updated_at = $2 WHERE id = $1`, id, s.d.Now()); err != nil {
			return nil, err
		}
		u, err := loadUser(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: u, Ident: map[string]any{"id": id}}, nil
	})
}

func decodeID(c *contract.Call) (uuid.UUID, error) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return uuid.Nil, err
	}
	return in.ID, nil
}

// revokeUserAuth 删除用户的全部会话并吊销其令牌（第 9.2 节），返回删除的会话数。NOTIFY auth_revoked 由 AuthRevoker 发送。
func (s *Service) revokeUserAuth(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int64, error) {
	if s.d.Revoker == nil {
		return 0, contract.Errorf(contract.CodeUnavailable, "会话与令牌吊销服务未启用")
	}
	var n int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.web_session WHERE user_id = $1`, id).Scan(&n); err != nil {
		return 0, fmt.Errorf("统计会话: %w", err)
	}
	if err := s.d.Revoker.RevokeUserSessions(ctx, tx, id.String()); err != nil {
		return 0, err
	}
	if err := s.d.Revoker.RevokeUserGrants(ctx, tx, id.String(), s.d.Now()); err != nil {
		return 0, err
	}
	return n, nil
}

// checkUserTarget 是停用、重置密码、退出会话的对象检查：system 用户不可操作；不能停用自己的账号
// （停用会立即失去访问，只能由其他管理员恢复，ADR-044）。
func checkUserTarget(c *contract.Call, id uuid.UUID) error {
	if id == contract.SystemUserID {
		return contract.Errorf(contract.CodeInvalidInput, "system 用户不能修改或停用")
	}
	if c.CapabilityID == "platform.user.disable" && c.Principal != nil && id == c.Principal.UserID {
		return contract.Errorf(contract.CodeInvalidInput, "不能停用自己的账号")
	}
	return nil
}

// precheckUserTarget 在确认前执行 checkUserTarget（第 10.5 节），避免确认后才报错。
func precheckUserTarget(_ context.Context, c *contract.Call) error {
	id, err := decodeID(c)
	if err != nil {
		return err
	}
	return checkUserTarget(c, id)
}

func (s *Service) setUserStatus(ctx context.Context, c *contract.Call, status string) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	if status == UserDisabled {
		if err := checkUserTarget(c, id); err != nil {
			return nil, err
		}
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if status == UserDisabled {
			if err := lockAdminSet(ctx, tx); err != nil {
				return nil, err
			}
		}
		if _, _, err := lockUser(ctx, tx, id); err != nil {
			return nil, err
		}
		if err := s.checkManagedUser(ctx, tx, c, id); err != nil {
			return nil, err
		}
		if status == UserDisabled {
			if err := ensureNotLocalAdmin(ctx, tx, id); err != nil {
				return nil, err
			}
		}
		// 停用即离职（ADR-076）：记录 left_at；重新启用时清空
		if _, err := tx.Exec(ctx, `UPDATE platform.users SET status = $2, updated_at = $3,
  left_at = CASE WHEN $2 = 'disabled' THEN coalesce(left_at, $3) ELSE NULL END WHERE id = $1`, id, status, s.d.Now()); err != nil {
			return nil, err
		}
		if status == UserDisabled {
			if err := ensureAdminRemains(ctx, tx); err != nil {
				return nil, err
			}
			if _, err := s.revokeUserAuth(ctx, tx, id); err != nil {
				return nil, err
			}
		}
		v := map[string]any{"id": id, "status": status}
		if status == UserDisabled {
			v["handoverSuggested"] = true // 提示发起离职交接（platform.user.handover）
		}
		return &outcome{Value: v}, nil
	})
}

func (s *Service) userDisable(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.setUserStatus(ctx, c, UserDisabled)
}

func (s *Service) userEnable(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.setUserStatus(ctx, c, UserActive)
}

func (s *Service) userResetPassword(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ID       uuid.UUID `json:"id"`
		Password string    `json:"password"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		username, isService, err := lockUser(ctx, tx, in.ID)
		if err != nil {
			return nil, err
		}
		if err := s.checkManagedUser(ctx, tx, c, in.ID); err != nil {
			return nil, err
		}
		if isService {
			return nil, contract.Errorf(contract.CodeInvalidInput, "服务账号不能设置密码（第 9.5 节）")
		}
		if err := s.checkPassword(ctx, tx, username, in.Password); err != nil {
			return nil, err
		}
		h, err := s.d.HashPassword(in.Password)
		if err != nil {
			return nil, fmt.Errorf("计算密码哈希: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.users SET password_hash = $2, updated_at = $3 WHERE id = $1`, in.ID, h, s.d.Now()); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": in.ID}}, nil
	})
}

func (s *Service) userRevokeSessions(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if _, _, err := lockUser(ctx, tx, id); err != nil {
			return nil, err
		}
		if err := s.checkManagedUser(ctx, tx, c, id); err != nil {
			return nil, err
		}
		n, err := s.revokeUserAuth(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": id, "revokedSessions": n}}, nil
	})
}

// deptIDsOf 返回部门分配中的部门 ID。
func deptIDsOf(ds []deptAssign) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.ID)
	}
	return out
}

// checkManagedUser 是停用、启用、重置密码、强制下线的范围检查（ADR-096）：分级管理员只能操作范围内可管理的人员。
func (s *Service) checkManagedUser(ctx context.Context, tx pgx.Tx, c *contract.Call, id uuid.UUID) error {
	sc, err := adminScope(ctx, tx, c)
	if err != nil {
		return err
	}
	return sc.checkUserManaged(ctx, tx, id)
}
