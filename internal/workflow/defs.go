package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"
)

// Resource 是 dsl_version.content 中的一个资源（第 5.3 节，规范化 JSON）。
type Resource struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name        string            `json:"name"`
		ID          string            `json:"id"`
		Title       string            `json:"title"`
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec json.RawMessage `json:"spec"`
}

// ApprovalDef 是 Approval 资源（第 5.8 节）。
type ApprovalDef struct {
	ID            string
	Name          string
	Title         string
	Object        string
	Steps         []ApprovalStepDef
	OnReject      string // back_to_initiator（默认）| back_to_previous | terminate
	AllowWithdraw bool   // 默认 true
	LockRecord    bool   // 默认 true
	Timeout       *ApprovalTimeout
	// RejectTo 是 onReject 对象形式的 to（ADR-074）：any_previous | initiator | previous | <步骤名>；字符串写法时为空。
	RejectTo string
	// Resubmit 是退回发起人后重新提交的起点：from_start（默认）| to_returner。
	Resubmit string
	// AllowReturn 为 true 时审批人可用 approval.returnTo 退回任一已完成的步骤（onReject.to = any_previous）。
	AllowReturn bool
	// Dedupe：同一人在连续（adjacent）或任意之前（all）步骤已同意时自动跳过；none（默认）不去重（ADR-072）。
	Dedupe string
	// SelfApprove：exclude（默认，去掉发起人，为空则挂起）| skip（只剩发起人时跳过该步）| keep（发起人也审批）。
	SelfApprove string
	// AllowDelegate 默认 true：审批人处于委托期时待办交给受托人（ADR-075）。
	AllowDelegate bool
}

// onRejectSpec 是 onReject：字符串（旧写法）或对象 {to, resubmit}（ADR-074）。
type onRejectSpec struct {
	Str      string
	To       string `json:"to"`
	Resubmit string `json:"resubmit"`
}

func (o *onRejectSpec) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &o.Str)
	}
	var obj struct {
		To       string `json:"to"`
		Resubmit string `json:"resubmit"`
	}
	if err := json.Unmarshal(b, &obj); err != nil {
		return err
	}
	o.To, o.Resubmit = obj.To, obj.Resubmit
	return nil
}

// apply 把 onReject 写入审批定义：对象形式中 initiator 等同 back_to_initiator，其余（previous、any_previous、
// 步骤名）在普通拒绝时回到上一步或指定步骤。
func (o onRejectSpec) apply(a *ApprovalDef) {
	switch {
	case o.Str != "":
		a.OnReject = o.Str
	case o.To == "":
	case o.To == "initiator":
		a.OnReject = "back_to_initiator"
		a.RejectTo = o.To
	default:
		a.OnReject = "back_to_previous"
		a.RejectTo = o.To
	}
	a.AllowReturn = o.To == "any_previous"
	a.Resubmit = o.Resubmit
}

// intExpr 是可以写成整数或 CEL 字符串的值（如 untilLevel: 5 或 "self.amount > 20000.0 ? 7 : 5"），统一保存为 CEL 源码。
type intExpr string

func (x *intExpr) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*x = intExpr(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	if _, err := n.Int64(); err != nil {
		return fmt.Errorf("应为整数或 CEL 表达式：%s", b)
	}
	*x = intExpr(n.String())
	return nil
}

// ApprovalTimeout 是审批超时（第 5.8 节 timeout，P1）。
type ApprovalTimeout struct {
	After  time.Duration
	Action string // remind | auto_approve | auto_reject | escalate
}

