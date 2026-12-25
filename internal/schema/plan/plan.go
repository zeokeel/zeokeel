// Package plan 把变更操作编排为分阶段的迁移计划：风险分级、阶段与步骤、拓扑顺序、中文说明
// （规格第 6.6、6.8 节）。
package plan

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/ddl"
	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/naming"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// Risk 是风险等级，对应第 10.1.2 节的 low / medium / high / critical。
type Risk string

const (
	RiskLow      Risk = "low"
	RiskMedium   Risk = "medium"
	RiskHigh     Risk = "high"
	RiskCritical Risk = "critical"
)

// Rank 返回序号（low=1 … critical=4）。
func (r Risk) Rank() int { return dsl.RiskRank(dsl.Risk(r)) }

// Label 返回中文名称。
func (r Risk) Label() string {
	switch r {
	case RiskLow:
		return "低"
	case RiskMedium:
		return "中"
	case RiskHigh:
		return "高"
	case RiskCritical:
		return "严重"
	}
	return string(r)
}

// MaxRisk 返回较高的风险。
func MaxRisk(a, b Risk) Risk {
	if b.Rank() > a.Rank() {
		return b
	}
	return a
}

// Phase 是执行阶段（第 6.8 节）。
type Phase string

const (
	PhasePreflight Phase = "preflight"
	PhaseExpand    Phase = "expand"
	PhaseOnline    Phase = "online"
	PhaseSwitch    Phase = "switch"
	PhaseBackfill  Phase = "backfill"
	PhaseContract  Phase = "contract"
	PhasePurge     Phase = "purge"
)

var phaseOrder = []Phase{PhasePreflight, PhaseExpand, PhaseOnline, PhaseSwitch, PhaseBackfill, PhaseContract, PhasePurge}

// 步骤种类（migration_step.kind）。
const (
	StepCreateTable   = "create_table"
	StepAddForeignKey = "add_foreign_key"
	StepAddColumn     = "add_column"
	StepCIC           = "cic"
	StepDropIndex     = "drop_index"
	// StepSwapIndex 换上重建的索引（ADR-535）：DROP INDEX CONCURRENTLY 旧索引，再把临时名 <原名>_zkn 下建好的新索引改回原名。
	StepSwapIndex         = "swap_index"
	StepValidate          = "validate"
	StepCheckDuplicates   = "check_duplicates"
	StepCheckDangling     = "check_dangling"
	StepCheckNulls        = "check_nulls"
	StepCheckEnum         = "check_enum"
	StepCheckConversion   = "check_conversion"
	StepCheckValues       = "check_values"
	StepTransitionTrigger = "transition_trigger"
	StepAddNotNull        = "add_not_null"
	StepBackfill          = "backfill"      // 发布前回填（第 6.11.2 节）：Statements = [取一批 ID, 按 ID 更新]
	StepBackfillCalc      = "backfill_calc" // 发布后回填计算字段（第 6.11.1 节）
	StepBackup            = "backup"        // Statements = [建备份表…、清空（owner）, 复制、登记回收站（migrator，最后两条）]
	StepSetDefault        = "set_default"
	StepDropDefault       = "drop_default"
	StepDropNotNull       = "drop_not_null"
	StepDropConstraint    = "drop_constraint"
	StepRename            = "rename"
	StepAlterType         = "alter_type"
	StepAlterPolicy       = "alter_policy"
	// StepCreatePolicy 在 switch 中、全部改名与改类型之后创建 RLS 策略（新建表的策略、被改类型步骤删除后重建的策略，ADR-466）。
	StepCreatePolicy = "create_policy"
	// StepDropPolicy 在 switch 最前删除引用了改类型列的 RLS 策略（PG 不允许改策略引用的列的类型，ADR-466）。
	StepDropPolicy  = "drop_policy"
	StepTrashColumn = "trash_column"
	StepDropColumn  = "drop_column" // 加密字段的盲索引列随字段删除直接删除（第 5.5.10 节）
	// StepBackfillBlindIndex 在发布后由密文重算加密字段的盲索引（从回收站恢复字段时，第 5.5.10、6.12 节）：
	// Statements = [取一批 (id, 密文), 按 id 写盲索引]，FieldID 为字段稳定 ID。
	StepBackfillBlindIndex = "backfill_bidx"
	StepTrashTable         = "trash_table"
	StepDropTrigger        = "drop_trigger"
	StepPurge              = "purge"
	StepRestore            = "restore"
	StepRollupFunction     = "rollup_function" // 创建或替换汇总函数（switch，以 migrator 创建，第 7.7 节）
	StepDropFunction       = "drop_function"   // 删除汇总函数（switch）
	StepPublish            = "publish"
	// BI 视图（第 6.18 节）：删除在 switch 最前（先于删列、改类型、删表），开启与重建在 switch 末尾（发布之前）。
	StepBIDropViews   = "bi_drop_views"
	StepBIEnable      = "bi_enable" // 执行器以 zeokeel_migrator 调用 store.EnableAppBI（幂等），Statements 为空
	StepBICreateViews = "bi_create_views"
)

// 有损类型变更时对转换失败的行的处理（migration.options.lossyChoices，第 6.6.2 节）。
const (
	LossyAbort   = "abort"   // 有失败行时中止（默认）
	LossyNull    = "null"    // 置空
	LossyDefault = "default" // 使用字段默认值
)

// 完成条件类型（migration_step.done_check，第 6.8.2 节）。
const (
	CheckTxn                 = "txn"                  // 与 DDL 同一事务写入 status = done
	CheckIndexValid          = "index_valid"          // 索引存在且 indisvalid
	CheckIndexAbsent         = "index_absent"         // 索引不存在
	CheckConstraintValidated = "constraint_validated" // pg_constraint.convalidated
	CheckProgress            = "progress"             // progress.done = true（备份、回填）
	CheckQuery               = "query"                // 预检：查询无结果
)

// DoneCheck 描述如何判断步骤已完成。
type DoneCheck struct {
	Type       string `json:"type"`
	Schema     string `json:"schema,omitempty"`
	Table      string `json:"table,omitempty"`
	Index      string `json:"index,omitempty"`
	Constraint string `json:"constraint,omitempty"`
}

// Step 是迁移步骤（migration_step 的一行）。
type Step struct {
	Seq        int       `json:"seq"`
	Phase      Phase     `json:"phase"`
	TxnGroup   *int      `json:"txnGroup,omitempty"` // 同组步骤在一个事务中执行；online、回填为空
	Kind       string    `json:"kind"`
	Table      string    `json:"table,omitempty"`
	Statements []string  `json:"statements"`
	DoneCheck  DoneCheck `json:"doneCheck"`
	// Supported 为 false 表示当前版本尚未实现该步骤的执行（计划可以生成与展示，执行时报错）。
	Supported bool `json:"supported"`
	Op        int  `json:"op"` // 对应的操作序号（Plan.Ops 下标）；不对应单个操作时为 -1
	// Message 是预检失败时的说明。
	Message string `json:"message,omitempty"`
	// ObjectID、CalcRev：计算字段回填（backfill_calc）的对象与目标版本号。
	ObjectID string `json:"objectId,omitempty"`
	CalcRev  int    `json:"calcRev,omitempty"`
	// FieldID：盲索引回填（backfill_bidx）的加密字段稳定 ID。
	FieldID string `json:"fieldId,omitempty"`
	// TimeoutSec 覆盖 DDL 事务的 statement_timeout（类型变更按表大小估算，上限 10 分钟，第 6.8.1 节）。
	TimeoutSec int `json:"timeoutSec,omitempty"`
	// Undo 是中止迁移时撤销本步骤的语句（只有发布之前、会改变结构的步骤才有；第 6.15 节中止）。
	// 语句幂等（IF EXISTS / IF NOT EXISTS），中止时对已开始的步骤按序号倒序执行。
	Undo []string `json:"undo,omitempty"`
}

// TableStats 是表的大小（第 6.6.3 节）。
type TableStats struct {
	Rows  int64 `json:"rows"`
	Bytes int64 `json:"bytes"`
}

// 小表阈值默认值（配置项 migration.small_table_rows / small_table_bytes）与回收站保留期默认值。
const (
	DefaultSmallRows  = 100_000
	DefaultSmallBytes = 100 << 20
	DefaultTrashDays  = 30
)

