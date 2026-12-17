package platform

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 创建阶段（platform.app.create 的 stage，第 6.19.1 节）。
const (
	StagePublished = "published"
	StageDraft     = "draft"
)

// ProvisionRequest 是 platform.app.create 交给 AppLifecycle.EnqueueProvision 的创建参数（第 6.19.1 节）。
type ProvisionRequest struct {
	Template    string // 内置模板名；空为空白应用
	Stage       string // published | draft
	TestEnv     bool   // 是否在启用后创建测试环境（stage = draft 时总是 true）
	Description string // 用户描述的需求（stage = draft 时写入空白 Application 的 description，前 1024 字符）
}

// DefaultPrimaryColor 是设计系统主色（第 12.10.1 节），branding 缺省时使用。
const DefaultPrimaryColor = "#3358D4"

// AppBrandingInfo 是 platform.app.list / get 的 branding（第 10.13 节）。
type AppBrandingInfo struct {
	Title        string `json:"title"`
	Icon         string `json:"icon,omitempty"`
	Logo         string `json:"logo,omitempty"`
	PrimaryColor string `json:"primaryColor"`
}

// AppBranding 由 Deps.Apps（platform.AppInfo 的实现）可选实现：返回应用快照中已填入默认值的 branding。
// draft = true 时取草稿（测试环境快照），用于构建中的应用；快照未加载时 ok = false。
type AppBranding interface {
	Branding(app string, draft bool) (AppBrandingInfo, bool)
}

// AppAccess 是调用者对一个应用的访问（platform.app.list / get 的 myAccess）。
type AppAccess struct {
	Prod  bool `json:"prod"`  // 在正式版中有任一有效角色
	Test  bool `json:"test"`  // 在测试版中有任一有效角色（含正式版负责人 / 开发者隐式拥有的 rol_admin，第 6.20.6 节）
	Admin bool `json:"admin"` // 正式版应用负责人（向后兼容，同 owner）
	// 内置角色（第 8.3.1 节，ADR-232）
	Owner   bool `json:"owner"`   // 应用负责人 rol_admin
	Develop bool `json:"develop"` // 负责人或开发者（构建工作室）
	Manage  bool `json:"manage"`  // 负责人或业务管理员（应用设置：角色与成员、运行记录；也表示全部数据可读）
}

// visible：非平台管理员 / 审计员可见的应用（第 8.11 节）：active；已上线时在任一环境有角色，构建中时为负责人 / 开发者或测试版成员。
// 另外，构建中应用的创建者在创建完成前（尚未绑定 rol_admin）与丢弃过程中也能看到它（新建向导轮询 platform.app.get）。
func (acc AppAccess) visible(a *AppRecord, user uuid.UUID) bool {
	if a.Building() && a.CreatedBy == user && a.Status != AppDeleted {
		return true
	}
	if a.Status != AppActive {
		return false
	}
	if a.Building() {
		return acc.Develop || acc.Test
	}
	return acc.Prod || acc.Test
}

// testEnvReady 报告测试环境是否已创建（可以访问）。
func testEnvReady(status string) bool {
	switch status {
	case "ready", "syncing", "blocked", "failed":
		return true
	}
	return false
}

// appAccess 计算调用者在应用两个环境中的访问。
func (s *Service) appAccess(ctx context.Context, a *AppRecord, user uuid.UUID) (AppAccess, error) {
	var acc AppAccess
	if s.d.Roles == nil {
		return acc, nil // 未注入应用角色服务（CLI）：不计算访问
	}
	roles, err := s.appRoleIDs(ctx, a.Key, user)
	if err != nil && !errors.Is(err, ErrAppNotReady) {
		return acc, err
	}
	acc.Prod = len(roles) > 0
	b := AppBuiltinRoles{}.with(roles)
	acc.Admin, acc.Owner = b.Owner, b.Owner
	acc.Develop = b.Owner || b.Developer
	acc.Manage = b.Owner || b.BizAdmin
	if !testEnvReady(a.TestEnvStatus) {
		return acc, nil
	}
	if acc.Develop {
		acc.Test = true // 正式版负责人 / 开发者隐式为测试版 rol_admin（第 6.20.6 节）
		return acc, nil
	}
	testRoles, err := s.d.Roles.AppRoleIDs(ctx, store.AppRef(a.Key, contract.EnvTest), user)
	if err != nil {
		// 测试环境角色暂不可读（同步中、部分创建）：视为无测试版访问，不影响列表
		s.d.Logger.Debug("读取测试环境角色失败", "app", a.Key, "err", err)
		return acc, nil
	}
	acc.Test = len(testRoles) > 0
	return acc, nil
}

