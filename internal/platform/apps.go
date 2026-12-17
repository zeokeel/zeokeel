package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// AppRecord 对应 platform.app 的一行（第 4.5.3 节）。
type AppRecord struct {
	ID          uuid.UUID  `json:"-"`
	Key         string     `json:"key"`
	Name        string     `json:"name"`
	Status      string     `json:"status"` // provisioning | active | disabled | deleting | deleted
	StorageMode string     `json:"-"`
	CreatedBy   uuid.UUID  `json:"createdBy"`
	CreatedAt   time.Time  `json:"createdAt"`
	DeletedAt   *time.Time `json:"deletedAt,omitempty"`
	// v2（第 4.5.3 节）
	Description   *string    `json:"description,omitempty"`
	Origin        string     `json:"origin"`               // blank | template:<模板名> | ai | import
	LaunchedAt    *time.Time `json:"launchedAt,omitempty"` // NULL = 构建中（第 6.20.7 节）
	TestEnvStatus string     `json:"testEnvStatus"`        // none | provisioning | ready | syncing | blocked | failed | deleting
	// CompanyID 是应用归属公司（ADR-095）：创建时取创建者的主公司，平台管理员可修改（platform.app.set_company）。
	CompanyID *uuid.UUID `json:"companyId,omitempty"`
}

// Building 报告应用是否构建中（从未发布到正式版，第 6.20.7 节）。
func (a *AppRecord) Building() bool { return a.LaunchedAt == nil }

// 应用状态（platform.app.status）。
const (
	AppProvisioning = "provisioning"
	AppActive       = "active"
	AppDisabled     = "disabled"
	AppDeleting     = "deleting"
	AppDeleted      = "deleted"
)

// 用户状态（platform.users.status，第 4.5.2 节）。
const (
	UserActive   = "active"
	UserDisabled = "disabled"
	UserPending  = "pending"
)

// 部门状态（platform.department.status）。
const (
	deptActive   = "active"
	deptArchived = "archived"
)

const appProps = `"key":{"type":"string"},"name":{"type":"string"},"status":{"type":"string","enum":["provisioning","active","disabled","deleting","deleted"]},` +
	`"createdBy":{"type":"string","format":"uuid"},"createdAt":{"type":"string","format":"date-time"},"deletedAt":{"type":"string","format":"date-time"},` +
	`"description":{"type":"string"},"origin":{"type":"string"},"launchedAt":{"type":"string","format":"date-time"},` +
	`"testEnvStatus":{"type":"string","enum":["none","provisioning","ready","syncing","blocked","failed","deleting"]},` +
	`"companyId":{"type":"string","format":"uuid","description":"归属公司"},"hasDraft":{"type":"boolean"},"updatedAt":{"type":"string","format":"date-time"},"myAccess":{"type":"object","properties":{"prod":{"type":"boolean"},"test":{"type":"boolean"},"admin":{"type":"boolean","description":"应用负责人（向后兼容，同 owner）"},"owner":{"type":"boolean"},"develop":{"type":"boolean","description":"负责人或开发者"},"manage":{"type":"boolean","description":"负责人或业务管理员"}},"required":["prod","test","admin","owner","develop","manage"]},"ownerCount":{"type":"integer","minimum":0,"description":"负责人人数（仅平台管理员与审计员可见）"},` +
	`"branding":{"type":"object","properties":{"title":{"type":"string"},"icon":{"type":"string"},"logo":{"type":"string"},"primaryColor":{"type":"string"}},"required":["title","primaryColor"]},` +
	`"mcpStage":{"type":"string","enum":["off","readonly","write_confirm","write"],"description":"正式版的 MCP 接入阶段；快照未加载时省略"}`

var appOutSchema = outSchema(appProps, "key", "name", "status", "origin", "hasDraft", "testEnvStatus", "myAccess", "branding")

const appKeySchema = `{"type":"string","pattern":"^[a-z][a-z0-9]{1,23}$","description":"应用 key：小写字母开头，小写字母与数字，2–24 个字符，创建后不可修改"}`

