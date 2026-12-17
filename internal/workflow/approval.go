package workflow

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
)

// 审批实例状态（第 11.5.1 节）。
const (
	ApprovalRunning        = "running"
	ApprovalApproved       = "approved"
	ApprovalApprovedFailed = "approved_failed"
	ApprovalRejected       = "rejected"
	ApprovalWithdrawn      = "withdrawn"
	ApprovalSuspended      = "suspended"
)

// 审批任务状态。
const (
	TaskPending     = "pending"
	TaskApproved    = "approved"
	TaskRejected    = "rejected"
	TaskTransferred = "transferred"
	TaskCancelled   = "cancelled"
)

// ApprovedCallInvoker 以冻结的发起人身份重新执行调用管道第 ②–⑥、⑧ 步，跳过第 ⑦ 步且不再创建审批（第 10.6.4 节）。
// 由 registry 实现、cmd/zeokeel 注入。idempotencyKey = approval:<实例 ID>。
type ApprovedCallInvoker interface {
	InvokeApproved(ctx context.Context, p *contract.Principal, capabilityID string, frozenArgs json.RawMessage, idempotencyKey string) (*contract.Result, error)
}

// ApprovedTransition 是审批通过后要执行的流转（第 11.5.2 节第 4 条）。
type ApprovedTransition struct {
	App                string
	ObjectID           string
	RecordID           uuid.UUID
	Transition         string
	Input              json.RawMessage // 冻结的流转 input
	Initiator          uuid.UUID       // updated_by 与历史操作人
	ApprovalInstanceID uuid.UUID
	// Claim 必须在执行事务（zeokeel_app_<key>_rw）中、写入业务数据之前调用：锁定审批实例，
	// 只有 status = 'approved' AND executed_at IS NULL 时返回 true 并在同一事务中设置 executed_at = now()。
	// 返回 false 时执行方应直接提交（不做任何修改）并返回 nil。
	Claim func(ctx context.Context, tx pgx.Tx) (bool, error)
}

// ApprovedTransitionRunner 以系统上下文执行审批通过的流转（data 实现，第 3.3 节注入边 workflow → data）。
// 返回的错误按 contract 错误码区分暂时性（unavailable、rate_limited、internal）与永久性错误。
type ApprovedTransitionRunner interface {
	RunApprovedTransition(ctx context.Context, t ApprovedTransition) error
}

// RecordView 是审批记录摘要的可见范围（第 11.5.2 节第 10 条）。
type RecordView string

const (
	ViewAssignee RecordView = "assignee" // 待办审批人：除敏感字段外全部字段，不经过行级与字段级权限
	ViewTitle    RecordView = "title"    // 只返回 titleField
	ViewSelf     RecordView = "self"     // 按查看者自身的读权限
	ViewAdmin    RecordView = "admin"    // 应用 admin：全部
)

// RecordSummaries 读取审批关联记录的摘要（data 实现）。每次读取由实现方写应用审计。
type RecordSummaries interface {
	ApprovalRecord(ctx context.Context, p *contract.Principal, app, objectID string, recordID uuid.UUID, view RecordView) (map[string]any, error)
}

// TransitionApprovalRequest 是写入管道第 16 步创建流转型审批的参数（data.ApprovalStarter）。
type TransitionApprovalRequest struct {
	App          string
	ApprovalName string // Approval 资源名（流转的 approval.use）
	ObjectID     string // 对象稳定 ID
	ObjectName   string // 对象名（事件 subject、通知链接）
	RecordID     uuid.UUID
	Record       map[string]any // 记录的 JSON 表示（事件与展示；审批条件与审批人表达式中的 self 由它按 RecordFields 转换）
	// RecordFields 是记录在 CEL 中的结构（系统列 + 全部字段，与 data 的 calc.Record 一致）。审批条件与审批人表达式按
	// 字段类型求值（decimal / money 为 double，date / datetime 为时间），与写入管道的 condition 一致；为空时 self 按 dyn 求值。
	RecordFields []expr.Field
	Transition   string
	Input        map[string]any
	Initiator    uuid.UUID
}