// ParseDuration 解析 DSL 时长：Go 时长加 d（天）单位（第 00 章命名约定），如 "48h"、"2d"、"1d12h"。
func ParseDuration(s string) (time.Duration, error) {
	var total time.Duration
	if i := strings.Index(s, "d"); i >= 0 {
		days, err := strconv.Atoi(s[:i])
		if err != nil || days < 0 {
			return 0, fmt.Errorf("时长 %q 无效", s)
		}
		total = time.Duration(days) * 24 * time.Hour
		s = s[i+1:]
		if s == "" {
			return total, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("时长 %q 无效", s)
	}
	return total + d, nil
}

// ApprovalStepDef 是审批步骤。
type ApprovalStepDef struct {
	Name      string         `json:"name"`
	Title     string         `json:"title"`
	When      string         `json:"when,omitempty"`
	Assignees []AssigneeSpec `json:"assignees"`
	Mode      string         `json:"mode,omitempty"` // single（默认）| all | any
	// Parallel 是步骤内并行的分支；与 Assignees 互斥（ADR-073）。
	Parallel []ApprovalBranchDef `json:"parallel,omitempty"`
	Join     string              `json:"join,omitempty"` // all（默认）| any
	// CC 是抄送人，CCOn 为生成抄送的时机：enter（默认，进入步骤时）| approved（审批通过时）| finished（审批结束时）。
	CC   []AssigneeSpec `json:"cc,omitempty"`
	CCOn string         `json:"ccOn,omitempty"`
	// EditableFields 是该步审批人同意时可以填写的字段，ApproverRequired 是其中必填的字段。
	EditableFields   []string `json:"editableFields,omitempty"`
	ApproverRequired []string `json:"approverRequired,omitempty"`
	// ChainOf 是链式审批人展开出的子步骤所属的定义步骤名（实例内部，ADR-072）。
	ChainOf string `json:"chainOf,omitempty"`
}

// ApprovalBranchDef 是并行分支。
type ApprovalBranchDef struct {
	Name      string         `json:"name"`
	Title     string         `json:"title,omitempty"`
	When      string         `json:"when,omitempty"`
	Assignees []AssigneeSpec `json:"assignees"`
	Mode      string         `json:"mode,omitempty"`
}

// hasChain 报告步骤的审批人是否为链式（managerChain / leaderChain），进入时展开为串行子步骤。
func (s ApprovalStepDef) hasChain() bool {
	for _, a := range s.Assignees {
		if a.ManagerChain != nil || a.LeaderChain != nil {
			return true
		}
	}
	return false
}

// branch 返回名为 name 的分支。
func (s ApprovalStepDef) branch(name string) *ApprovalBranchDef {
	for i := range s.Parallel {
		if s.Parallel[i].Name == name {
			return &s.Parallel[i]
		}
	}
	return nil
}

// AssigneeSpec 是审批人项（恰好一个键）。
type AssigneeSpec struct {
	User               string `json:"user,omitempty"`
	Role               string `json:"role,omitempty"`
	ManagerOf          string `json:"managerOf,omitempty"`
	DepartmentLeaderOf string `json:"departmentLeaderOf,omitempty"`
	Field              string `json:"field,omitempty"`
	Expr               string `json:"expr,omitempty"`
	// 组织审批人（ADR-072）。
	ManagerChain     *ManagerChainSpec `json:"managerChain,omitempty"`
	LeaderChain      *LeaderChainSpec  `json:"leaderChain,omitempty"`
	DepartmentLeader *DeptRefSpec      `json:"departmentLeader,omitempty"`
	Position         *PositionSpec     `json:"position,omitempty"`
	RoleInDepartment *RoleInDeptSpec   `json:"roleInDepartment,omitempty"`
}

// ManagerChainSpec：从 of（CEL 用户，默认发起人）的第 from 级上级起逐级向上，到职级达到 untilLevel（含）或 maxLevels 级为止。
type ManagerChainSpec struct {
	Of         string  `json:"of,omitempty"`
	From       int     `json:"from,omitempty"`
	UntilLevel intExpr `json:"untilLevel,omitempty"`
	MaxLevels  int     `json:"maxLevels,omitempty"`
}

// LeaderChainSpec：从 department（CEL 部门，默认发起人主部门）的负责人起逐级向上级部门的负责人；
// includeSupervisor 时最后加上该部门的分管领导。
type LeaderChainSpec struct {
	Department        string  `json:"department,omitempty"`
	UntilLevel        intExpr `json:"untilLevel,omitempty"`
	MaxLevels         int     `json:"maxLevels,omitempty"`
	IncludeSupervisor bool    `json:"includeSupervisor,omitempty"`
}

// DeptRefSpec：部门（CEL，结果为部门 ID）的负责人。
type DeptRefSpec struct {
	Department string `json:"department"`
}

// PositionSpec：担任岗位 code 的人；给出 department 时只取该部门（includeChildren 含下级部门）。
type PositionSpec struct {
	Code            string `json:"code"`
	Department      string `json:"department,omitempty"`
	IncludeChildren bool   `json:"includeChildren,omitempty"`
}

// RoleInDeptSpec：按部门授予的应用角色 role 中，授权范围覆盖 department 的成员（取最近一层，ADR-071）。
type RoleInDeptSpec struct {
	Role       string `json:"role"`
	Department string `json:"department"`
}

// describe 返回审批人项的种类与值（approval.get 的审批人描述）。
func (a AssigneeSpec) describe() (kind, value string) {
	switch {
	case a.User != "":
		return "user", a.User
	case a.Role != "":
		return "role", a.Role
	case a.ManagerOf != "":
		return "managerOf", a.ManagerOf
	case a.DepartmentLeaderOf != "":
		return "departmentLeaderOf", a.DepartmentLeaderOf
	case a.Field != "":
		return "field", a.Field
	case a.Expr != "":
		return "expr", a.Expr
	case a.ManagerChain != nil:
		return "managerChain", a.ManagerChain.Of
	case a.LeaderChain != nil:
		return "leaderChain", a.LeaderChain.Department
	case a.DepartmentLeader != nil:
		return "departmentLeader", a.DepartmentLeader.Department
	case a.Position != nil:
		return "position", a.Position.Code
	case a.RoleInDepartment != nil:
		return "roleInDepartment", a.RoleInDepartment.Role
	}
	return "", ""
}

// ActionDef 是 Action 资源（第 5.9.1 节）。
type ActionDef struct {
	ID     string
	Name   string
	Object string          `json:"object"`
	Kind   string          `json:"kind"`
	Output json.RawMessage `json:"output"`
	Run    struct {
		Workflow string `json:"workflow"`
		Script   string `json:"script"`
	} `json:"run"`

	outOnce   sync.Once
	outSchema *jsonschema.Schema
	outErr    error
}

// ScriptDef 是 Script 资源（第 5.9.2 节）。
type ScriptDef struct {
	ID        string
	Name      string
	Source    string `json:"source"`
	TimeoutMs int    `json:"timeoutMs"`
}

// WebhookDef 是 Application.spec.webhooks 中的一项（第 5.4 节、第 11.7 节）。
type WebhookDef struct {
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Events    []string `json:"events"`
	SecretRef string   `json:"secretRef"`
}

// Subscribes 报告 Webhook 是否订阅该事件类型。
func (w *WebhookDef) Subscribes(typ string) bool {
	for _, e := range w.Events {
		if e == typ {
			return true
		}
	}
	return false
}

// ConnectorDef 是 Connector 资源（第 5.14 节）。
type ConnectorDef struct {
	ID      string
	Name    string
	BaseURL string `json:"baseUrl"`
	Auth    struct {
		Type      string `json:"type"` // none（默认）| basic | bearer | oauth2_client_credentials
		SecretRef string `json:"secretRef"`
		// oauth2_client_credentials：令牌端点、客户端 ID 与 scope（密钥为 client_secret）。
		TokenURL string `json:"tokenUrl"`
		ClientID string `json:"clientId"`
		Scope    string `json:"scope"`
	} `json:"auth"`
	AllowedPaths []string `json:"allowedPaths"`
	TimeoutMs    int      `json:"timeoutMs"`
}

// Timeout 返回实际超时 min(timeoutMs, 30000)，省略时 10000（第 5.14 节）。
func (c *ConnectorDef) Timeout() time.Duration {
	if c.TimeoutMs <= 0 {
		return 10 * time.Second
	}
	return min(time.Duration(c.TimeoutMs)*time.Millisecond, 30*time.Second)
}

// AppDefs 是一个应用某个 DSL 版本中流程引擎使用的定义。
type AppDefs struct {
	App       string
	Version   int64
	Loc       *time.Location
	Workflows map[string]*Workflow // 稳定 ID → 流程
	Approvals map[string]*ApprovalDef
	Actions   map[string]*ActionDef
	Scripts   map[string]*ScriptDef
	// Webhooks 是 Application.spec.webhooks（P1）。
	Webhooks []*WebhookDef
	// Connectors 是 Connector 资源（名称 → 定义，P1）。
	Connectors map[string]*ConnectorDef
	// Inbounds 是入站接口、PublicForms 是公开表单（名称 → 定义，ADR-081、086，inbound_defs.go）。
	Inbounds    map[string]*InboundDef
	PublicForms map[string]*PublicFormDef
	// Calendar 是 Application.spec.calendar（工作日函数与 SLA 的默认日历，ADR-090）；SLAs 是对象名 → 服务时限（ADR-091，sla_defs.go）。
	Calendar string
	SLAs     map[string][]*SLADef

	wfByName map[string]*Workflow
	apvByID  map[string]*ApprovalDef
}

// WorkflowByName 按 metadata.name 查找流程。
func (d *AppDefs) WorkflowByName(name string) *Workflow { return d.wfByName[name] }

// ApprovalByID 按稳定 ID 查找审批。
func (d *AppDefs) ApprovalByID(id string) *ApprovalDef { return d.apvByID[id] }

// SortedWorkflows 返回按稳定 ID 排序的流程。
func (d *AppDefs) SortedWorkflows() []*Workflow {
	out := make([]*Workflow, 0, len(d.Workflows))
	for _, w := range d.Workflows {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// BuildAppDefs 从 dsl_version.content（{"resources": [...]}）构建定义并编译流程。
func BuildAppDefs(app string, version int64, content json.RawMessage, eng *expr.Engine, apiGroup string) (*AppDefs, error) {
	return BuildAppDefsWith(app, version, content, eng, apiGroup, BuildOptions{})
}

// BuildOptions 是 BuildAppDefsWith 的可选项。
type BuildOptions struct {
	// CompileWorkflow 非 nil 时代替 CompileWorkflow(r, eng, loc, apiGroup) 编译每个流程，结果必须相同
	// （草稿第 8 步按流程缓存编译结果，ADR-512）。
	CompileWorkflow func(r WorkflowResource, loc *time.Location) (*Workflow, error)
}

// BuildAppDefsWith 同 BuildAppDefs，可替换流程的编译。
func BuildAppDefsWith(app string, version int64, content json.RawMessage, eng *expr.Engine, apiGroup string, o BuildOptions) (*AppDefs, error) {
	var doc struct {
		Resources []Resource `json:"resources"`
	}
	if err := json.Unmarshal(content, &doc); err != nil {
		return nil, fmt.Errorf("解析 DSL 内容: %w", err)
	}
	d := &AppDefs{App: app, Version: version, Loc: time.UTC, Workflows: map[string]*Workflow{}, Approvals: map[string]*ApprovalDef{},
		Actions: map[string]*ActionDef{}, Scripts: map[string]*ScriptDef{}, Connectors: map[string]*ConnectorDef{}, wfByName: map[string]*Workflow{}, apvByID: map[string]*ApprovalDef{}}
	for _, r := range doc.Resources {
		if r.Kind == "Application" {
			var s struct {
				Timezone string        `json:"timezone"`
				Calendar string        `json:"calendar"`
				Webhooks []*WebhookDef `json:"webhooks"`
			}
			_ = json.Unmarshal(r.Spec, &s)
			d.Webhooks, d.Calendar = s.Webhooks, s.Calendar
			if s.Timezone != "" {
				loc, err := time.LoadLocation(s.Timezone)
				if err != nil {
					return nil, fmt.Errorf("应用时区 %q: %w", s.Timezone, err)
				}
				d.Loc = loc
			}
		}
	}
	var ir integrationResources
	for _, r := range doc.Resources {
		ir.add(r)
		switch r.Kind {
		case "Workflow":
			wr := WorkflowResource{ID: r.Metadata.ID, Name: r.Metadata.Name, Annotations: r.Metadata.Annotations, Spec: r.Spec}
			var w *Workflow
			var err error
			if o.CompileWorkflow != nil {
				w, err = o.CompileWorkflow(wr, d.Loc)
			} else {
				w, err = CompileWorkflow(wr, eng, d.Loc, apiGroup)
			}
			if err != nil {
				return nil, err
			}
			d.Workflows[w.ID] = w
			d.wfByName[w.Name] = w
		case "Approval":
			var s struct {
				Object        string            `json:"object"`
				Steps         []ApprovalStepDef `json:"steps"`
				OnReject      onRejectSpec      `json:"onReject"`
				AllowWithdraw *bool             `json:"allowWithdraw"`
				LockRecord    *bool             `json:"lockRecord"`
				Dedupe        string            `json:"dedupe"`
				SelfApprove   string            `json:"selfApprove"`
				AllowDelegate *bool             `json:"allowDelegate"`
				Timeout       *struct {
					After  string `json:"after"`
					Action string `json:"action"`
				} `json:"timeout"`
			}
			if err := json.Unmarshal(r.Spec, &s); err != nil {
				return nil, fmt.Errorf("审批 %s: %w", r.Metadata.Name, err)
			}
			a := &ApprovalDef{ID: r.Metadata.ID, Name: r.Metadata.Name, Title: r.Metadata.Title, Object: s.Object, Steps: s.Steps,
				AllowWithdraw: s.AllowWithdraw == nil || *s.AllowWithdraw, LockRecord: s.LockRecord == nil || *s.LockRecord,
				Dedupe: s.Dedupe, SelfApprove: s.SelfApprove, AllowDelegate: s.AllowDelegate == nil || *s.AllowDelegate}
			s.OnReject.apply(a)
			if a.Dedupe == "" {
				a.Dedupe = "none"
			}
			if a.SelfApprove == "" {
				a.SelfApprove = "exclude"
			}
			if s.Timeout != nil {
				d, err := ParseDuration(s.Timeout.After)
				if err != nil || d <= 0 {
					return nil, fmt.Errorf("审批 %s 的 timeout.after 无效: %q", r.Metadata.Name, s.Timeout.After)
				}
				switch s.Timeout.Action {
				case "remind", "auto_approve", "auto_reject", "escalate":
				default:
					return nil, fmt.Errorf("审批 %s 的 timeout.action 无效: %q", r.Metadata.Name, s.Timeout.Action)
				}
				a.Timeout = &ApprovalTimeout{After: d, Action: s.Timeout.Action}
			}
			if a.OnReject == "" {
				a.OnReject = "back_to_initiator"
			}
			for i := range a.Steps {
				st := &a.Steps[i]
				if st.Mode == "" {
					st.Mode = "single"
				}
				if st.Join == "" {
					st.Join = "all"
				}
				if st.CCOn == "" {
					st.CCOn = "enter"
				}
				for j := range st.Parallel {
					b := &st.Parallel[j]
					if b.Mode == "" {
						b.Mode = "single"
					}
					if b.Title == "" {
						b.Title = b.Name
					}
				}
				for _, as := range st.Assignees {
					if c := as.ManagerChain; c != nil && c.From <= 0 {
						c.From = 1
					}
				}
			}
			d.Approvals[a.Name] = a
			d.apvByID[a.ID] = a
		case "Action":
			a := &ActionDef{ID: r.Metadata.ID, Name: r.Metadata.Name}
			if err := json.Unmarshal(r.Spec, a); err != nil {
				return nil, fmt.Errorf("动作 %s: %w", r.Metadata.Name, err)
			}
			d.Actions[a.Name] = a
		case "Connector":
			c := &ConnectorDef{ID: r.Metadata.ID, Name: r.Metadata.Name}
			if err := json.Unmarshal(r.Spec, c); err != nil {
				return nil, fmt.Errorf("连接器 %s: %w", r.Metadata.Name, err)
			}
			d.Connectors[c.Name] = c
		case "Script":
			s := &ScriptDef{ID: r.Metadata.ID, Name: r.Metadata.Name}
			if err := json.Unmarshal(r.Spec, s); err != nil {
				return nil, fmt.Errorf("脚本 %s: %w", r.Metadata.Name, err)
			}
			d.Scripts[s.Name] = s
		}
	}
	if err := ir.build(d, eng); err != nil {
		return nil, err
	}
	if err := buildSLADefs(d, ir.objects, eng); err != nil {
		return nil, err
	}
	return d, nil
}

// DefsSource 提供应用定义：当前发布版本与指定版本（实例按启动时版本解释，第 11.4.2 节）。
type DefsSource interface {
	Current(ctx context.Context, app string) (*AppDefs, error)
	Version(ctx context.Context, app string, version int64) (*AppDefs, error)
}

// ErrNotPublished 表示应用尚未发布 DSL。
var ErrNotPublished = errors.New("应用尚未发布 DSL")

// maxCachedVersions 是每个应用在内存中缓存的已编译版本数（第 11.4.2 节）。
const maxCachedVersions = 20

// Catalog 从 app_<key>_sys.dsl_version 读取并编译定义，按应用缓存最近 20 个版本。
type Catalog struct {
	db       store.Beginner
	eng      *expr.Engine
	apiGroup string
	mu       sync.Mutex
	cache    map[string]map[int64]*AppDefs
}

// NewCatalog 创建 Catalog（db 为 zeokeel_runtime 连接池）。
func NewCatalog(db store.Beginner, eng *expr.Engine, apiGroup string) *Catalog {
	return &Catalog{db: db, eng: eng, apiGroup: apiGroup, cache: map[string]map[int64]*AppDefs{}}
}

func appTx(ctx context.Context, db store.Beginner, app string, readOnly bool, fn func(ctx context.Context, tx pgx.Tx, n store.AppNames) error) error {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	return store.InTx(ctx, db, store.TxOptions{Role: n.RWRole, Session: store.SystemSession(""), ReadOnly: readOnly},
		func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, n) })
}

// Current 返回当前发布版本的定义。
func (c *Catalog) Current(ctx context.Context, app string) (*AppDefs, error) {
	var v *int64
	err := appTx(ctx, c.db, app, true, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		return tx.QueryRow(ctx, sqlq("current_version", n)).Scan(&v)
	})
	if err != nil {
		return nil, fmt.Errorf("读取应用 %s 的当前版本: %w", app, err)
	}
	if v == nil {
		return nil, ErrNotPublished
	}
	return c.Version(ctx, app, *v)
}

// Version 返回指定 DSL 版本的定义。
func (c *Catalog) Version(ctx context.Context, app string, version int64) (*AppDefs, error) {
	c.mu.Lock()
	if d := c.cache[app][version]; d != nil {
		c.mu.Unlock()
		return d, nil
	}
	c.mu.Unlock()
	var content []byte
	err := appTx(ctx, c.db, app, true, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		return tx.QueryRow(ctx, sqlq("dsl_content", n), version).Scan(&content)
	})
	if err != nil {
		return nil, fmt.Errorf("读取应用 %s 的 DSL 版本 %d: %w", app, version, err)
	}
	d, err := BuildAppDefs(app, version, content, c.eng, c.apiGroup)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.cache[app]
	if m == nil {
		m = map[int64]*AppDefs{}
		c.cache[app] = m
	}
	m[version] = d
	for len(m) > maxCachedVersions {
		oldest := int64(-1)
		for v := range m {
			if oldest < 0 || v < oldest {
				oldest = v
			}
		}
		delete(m, oldest)
	}
	return d, nil
}

// Forget 丢弃应用的缓存（应用删除时）。
func (c *Catalog) Forget(app string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.cache, app)
}
