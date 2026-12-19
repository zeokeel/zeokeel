package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 应用运营视图（ADR-291，第 12.11.3 节 "使用情况"）：platform.app.usage {app}。
// 分区按调用者在该应用的内置角色裁剪（8.3.1）：平台管理员、负责人全部；业务管理员 activity/roles/approvals/data；
// 开发者 activity/assistant/errors；其他人 forbidden。

//go:embed app_usage.sql
var appUsageSQLText string

var appUsageSQL = parseNamedSQL(appUsageSQLText)

func appUsageQ(name string) string { return namedQ(appUsageSQL, "app_usage.sql", name) }

// AppUsageObject、AppUsageRole 是运营视图需要的应用模型信息（显示名）。
type AppUsageObject struct{ Name, Title string }

// AppUsageRole 是 DSL 业务角色的稳定 ID、名称与显示名。
type AppUsageRole struct{ ID, Name, Title string }

// AppUsageModelInfo 是应用正式版快照中的对象与业务角色。
type AppUsageModelInfo struct {
	Objects []AppUsageObject
	Roles   []AppUsageRole
}

// AppUsageModel 是 Deps.Apps 的可选扩展（cmd/zeokeel 以当前快照实现）；未实现时对象与角色只显示名称 / ID。
type AppUsageModel interface {
	UsageModel(app string) (AppUsageModelInfo, bool)
}

// 分区名。
const (
	usageActivity  = "activity"
	usageRoles     = "roles"
	usageApprovals = "approvals"
	usageData      = "data"
	usageAssistant = "assistant"
	usageErrors    = "errors"

	usageDays       = 30
	usageTopObjects = 6
)

var usageAllSections = []string{usageActivity, usageRoles, usageApprovals, usageData, usageAssistant, usageErrors}

// usageUserErrors 是 "使用问题"（权限、输入、冲突等）的错误码，其余算 "系统问题"。
// bounded: 只读常量表，初始化后不再写入。
var usageUserErrors = map[string]bool{
	"validation_failed": true, "invalid_input": true, "forbidden": true, "not_found": true, "conflict": true,
	"confirmation_required": true, "unauthenticated": true, "rate_limited": true, "precondition_failed": true, "quota_exceeded": true,
	"expired": true, "denied": true,
}

// bounded: 只读常量表，初始化后不再写入。
var builtinRoleTitles = map[string][2]string{
	store.RoleAdminID:     {"应用负责人", "owner"},
	store.RoleDeveloperID: {"应用开发者", "developer"},
	store.RoleBizAdminID:  {"业务管理员", "biz_admin"},
}