type approvalPurpose struct {
	Type   string         `json:"type"` // transition | capability
	Name   string         `json:"name,omitempty"`
	Input  map[string]any `json:"input,omitempty"`
	Object string         `json:"object,omitempty"` // 对象名
	Record map[string]any `json:"record,omitempty"` // 发起时的记录快照（后续步骤的 when 与审批人表达式）
	// RecordFields 是快照的字段类型（TransitionApprovalRequest.RecordFields）；旧实例没有时 self 按 dyn 求值。
	RecordFields []recordField `json:"recordFields,omitempty"`
	Title        string        `json:"title,omitempty"`
	// Inserted 是加签插入的临时步骤（第 11.5.2 节第 7 条）与链式审批人展开的子步骤（ADR-072）。
	Inserted []insertedStep `json:"inserted,omitempty"`
	// Expanded 是已展开为子步骤的链式步骤：effectiveSteps 中不再出现原步骤，只出现其子步骤。
	Expanded []string `json:"expanded,omitempty"`
	// ReturnedAt 是退回发起人时所在的定义步骤（resubmit: to_returner，ADR-074）。
	ReturnedAt string `json:"returnedAt,omitempty"`
	// Returns 是退回记录（approval.get 的 returns）。
	Returns []returnRecord `json:"returns,omitempty"`
}

// returnRecord 是一次退回。
type returnRecord struct {
	At       time.Time `json:"at"`
	By       string    `json:"by"`
	FromStep string    `json:"fromStep"`
	ToStep   string    `json:"toStep"`
	Comment  string    `json:"comment,omitempty"`
}

// recordField 是持久化的 expr.Field。
type recordField struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	MaxLength int    `json:"maxLength,omitempty"`
	MaxItems  int    `json:"maxItems,omitempty"`
}

func toRecordFields(fs []expr.Field) []recordField {
	out := make([]recordField, 0, len(fs))
	for _, f := range fs {
		out = append(out, recordField{Name: f.Name, Type: f.Type, MaxLength: f.MaxLength, MaxItems: f.MaxItems})
	}
	return out
}

// selfRecord 返回审批条件中 self 的结构；没有字段类型时返回 nil（self 为 dyn）。
func (p *approvalPurpose) selfRecord() *expr.Record {
	if len(p.RecordFields) == 0 {
		return nil
	}
	r := &expr.Record{Name: p.Object, Fields: make([]expr.Field, 0, len(p.RecordFields))}
	if r.Name == "" {
		r.Name = "record"
	}
	for _, f := range p.RecordFields {
		r.Fields = append(r.Fields, expr.Field{Name: f.Name, Type: f.Type, MaxLength: f.MaxLength, MaxItems: f.MaxItems})
	}
	return r
}

// typedSelf 把记录快照按字段类型转换为 CEL 值（与 data 的 calc.Self 一致）：值为 NULL 的字段、结构中没有的字段
// 与无法转换的值（加密字段在快照中为 "***"，规格第 5.5.10 节禁止在审批条件中引用）不出现。
func typedSelf(r *expr.Record, rec map[string]any, loc *time.Location) map[string]any {
	out := make(map[string]any, len(rec))
	for _, f := range r.Fields {
		v, err := expr.FieldValue(f, rec[f.Name], loc)
		if err == nil && v != nil {
			out[f.Name] = v
		}
	}
	return out
}

// insertedStep 是加签插入在 After 步骤之后的临时步骤。
type insertedStep struct {
	After string          `json:"after"`
	Step  ApprovalStepDef `json:"step"`
}

// effectiveSteps 返回定义的步骤与加签插入的临时步骤：每个步骤之后紧跟插在它后面的临时步骤（按插入顺序，可递归）。
func effectiveSteps(def *ApprovalDef, row *approvalRow) []ApprovalStepDef {
	var out []ApprovalStepDef
	var add func(s ApprovalStepDef)
	add = func(s ApprovalStepDef) {
		if !slices.Contains(row.Purpose.Expanded, s.Name) {
			out = append(out, s)
		}
		for _, in := range row.Purpose.Inserted {
			if in.After == s.Name {
				add(in.Step)
			}
		}
	}
	for _, s := range def.Steps {
		add(s)
	}
	return out
}