// Options 是计划参数（migration.options 与预检数据）。
type Options struct {
	Key      string
	Timezone string // Application.spec.timezone（date → datetime 的 USING）
	// MigrationID 是迁移 ID（过渡触发器名、备份表名中的迁移短码）；为空时生成一个。
	MigrationID string
	// TrashDays 是 retention.trashDays（回收站登记的 purge_after）；0 时为 30。
	TrashDays int
	// Stats 按表名给出表大小；缺失的表视为小表。
	Stats      map[string]TableStats
	SmallRows  int64
	SmallBytes int64
	// Maintenance 对应 --maintenance：允许大表类型变更（持有表锁）。
	Maintenance bool
	// ExternalBackupConfirmed：大表的高风险迁移要求确认已有外部备份（第 6.16 节）。
	ExternalBackupConfirmed bool
	// EnumMappings：字段稳定 ID → {被删除的选项: 映射到的选项（nil 表示置空）}。
	EnumMappings map[string]map[string]*string
	// Using：字段稳定 ID → 有损类型变更的 USING 转换表达式（SQL，由第 8.6 节可翻译子集翻译而来）。
	Using map[string]string
	// NoPublish 为 true 时计划不含发布步骤（漂移修复、回收站清理：只修改结构，不发布 DSL）。
	NoPublish bool
	// LossyChoices：字段稳定 ID → 转换失败的行的处理（LossyAbort / LossyNull / LossyDefault）。
	LossyChoices map[string]string
	// Restore 非空时计划是 trash.restore（第 6.12 节）：对象先移回业务 schema（expand 最前），
	// 登记在最后的 switch 事务中置为 restored。字段的改名回原名与约束重建由 diff 生成。
	Restore *RestoreItem
	// BI 是 BI 视图的重建计划（bi.PlanRebuild）；nil 表示不处理 BI 视图（第 6.18 节）。
	BI *bi.Plan
	// NoBackup 为 true 时高风险计划不添加备份步骤（测试环境的测试策略，第 6.20.2 节）。
	NoBackup bool
	// ImmediatePurge 为 true 时回收站登记立即到期（相当于 trashDays = 0，测试环境的测试策略，第 6.20.2 节）。
	ImmediatePurge bool
	// RestoreAlso 是随对象一并恢复的引用字段登记（同一次删除产生、指向该对象，第 6.12 节）：
	// 改名回原名与约束重建同样由 diff 生成，这里只在 switch 中把登记置为 restored。
	RestoreAlso []RestoreItem
}

// RestoreItem 是被恢复的回收站登记。
type RestoreItem struct {
	ID        string // trash.id
	Kind      string // column | table
	TrashName string // 回收站中的名字
}

// Plan 是迁移计划（migration.plan）。
type Plan struct {
	App         string    `json:"app"`
	MigrationID string    `json:"migrationId,omitempty"`
	Risk        Risk      `json:"risk"`
	Ops         []diff.Op `json:"ops"`
	Risks       []Risk    `json:"opRisks"` // 与 Ops 一一对应
	Steps       []Step    `json:"steps"`
	Notes       []string  `json:"notes"`
	// Blocked 非空时计划不能执行（预检或参数不足）。
	Blocked []string        `json:"blocked"`
	Target  *physical.Model `json:"target"`
	// ContentHash 是生成计划时草稿的 content_hash（由调用方填写）；执行时草稿已被修改则中止（第 6.7 节）。
	ContentHash string `json:"contentHash,omitempty"`
	// Publish 非空时发布步骤插入这份 DSL 版本（trash.restore 生成的版本）；为空时发布迁移的草稿。
	Publish *Content `json:"publish,omitempty"`
}

// Content 是要发布的 DSL 版本内容。
type Content struct {
	Content     []byte            `json:"content"`
	Sources     map[string]string `json:"sources"`
	ContentHash string            `json:"contentHash"`
}

// Supported 报告全部步骤是否都已实现。
func (p *Plan) Supported() bool {
	for _, s := range p.Steps {
		if !s.Supported {
			return false
		}
	}
	return true
}

// UnsupportedSteps 返回尚未实现的步骤。
func (p *Plan) UnsupportedSteps() []Step {
	var out []Step
	for _, s := range p.Steps {
		if !s.Supported {
			out = append(out, s)
		}
	}
	return out
}

type builder struct {
	opts    Options
	g       *ddl.Gen
	p       *Plan
	byPhase map[Phase][]Step
	backups map[string]string // 当前表名 → 对象 ID
	cic     bool
	// renamed：目标表名 → 当前表名（expand / online 在 switch 改名之前执行，必须使用当前名字）。
	renamed map[string]string
	// notValid：当前表名 → 本次新增 NOT VALID NOT NULL 约束的列（备份表不复制这些约束，存量行可能为空）。
	notValid map[string][]string
	// triggers：当前表名 → 过渡触发器（同一表的多个操作合并为一个）。
	triggers map[string]*trigger
	trigOrd  []string
	// created：本次新建的表（目标表名）。引用它们的预检不能连接尚不存在的表（ADR-466）。
	created map[string]bool
	// curTables：对象 ID → 当前模型中的表（取自操作的 CurTable），用于判断策略引用。
	curTables map[string]*physical.Table
	// policies：在 switch 中、全部改名与改类型之后执行的策略步骤（按操作顺序，ADR-466）。
	policies []policyStep
	// dropped：改类型前在 switch 最前删除的策略（键为 目标表名/策略名），之后按目标定义重建。
	dropped    map[string]droppedPolicy
	droppedOrd []string
	// switchRefs：在 switch 中改名或改类型的表（目标名，已引用）。新建表的策略提到它们时延后到 switch 创建。
	switchRefs []string
	// rebuilt：本次定义改变、名字不变的索引（同名的 DropIndex 与 CreateIndex）→ 旧定义。
	// 不先删后建：在临时名下 CIC 建好新索引后换上（ADR-535）。
	rebuilt map[string]*physical.Index
}

// RebuildTempName 返回重建索引时新索引的临时名（ADR-535）。
func RebuildTempName(index string) string { return index + "_zkn" }

// policyStep 是一个延后到 switch 末尾的策略步骤。
type policyStep struct {
	op    int
	kind  string // StepAlterPolicy（策略变更）或 StepCreatePolicy（新建表的策略）
	t     *physical.Table
	p     *physical.Policy
	alter bool // true 时 ALTER POLICY，否则 CREATE POLICY
}

// droppedPolicy 是因改类型而删除、需要重建的策略。
type droppedPolicy struct {
	op  int
	cur string // 删除时（改名之前）的表名
	t   *physical.Table
	p   *physical.Policy
}

type trigger struct {
	objectID, cur, target string
	body                  []string
}