func (s *Service) appSpecs() []contract.CapabilitySpec {
	keyIn := prop("key", appKeySchema)
	list := querySpec("platform.app.list", "应用列表", "列出调用者可以使用的应用（在正式版或测试版中有任一有效角色；构建中的应用只对其负责人、开发者与测试版成员列出）；平台管理员与审计员看到全部应用。myAccess 给出调用者在正式版、测试版的访问与内置角色（owner 负责人、develop 负责人或开发者、manage 负责人或业务管理员；admin 同 owner），branding 为应用站点外观；平台管理员与审计员另得到 ownerCount（负责人人数）。",
		prop("status", `{"type":"string","enum":["provisioning","active","disabled","deleting","deleted"]}`),
		outSchema(`"items":{"type":"array","items":`+appOutSchema+`}`, "items"), s.appList, ex("我的应用", `{}`, ""))
	list.Tier = contract.TierCore
	get := querySpec("platform.app.get", "应用详情", "按 key 读取应用的注册信息与状态。",
		keyIn, appOutSchema, s.appGet, ex("读取 CRM", `{"key":"crm"}`, ""))
	get.Input = json.RawMessage(objSchema(keyIn, "key"))

	jobOut := outSchema(`"key":{"type":"string"},"status":{"type":"string"},"jobId":{"type":"string","format":"uuid"}`, "key", "status", "jobId")
	createOut := outSchema(`"key":{"type":"string"},"status":{"type":"string"},"jobId":{"type":"string","format":"uuid"},"testEnvStatus":{"type":"string"}`,
		"key", "status", "jobId", "testEnvStatus")
	create := mutationSpec("platform.app.create", "新建应用",
		"登记新应用（状态 provisioning）并入队建库任务；任务完成后应用变为 active，创建者成为应用负责人。template 为内置模板名（例如 crm、oa），省略时为空白应用。"+
			"stage 为 draft 时正式版只发布空白应用、模板内容成为草稿（构建中，可在测试版试用后发布）；testEnv 为是否创建测试版（stage 为 draft 时默认是）。"+
			"应用构建者同时构建中的应用数有上限。",
		contract.RiskMedium, false,
		keyIn+","+prop("name", `{"type":"string","minLength":1,"maxLength":100}`)+","+prop("template", `{"type":"string","pattern":"^[a-z][a-z0-9_-]{0,63}$"}`)+","+
			prop("description", `{"type":"string","maxLength":2000,"description":"用户描述的业务需求"}`)+","+
			prop("stage", `{"type":"string","enum":["published","draft"],"default":"published"}`)+","+prop("testEnv", `{"type":"boolean"}`)+","+
			prop("origin", `{"type":"string","enum":["ai"],"description":"向导经 AI 生成应用时传 ai；其他来源由服务端推导（给出 template 时为 template:<名>）"}`),
		createOut, []string{"key", "name"}, s.appCreate,
		ex("从 OA 模板新建", `{"key":"hr","name":"人事管理","template":"oa"}`, ""),
		ex("向导：从模板构建", `{"key":"hr2","name":"人事管理","description":"请假与入职","template":"oa","stage":"draft"}`, ""))
	create.Annotations = contract.Annotations{}
	discard := mutationSpec("platform.app.discard", "丢弃构建中的应用",
		"删除从未发布到正式版的应用（含测试版）：只限应用创建者本人或平台管理员；已上线的应用请用 platform.app.delete。丢弃后 key 不可复用。",
		contract.RiskMedium, true, keyIn, jobOut, []string{"key"}, s.appDiscard, ex("丢弃向导中新建的应用", `{"key":"hr2"}`, ""))
	// ADR-029：丢弃从未上线的应用与创建对等（无正式数据与使用者），不需要人工确认；已上线的应用走 platform.app.delete（人工确认）。
	discard.Confirm = contract.ConfirmNone
	statusOut := outSchema(`"key":{"type":"string"},"status":{"type":"string"}`, "key", "status")
	disable := mutationSpec("platform.app.disable", "停用应用", "停用 active 应用：其全部能力返回 unavailable，数据保留。", contract.RiskHigh, true,
		keyIn, statusOut, []string{"key"}, s.appDisable, ex("停用", `{"key":"crm"}`, `{"key":"crm","status":"disabled"}`))
	enable := mutationSpec("platform.app.enable", "启用应用", "重新启用已停用的应用。", contract.RiskHigh, true,
		keyIn, statusOut, []string{"key"}, s.appEnable, ex("启用", `{"key":"crm"}`, `{"key":"crm","status":"active"}`))
	del := mutationSpec("platform.app.delete", "删除应用",
		"删除应用：立即停止服务（deleting），后台删除其全部 schema、角色与附件，不可恢复；key 不可复用。exportBackup 为 true 时先导出备份。需要重新认证。",
		contract.RiskCritical, true, keyIn+","+prop("exportBackup", `{"type":"boolean","default":false}`),
		jobOut, []string{"key"}, s.appDelete, ex("删除并备份", `{"key":"oa","exportBackup":true}`, ""))
	queued := outSchema(`"jobId":{"type":"string","format":"uuid"},"status":{"type":"string","enum":["queued"]}`, "jobId", "status")
	export := mutationSpec("platform.app.export", "导出应用", "后台导出应用的 DSL 与业务数据到文件存储，用 job 查询进度与文件。", contract.RiskHigh, false,
		keyIn, queued, []string{"key"}, s.appExport,
		ex("导出 CRM", `{"key":"crm"}`, `{"jobId":"`+exJobID+`","status":"queued"}`))
	export.Kind = contract.KindJob
	imp := mutationSpec("platform.app.import", "导入应用",
		"从导出包新建应用（状态 provisioning），后台发布导出包中的 DSL（组名与应用 key 改写为本部署与新 key）。导出包由 fileId（导出任务结果中的 <应用 key>/<文件 ID>）或 content（导出包文本，≤ 10 MiB）给出，二者选一。"+
			"给出 targetApp 时为升级导入（不能同时给出 key / name）：导出包必须来自同一应用（应用标识相同），其 DSL 存为该应用的草稿并返回迁移计划；不导入数据、不发布（发布用 <app>.dsl.publish）。"+
			"目标已有内容不同的草稿时返回 conflict，replaceDraft 为 true 时覆盖。新建导入仅平台管理员；升级导入为平台管理员或目标应用的负责人 / 开发者。",
		contract.RiskHigh, true,
		keyIn+","+prop("name", `{"type":"string","minLength":1,"maxLength":100}`)+","+
			prop("fileId", `{"type":"string","minLength":1,"maxLength":200}`)+","+
			prop("content", fmt.Sprintf(`{"type":"string","minLength":1,"maxLength":%d,"description":"导出包文本（与 fileId 二选一，UTF-8 不超过 10 MiB）"}`, MaxImportContentBytes))+","+
			prop("targetApp", `{"type":"string","minLength":1,"maxLength":63,"description":"升级导入的目标应用 key"}`)+","+
			prop("replaceDraft", `{"type":"boolean","default":false,"description":"升级导入时覆盖目标应用未发布的草稿"}`),
		`{"type":"object","properties":{"jobId":{"type":"string","format":"uuid"},"status":{"type":"string","enum":["queued"]},`+
			`"draft":{"type":"object"},"plan":{"type":"object"},"trashDays":{"type":"integer"}}}`, nil, s.appImport,
		ex("导入备份", `{"key":"crmcopy","name":"CRM 副本","fileId":"fil_01JF8Z6X3T8ZK4MNT9Q2W7E4R6"}`, ""),
		ex("粘贴导出包导入", `{"key":"crmcopy2","name":"CRM 副本 2","content":"apiVersion: zeokeel.io/v1\nkind: Application\nmetadata:\n  name: crmcopy2\n"}`, ""),
		ex("把测试部署导出的新版本升级到正式部署（存为草稿）", `{"targetApp":"crm","content":"apiVersion: zeokeel.io/v1\nkind: Application\nmetadata:\n  name: crm\n"}`, ""))
	imp.Kind = contract.KindJob
	imp.Authorize = s.authorizeImport // 新建导入：平台管理员；升级导入：平台管理员或目标应用的负责人 / 开发者（appimport_upgrade.go）
	return []contract.CapabilitySpec{list, get, create, discard, disable, enable, del, export, imp}
}