func (s *Service) appUsageSpecs() []contract.CapabilitySpec {
	daily := func(props string) string {
		return `{"type":"array","items":{"type":"object","properties":{"date":{"type":"string","format":"date"},` + props + `},"required":["date"]}}`
	}
	n := `{"type":"integer","minimum":0}`
	out := outSchema(
		prop("app", `{"type":"string"}`)+","+prop("generatedAt", dateTime)+","+
			prop("sections", `{"type":"array","items":{"type":"string","enum":["activity","roles","approvals","data","assistant","errors"]}}`)+","+
			prop("activity", outSchema(prop("active7", n)+","+prop("active30", n)+","+prop("prevActive7", n)+","+
				prop("daily", daily(`"users":`+n+`,"calls":`+n)), "active7", "active30", "prevActive7", "daily"))+","+
			prop("roles", `{"type":"array","items":`+outSchema(prop("id", `{"type":"string"}`)+","+prop("name", `{"type":"string"}`)+","+
				prop("title", `{"type":"string"}`)+","+prop("level", `{"type":"string","enum":["owner","developer","biz_admin","business"]}`)+","+
				prop("members", n), "id", "title", "level", "members")+`}`)+","+
			prop("approvals", outSchema(prop("open", n)+","+prop("overdue", n)+","+prop("oldest", `{"type":"array","items":`+
				outSchema(prop("title", `{"type":"string"}`)+","+prop("assignee", `{"type":"string"}`)+","+prop("since", dateTime)+","+
					prop("dueAt", dateTime)+","+prop("overdue", `{"type":"boolean"}`)+","+prop("refId", `{"type":"string"}`)+","+
					prop("link", `{"type":"object"}`), "title", "assignee", "since", "overdue")+`}`), "open", "overdue", "oldest"))+","+
			prop("data", outSchema(prop("new30", n)+","+prop("objects", `{"type":"array","items":`+
				outSchema(prop("name", `{"type":"string"}`)+","+prop("title", `{"type":"string"}`)+","+prop("total", n)+","+
					prop("new7", n)+","+prop("new30", n)+","+prop("daily", daily(`"count":`+n)), "name", "title", "total", "new7", "new30", "daily")+`}`),
				"new30", "objects"))+","+
			prop("assistant", outSchema(prop("calls30", n)+","+prop("failed30", n)+","+prop("failureRate", `{"type":"number","minimum":0,"maximum":1}`)+","+
				prop("users30", n)+","+prop("daily", daily(`"calls":`+n+`,"failed":`+n)), "calls30", "failed30", "failureRate", "users30", "daily"))+","+
			prop("errors", outSchema(prop("count7", n)+","+prop("items", `{"type":"array","items":`+
				outSchema(prop("capability", `{"type":"string"}`)+","+prop("title", `{"type":"string"}`)+","+prop("code", `{"type":"string"}`)+","+
					prop("kind", `{"type":"string","enum":["system","user"]}`)+","+prop("count", n)+","+prop("lastAt", dateTime),
					"capability", "title", "code", "kind", "count", "lastAt")+`}`), "count7", "items")),
		"app", "generatedAt", "sections")
	sp := querySpec("platform.app.usage", "应用使用情况",
		"应用运营视图：近 7 / 30 天活跃用户与趋势、各角色人数、卡住的审批、主要对象的数据增长、助理在本应用的调用量与失败率、最近错误。"+
			"按调用者在该应用的角色返回可见的分区（平台管理员与负责人全部；业务管理员看业务部分；开发者看技术部分）。",
		prop("app", `{"type":"string","minLength":1,"maxLength":64}`), out, s.appUsage, ex("客户关系管理的使用情况", `{"app":"crm"}`, ""))
	sp.Input = []byte(objSchema(prop("app", `{"type":"string","minLength":1,"maxLength":64}`), "app"))
	uiOnly(&sp)
	return []contract.CapabilitySpec{sp}
}

// usageSectionsFor 按平台管理员身份与应用内置角色决定可见分区（8.3.1）；nil 表示无权。
func usageSectionsFor(platformAdmin bool, roles []string) []string {
	if platformAdmin || slices.Contains(roles, store.RoleAdminID) {
		return usageAllSections
	}
	set := map[string]bool{}
	if slices.Contains(roles, store.RoleBizAdminID) {
		for _, k := range []string{usageActivity, usageRoles, usageApprovals, usageData} {
			set[k] = true
		}
	}
	if slices.Contains(roles, store.RoleDeveloperID) {
		for _, k := range []string{usageActivity, usageAssistant, usageErrors} {
			set[k] = true
		}
	}
	var out []string
	for _, k := range usageAllSections {
		if set[k] {
			out = append(out, k)
		}
	}
	return out
}