// appView 是 platform.app.list / get 的项。
type appView struct {
	*AppRecord
	HasDraft bool `json:"hasDraft"` // 存在未发布的草稿（工作台 "待发布"）
	// UpdatedAt 是应用最近更新时间：创建、首次发布与 DSL 版本（草稿保存、发布）时间中的最大值（工作台 "我的应用" 排序，第 12.11.2 节）。
	UpdatedAt time.Time `json:"updatedAt"`
	MyAccess  AppAccess `json:"myAccess"`
	// OwnerCount 是应用当前负责人人数（仅平台管理员 / 审计员可见，/admin/apps 标红 "无负责人"，ADR-235）；未注入或应用未就绪时省略。
	OwnerCount *int            `json:"ownerCount,omitempty"`
	Branding   AppBrandingInfo `json:"branding"`
	// MCPStage 是正式版的 MCP 接入阶段（Application.spec.mcp.stage，缺省 readonly，第 10.9.3 节，ADR-105）；快照未加载时省略。
	MCPStage string `json:"mcpStage,omitempty"`
}

// withDSLState 填入 hasDraft 与 updatedAt（第 10.13 节）。
func (s *Service) withDSLState(ctx context.Context, v *appView) error {
	has, latest, err := s.dslState(ctx, v.AppRecord)
	if err != nil {
		return err
	}
	v.HasDraft, v.UpdatedAt = has, v.CreatedAt
	if v.LaunchedAt != nil && v.LaunchedAt.After(v.UpdatedAt) {
		v.UpdatedAt = *v.LaunchedAt
	}
	if latest != nil && latest.After(v.UpdatedAt) {
		v.UpdatedAt = *latest
	}
	return nil
}

// dslState 报告应用正式版是否有与正式版内容不同的未发布草稿，以及 DSL 版本最近的保存或发布时间；系统表未就绪时为 false 与 nil。
func (s *Service) dslState(ctx context.Context, a *AppRecord) (bool, *time.Time, error) {
	if a.Status != AppActive && a.Status != AppDisabled {
		return false, nil, nil
	}
	var (
		has    bool
		latest *time.Time
	)
	err := s.appTx(ctx, a.Key, contract.SystemUserID, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		// 草稿内容与当前正式版相同（保存了但没有改动）不算待发布
		t := pgx.Identifier{n.SysSchema, "dsl_version"}.Sanitize()
		return tx.QueryRow(ctx, `SELECT COALESCE(bool_or(d.status = 'draft' AND d.content_hash IS DISTINCT FROM
         (SELECT p.content_hash FROM `+t+` p WHERE p.status = 'published' ORDER BY p.version_no DESC LIMIT 1)), false),
       max(GREATEST(d.updated_at, d.published_at)) FROM `+t+` d`).Scan(&has, &latest)
	})
	if errors.Is(err, ErrAppNotReady) {
		return false, nil, nil
	}
	return has, latest, err
}

func (s *Service) viewOf(a *AppRecord, acc AppAccess) appView {
	b := AppBrandingInfo{Title: a.Name, PrimaryColor: DefaultPrimaryColor}
	if src, ok := s.d.Apps.(AppBranding); ok {
		if got, ok := src.Branding(a.Key, a.Building()); ok {
			b = got
			if b.Title == "" {
				b.Title = a.Name
			}
			if b.PrimaryColor == "" {
				b.PrimaryColor = DefaultPrimaryColor
			}
		}
	}
	v := appView{AppRecord: a, MyAccess: acc, Branding: b}
	if s.d.Apps != nil {
		if st, _, ok := s.d.Apps.MCPSettings(a.Key); ok {
			if st == "" {
				st = "readonly"
			}
			v.MCPStage = st
		}
	}
	return v
}

// withOwnerCount 为平台管理员 / 审计员填入负责人人数（ADR-235）；未注入 RoleAdmin 或应用未就绪时省略。
func (s *Service) withOwnerCount(ctx context.Context, v *appView) {
	if s.d.RoleAdmin == nil || (v.Status != AppActive && v.Status != AppDisabled) {
		return
	}
	n, err := s.d.RoleAdmin.OwnerCount(ctx, v.Key)
	if err != nil {
		s.d.Logger.Debug("读取负责人人数失败", "app", v.Key, "err", err)
		return
	}
	v.OwnerCount = &n
}