const appCols = `id, key, name, status, storage_mode, created_by, created_at, deleted_at, description, origin, launched_at, test_env_status, company_id`

func scanApp(row pgx.Row) (*AppRecord, error) {
	var a AppRecord
	err := row.Scan(&a.ID, &a.Key, &a.Name, &a.Status, &a.StorageMode, &a.CreatedBy, &a.CreatedAt, &a.DeletedAt,
		&a.Description, &a.Origin, &a.LaunchedAt, &a.TestEnvStatus, &a.CompanyID)
	return &a, err
}

func loadApp(ctx context.Context, tx pgx.Tx, key string, lock bool) (*AppRecord, error) {
	q := `SELECT ` + appCols + ` FROM platform.app WHERE key = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	a, err := scanApp(tx.QueryRow(ctx, q, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("应用")
	}
	return a, err
}

// seesAllApps：platform_admin、auditor 看到全部应用（第 8.11 节）。
func (s *Service) seesAllApps(ctx context.Context, userID uuid.UUID) (bool, error) {
	sub, err := s.Subject(ctx, userID)
	if err != nil {
		return false, err
	}
	return slices.Contains(sub.PlatformRoles, RolePlatformAdmin) || slices.Contains(sub.PlatformRoles, RoleAuditor), nil
}

// hasAnyAppRole 报告用户在应用中是否有任一有效角色（应用未就绪视为没有）。
func (s *Service) hasAnyAppRole(ctx context.Context, app string, userID uuid.UUID) (bool, error) {
	roles, err := s.appRoleIDs(ctx, app, userID)
	if errors.Is(err, ErrAppNotReady) {
		return false, nil
	}
	return len(roles) > 0, err
}

func (s *Service) appList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Status string `json:"status"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	all, err := s.seesAllApps(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	var apps []*AppRecord
	var sc *orgScope // 分级管理员另看到归属其范围内公司的应用（只读，ADR-096）
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		if !all {
			var err error
			if sc, _, err = loadAdminScope(ctx, tx, c.Principal.UserID); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+appCols+` FROM platform.app
WHERE ($1 = '' AND status <> 'deleted') OR status = $1 ORDER BY key`, in.Status)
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
	items := []appView{}
	for _, a := range apps {
		acc, err := s.appAccess(ctx, a, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if !all && !acc.visible(a, c.Principal.UserID) && (sc == nil || a.CompanyID == nil || !sc.has(*a.CompanyID)) {
			continue
		}
		v := s.viewOf(a, acc)
		if err = s.withDSLState(ctx, &v); err != nil {
			return nil, err
		}
		if all {
			s.withOwnerCount(ctx, &v)
		}
		items = append(items, v)
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) appGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var a *AppRecord
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		a, err = loadApp(ctx, tx, in.Key, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	all, err := s.seesAllApps(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	acc, err := s.appAccess(ctx, a, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	if !all && !acc.visible(a, c.Principal.UserID) {
		return nil, notFound("应用") // 不泄露无权访问的应用是否存在
	}
	v := s.viewOf(a, acc)
	if err = s.withDSLState(ctx, &v); err != nil {
		return nil, err
	}
	if all {
		s.withOwnerCount(ctx, &v)
	}
	return result(v), nil
}

func (s *Service) lifecycle() (AppLifecycle, error) {
	if s.d.Lifecycle == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "应用生命周期服务未启用")
	}
	return s.d.Lifecycle, nil
}

// newApp 是 insertApp 的 v2 字段。
type newApp struct {
	Description   string
	Origin        string // 空为 blank
	TestEnvStatus string // 空为 none
}

// insertApp 登记 provisioning 应用（第 6.19.1 节）。
func (s *Service) insertApp(ctx context.Context, tx pgx.Tx, key, name string, by uuid.UUID, opts ...newApp) (*AppRecord, error) {
	if err := store.ValidateAppKey(key); err != nil {
		return nil, validation("key", reasonInvalid, "应用 key 不合法或为保留名")
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.app WHERE key = $1)`, key).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, validation("key", reasonDuplicate, "应用 key 已被使用（已删除应用的 key 也不可复用）")
	}
	a := &AppRecord{ID: s.d.NewID(), Key: key, Name: name, Status: AppProvisioning, StorageMode: "schema", CreatedBy: by, CreatedAt: s.d.Now(),
		Origin: "blank", TestEnvStatus: "none"}
	for _, o := range opts {
		if o.Description != "" {
			a.Description = &o.Description
		}
		if o.Origin != "" {
			a.Origin = o.Origin
		}
		if o.TestEnvStatus != "" {
			a.TestEnvStatus = o.TestEnvStatus
		}
	}
	company, err := primaryCompanyOf(ctx, tx, by) // 应用归属创建者的主公司（ADR-095）
	if err != nil {
		return nil, err
	}
	a.CompanyID = company
	if _, err := tx.Exec(ctx, `INSERT INTO platform.app (id, key, name, status, storage_mode, created_by, created_at, description, origin, test_env_status, company_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		a.ID, a.Key, a.Name, a.Status, a.StorageMode, a.CreatedBy, a.CreatedAt, a.Description, a.Origin, a.TestEnvStatus, a.CompanyID); err != nil {
		return nil, mapDBError(err)
	}
	return a, nil
}

func (s *Service) appCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key         string `json:"key"`
		Name        string `json:"name"`
		Template    string `json:"template"`
		Description string `json:"description"`
		Stage       string `json:"stage"`
		TestEnv     *bool  `json:"testEnv"`
		Origin      string `json:"origin"` // 只接受 "ai"（inputSchema 限定）
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	req := ProvisionRequest{Template: in.Template, Stage: in.Stage, Description: in.Description}
	if req.Stage == "" {
		req.Stage = StagePublished
	}
	req.TestEnv = req.Stage == StageDraft // stage = draft 默认（且总是）创建测试环境（第 6.19.1 节）
	if in.TestEnv != nil && req.Stage != StageDraft {
		req.TestEnv = *in.TestEnv
	}
	opts := newApp{Description: in.Description, Origin: "blank", TestEnvStatus: "none"}
	if in.Origin == "ai" {
		opts.Origin = "ai"
	}
	if in.Template != "" {
		opts.Origin = "template:" + in.Template
	}
	if req.TestEnv {
		opts.TestEnvStatus = "provisioning"
	}
	lc, err := s.lifecycle()
	if err != nil {
		return nil, err
	}
	sub, err := s.Subject(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	limited := !slices.Contains(sub.PlatformRoles, RolePlatformAdmin) // platform_admin 不受构建中应用上限约束（第 6.20.8 节）
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if limited {
			if err := checkUnlaunchedLimit(ctx, tx, c.Principal.UserID); err != nil {
				return nil, err
			}
		}
		a, err := s.insertApp(ctx, tx, in.Key, in.Name, c.Principal.UserID, opts)
		if err != nil {
			return nil, err
		}
		job, err := lc.EnqueueProvision(ctx, tx, *a, req, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"key": a.Key, "status": a.Status, "jobId": job, "testEnvStatus": a.TestEnvStatus}}, nil
	})
}

