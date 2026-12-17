// Package data（第 3 层）：查询编译器、写入管道、公式、变更历史（规格第 7 章）。
//
// 子包：model（应用模型与权限条目）、query（查询编译器）、calc（公式与自动编号）、history（变更历史）。
// 本包定义注入接口（第 3.3 节注入边）：Decider（authz 实现）、ApprovalStarter（workflow 实现）、
// Linker（files 实现），并为每个对象生成能力（第 10.4.1 节）。
package data

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Decider 判定功能权限、行级谓词与字段权限（第 7.3、7.5、8.8 节），由 authz 实现、cmd/zeokeel 注入。
type Decider interface {
	// Subject 返回调用者在应用中的身份：有效角色、部门、是否应用 admin。
	Subject(ctx context.Context, app string, p *contract.Principal) (*model.Subject, error)
	// Entries 返回用户在应用中适用于对象 object、授予动作 action 的权限条目（第 8.4 节）；
	// 行谓词以 alias 为目标表别名、参数从 $1 起编号。应用 admin 返回一个 rows = true、无字段限制的条目。
	// 没有条目时返回空。
	Entries(ctx context.Context, app string, s *model.Subject, object, action, alias string) ([]model.Entry, error)
	// FileUploadAllowed 报告 s 能否向 object.field 上传附件（第 8.11 节、第 13.1.3 节第 1 步：存在授予 create 或 update
	// 的条目，且字段在其中至少一个条目中可写；authz.Policy.FileUploadAllowed）。
	FileUploadAllowed(ctx context.Context, app string, s *model.Subject, object, field string) (bool, error)
}

// TransitionApproval 是需要审批的流转（第 7.5 节第 16 步、第 11.5.2 节第 1 条）。
type TransitionApproval struct {
	App        *model.App
	Object     *model.Object
	RecordID   uuid.UUID
	Transition *model.Transition
	Input      map[string]any
	Initiator  uuid.UUID
	Record     map[string]any // 流转前的记录（JSON 表示）
}

// ApprovalStarter 由 workflow 实现：审批锁检查与创建流转审批实例（第 7.5 节第 6、16 步，第 11.5 节）。
// 两个方法都在写入管道的事务 tx 中执行（以 zeokeel_app_<key>_rw）。
type ApprovalStarter interface {
	// Locked 报告记录是否处于审批锁定：存在 running / suspended，或 approved 且未执行的实例，
	// 且对应 Approval.lockRecord = true（第 11.5.1 节）。
	Locked(ctx context.Context, tx pgx.Tx, app *model.App, objectID string, recordID uuid.UUID) (bool, error)
	// StartTransition 创建审批实例（使记录处于审批锁定），返回实例 ID。
	StartTransition(ctx context.Context, tx pgx.Tx, req *TransitionApproval) (uuid.UUID, error)
}

// Linker 由 files 实现（*files.Service 直接满足）：写入 file_link 前校验文件、移除关联后释放文件
// （第 13.1.3 节第 5、6 步）。两个方法都在写入管道的事务 tx 中执行。
type Linker interface {
	// CheckFiles 校验 fileIDs 可以关联到对象 objectID 的字段 fieldID：status = ready、上传者为 userID
	// 或已对其可读、目标字段一致；读取 files 行使用 FOR SHARE。不满足时返回 validation_failed。
	CheckFiles(ctx context.Context, tx pgx.Tx, app, objectID, fieldID string, userID uuid.UUID, fileIDs []uuid.UUID) error
	// ReleaseUnlinked 把不再被任何 file_link 引用的 ready 文件标记为 orphan。
	ReleaseUnlinked(ctx context.Context, tx pgx.Tx, app string, fileIDs []uuid.UUID) error
}

// ReadAudit 是一条读审计（第 10.8 节：异步批量写入 app_<key>_sys.audit）。
type ReadAudit struct {
	App          string
	At           time.Time
	UserID       uuid.UUID
	ClientID     string
	Channel      contract.Channel
	CapabilityID string
	ObjectID     string
	RecordIDs    []uuid.UUID
	FieldReads   []string // 读取过的敏感字段稳定 ID
	TraceID      string
}