func (s *Service) appUsage(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		App string `json:"app"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		_, err := loadApp(ctx, tx, in.App, false)
		return err
	}); err != nil {
		return nil, err
	}
	sub, err := s.Subject(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	admin := slices.Contains(sub.PlatformRoles, RolePlatformAdmin)
	var roles []string
	if !admin {
		roles, err = s.appRoleIDs(ctx, in.App, c.Principal.UserID)
		if err != nil && !errors.Is(err, ErrAppNotReady) {
			return nil, err
		}
	}
	sections := usageSectionsFor(admin, roles)
	if len(sections) == 0 {
		return nil, contract.Errorf(contract.CodeForbidden, "只有应用负责人、开发者、业务管理员或平台管理员可以查看使用情况")
	}
	var model AppUsageModelInfo
	if m, ok := s.d.Apps.(AppUsageModel); ok && s.d.Apps != nil {
		model, _ = m.UsageModel(in.App)
	}
	now := s.d.Now()
	loc := s.billingLoc()
	today := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc)
	start := today.AddDate(0, 0, -(usageDays - 1))
	days := make([]string, usageDays)
	for i := range days {
		days[i] = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	u := &usageBuilder{s: s, app: in.App, now: now, start: start, loc: loc, days: days, model: model}
	out := map[string]any{"app": in.App, "generatedAt": now, "sections": sections}
	has := func(k string) bool { return slices.Contains(sections, k) }

	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		if has(usageActivity) {
			v, err := u.activity(ctx, tx)
			if err != nil {
				return err
			}
			out[usageActivity] = v
		}
		if has(usageApprovals) {
			v, err := u.approvals(ctx, tx)
			if err != nil {
				return err
			}
			out[usageApprovals] = v
		}
		if has(usageAssistant) {
			v, err := u.assistant(ctx, tx)
			if err != nil {
				return err
			}
			out[usageAssistant] = v
		}
		if has(usageErrors) {
			v, err := u.errors(ctx, tx)
			if err != nil {
				return err
			}
			out[usageErrors] = v
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if has(usageRoles) || has(usageData) {
		roleUsers, data, err := u.appSide(ctx, has(usageRoles), has(usageData))
		if err != nil {
			return nil, err
		}
		if has(usageRoles) {
			v, err := u.roles(ctx, c, roleUsers)
			if err != nil {
				return nil, err
			}
			out[usageRoles] = v
		}
		if has(usageData) {
			out[usageData] = data
		}
	}
	return result(out), nil
}

type usageBuilder struct {
	s     *Service
	app   string
	now   time.Time
	start time.Time
	loc   *time.Location
	days  []string
	model AppUsageModelInfo
}

// dayIndex 返回日期在 30 天窗口中的下标（不在窗口内为 -1）。
func (u *usageBuilder) dayIndex(d time.Time) int {
	k := d.Format(time.DateOnly)
	return slices.Index(u.days, k)
}

func (u *usageBuilder) activity(ctx context.Context, tx pgx.Tx) (map[string]any, error) {
	var a7, a30, prev int64
	if err := tx.QueryRow(ctx, appUsageQ("activity_counts"), u.app, u.now.Add(-7*24*time.Hour), u.now.Add(-30*24*time.Hour),
		u.now.Add(-14*24*time.Hour), contract.SystemUserID).Scan(&a7, &a30, &prev); err != nil {
		return nil, fmt.Errorf("统计活跃用户: %w", err)
	}
	daily := make([]map[string]any, len(u.days))
	for i, d := range u.days {
		daily[i] = map[string]any{"date": d, "users": 0, "calls": 0}
	}
	rows, err := tx.Query(ctx, appUsageQ("activity_daily"), u.app, u.start, u.loc.String(), contract.SystemUserID)
	if err != nil {
		return nil, fmt.Errorf("统计每日活跃: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d time.Time
		var users, calls int64
		if err := rows.Scan(&d, &users, &calls); err != nil {
			return nil, err
		}
		if i := u.dayIndex(d); i >= 0 {
			daily[i]["users"], daily[i]["calls"] = users, calls
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"active7": a7, "active30": a30, "prevActive7": prev, "daily": daily}, nil
}

func (u *usageBuilder) approvals(ctx context.Context, tx pgx.Tx) (map[string]any, error) {
	var open, overdue int64
	if err := tx.QueryRow(ctx, appUsageQ("approvals_counts"), u.app, u.now).Scan(&open, &overdue); err != nil {
		return nil, fmt.Errorf("统计审批待办: %w", err)
	}
	rows, err := tx.Query(ctx, appUsageQ("approvals_oldest"), u.app)
	if err != nil {
		return nil, fmt.Errorf("读取审批待办: %w", err)
	}
	defer rows.Close()
	oldest := []map[string]any{}
	for rows.Next() {
		var title, assignee, ref string
		var since time.Time
		var due *time.Time
		var link []byte
		if err := rows.Scan(&title, &assignee, &since, &due, &ref, &link); err != nil {
			return nil, err
		}
		item := map[string]any{"title": title, "assignee": assignee, "since": since, "overdue": due != nil && due.Before(u.now), "refId": ref}
		if due != nil {
			item["dueAt"] = *due
		}
		if len(link) > 0 && json.Valid(link) && link[0] == '{' {
			item["link"] = json.RawMessage(link)
		}
		oldest = append(oldest, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"open": open, "overdue": overdue, "oldest": oldest}, nil
}

func (u *usageBuilder) assistant(ctx context.Context, tx pgx.Tx) (map[string]any, error) {
	var calls, failed, users int64
	if err := tx.QueryRow(ctx, appUsageQ("assistant_counts"), u.app, u.now.Add(-30*24*time.Hour)).Scan(&calls, &failed, &users); err != nil {
		return nil, fmt.Errorf("统计助理调用: %w", err)
	}
	daily := make([]map[string]any, len(u.days))
	for i, d := range u.days {
		daily[i] = map[string]any{"date": d, "calls": 0, "failed": 0}
	}
	rows, err := tx.Query(ctx, appUsageQ("assistant_daily"), u.app, u.start, u.loc.String())
	if err != nil {
		return nil, fmt.Errorf("统计每日助理调用: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d time.Time
		var cn, fn int64
		if err := rows.Scan(&d, &cn, &fn); err != nil {
			return nil, err
		}
		if i := u.dayIndex(d); i >= 0 {
			daily[i]["calls"], daily[i]["failed"] = cn, fn
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rate := 0.0
	if calls > 0 {
		rate = float64(failed) / float64(calls)
	}
	return map[string]any{"calls30": calls, "failed30": failed, "failureRate": rate, "users30": users, "daily": daily}, nil
}

func (u *usageBuilder) errors(ctx context.Context, tx pgx.Tx) (map[string]any, error) {
	since := u.now.Add(-7 * 24 * time.Hour)
	var total int64
	if err := tx.QueryRow(ctx, appUsageQ("errors_total"), u.app, since).Scan(&total); err != nil {
		return nil, fmt.Errorf("统计错误: %w", err)
	}
	rows, err := tx.Query(ctx, appUsageQ("errors_top"), u.app, since)
	if err != nil {
		return nil, fmt.Errorf("读取错误: %w", err)
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var capID, code string
		var n int64
		var last time.Time
		if err := rows.Scan(&capID, &code, &n, &last); err != nil {
			return nil, err
		}
		kind := "system"
		if usageUserErrors[code] {
			kind = "user"
		}
		items = append(items, map[string]any{"capability": capID, "title": u.s.capabilityTitle(capID), "code": code, "kind": kind, "count": n, "lastAt": last})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"count7": total, "items": items}, nil
}

// capabilityTitle 返回能力的业务名（目录中的标题；没有时用对象与动作拼）。
func (s *Service) capabilityTitle(capID string) string {
	if s.d.Catalog != nil {
		if info, ok := s.d.Catalog.CapabilityInfo(capID); ok && info.Title != "" {
			return info.Title
		}
	}
	parts := strings.Split(capID, ".")
	if len(parts) >= 2 {
		return strings.Join(parts[1:], " · ")
	}
	return capID
}

// appSide 以 zeokeel_app_<key>_rw 读取角色绑定（展开为用户）与数据增长。
func (u *usageBuilder) appSide(ctx context.Context, wantRoles, wantData bool) (map[string][]uuid.UUID, map[string]any, error) {
	roleUsers := map[string][]uuid.UUID{}
	var data map[string]any
	err := u.s.appTx(ctx, u.app, contract.SystemUserID, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		sys := pgx.Identifier{n.SysSchema}.Sanitize()
		if wantRoles {
			rows, err := tx.Query(ctx, strings.ReplaceAll(appUsageQ("role_members"), "{{sys}}", sys))
			if err != nil {
				return fmt.Errorf("读取角色成员: %w", err)
			}
			for rows.Next() {
				var role string
				var user uuid.UUID
				if err := rows.Scan(&role, &user); err != nil {
					rows.Close()
					return err
				}
				roleUsers[role] = append(roleUsers[role], user)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		if wantData {
			var err error
			data, err = u.data(ctx, tx, n.Schema, sys)
			return err
		}
		return nil
	})
	if errors.Is(err, ErrAppNotReady) {
		return roleUsers, map[string]any{"new30": 0, "objects": []any{}}, nil
	}
	if data == nil && wantData {
		data = map[string]any{"new30": 0, "objects": []any{}}
	}
	return roleUsers, data, err
}

func (u *usageBuilder) data(ctx context.Context, tx pgx.Tx, schema, sys string) (map[string]any, error) {
	type obj struct {
		name, title      string
		total, new7, n30 int64
		daily            []int64
	}
	objs := map[string]*obj{}
	known := map[string]string{}
	for _, o := range u.model.Objects {
		known[o.Name] = o.Title
	}
	get := func(name string) *obj {
		if len(known) > 0 {
			if _, ok := known[name]; !ok {
				return nil
			}
		}
		o := objs[name]
		if o == nil {
			o = &obj{name: name, title: name, daily: make([]int64, len(u.days))}
			if t := known[name]; t != "" {
				o.title = t
			}
			objs[name] = o
		}
		return o
	}
	rows, err := tx.Query(ctx, appUsageQ("data_totals"), schema)
	if err != nil {
		return nil, fmt.Errorf("读取记录数: %w", err)
	}
	for rows.Next() {
		var name string
		var total int64
		if err := rows.Scan(&name, &total); err != nil {
			rows.Close()
			return nil, err
		}
		if o := get(name); o != nil {
			o.total = total
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, strings.ReplaceAll(appUsageQ("data_new"), "{{sys}}", sys), u.start, u.loc.String())
	if err != nil {
		return nil, fmt.Errorf("统计新增记录: %w", err)
	}
	cut7 := u.now.In(u.loc).AddDate(0, 0, -6).Format(time.DateOnly)
	var new30 int64
	for rows.Next() {
		var name string
		var d time.Time
		var cnt int64
		if err := rows.Scan(&name, &d, &cnt); err != nil {
			rows.Close()
			return nil, err
		}
		o := get(name)
		i := u.dayIndex(d)
		if o == nil || i < 0 {
			continue
		}
		o.daily[i] += cnt
		o.n30 += cnt
		new30 += cnt
		if u.days[i] >= cut7 {
			o.new7 += cnt
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	list := make([]*obj, 0, len(objs))
	for _, o := range objs {
		list = append(list, o)
	}
	slices.SortFunc(list, func(a, b *obj) int {
		if a.total != b.total {
			return int(b.total - a.total)
		}
		if a.n30 != b.n30 {
			return int(b.n30 - a.n30)
		}
		return strings.Compare(a.name, b.name)
	})
	if len(list) > usageTopObjects {
		list = list[:usageTopObjects]
	}
	out := make([]map[string]any, 0, len(list))
	for _, o := range list {
		daily := make([]map[string]any, len(u.days))
		for i, d := range u.days {
			daily[i] = map[string]any{"date": d, "count": o.daily[i]}
		}
		out = append(out, map[string]any{"name": o.name, "title": o.title, "total": o.total, "new7": o.new7, "new30": o.n30, "daily": daily})
	}
	return map[string]any{"new30": new30, "objects": out}, nil
}

// roles 汇总各角色的 active 人数：内置角色在前，其后按 DSL 顺序；没有成员的 DSL 角色也列出。
func (u *usageBuilder) roles(ctx context.Context, c *contract.Call, roleUsers map[string][]uuid.UUID) ([]map[string]any, error) {
	var all []uuid.UUID
	for _, us := range roleUsers {
		all = append(all, us...)
	}
	active := map[uuid.UUID]bool{}
	if len(all) > 0 {
		err := u.s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, appUsageQ("active_users"), all)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			for _, id := range ids {
				active[id] = true
			}
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("读取用户状态: %w", err)
		}
	}
	count := func(role string) int {
		seen := map[uuid.UUID]bool{}
		for _, id := range roleUsers[role] {
			if active[id] {
				seen[id] = true
			}
		}
		return len(seen)
	}
	out := []map[string]any{}
	done := map[string]bool{}
	for _, id := range []string{store.RoleAdminID, store.RoleDeveloperID, store.RoleBizAdminID} {
		t := builtinRoleTitles[id]
		out = append(out, map[string]any{"id": id, "title": t[0], "level": t[1], "members": count(id)})
		done[id] = true
	}
	for _, r := range u.model.Roles {
		if done[r.ID] {
			continue
		}
		title := r.Title
		if title == "" {
			title = r.Name
		}
		out = append(out, map[string]any{"id": r.ID, "name": r.Name, "title": title, "level": "business", "members": count(r.ID)})
		done[r.ID] = true
	}
	var rest []string
	for id := range roleUsers {
		if !done[id] {
			rest = append(rest, id)
		}
	}
	slices.Sort(rest)
	for _, id := range rest {
		out = append(out, map[string]any{"id": id, "title": id, "level": "business", "members": count(id)})
	}
	return out, nil
}