// SettingMaxUnlaunched 是每个用户同时拥有的构建中应用数上限（第 6.20.8 节，默认 DefaultMaxUnlaunched）。
const (
	SettingMaxUnlaunched = "app.max_unlaunched_per_user"
	DefaultMaxUnlaunched = 5
)

// checkUnlaunchedLimit 在事务中（按用户加锁，避免并发创建越过上限）检查调用者的构建中应用数。
func checkUnlaunchedLimit(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('zeokeel:app.create:' || $1::text, 0))`, user); err != nil {
		return fmt.Errorf("构建中应用上限加锁: %w", err)
	}
	limit := DefaultMaxUnlaunched
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT value FROM platform.setting WHERE key = $1`, SettingMaxUnlaunched).Scan(&raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if len(raw) > 0 {
		var v int
		if json.Unmarshal(raw, &v) == nil && v > 0 {
			limit = v
		}
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.app
WHERE created_by = $1 AND launched_at IS NULL AND status NOT IN ('deleting', 'deleted')`, user).Scan(&n); err != nil {
		return err
	}
	if n >= limit {
		return contract.Errorf(contract.CodeConflict, "构建中的应用过多（上限 %d 个），请先发布或丢弃", limit)
	}
	return nil
}

// appDiscard 丢弃构建中的应用（第 6.20.8 节）：创建者本人或 platform_admin；已上线返回 conflict；执行与删除相同的任务（不导出备份）。
func (s *Service) appDiscard(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	lc, err := s.lifecycle()
	if err != nil {
		return nil, err
	}
	sub, err := s.Subject(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	admin := slices.Contains(sub.PlatformRoles, RolePlatformAdmin)
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		a, err := loadApp(ctx, tx, in.Key, true)
		if err != nil {
			return nil, err
		}
		if !admin && a.CreatedBy != c.Principal.UserID {
			return nil, notFound("应用") // 不泄露他人应用是否存在
		}
		if !a.Building() {
			return nil, contract.Errorf(contract.CodeConflict, "应用已上线，不能丢弃；请由平台管理员删除（platform.app.delete）")
		}
		if !slices.Contains([]string{AppProvisioning, AppActive, AppDisabled}, a.Status) {
			return nil, validation("key", reasonInvalid, "应用当前状态为 "+a.Status+"，不能执行该操作")
		}
		if err := setAppStatus(ctx, tx, a.Key, AppDeleting); err != nil {
			return nil, err
		}
		job, err := lc.EnqueueDelete(ctx, tx, *a, false, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"key": a.Key, "status": AppDeleting, "jobId": job}}, nil
	})
}

// setAppStatus 修改应用状态并广播 app_status（第 4.3 节、第 6.19 节）。
func setAppStatus(ctx context.Context, tx pgx.Tx, key, status string) error {
	if _, err := tx.Exec(ctx, `UPDATE platform.app SET status = $2 WHERE key = $1`, key, status); err != nil {
		return err
	}
	return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventAppStatus, App: key, Status: status})
}

// transitionApp 在 from 状态下把应用置为 to（to 为空表示不改状态），after 在同一事务中执行（入队任务）。
func (s *Service) transitionApp(ctx context.Context, c *contract.Call, from []string, to string,
	after func(ctx context.Context, tx pgx.Tx, a *AppRecord) (map[string]any, error)) (*contract.Result, error) {
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		a, err := loadApp(ctx, tx, in.Key, true)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(from, a.Status) {
			return nil, validation("key", reasonInvalid, "应用当前状态为 "+a.Status+"，不能执行该操作")
		}
		status := a.Status
		if to != "" {
			if err := setAppStatus(ctx, tx, a.Key, to); err != nil {
				return nil, err
			}
			status = to
		}
		out := map[string]any{"key": a.Key, "status": status}
		if after != nil {
			extra, err := after(ctx, tx, a)
			if err != nil {
				return nil, err
			}
			for k, v := range extra {
				out[k] = v
			}
		}
		return &outcome{Value: out}, nil
	})
}

func (s *Service) appDisable(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.transitionApp(ctx, c, []string{AppActive}, AppDisabled, nil)
}

func (s *Service) appEnable(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	return s.transitionApp(ctx, c, []string{AppDisabled}, AppActive, nil)
}

func (s *Service) appDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		ExportBackup bool `json:"exportBackup"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	lc, err := s.lifecycle()
	if err != nil {
		return nil, err
	}
	// provisioning 的应用也可以删除（第 6.19.1 节：任务失败后可直接删除，6.19.2 能处理部分创建的状态）。
	return s.transitionApp(ctx, c, []string{AppProvisioning, AppActive, AppDisabled}, AppDeleting,
		func(ctx context.Context, tx pgx.Tx, a *AppRecord) (map[string]any, error) {
			job, err := lc.EnqueueDelete(ctx, tx, *a, in.ExportBackup, c.Principal.UserID)
			return map[string]any{"jobId": job}, err
		})
}

func (s *Service) appExport(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	lc, err := s.lifecycle()
	if err != nil {
		return nil, err
	}
	return s.transitionApp(ctx, c, []string{AppActive, AppDisabled}, "",
		func(ctx context.Context, tx pgx.Tx, a *AppRecord) (map[string]any, error) {
			job, err := lc.EnqueueExport(ctx, tx, *a, c.Principal.UserID)
			return map[string]any{"jobId": job, "status": "queued"}, err
		})
}

// MaxImportContentBytes 是 platform.app.import 的 content（导出包文本）的上限。
const MaxImportContentBytes = 10 << 20

func (s *Service) appImport(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Key          string `json:"key"`
		Name         string `json:"name"`
		FileID       string `json:"fileId"`
		Content      string `json:"content"`
		TargetApp    string `json:"targetApp"`
		ReplaceDraft bool   `json:"replaceDraft"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if (in.FileID == "") == (in.Content == "") {
		return nil, validation("fileId", reasonRequired, "fileId 与 content 必须且只能给出一个")
	}
	if len(in.Content) > MaxImportContentBytes {
		return nil, validation("content", reasonInvalid, "导出包文本不能超过 10 MiB")
	}
	src := ImportSource{FileID: in.FileID, Content: in.Content}
	if in.TargetApp != "" {
		if in.Key != "" || in.Name != "" {
			return nil, validation("targetApp", reasonInvalid, "升级导入（targetApp）不能同时给出 key 或 name")
		}
		return s.appImportInto(ctx, c, in.TargetApp, src, in.ReplaceDraft)
	}
	switch {
	case in.Key == "":
		return nil, validation("key", reasonRequired, "新建导入必须给出 key")
	case in.Name == "":
		return nil, validation("name", reasonRequired, "新建导入必须给出 name")
	}
	lc, err := s.lifecycle()
	if err != nil {
		return nil, err
	}
	// 审计不保存导出包正文，只记录其字节数。
	var auditArgs json.RawMessage
	if in.Content != "" {
		auditArgs, _ = json.Marshal(map[string]any{"key": in.Key, "name": in.Name, "contentBytes": len(in.Content)})
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		a, err := s.insertApp(ctx, tx, in.Key, in.Name, c.Principal.UserID, newApp{Origin: "import"})
		if err != nil {
			return nil, err
		}
		job, err := lc.EnqueueImport(ctx, tx, *a, src, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"jobId": job, "status": "queued"}, AuditArgs: auditArgs}, nil
	})
}