// Build 生成迁移计划。target 是目标物理模型（随计划保存，发布时写入快照）。
func Build(ops []diff.Op, target *physical.Model, opts Options) (*Plan, error) {
	g, err := ddl.New(opts.Key)
	if err != nil {
		return nil, err
	}
	if opts.SmallRows == 0 {
		opts.SmallRows = DefaultSmallRows
	}
	if opts.SmallBytes == 0 {
		opts.SmallBytes = DefaultSmallBytes
	}
	if opts.TrashDays == 0 {
		opts.TrashDays = DefaultTrashDays
	}
	if opts.ImmediatePurge {
		opts.TrashDays = 0
	}
	if opts.MigrationID == "" {
		opts.MigrationID = naming.NewID(naming.PrefixMigration)
	}
	b := &builder{opts: opts, g: g, byPhase: map[Phase][]Step{}, backups: map[string]string{}, renamed: map[string]string{}, notValid: map[string][]string{},
		triggers: map[string]*trigger{}, created: map[string]bool{}, curTables: map[string]*physical.Table{}, dropped: map[string]droppedPolicy{},
		p: &Plan{App: opts.Key, MigrationID: opts.MigrationID, Risk: RiskLow, Ops: ops, Notes: []string{}, Blocked: []string{}, Target: target}}
	if b.p.Ops == nil {
		b.p.Ops = []diff.Op{}
	}
	for _, op := range ops {
		if op.Kind == diff.RenameTable {
			b.renamed[op.NewName] = op.OldName
		}
		if op.Kind == diff.CreateTable || op.Kind == diff.CreateM2M {
			b.created[op.Table] = true
		}
		if op.CurTable != nil {
			b.curTables[op.ObjectID] = op.CurTable
		}
		if op.Kind == diff.RenameTable || op.Kind == diff.RenameColumn || op.Kind == diff.AlterType {
			b.switchRefs = append(b.switchRefs, b.qual(op.Table))
		}
	}
	b.blockNameReuse(ops)
	b.rebuilt = rebuiltIndexes(ops)
	for i, op := range ops {
		r, err := b.op(i, op)
		if err != nil {
			return nil, err
		}
		b.p.Risks = append(b.p.Risks, r)
		b.p.Risk = MaxRisk(b.p.Risk, r)
	}
	b.policySteps()
	if err := b.backup(); err != nil {
		return nil, err
	}
	if err := b.transitionTriggers(); err != nil {
		return nil, err
	}
	if r := opts.Restore; r != nil {
		if r.Kind == "table" {
			b.byPhase[PhaseExpand] = append([]Step{{Kind: StepRestore, Table: r.TrashName, Op: -1, Phase: PhaseExpand, Supported: true,
				Statements: []string{g.RestoreTableFromTrash(r.TrashName)}, DoneCheck: DoneCheck{Type: CheckTxn},
				Undo: []string{"ALTER TABLE IF EXISTS " + b.qual(r.TrashName) + " SET SCHEMA " + ddl.Ident(g.Names.TrashSchema)}}}, b.byPhase[PhaseExpand]...)
		}
		b.add(-1, PhaseSwitch, Step{Kind: StepRestore, Statements: []string{g.MarkTrash("restored", r.ID)}})
		for _, c := range opts.RestoreAlso {
			b.add(-1, PhaseSwitch, Step{Kind: StepRestore, Statements: []string{g.MarkTrash("restored", c.ID)}})
		}
	}
	b.biSteps()
	if !opts.NoPublish {
		b.add(-1, PhaseSwitch, Step{Kind: StepPublish, Statements: []string{}})
	}
	b.finish()
	return b.p, nil
}

// blockNameReuse 阻止同一次发布中 "改名后用旧名字新建"（ADR-470）：新建表 / 加列在 expand 执行，改名在 switch 执行，
// 新建时旧名字仍被占用。为兼容旧运行时，改名不能提前到 expand，因此要求分两次发布。
// rebuiltIndexes 返回同名先删后建的索引（定义改变、名字不变）→ 旧定义。
func rebuiltIndexes(ops []diff.Op) map[string]*physical.Index {
	created := map[string]bool{}
	for _, op := range ops {
		if (op.Kind == diff.CreateIndex || op.Kind == diff.CreateUniqueIndex) && op.Index != nil {
			created[op.Table+"\x00"+op.Index.Name] = true
		}
	}
	out := map[string]*physical.Index{}
	for _, op := range ops {
		if op.Kind == diff.DropIndex && op.Index != nil && created[op.Table+"\x00"+op.Index.Name] {
			out[op.Table+"\x00"+op.Index.Name] = op.Index
		}
	}
	return out
}

func (b *builder) blockNameReuse(ops []diff.Op) {
	oldTables := map[string]string{}  // 旧表名 → 新表名
	oldCols := map[[2]string]string{} // {目标表名, 旧列名} → 新列名
	for _, op := range ops {
		switch op.Kind {
		case diff.RenameTable:
			oldTables[op.OldName] = op.NewName
		case diff.RenameColumn:
			oldCols[[2]string{op.Table, op.OldName}] = op.NewName
		}
	}
	for _, op := range ops {
		switch op.Kind {
		case diff.CreateTable, diff.CreateM2M:
			if to, ok := oldTables[op.Table]; ok {
				b.block("对象 %s 本次改名为 %s，同时又新建了名为 %s 的对象：同一次发布中旧名字仍被占用。请分两次发布：先发布改名，再新建同名对象", op.Table, to, op.Table)
			}
		case diff.AddColumn, diff.AddColumnNotNull:
			if to, ok := oldCols[[2]string{op.Table, op.Column}]; ok {
				b.block("字段 %s.%s 本次改名为 %s，同时又新增了同名字段 %s：同一次发布中旧名字仍被占用。请分两次发布：先发布改名，再新增同名字段", op.Table, op.Column, to, op.Column)
			}
		}
	}
}

// biNoRowLevel 是开启 BI 时计划说明必须写明的风险（第 6.18 节）。
const biNoRowLevel = "开启 BI 视图：BI 登录角色可读取视图中的全部行与列，不做应用层的行级、字段级权限裁剪（敏感字段默认排除），风险为高"

// biSteps 加入 BI 视图的步骤与说明。
func (b *builder) biSteps() {
	bp := b.opts.BI
	if bp == nil {
		return
	}
	if len(bp.Drop) > 0 {
		b.byPhase[PhaseSwitch] = append([]Step{{Kind: StepBIDropViews, Op: -1, Phase: PhaseSwitch, Supported: true,
			Statements: slices.Clone(bp.Drop), DoneCheck: DoneCheck{Type: CheckTxn}}}, b.byPhase[PhaseSwitch]...)
	}
	if bp.Enable {
		b.add(-1, PhaseSwitch, Step{Kind: StepBIEnable})
	}
	if len(bp.Create) > 0 {
		b.add(-1, PhaseSwitch, Step{Kind: StepBICreateViews, Statements: slices.Clone(bp.Create)})
	}
	if bp.Enabling {
		b.note(biNoRowLevel)
		b.p.Risk = MaxRisk(b.p.Risk, RiskHigh)
	}
	for _, n := range bp.Notes {
		b.note(n)
	}
}

func (b *builder) add(op int, ph Phase, s Step) {
	s.Op, s.Phase, s.Supported = op, ph, true
	if s.Statements == nil {
		s.Statements = []string{}
	}
	if s.DoneCheck.Type == "" {
		s.DoneCheck = DoneCheck{Type: CheckTxn}
	}
	b.byPhase[ph] = append(b.byPhase[ph], s)
}

func (b *builder) block(format string, a ...any) {
	b.p.Blocked = append(b.p.Blocked, fmt.Sprintf(format, a...))
}

func (b *builder) note(s string) {
	for _, n := range b.p.Notes {
		if n == s {
			return
		}
	}
	b.p.Notes = append(b.p.Notes, s)
}

func (b *builder) small(table string) bool {
	st, ok := b.opts.Stats[table]
	return !ok || (st.Rows < b.opts.SmallRows && st.Bytes < b.opts.SmallBytes)
}

func (b *builder) schema() string { return b.g.Names.Schema }