// ReadAuditor 异步批量写入读审计。Record 不得阻塞。
type ReadAuditor interface {
	Record(a ReadAudit)
}

// Signer 签名查询游标，由 crypto.Signer 实现。
type Signer = query.Signer

// Deps 是 Service 的依赖。
type Deps struct {
	DB store.Beginner
	// Migrator 是迁移器连接池（软删除记录的物理清理以 zeokeel_app_<key>_migrator 执行，第 7.8 节）；可选。
	Migrator  store.Beginner
	Decider   Decider
	Signer    Signer
	Approvals ApprovalStarter // 可选：为空时不检查审批锁、需要审批的流转报错
	Linker    Linker          // 可选：为空时 file 字段的写入报错
	Expr      *expr.Engine    // 公式、校验规则、when、guard
	Org       expr.Org        // isSubordinateOf / inDepartment 的内存求值；可选
	ReadAudit ReadAuditor     // 可选
	Files     FileStore       // 可选：为空时导入、导出报错
	// Directory 是组织目录（authz.Directory）：导入时按名称解析人员、部门，导出时输出可读名称（第 7.12.1、7.12.2 节）。
	// 可选：为空时人员、部门只接受和输出 ID。
	Directory Directory
	// BulkMax 是一次批量操作最多影响的记录数（quota.bulk_max，默认 10000）。
	BulkMax int
	// ExportRowsPerDay 是每人每天的导出行数上限（quota.export_rows_per_day，默认 100000）。
	ExportRowsPerDay int
	// Snapshot 按应用 key 返回当前快照（files / search 的可见性接口只给出应用 key）；为空时使用 Reload。
	Snapshot func(ctx context.Context, app string) (*model.App, error)
	// Reload 重新加载应用快照（写事务发现 snapshot_no 变化时整笔重试一次，第 6.10 节）；可选。
	Reload func(ctx context.Context, app string) (*model.App, error)
	// CrossApp 执行跨应用引用的 expand：调用目标应用的 <app>.<object>.get 能力（第 5.5.3 节；registry 实现，
	// cmd/zeokeel 注入）。可选：为空时跨应用引用展开为 null。
	CrossApp contract.Invoker
	// ShowSensitiveHistory 为 true 时历史中保留敏感字段的值（配置 history.mask_sensitive = false）。
	ShowSensitiveHistory bool
	// Print 是打印的可选依赖：PDF 转换、站点地址、公司名称（print.go，ADR-087）。
	Print PrintDeps
	Now   func() time.Time
	NewID func() uuid.UUID
}

// Service 提供对象能力的实现。
type Service struct {
	d     Deps
	quota atomic.Pointer[quotaValues] // 运行时额度（SetQuotas）；nil 时使用 Deps 中的值
	// exportRoles 是按角色覆盖的导出额度（SetExportRoleQuotas，quota.go）。
	exportRoles atomic.Pointer[map[string]map[string]int]
	schemas     sync.Map // *model.Transition / 对象 inputSchema → *jsonschema.Schema
	batch       int      // 任务每个事务处理的记录数；0 为 100（测试可调小）
	// recalcHook 只在测试中设置：Recalc 读取行之后、写回之前调用（模拟并发修改）。
	recalcHook func(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// refFetchHook 只在测试中设置：跨对象预取每读取一次目标对象调用一次（N+1 断言，refload.go）。
	refFetchHook func(object string, n int)
}

// New 创建 Service。
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.NewID == nil {
		d.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	if d.Expr == nil {
		d.Expr = expr.NewEngine(expr.EngineOptions{})
	}
	return &Service{d: d}
}

// queryStatementTimeout 是查询事务的 statement_timeout（第 7.3 节第 4 步）。
const queryStatementTimeout = 10 * time.Second