// approvalSteps 返回 approval.get 的步骤（第 11.5.3 节）：审批定义的步骤与加签插入的临时步骤，按执行顺序；
// 审批人为定义中的描述（{kind, value}），实际审批人见任务。状态：当前步骤（实例 running / suspended）为 active；
// 有拒绝的任务为 rejected；有同意的任务为 done；在当前步骤之前或实例已通过而没有任务的为 skipped（when 不满足）；其余为 pending。
// 抄送与已作废（被退回）的任务不参与。链式子步骤带 chainOf / chainLevel；并行步骤带各分支的状态（ADR-072、073）。
func approvalSteps(def *ApprovalDef, row *approvalRow, tasks []*taskRow) []map[string]any {
	steps := effectiveSteps(def, row)
	inserted := map[string]bool{}
	for _, in := range row.Purpose.Inserted {
		if in.Step.ChainOf == "" {
			inserted[in.Step.Name] = true
		}
	}
	cur := -1
	if row.CurrentStep != nil {
		cur = stepIndex(steps, *row.CurrentStep)
	}
	open := row.Status == ApprovalRunning || row.Status == ApprovalSuspended
	passed := row.Status == ApprovalApproved || row.Status == ApprovalApprovedFailed
	describe := func(list []AssigneeSpec) []map[string]any {
		as := make([]map[string]any, 0, len(list))
		for _, a := range list {
			if k, v := a.describe(); k != "" {
				as = append(as, map[string]any{"kind": k, "value": v})
			}
		}
		return as
	}
	state := func(step string, branch *string) (approved, rejected, pending bool) {
		for _, t := range tasks {
			if t.Step != step || t.Kind == TaskKindCC || t.SupersededAt != nil || (branch != nil && t.Branch != *branch) {
				continue
			}
			approved = approved || t.Status == TaskApproved
			rejected = rejected || t.Status == TaskRejected || t.Status == TaskReturned
			pending = pending || t.Status == TaskPending
		}
		return
	}
	out := make([]map[string]any, 0, len(steps))
	for i, s := range steps {
		approved, rejected, _ := state(s.Name, nil)
		status := "pending"
		switch {
		case open && i == cur:
			status = "active"
		case rejected:
			status = "rejected"
		case approved:
			status = "done"
		case i < cur || passed:
			status = "skipped"
		}
		mode := s.Mode
		if mode == "" {
			mode = "single"
		}
		m := map[string]any{"name": s.Name, "title": s.Title, "mode": mode, "conditional": s.When != "",
			"inserted": inserted[s.Name], "assignees": describe(s.Assignees), "status": status}
		if s.ChainOf != "" {
			m["chainOf"] = s.ChainOf
			if _, k, ok := strings.Cut(s.Name, "#"); ok {
				if n, err := strconv.Atoi(k); err == nil {
					m["chainLevel"] = n
				}
			}
		}
		if len(s.Parallel) > 0 {
			join := s.Join
			if join == "" {
				join = "all"
			}
			m["join"] = join
			var bs []map[string]any
			for _, b := range s.Parallel {
				name := b.Name
				ba, br, bp := state(s.Name, &name)
				bst := "pending"
				switch {
				case br:
					bst = "rejected"
				case ba:
					bst = "done"
				case open && i == cur && bp:
					bst = "active"
				case i < cur || passed || (open && i == cur):
					bst = "skipped"
				}
				bs = append(bs, map[string]any{"name": b.Name, "title": b.Title, "mode": cmpOr(b.Mode, "single"), "status": bst,
					"assignees": describe(b.Assignees)})
			}
			m["parallel"] = bs
		}
		if len(s.CC) > 0 {
			m["cc"] = describe(s.CC)
			m["ccOn"] = cmpOr(s.CCOn, "enter")
		}
		if len(s.EditableFields) > 0 {
			m["editableFields"] = s.EditableFields
		}
		if len(s.ApproverRequired) > 0 {
			m["approverRequired"] = s.ApproverRequired
		}
		out = append(out, m)
	}
	return out
}