// op 为一个操作生成步骤并返回其风险（第 6.6.2 节操作表）。
// expand、online 与预检在 switch 的改名之前执行，使用当前表名与列名；switch 及之后使用目标名字。
func (b *builder) op(i int, op diff.Op) (Risk, error) {
	g := b.g
	switch op.Kind {
	case diff.CreateTable, diff.CreateM2M:
		stmts := g.CreateTableBase(op.Target)
		for _, p := range op.Target.Policies {
			if b.refsSwitch(p) {
				// 策略引用本次改名（组成明细引用父表）或改类型的表：延后到 switch 的改名与改类型之后创建（ADR-466）。
				b.policies = append(b.policies, policyStep{op: i, kind: StepCreatePolicy, t: op.Target, p: p})
				continue
			}
			stmts = append(stmts, g.CreatePolicy(op.Target, p))
		}
		if op.Kind == diff.CreateM2M {
			for _, fk := range op.Target.ForeignKeys {
				stmts = append(stmts, g.AddForeignKey(op.Target, b.curFK(fk)))
			}
		}
		risk := RiskLow
		if op.Kind == diff.CreateTable && op.Target.AdoptFrom != nil { // 迁入外部对象（第 10.9.6 节）
			b.adoptCheck(i, op.Target)
			stmts = append(stmts, b.adoptCopy(op.Target))
			risk = RiskMedium
		}
		b.add(i, PhaseExpand, Step{Kind: StepCreateTable, Table: op.Table, Statements: stmts, Undo: []string{"DROP TABLE IF EXISTS " + b.qual(op.Table)}})
		return risk, nil

	case diff.AddForeignKey:
		t := tableOf(op)
		if op.NewTable {
			b.add(i, PhaseExpand, Step{Kind: StepAddForeignKey, Table: op.Table, Statements: []string{g.AddForeignKey(t, b.curFK(op.FK))},
				Undo: []string{b.dropConstraintIfExists(op.Table, op.FK.Name)}})
			return RiskLow, nil
		}
		cur := b.cur(op)
		fk := b.curFK(op.FK)
		fk.Columns = b.curCols(op, op.FK.Columns)
		switch {
		case op.NewColumn:
		case b.created[op.FK.RefTable] && op.FK.RefSchema == b.schema():
			// 引用本次新建的对象：预检时表还不存在、建好后也是空表，已有非空值必然悬空（ADR-466）。
			c := ddl.Ident(fk.Columns[0])
			b.add(i, PhasePreflight, Step{Kind: StepCheckDangling, Table: cur.Name, DoneCheck: DoneCheck{Type: CheckQuery},
				Statements: []string{fmt.Sprintf("SELECT t.%s FROM %s t WHERE t.%s IS NOT NULL LIMIT 20", c, b.qual(cur.Name), c)},
				Message: fmt.Sprintf("字段 %s.%s 改为引用本次新建的对象 %s：已有记录在该字段中有值，而 %s 中还没有任何记录，这些值都会成为悬空引用；"+
					"请先清空这些值，或先单独发布新对象并录入被引用的记录", op.Table, op.Column, op.FK.RefTable, op.FK.RefTable)})
		default:
			b.add(i, PhasePreflight, Step{Kind: StepCheckDangling, Table: cur.Name, Statements: []string{b.danglingQuery(cur, fk)},
				DoneCheck: DoneCheck{Type: CheckQuery}, Message: "存在悬空引用"})
		}
		b.add(i, PhaseExpand, Step{Kind: StepAddForeignKey, Table: cur.Name, Statements: []string{g.AddForeignKeyNotValid(cur, fk)},
			Undo: []string{b.dropConstraintIfExists(cur.Name, fk.Name)}})
		b.validate(i, cur, op.FK.Name)
		if op.NewColumn {
			return RiskLow, nil
		}
		return RiskMedium, nil

	case diff.DropForeignKey:
		if op.TargetT != nil && op.TargetT.ForeignKey(op.FK.ID) != nil {
			// 外键重新定义（引用目标变化，名字不变）：先在 expand 中删除旧外键，再添加 NOT VALID 的新外键。
			b.add(i, PhaseExpand, Step{Kind: StepDropConstraint, Table: b.cur(op).Name, Statements: []string{g.DropForeignKey(b.cur(op), op.FK.Name)},
				Undo: []string{b.dropConstraintIfExists(b.cur(op).Name, op.FK.Name), g.AddForeignKey(b.cur(op), op.FK)}})
			return RiskLow, nil
		}
		b.add(i, PhaseSwitch, Step{Kind: StepDropConstraint, Table: op.Table, Statements: []string{g.DropForeignKey(tableAs(op.CurTable, op.Table), op.FK.Name)}})
		return RiskLow, nil

	case diff.AddColumn, diff.AddColumnNotNull:
		if op.Kind == diff.AddColumnNotNull && op.Col.Default == nil {
			b.block("字段 %s.%s 设置了 notNull，DSL 中必须给出常量 default", op.Table, op.Column)
		}
		b.add(i, PhaseExpand, Step{Kind: StepAddColumn, Table: op.Table, Statements: []string{g.AddColumn(b.cur(op), op.Col)},
			Undo: []string{"ALTER TABLE IF EXISTS " + b.qual(b.cur(op).Name) + " DROP COLUMN IF EXISTS " + ddl.Ident(op.Col.Name)}})
		if b.opts.Restore != nil {
			b.blindIndexBackfill(i, op)
		}
		return RiskLow, nil

	case diff.SetDefault:
		b.add(i, PhaseSwitch, Step{Kind: StepSetDefault, Table: op.Table, Statements: []string{g.SetDefault(op.TargetT, op.Col)}})
		return RiskLow, nil

	case diff.DropDefault:
		b.add(i, PhaseSwitch, Step{Kind: StepDropDefault, Table: op.Table, Statements: []string{g.DropDefault(op.TargetT, op.Column)}})
		return RiskLow, nil

	case diff.RenameTable:
		b.add(i, PhaseSwitch, Step{Kind: StepRename, Table: op.OldName, Statements: []string{g.RenameTable(op.OldName, op.NewName)}})
		b.note("改名会使旧名称在别名保留期内仍可用；开启 BI 时视图名随之改变，BI 用户需要调整报表")
		return RiskMedium, nil

	case diff.RenameColumn:
		b.add(i, PhaseSwitch, Step{Kind: StepRename, Table: op.Table, Statements: []string{g.RenameColumn(tableAs(op.CurTable, op.Table), op.OldName, op.NewName)}})
		b.note("改名会使旧名称在别名保留期内仍可用；开启 BI 时视图列名随之改变，BI 用户需要调整报表")
		return RiskMedium, nil

	case diff.CreateIndex, diff.CreateUniqueIndex:
		cur := b.cur(op)
		ix := *op.Index
		ix.Columns = b.curCols(op, op.Index.Columns)
		r := RiskLow
		if op.Kind == diff.CreateUniqueIndex {
			r = RiskMedium
			b.add(i, PhasePreflight, Step{Kind: StepCheckDuplicates, Table: cur.Name, Statements: []string{b.duplicateQuery(cur, &ix)},
				DoneCheck: DoneCheck{Type: CheckQuery}, Message: "存在重复值"})
		}
		if old := b.rebuilt[op.Table+"\x00"+ix.Name]; old != nil {
			// 重建（ADR-535）：新索引建在临时名下，建好后换上；期间旧索引一直可用
			name := ix.Name
			ix.Name = RebuildTempName(name)
			b.add(i, PhaseOnline, Step{Kind: StepCIC, Table: cur.Name, Statements: []string{g.CreateIndex(cur, &ix, true)},
				DoneCheck: DoneCheck{Type: CheckIndexValid, Schema: b.schema(), Index: ix.Name}, Undo: []string{g.DropIndex(ix.Name, false)}})
			b.add(i, PhaseOnline, Step{Kind: StepSwapIndex, Table: cur.Name,
				Statements: []string{g.DropIndex(name, true), g.RenameIndex(ix.Name, name)},
				DoneCheck:  DoneCheck{Type: CheckIndexValid, Schema: b.schema(), Index: name},
				Undo: []string{g.RenameIndex(name, ix.Name),
					strings.Replace(g.CreateIndex(cur, old, false), "INDEX ", "INDEX IF NOT EXISTS ", 1)}})
			b.cic = true
			return r, nil
		}
		b.add(i, PhaseOnline, Step{Kind: StepCIC, Table: cur.Name, Statements: []string{g.CreateIndex(cur, &ix, true)},
			DoneCheck: DoneCheck{Type: CheckIndexValid, Schema: b.schema(), Index: ix.Name}, Undo: []string{g.DropIndex(ix.Name, false)}})
		b.cic = true
		return r, nil

	case diff.DropIndex:
		if b.rebuilt[op.Table+"\x00"+op.Index.Name] != nil {
			return RiskLow, nil // 由同名的建索引操作重建并换上
		}
		b.add(i, PhaseOnline, Step{Kind: StepDropIndex, Table: b.cur(op).Name, Statements: []string{g.DropIndex(op.Index.Name, true)},
			DoneCheck: DoneCheck{Type: CheckIndexAbsent, Schema: b.schema(), Index: op.Index.Name},
			Undo:      []string{strings.Replace(g.CreateIndex(b.cur(op), op.Index, false), "INDEX ", "INDEX IF NOT EXISTS ", 1)}})
		return RiskLow, nil

	case diff.AddNotNull:
		cur := b.cur(op)
		col := ddl.Ident(op.OldCol.Name)
		cc := *op.Col
		cc.Name = op.OldCol.Name
		if op.Col.Default == nil {
			b.add(i, PhasePreflight, Step{Kind: StepCheckNulls, Table: cur.Name, DoneCheck: DoneCheck{Type: CheckQuery},
				Statements: []string{fmt.Sprintf("SELECT id FROM %s WHERE %s IS NULL LIMIT 20", b.qual(cur.Name), col)},
				Message:    fmt.Sprintf("字段 %s.%s 存在空值且没有默认值，不能设置 notNull", op.Table, op.Column)})
			b.note(fmt.Sprintf("字段 %s.%s 没有默认值：存在 NULL 行时计划会被预检阻止", op.Table, op.Column))
		} else {
			def := *op.Col.Default
			b.trigger(op, fmt.Sprintf("IF NEW.%s IS NULL THEN NEW.%s := %s; END IF;", col, col, def))
		}
		b.notValid[cur.Name] = append(b.notValid[cur.Name], op.OldCol.Name)
		b.add(i, PhaseExpand, Step{Kind: StepAddNotNull, Table: cur.Name, Statements: []string{g.AddNotNullNotValid(cur, &cc)},
			Undo: []string{b.dropConstraintIfExists(cur.Name, op.Col.NotNullConstraint)}})
		if op.Col.Default != nil {
			cond := col + " IS NULL"
			b.add(i, PhaseOnline, Step{Kind: StepBackfill, Table: cur.Name, DoneCheck: DoneCheck{Type: CheckProgress},
				Statements: b.backfill(cur.Name, cond, col+" = "+*op.Col.Default)})
		}
		b.validate(i, cur, op.Col.NotNullConstraint)
		return RiskMedium, nil

	case diff.DropNotNull:
		b.add(i, PhaseSwitch, Step{Kind: StepDropNotNull, Table: op.Table, Statements: []string{g.DropConstraint(op.TargetT, notNullName(op))}})
		return RiskLow, nil

	case diff.DropColumn:
		if strings.HasPrefix(op.FieldID, naming.AutoID(naming.AutoBlindIndex, "")) {
			// 盲索引列不进回收站：可由密文重算，索引由 drop_index 步骤先行删除。
			b.add(i, PhaseSwitch, Step{Kind: StepDropColumn, Table: op.Table, Statements: []string{g.DropColumn(op.Table, op.Column)}})
			return RiskLow, nil
		}
		trash, err := naming.TrashColumnName(op.FieldID)
		if err != nil {
			return "", err
		}
		cur := tableAs(op.CurTable, op.Table)
		var stmts []string
		var removed []ddl.RemovedConstraint
		for _, ix := range op.CurTable.Indexes {
			if !ix.Primary && hasColumn(ix.Columns, op.Column) {
				stmts = append(stmts, g.DropIndex(ix.Name, false))
				removed = append(removed, ddl.RemovedConstraint{Kind: "index", Name: ix.Name, DDL: g.CreateIndex(cur, ix, false)})
			}
		}
		for _, fk := range op.CurTable.ForeignKeys {
			if hasColumn(fk.Columns, op.Column) {
				stmts = append(stmts, g.DropConstraint(cur, fk.Name))
				removed = append(removed, ddl.RemovedConstraint{Kind: "foreign_key", Name: fk.Name, DDL: g.AddForeignKey(cur, fk)})
			}
		}
		if op.OldCol.NotNullConstraint != "" {
			stmts = append(stmts, g.DropConstraint(cur, op.OldCol.NotNullConstraint))
			removed = append(removed, ddl.RemovedConstraint{Kind: "not_null", Name: op.OldCol.NotNullConstraint, DDL: g.AddNotNullNotValid(cur, op.OldCol)})
		}
		if op.OldCol.Default != nil {
			stmts = append(stmts, g.DropDefault(cur, op.Column))
			removed = append(removed, ddl.RemovedConstraint{Kind: "default", Name: op.Column, DDL: g.SetDefault(cur, op.OldCol)})
		}
		stmts = append(stmts, g.RenameColumn(cur, op.Column, trash), g.InsertTrash(ddl.TrashEntry{Kind: "column", ObjectID: op.ObjectID,
			FieldID: op.FieldID, OriginalName: op.Column, TrashName: trash, Removed: removed, Definition: op.Definition,
			MigrationID: b.opts.MigrationID, Days: b.opts.TrashDays}))
		b.add(i, PhaseSwitch, Step{Kind: StepTrashColumn, Table: op.Table, Statements: stmts})
		b.backups[op.CurTable.Name] = op.ObjectID
		b.note("删除的字段进入回收站（列改名为 " + trash + "），保留期内可在回收站中恢复")
		return RiskHigh, nil

	case diff.DropTable, diff.DropM2M:
		var stmts []string
		var removed []ddl.RemovedConstraint
		for _, fk := range op.Target.ForeignKeys {
			stmts = append(stmts, g.DropConstraint(op.Target, fk.Name))
			removed = append(removed, ddl.RemovedConstraint{Kind: "foreign_key", Name: fk.Name, DDL: g.AddForeignKey(op.Target, fk)})
		}
		for _, in := range op.Incoming {
			stmts = append(stmts, g.DropConstraint(in.Table, in.FK.Name))
			removed = append(removed, ddl.RemovedConstraint{Kind: "foreign_key", Name: in.FK.Name, DDL: g.AddForeignKey(in.Table, in.FK)})
		}
		kind := "table"
		stmts = append(stmts, g.MoveTableToTrash(op.Table), g.InsertTrash(ddl.TrashEntry{Kind: kind, ObjectID: op.ObjectID, FieldID: op.FieldID,
			OriginalName: op.Table, TrashName: op.Table, Removed: removed, Definition: op.Definition, MigrationID: b.opts.MigrationID,
			Days: b.opts.TrashDays}))
		b.add(i, PhaseSwitch, Step{Kind: StepTrashTable, Table: op.Table, Statements: stmts})
		if op.Kind == diff.DropTable {
			b.backups[op.Table] = op.ObjectID
		}
		b.note("删除的对象进入回收站（表移到 " + b.g.Names.TrashSchema + "），保留期内可在回收站中恢复")
		return RiskHigh, nil

	case diff.AlterType:
		return b.alterType(i, op), nil

	case diff.NarrowType:
		cur := b.cur(op)
		col := ddl.Ident(op.OldCol.Name)
		var cond, what string
		if op.NewLogical == dsl.TypeEnum {
			cond = fmt.Sprintf("%s IS NOT NULL AND NOT (%s = ANY (%s))", col, col, textArray(op.Allowed))
			what = "存在不是合法选项的值"
		} else {
			cond = fmt.Sprintf("char_length(%s) > %d", col, op.MaxLength)
			what = fmt.Sprintf("存在超过 maxLength（%d）的值", op.MaxLength)
		}
		b.add(i, PhasePreflight, Step{Kind: StepCheckValues, Table: cur.Name, DoneCheck: DoneCheck{Type: CheckQuery},
			Statements: []string{fmt.Sprintf("SELECT id, %s FROM %s WHERE %s LIMIT 20", col, b.qual(cur.Name), cond)},
			Message:    fmt.Sprintf("字段 %s.%s 改为 %s：%s", op.Table, op.Column, op.NewLogical, what)})
		return RiskMedium, nil

	case diff.AlterPolicy:
		// 延后到 switch 末尾：策略可能引用本次改名的表（父表）；策略缺失时（漂移修复）创建。
		b.policies = append(b.policies, policyStep{op: i, kind: StepAlterPolicy, t: op.TargetT, p: op.Policy, alter: hasPolicy(op.CurTable, op.Policy.Name)})
		return RiskHigh, nil

	case diff.RemoveEnumOptions:
		return b.removeEnum(i, op), nil

	case diff.RecalcTable:
		b.add(i, PhaseBackfill, Step{Kind: StepBackfillCalc, Table: op.Table, ObjectID: op.ObjectID, CalcRev: op.CalcRev,
			DoneCheck: DoneCheck{Type: CheckProgress}})
		b.note("计算字段在发布后回填：回填完成前按该字段过滤、排序、聚合返回 unavailable")
		return RiskLow, nil

	case diff.CreateFunction:
		b.add(i, PhaseSwitch, Step{Kind: StepRollupFunction, Table: op.Table, Statements: g.RollupFunction(op.Function.Name, op.Function.Definition)})
		return RiskLow, nil

	case diff.DropFunction:
		b.add(i, PhaseSwitch, Step{Kind: StepDropFunction, Table: op.Table, Statements: g.DropRollupFunction(op.Function.Name)})
		return RiskLow, nil

	case diff.Unsupported:
		b.block("%s：%s", op.Table, op.Message)
		return RiskHigh, nil
	}
	return "", fmt.Errorf("未知的变更操作 %s", op.Kind)
}

