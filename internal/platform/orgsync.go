package platform

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// 组织同步（第 9.4 节；P1，企业微信与钉钉的适配器在 M4 实现）。
//
// 每个身份提供方（platform.idp）可在 sync 列配置组织同步（OrgSyncConfig）：OIDC 类型的企业微信、钉钉
// 通过各自的通讯录 API 同步部门与人员，LDAP 按 base DN 与过滤条件同步用户与组、部门由 OU 映射。
// platform.idp.sync 与定时任务（默认每天 02:00）入队 JobKindIdPSync 任务；任务处理器（M4）用
// DirectorySource 读取外部目录，按 "外部系统为准" 的规则写入平台：只更新由该 IdP 同步而来的部门与人员
// （部门按 code、人员按 user_identity 匹配），手工创建的数据不受影响；外部删除的人员设为 disabled
// 并吊销会话与令牌（AuthRevoker），每次同步写一份差异报告（SyncReport）到任务的 result。

// JobKindIdPSync 是组织同步任务的处理器名（platform.job.kind，queue = maintenance）。
const JobKindIdPSync = "idp.sync"

// 组织同步的提供方（OrgSyncConfig.Provider）。
const (
	SyncProviderWeCom    = "wecom"    // 企业微信（wecom 或 OIDC 类型的 IdP）
	SyncProviderDingTalk = "dingtalk" // 钉钉（dingtalk 或 OIDC 类型的 IdP）
	SyncProviderFeishu   = "feishu"   // 飞书（feishu 类型的 IdP，ADR-085）
	SyncProviderLDAP     = "ldap"     // LDAP / AD（LDAP 类型的 IdP）
)

// DefaultSyncSchedule 是同步的默认时间：每天 02:00（cron 五段式，平台时区）。
const DefaultSyncSchedule = "0 2 * * *"

// OrgSyncConfig 是 platform.idp.sync 列的结构。
type OrgSyncConfig struct {
	Provider string `json:"provider"`
	Enabled  bool   `json:"enabled"`
	Schedule string `json:"schedule"`
	// CorpID 是企业微信的企业 ID（corpid）；钉钉、LDAP 不用。凭据沿用该 IdP 的 clientId 与加密保存的 secret。
	CorpID string `json:"corpId,omitempty"`
	// RootDepartment 是只同步该外部部门（编码）及其下级；为空时同步全部。
	RootDepartment string `json:"rootDepartment,omitempty"`
	// HandoverTo 是同步检测到人员离职时的交接方式（ADR-076）：manager 表示自动以其直属上级为接收人创建离职交接；
	// 为空或 none 时不自动交接，只在差异报告中列出并通知平台管理员。
	HandoverTo string `json:"handoverTo,omitempty"`
	// ManagerFrom 是直属上级的来源（ADR-070）：explicit（默认）只用外部目录给出的上级；deptLeader 在外部未给出时
	// 取主部门负责人（本人即负责人时取上级部门的负责人）。
	ManagerFrom string `json:"managerFrom,omitempty"`
}

// 离职交接方式（OrgSyncConfig.HandoverTo）与上级来源（OrgSyncConfig.ManagerFrom）。
const (
	HandoverToManager     = "manager"
	HandoverToNone        = "none"
	ManagerFromExplicit   = "explicit"
	ManagerFromDeptLeader = "deptLeader"
)

// Directory 是从外部系统读取的完整组织目录。
type Directory struct {
	Departments []DirectoryDepartment
	Users       []DirectoryUser
	// PositionsMapped 表示同步配置了岗位映射（如 LDAP 的 positionMap）：此时按成员关系的 PositionCode
	// 整体替换同步人员的岗位；为 false 时不写岗位，保留手工维护的岗位（ADR-079）。
	PositionsMapped bool
}