// removeEnum：删除枚举选项（第 6.6.2、6.11.2 节）。映射不完整时预检：存在未映射的被删除值即阻止。
func (b *builder) removeEnum(i int, op diff.Op) Risk {
	cur := b.cur(op)
	col := ddl.Ident(op.OldCol.Name)
	multi := strings.HasSuffix(op.Col.PGType, "[]")
	mapping := b.opts.EnumMappings[op.FieldID]
	var mapped, unmapped []string
	for _, v := range op.Removed {
		to, ok := mapping[v]
		switch {
		case !ok:
			unmapped = append(unmapped, v)
		case to == nil && op.Col.NotNull && !multi:
			b.block("字段 %s.%s 为 notNull，选项 %q 不能映射为空", op.Table, op.Column, v)
		default:
			mapped = append(mapped, v)
		}
	}
	match := func(vals []string) string {
		if multi {
			return fmt.Sprintf("%s && %s", col, textArray(vals))
		}
		return fmt.Sprintf("%s = ANY (%s)", col, textArray(vals))
	}
	if len(unmapped) > 0 {
		b.add(i, PhasePreflight, Step{Kind: StepCheckEnum, Table: cur.Name, DoneCheck: DoneCheck{Type: CheckQuery},
			Statements: []string{fmt.Sprintf("SELECT id, %s FROM %s WHERE %s LIMIT 20", col, b.qual(cur.Name), match(unmapped))},
			Message: fmt.Sprintf("字段 %s.%s 存在被删除的选项 %s 且未给出映射（映射到另一个选项，字段非 notNull 时可映射为空）",
				op.Table, op.Column, strings.Join(unmapped, ", "))})
	}
	if len(mapped) > 0 {
		expr := func(c string) string { return enumMapExpr(c, mapped, mapping, multi) }
		b.trigger(op, fmt.Sprintf("IF %s THEN NEW.%s := %s; END IF;", strings.Replace(match(mapped), col, "NEW."+col, 1), col, expr("NEW."+col)))
		b.add(i, PhaseOnline, Step{Kind: StepBackfill, Table: cur.Name, DoneCheck: DoneCheck{Type: CheckProgress},
			Statements: b.backfill(cur.Name, match(mapped), col+" = "+expr(col))})
		b.backups[cur.Name] = op.ObjectID
	}
	return RiskMedium
}

// enumMapExpr 返回按映射替换被删除选项的表达式（第 6.11.2 节）：enum 用 CASE；multienum 用 array_replace / array_remove，
// 替换后去重并保持首次出现的顺序。
func enumMapExpr(c string, vals []string, mapping map[string]*string, multi bool) string {
	if !multi {
		var b strings.Builder
		b.WriteString("CASE " + c)
		for _, v := range vals {
			to := "NULL"
			if t := mapping[v]; t != nil {
				to = physical.Quote(*t)
			}
			b.WriteString(" WHEN " + physical.Quote(v) + " THEN " + to)
		}
		b.WriteString(" END")
		return b.String()
	}
	e := c
	for _, v := range vals {
		if t := mapping[v]; t != nil {
			e = fmt.Sprintf("array_replace(%s, %s, %s)", e, physical.Quote(v), physical.Quote(*t))
		} else {
			e = fmt.Sprintf("array_remove(%s, %s)", e, physical.Quote(v))
		}
	}
	return "ARRAY(SELECT v FROM unnest(" + e + ") WITH ORDINALITY AS u(v, n) GROUP BY v ORDER BY min(n))"
}

// textArray 返回 text[] 字面量。
func textArray(vals []string) string {
	q := make([]string, len(vals))
	for i, v := range vals {
		q[i] = physical.Quote(v)
	}
	return "ARRAY[" + strings.Join(q, ", ") + "]::text[]"
}

// trigger 为操作所在的表追加过渡触发器语句（同一表的多个操作合并为一个触发器，第 6.9 节）。
func (b *builder) trigger(op diff.Op, stmt string) {
	cur := b.cur(op).Name
	t := b.triggers[cur]
	if t == nil {
		t = &trigger{objectID: op.ObjectID, cur: cur, target: op.Table}
		b.triggers[cur] = t
		b.trigOrd = append(b.trigOrd, cur)
	}
	t.body = append(t.body, stmt)
}

// transitionTriggers 生成过渡触发器（expand，排在其他 expand 步骤之前）与删除触发器（contract）。
func (b *builder) transitionTriggers() error {
	var steps []Step
	for _, cur := range b.trigOrd {
		t := b.triggers[cur]
		name, err := naming.TransitionTriggerName(t.objectID, b.opts.MigrationID)
		if err != nil {
			return err
		}
		steps = append(steps, Step{Kind: StepTransitionTrigger, Table: cur, Op: -1, Phase: PhaseExpand, Supported: true,
			Statements: []string{b.g.TransitionFunction(name, t.body), "DROP TRIGGER IF EXISTS " + ddl.Ident(name) + " ON " + b.qual(cur),
				b.g.CreateTrigger(cur, name)}, DoneCheck: DoneCheck{Type: CheckTxn}, Undo: b.g.DropTrigger(cur, name)})
		b.add(-1, PhaseContract, Step{Kind: StepDropTrigger, Table: t.target, Statements: b.g.DropTrigger(t.target, name)})
	}
	b.byPhase[PhaseExpand] = append(steps, b.byPhase[PhaseExpand]...)
	return nil
}

// backfill 返回发布前回填的两条语句：取一批 ID（$1 游标、$2 批大小）与按 ID 更新（$1 ID 数组）。
func (b *builder) backfill(table, cond, set string) []string {
	return []string{
		fmt.Sprintf(`SELECT "id" FROM %s WHERE "id" > $1 AND %s ORDER BY "id" LIMIT $2`, b.qual(table), cond),
		fmt.Sprintf(`UPDATE %s SET %s WHERE "id" = ANY ($1::uuid[]) AND %s`, b.qual(table), set, cond),
	}
}

// validate 添加 online 的 VALIDATE CONSTRAINT 步骤。
func (b *builder) validate(i int, t *physical.Table, name string) {
	b.add(i, PhaseOnline, Step{Kind: StepValidate, Table: t.Name, Statements: []string{b.g.ValidateConstraint(t, name)},
		DoneCheck: DoneCheck{Type: CheckConstraintValidated, Schema: b.schema(), Table: t.Name, Constraint: name}})
	b.cic = true
}

// alterType 按第 6.6.2 节的白名单区分无损 / 有损，并处理大表。
func (b *builder) alterType(i int, op diff.Op) Risk {
	risk := RiskMedium
	using := ""
	lossless := false
	op1, op2 := op.OldCol.PGType, op.Col.PGType
	col := ddl.Ident(op.Column)
	switch {
	case op.OldLogical == dsl.TypeInteger && strings.HasPrefix(op2, "numeric("):
		p, s := precision(op2)
		lossless = p-s >= 19
	case strings.HasPrefix(op1, "numeric(") && strings.HasPrefix(op2, "numeric("):
		p1, s1 := precision(op1)
		p2, s2 := precision(op2)
		lossless = s1 == s2 && p2 >= p1
	case op.OldLogical == dsl.TypeDate && op.NewLogical == dsl.TypeDatetime:
		lossless = true
		using = fmt.Sprintf("(%s::timestamp AT TIME ZONE %s)", col, physical.Quote(b.opts.Timezone))
	}
	if !lossless {
		risk = RiskHigh
		u, ok := b.opts.Using[op.FieldID]
		if !ok {
			b.block("字段 %s.%s 的类型变更（%s → %s）是有损的，必须提供 USING 转换表达式并在预检后选择中止 / 置空 / 使用默认值", op.Table, op.Column, op1, op2)
		} else {
			using = b.lossyUsing(i, op, u)
		}
	}
	timeout := 0
	if !b.small(op.Table) {
		risk = RiskHigh
		if !b.opts.Maintenance {
			b.block("表 %s 是大表：MVP 不支持在线类型变更，请在维护窗口用 --maintenance 执行（持有表锁）", op.Table)
		}
	}
	if st, ok := b.opts.Stats[b.cur(op).Name]; ok {
		// 按表大小估算：30 秒 + 每 50 MB 1 秒，上限 10 分钟（第 6.8.1 节）。
		timeout = min(30+int(st.Bytes/(50<<20)), 600)
	}
	b.dropPoliciesUsing(i, op)
	t := tableAs(op.TargetT, op.Table)
	var stmts []string
	if op.OldCol.Default != nil {
		stmts = append(stmts, b.g.DropDefault(t, op.Column))
	}
	stmts = append(stmts, b.g.AlterType(t, op.Column, op2, using))
	if op.Col.Default != nil {
		stmts = append(stmts, b.g.SetDefault(t, op.Col))
	}
	b.add(i, PhaseSwitch, Step{Kind: StepAlterType, Table: op.Table, Statements: stmts, TimeoutSec: timeout})
	b.backups[b.cur(op).Name] = op.ObjectID
	b.note("类型变更会重写表，与 REPACK 一样不是 MVCC 安全的：重写提交前开始的长事务（如 BI 工具的可重复读事务）在提交后读取该表会看到空表")
	return risk
}