// DirectoryDepartment 是外部部门；Code 写入 platform.department.code。
type DirectoryDepartment struct {
	Code       string
	ParentCode string // 根部门为空
	Name       string
	Sort       int
	LeaderSub  string // 部门负责人的外部 subject，可为空
	// SupervisorSub 是分管领导的外部 subject（可为空；当前适配器不提供，保留给后续映射）。
	SupervisorSub string
}

// DirectoryUser 是外部人员；Subject 对应 platform.user_identity.subject。
type DirectoryUser struct {
	Subject     string
	Username    string
	DisplayName string
	Email       string
	Phone       string
	ManagerSub  string
	Departments []DirectoryMembership
	Active      bool
	// IMUserID 是 IM 内的用户 ID（企业微信、钉钉为 userid，飞书为 user_id），写入 user_identity.im_user_id，
	// 供个人工作通知使用（ADR-084）；为空时不改动。
	IMUserID string
}

// DirectoryMembership 是人员的部门成员关系。
type DirectoryMembership struct {
	Code    string
	Primary bool
	Title   string
	// PositionCode 是按同步配置的岗位映射（如 LDAP 的 positionMap）得到的岗位编码，可为空。
	PositionCode string
}

// IdPCredentials 是同步适配器使用的 IdP 配置与解密后的密钥（只在任务处理器内存中存在）。
// 国内 IM 类型（wecom / dingtalk / feishu）的 Secret 为通讯录 Secret（未配置时为应用 Secret）；
// wecom 类型未配置 sync.corpId 时取 config.clientId（ADR-083）。
type IdPCredentials struct {
	IdPID    string
	Kind     string
	ClientID string
	Secret   string
	Config   map[string]any
	Sync     OrgSyncConfig
}

// DirectorySource 是一个同步提供方的适配器（企业微信、钉钉、LDAP 各一个，M4）。
// 出站 HTTP 必须经过 internal/outbound（第 16.6 节），由 cmd/zeokeel 注入实现。
type DirectorySource interface {
	Provider() string
	Fetch(ctx context.Context, cred IdPCredentials) (*Directory, error)
}

// SyncReport 是一次同步的差异报告（任务 result）。
type SyncReport struct {
	StartedAt           time.Time `json:"startedAt"`
	FinishedAt          time.Time `json:"finishedAt"`
	DepartmentsCreated  int       `json:"departmentsCreated"`
	DepartmentsUpdated  int       `json:"departmentsUpdated"`
	DepartmentsArchived int       `json:"departmentsArchived"`
	UsersCreated        int       `json:"usersCreated"`
	UsersUpdated        int       `json:"usersUpdated"`
	UsersDisabled       int       `json:"usersDisabled"`
	Errors              []string  `json:"errors,omitempty"`
	// Departed 是本次同步停用（离职）的人员（ADR-076）；HandoverID 为自动创建的离职交接。
	Departed []DepartedUser `json:"departed,omitempty"`
}

// DepartedUser 是同步中被停用的人员。ManagerID 是停用前平台中的直属上级（自动交接的接收人）。
type DepartedUser struct {
	UserID     uuid.UUID  `json:"userId"`
	Username   string     `json:"username"`
	ManagerID  *uuid.UUID `json:"managerId,omitempty"`
	HandoverID *uuid.UUID `json:"handoverId,omitempty"`
}

// Validate 校验 handoverTo 与 managerFrom（provider 与 IdP 类型的匹配由 normalizeSync 检查）。
func (c *OrgSyncConfig) Validate() error {
	switch c.HandoverTo {
	case "", HandoverToManager, HandoverToNone:
	default:
		return fmt.Errorf("handoverTo 只能是 manager 或 none，不能是 %q", c.HandoverTo)
	}
	switch c.ManagerFrom {
	case "", ManagerFromExplicit, ManagerFromDeptLeader:
	default:
		return fmt.Errorf("managerFrom 只能是 explicit 或 deptLeader，不能是 %q", c.ManagerFrom)
	}
	return nil
}