// refsSwitch 报告策略是否提到在 switch 中改名或改类型的表。
func (b *builder) refsSwitch(p *physical.Policy) bool {
	return slices.ContainsFunc(b.switchRefs, func(n string) bool { return strings.Contains(p.Using, n) || strings.Contains(p.WithCheck, n) })
}

// dropPoliciesUsing 登记引用了改类型列的策略（PG 不允许改策略引用的列的类型）：
// 所在表上提到该列的策略，以及其他已有表上同时提到该表与该列的策略（按目标定义与当前定义的文本判断，宁多勿少）。
// 它们在 switch 最前删除、在全部改名与改类型之后按目标定义重建，同一事务内完成（ADR-466）。
func (b *builder) dropPoliciesUsing(i int, op diff.Op) {
	if b.p.Target == nil {
		return
	}
	tables := make([]*physical.Table, 0, len(b.p.Target.Tables))
	for _, t := range b.p.Target.Tables {
		tables = append(tables, t)
	}
	sort.Slice(tables, func(x, y int) bool { return tables[x].Name < tables[y].Name })
	names := []string{b.qual(op.Table), b.qual(b.cur(op).Name)}
	cols := []string{ddl.Ident(op.Column), ddl.Ident(op.OldCol.Name)}
	hasCol := func(text string) bool {
		return slices.ContainsFunc(cols, func(c string) bool { return strings.Contains(text, c) })
	}
	for _, t := range tables {
		if b.created[t.Name] {
			continue // 新建表上提到改类型表的策略已延后到 switch 末尾创建（refsSwitch）
		}
		ct := b.curTables[t.ObjectID]
		mentions := func(text string) bool {
			if t.ObjectID == op.ObjectID { // 本表的策略中列名不带表名
				return hasCol(text)
			}
			return hasCol(text) && slices.ContainsFunc(names, func(n string) bool { return strings.Contains(text, n) })
		}
		for _, p := range t.Policies {
			hit := mentions(p.Using) || mentions(p.WithCheck)
			if ct != nil {
				for _, cp := range ct.Policies {
					if cp.Name == p.Name && (mentions(cp.Using) || mentions(cp.WithCheck)) {
						hit = true
					}
				}
			}
			key := t.Name + "/" + p.Name
			if _, seen := b.dropped[key]; !hit || seen {
				continue
			}
			cur := t.Name
			if old, ok := b.renamed[t.Name]; ok {
				cur = old
			}
			b.dropped[key] = droppedPolicy{op: i, cur: cur, t: t, p: p}
			b.droppedOrd = append(b.droppedOrd, key)
		}
	}
}

// policySteps 生成策略步骤（ADR-466）：因改类型删除的策略在 switch 最前删除（改名之前，用当前表名）；
// 策略变更、新建表的策略与被删除策略的重建排在 switch 的全部操作步骤之后（改名、改类型、删除之后，汇总函数之后），
// 使用目标表名。它们与改名、改类型在同一个 switch 事务中。
func (b *builder) policySteps() {
	var drops []Step
	for _, key := range b.droppedOrd {
		d := b.dropped[key]
		drops = append(drops, Step{Kind: StepDropPolicy, Table: d.cur, Op: d.op, Phase: PhaseSwitch, Supported: true,
			Statements: []string{b.g.DropPolicy(d.cur, d.p.Name)}, DoneCheck: DoneCheck{Type: CheckTxn}})
	}
	b.byPhase[PhaseSwitch] = append(drops, b.byPhase[PhaseSwitch]...)
	done := map[string]bool{}
	for _, ps := range b.policies {
		key := ps.t.Name + "/" + ps.p.Name
		stmt := b.g.CreatePolicy(ps.t, ps.p)
		if ps.alter && b.dropped[key].p == nil {
			stmt = b.g.AlterPolicy(ps.t, ps.p)
		}
		done[key] = true
		b.add(ps.op, PhaseSwitch, Step{Kind: ps.kind, Table: ps.t.Name, Statements: []string{stmt}})
	}
	for _, key := range b.droppedOrd {
		if d := b.dropped[key]; !done[key] {
			b.add(d.op, PhaseSwitch, Step{Kind: StepCreatePolicy, Table: d.t.Name, Statements: []string{b.g.CreatePolicy(d.t, d.p)}})
		}
	}
}

// lossyUsing 按用户的选择返回有损类型变更的 USING：中止（默认）时预检转换失败的行数；置空 / 使用默认值时在 USING 中处理。
func (b *builder) lossyUsing(i int, op diff.Op, u string) string {
	typ := op.Col.PGType
	valid := fmt.Sprintf("pg_input_is_valid((%s)::text, %s)", u, physical.Quote(typ))
	conv := fmt.Sprintf("((%s)::text)::%s", u, typ)
	switch b.opts.LossyChoices[op.FieldID] {
	case LossyNull:
		if op.Col.NotNull {
			b.block("字段 %s.%s 为 notNull，转换失败的行不能置空", op.Table, op.Column)
		}
		return fmt.Sprintf("CASE WHEN %s THEN %s END", valid, conv)
	case LossyDefault:
		if op.Col.Default == nil {
			b.block("字段 %s.%s 没有默认值，转换失败的行不能使用默认值", op.Table, op.Column)
			return conv
		}
		return fmt.Sprintf("CASE WHEN %s THEN %s ELSE %s END", valid, conv, *op.Col.Default)
	}
	cur := b.cur(op)
	src := strings.ReplaceAll(u, ddl.Ident(op.Column), ddl.Ident(op.OldCol.Name))
	b.add(i, PhasePreflight, Step{Kind: StepCheckConversion, Table: cur.Name, DoneCheck: DoneCheck{Type: CheckQuery},
		Statements: []string{fmt.Sprintf("SELECT id, count(*) OVER () FROM %s WHERE (%s) IS NOT NULL AND NOT pg_input_is_valid((%s)::text, %s) LIMIT 20",
			b.qual(cur.Name), src, src, physical.Quote(typ))},
		Message: fmt.Sprintf("字段 %s.%s 的类型变更存在转换失败的行；可选择中止、置空（lossyChoices: null）或使用默认值（lossyChoices: default）",
			op.Table, op.Column)})
	return conv
}

// backup 为高风险计划中会修改数据的小表添加备份步骤；大表要求确认外部备份（第 6.16 节）。
func (b *builder) backup() error {
	if b.opts.NoBackup || b.p.Risk.Rank() < RiskHigh.Rank() || len(b.backups) == 0 {
		return nil
	}
	tables := make([]string, 0, len(b.backups))
	for t := range b.backups {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	for _, t := range tables {
		if !b.small(t) {
			if !b.opts.ExternalBackupConfirmed {
				b.block("表 %s 是大表：高风险迁移需要勾选 \"已确认存在外部备份\"（externalBackupConfirmed）", t)
			}
			continue
		}
		oid := b.backups[t]
		name, err := naming.BackupTableName(b.opts.MigrationID, oid)
		if err != nil {
			return err
		}
		stmts := []string{b.g.CreateBackup(t, name)}
		for _, c := range b.notValid[t] {
			// LIKE 会复制 expand 中新增的 NOT VALID NOT NULL（作为有效约束），而存量行在回填前可能为空。
			stmts = append(stmts, "ALTER TABLE "+ddl.Qualified(b.g.Names.TrashSchema, name)+" ALTER COLUMN "+ddl.Ident(c)+" DROP NOT NULL")
		}
		stmts = append(stmts, b.g.TruncateBackup(name), b.g.CopyBackup(t, name), b.g.InsertTrash(ddl.TrashEntry{Kind: "backup", ObjectID: oid,
			OriginalName: t, TrashName: name, MigrationID: b.opts.MigrationID, Days: b.opts.TrashDays}))
		b.add(-1, PhaseOnline, Step{Kind: StepBackup, Table: t, DoneCheck: DoneCheck{Type: CheckProgress}, Statements: stmts})
	}
	b.note("备份反映复制时刻的数据；复制之后到 switch 之间的写入不在备份中")
	return nil
}

func (b *builder) qual(table string) string { return ddl.Qualified(b.schema(), table) }

func (b *builder) dropConstraintIfExists(table, name string) string {
	return "ALTER TABLE IF EXISTS " + b.qual(table) + " DROP CONSTRAINT IF EXISTS " + ddl.Ident(name)
}

// cur 返回操作所在表在改名之前的副本（只用于生成 SQL）。
func (b *builder) cur(op diff.Op) *physical.Table {
	t := tableOf(op)
	name := op.Table
	if op.CurTable != nil {
		name = op.CurTable.Name
	}
	return tableAs(t, name)
}

// curCols 把目标列名映射为改名之前的列名（保留 " DESC"）。
func (b *builder) curCols(op diff.Op, cols []string) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		name, desc := strings.CutSuffix(c, " DESC")
		out[i] = c
		if op.TargetT == nil || op.CurTable == nil {
			continue
		}
		if tc := op.TargetT.Column(name); tc != nil {
			if cc := op.CurTable.ColumnByField(tc.FieldID); cc != nil {
				out[i] = cc.Name
				if desc {
					out[i] += " DESC"
				}
			}
		}
	}
	return out
}

// curFK 返回引用表名映射为改名之前名字的外键副本。
func (b *builder) curFK(fk *physical.ForeignKey) *physical.ForeignKey {
	c := *fk
	if old, ok := b.renamed[fk.RefTable]; ok && fk.RefSchema == b.schema() {
		c.RefTable = old
	}
	return &c
}

// finish 按阶段排序、编号并分配事务组。
func (b *builder) finish() {
	group := 0
	seq := 0
	for _, ph := range phaseOrder {
		steps := b.byPhase[ph]
		if len(steps) == 0 {
			continue
		}
		if ph == PhaseOnline {
			// 备份在第一个修改该表的事务之前：排在 online 阶段最前。
			sort.SliceStable(steps, func(i, j int) bool { return steps[i].Kind == StepBackup && steps[j].Kind != StepBackup })
		}
		var g *int
		if ph == PhaseExpand || ph == PhaseSwitch || ph == PhaseContract || ph == PhasePurge {
			group++
			n := group
			g = &n
		}
		tables := map[string]bool{}
		for _, s := range steps {
			seq++
			s.Seq = seq
			s.TxnGroup = g
			b.p.Steps = append(b.p.Steps, s)
			if ph == PhaseSwitch && s.Table != "" {
				tables[s.Table] = true
			}
		}
		if ph == PhaseSwitch && len(tables) > 10 {
			b.note(fmt.Sprintf("最后一个 switch 事务涉及 %d 张表，获取锁失败重试达到上限时迁移会暂停", len(tables)))
		}
	}
	if b.cic {
		b.note("计划含 CREATE INDEX CONCURRENTLY 或 VALIDATE CONSTRAINT：它们会等待开始时间更早的长事务结束")
	}
}

func (b *builder) duplicateQuery(t *physical.Table, ix *physical.Index) string {
	cols := make([]string, len(ix.Columns))
	for i, c := range ix.Columns {
		cols[i] = ddl.Ident(c)
	}
	cl := strings.Join(cols, ", ")
	return fmt.Sprintf("SELECT %s, count(*) FROM %s WHERE deleted_at IS NULL GROUP BY %s HAVING count(*) > 1 LIMIT 20",
		cl, ddl.Qualified(b.schema(), t.Name), cl)
}

func (b *builder) danglingQuery(t *physical.Table, fk *physical.ForeignKey) string {
	c := ddl.Ident(fk.Columns[0])
	return fmt.Sprintf("SELECT t.%s FROM %s t LEFT JOIN %s r ON r.id = t.%s WHERE t.%s IS NOT NULL AND r.id IS NULL LIMIT 20",
		c, ddl.Qualified(b.schema(), t.Name), ddl.Qualified(fk.RefSchema, fk.RefTable), c, c)
}

func tableOf(op diff.Op) *physical.Table {
	if op.TargetT != nil {
		return op.TargetT
	}
	return op.Target
}

// tableAs 返回改名为 name 的表副本（只用于生成 SQL）。
func tableAs(t *physical.Table, name string) *physical.Table {
	c := *t
	c.Name = name
	return &c
}

func notNullName(op diff.Op) string {
	if op.OldCol != nil && op.OldCol.NotNullConstraint != "" {
		return op.OldCol.NotNullConstraint
	}
	n, _ := naming.NotNullName(op.ObjectID, op.FieldID)
	return n
}

func hasColumn(cols []string, c string) bool {
	for _, x := range cols {
		if strings.TrimSuffix(x, " DESC") == c {
			return true
		}
	}
	return false
}

func precision(pg string) (int, int) {
	var p, s int
	_, _ = fmt.Sscanf(pg, "numeric(%d,%d)", &p, &s)
	return p, s
}

func hasPolicy(t *physical.Table, name string) bool {
	if t == nil {
		return true
	}
	for _, p := range t.Policies {
		if p.Name == name {
			return true
		}
	}
	return false
}

// PurgeItem 是回收站清理的一项（app_<key>_sys.trash 的一行）。
type PurgeItem struct {
	ID           string // trash.id
	Kind         string // column | table | backup
	Table        string // kind = column 时所在表的当前表名；为空表示该表已不在模型中（随表一起清理）
	TrashName    string
	OriginalName string
}

// Purge 生成回收站清理计划（trash.purge，第 6.12 节）：每项一个 purge 步骤，物理删除并把登记置为 purged，
// 全部在 purge 阶段的同一事务中；模型不变，不发布 DSL。risk 由调用方给出（定时清理到期项为 low，手动清理为 high）。
func Purge(items []PurgeItem, target *physical.Model, opts Options, risk Risk) (*Plan, error) {
	g, err := ddl.New(opts.Key)
	if err != nil {
		return nil, err
	}
	b := &builder{opts: opts, g: g, byPhase: map[Phase][]Step{},
		p: &Plan{App: opts.Key, MigrationID: opts.MigrationID, Risk: risk, Ops: []diff.Op{}, Risks: []Risk{}, Notes: []string{}, Blocked: []string{},
			Target: target}}
	for _, it := range items {
		var stmts []string
		switch {
		case it.Kind == "column" && it.Table != "":
			stmts = append(stmts, g.DropColumn(it.Table, it.TrashName))
			b.p.Notes = append(b.p.Notes, fmt.Sprintf("物理删除回收站中的字段 %s.%s（%s）", it.Table, it.OriginalName, it.TrashName))
		case it.Kind == "column":
			b.p.Notes = append(b.p.Notes, fmt.Sprintf("字段 %s（%s）所在的表已删除，随表清理", it.OriginalName, it.TrashName))
		default:
			stmts = append(stmts, g.DropTrashTable(it.TrashName))
			what := "对象"
			if it.Kind == "backup" {
				what = "备份表"
			}
			b.p.Notes = append(b.p.Notes, fmt.Sprintf("物理删除回收站中的%s %s（%s）", what, it.OriginalName, it.TrashName))
		}
		stmts = append(stmts, g.MarkTrash("purged", it.ID))
		table := it.Table
		if it.Kind != "column" {
			table = ""
		}
		b.add(-1, PhasePurge, Step{Kind: StepPurge, Table: table, Statements: stmts})
	}
	b.finish()
	return b.p, nil
}
