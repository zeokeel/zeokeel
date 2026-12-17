package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

const idemProp = `"idempotency_key":{"type":"string","minLength":1,"maxLength":128,"description":"幂等键：相同键与相同参数的重复请求返回第一次的结果"}`

// 示例中使用的固定 ID。
const (
	exTask     = "0193a5c0-0000-7000-8000-000000000a01"
	exInstance = "0193a5c0-0000-7000-8000-000000000a02"
	exUser     = "0193a5c0-0000-7000-8000-000000000a03"
	exJob      = "0193a5c0-0000-7000-8000-000000000a04"
)

func objIn(props string, required ...string) json.RawMessage {
	req := ""
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		req = `,"required":` + string(b)
	}
	return json.RawMessage(`{"type":"object","properties":{` + props + `}` + req + `,"additionalProperties":false}`)
}

func objOut(props string, required ...string) json.RawMessage {
	req := ""
	if len(required) > 0 {
		b, _ := json.Marshal(required)
		req = `,"required":` + string(b)
	}
	return json.RawMessage(`{"type":"object","properties":{` + props + `}` + req + `}`)
}

func ex(title, in string) contract.Example {
	return contract.Example{Title: title, Input: json.RawMessage(in)}
}

type capHandler func(ctx context.Context, c *contract.Call) (any, error)

func (e *Engine) spec(app, name string, kind contract.Kind, tier contract.Tier, title, desc string, in, out json.RawMessage,
	h capHandler, exs ...contract.Example) contract.CapabilitySpec {
	key, _ := store.SplitAppRef(app) // app 为应用引用（测试环境 "<key>@test"）；能力 ID 以 key 为前缀
	s := contract.CapabilitySpec{ID: key + "." + name, Scope: contract.ScopeApp, App: key, Kind: kind, Verb: contract.VerbOther,
		Title: title, Description: desc, Input: in, Output: out, Examples: exs, Risk: contract.RiskLow, Confirm: contract.ConfirmNone,
		Tier: tier, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
			v, err := h(ctx, c)
			if err != nil {
				return nil, err
			}
			return &contract.Result{Value: v}, nil
		}}
	if kind == contract.KindMutation {
		s.Risk, s.Idempotent = contract.RiskMedium, true
	}
	return s
}

func decodeArgs(c *contract.Call, v any) error {
	if len(c.Args) == 0 {
		return nil
	}
	if err := json.Unmarshal(c.Args, v); err != nil {
		return contract.Errorf(contract.CodeInvalidInput, "参数无效：%v", err)
	}
	return nil
}

// AppCapabilities 返回应用的流程、审批与任务能力（第 10.4 节、第 11.5.4 节）：
// <app>.approval.list_tasks / list_instances / get / decide / withdraw / transfer / reassign、<app>.job.get / cancel、<app>.flow.list / get / cancel。
func (e *Engine) AppCapabilities(app string) []contract.CapabilitySpec {
	uuidT := `{"type":"string","format":"uuid"}`
	statusOut := objOut(`"status":{"type":"string"}`, "status")
	taskItem := `{"type":"object","properties":{"taskId":{"type":"string"},"instanceId":{"type":"string"},"approval":{"type":"string"},"title":{"type":"string"},` +
		`"step":{"type":"string"},"status":{"type":"string"},"initiatorId":{"type":"string"},"objectId":{"type":["string","null"]},"recordId":{"type":["string","null"]},` +
		`"assigneeId":{"type":"string"},"substitutedFor":{"type":["string","null"],"description":"测试环境中被代替的原审批人"},"comment":{"type":"string"},"createdAt":{"type":"string"},"decidedAt":{"type":["string","null"]},` +
		`"kind":{"type":"string","enum":["approve","cc"]},"branch":{"type":["string","null"],"description":"并行分支"},"delegatedFrom":{"type":["string","null"],"description":"委托：原审批人"},` +
		`"fieldValues":{"type":["object","null"]},"readAt":{"type":["string","null"]},"superseded":{"type":"boolean","description":"被退回而作废"}},"required":["taskId","instanceId","status"]}`
	instItem := `{"type":"object","properties":{"id":{"type":"string"},"approval":{"type":"string"},"title":{"type":"string"},"status":{"type":"string"},` +
		`"currentStep":{"type":["string","null"]},"initiatorId":{"type":"string"},"objectId":{"type":["string","null"]},"recordId":{"type":["string","null"]},` +
		`"createdAt":{"type":"string"},"finishedAt":{"type":["string","null"]}},"required":["id","status"]}`
	limit := `"limit":{"type":"integer","minimum":1,"maximum":200,"default":50},"cursor":{"type":"string","maxLength":1000,"description":"上一页返回的 nextCursor"}`
	pageOut := `,"hasMore":{"type":"boolean"},"nextCursor":{"type":"string"}`
	assigneesT := `{"type":"array","items":{"type":"object","properties":{"kind":{"type":"string","enum":["user","role","managerOf","departmentLeaderOf","field","expr",` +
		`"managerChain","leaderChain","departmentLeader","position","roleInDepartment"]},"value":{"type":"string"}},"required":["kind","value"]}}`
	stepStatus := `{"type":"string","enum":["pending","active","done","rejected","skipped"]}`
	stepItem := `{"type":"object","properties":{"name":{"type":"string"},"title":{"type":"string"},"mode":{"type":"string","enum":["single","all","any"]},` +
		`"conditional":{"type":"boolean"},"inserted":{"type":"boolean"},"status":` + stepStatus + `,"assignees":` + assigneesT + `,` +
		`"chainOf":{"type":"string","description":"链式审批人展开的子步骤所属的步骤"},"chainLevel":{"type":"integer"},"join":{"type":"string","enum":["all","any"]},` +
		`"parallel":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"title":{"type":"string"},"mode":{"type":"string"},"status":` + stepStatus + `,"assignees":` + assigneesT + `},"required":["name","status"]}},` +
		`"cc":` + assigneesT + `,"ccOn":{"type":"string","enum":["enter","approved","finished"]},"editableFields":{"type":"array","items":{"type":"string"}},"approverRequired":{"type":"array","items":{"type":"string"}}},` +
		`"required":["name","mode","assignees","status"]}`
	mut, q := contract.KindMutation, contract.KindQuery
	core, ext := contract.TierCore, contract.TierExtended
	specs := []contract.CapabilitySpec{
		e.spec(app, "approval.list_tasks", q, core, "我的审批待办", "列出当前用户的审批任务：status 为 pending（默认，待办）或 done（已处理）；kind 为 cc 时列出抄送我的（status 为 pending 未读或 read 已读）；delegated 为 true 时列出我委托给他人处理的待办。",
			objIn(`"status":{"type":"string","enum":["pending","done"],"default":"pending"},"kind":{"type":"string","enum":["approve","cc"],"default":"approve"},"delegated":{"type":"boolean"},"objectId":{"type":"string","maxLength":64},`+limit),
			objOut(`"items":{"type":"array","items":`+taskItem+`}`+pageOut, "items", "hasMore"), e.capListTasks(app), ex("我的待办", `{}`)),
		e.spec(app, "approval.list_instances", q, core, "审批实例列表", "列出当前用户发起的（initiated，默认）或参与审批的（involved）审批实例；应用负责人、业务管理员可用 all 查看全部。可按对象（objectId）与记录（recordId，需同时给出 objectId）过滤。",
			objIn(`"role":{"type":"string","enum":["initiated","involved","all"],"default":"initiated"},"status":{"type":"string","enum":["running","approved","approved_failed","rejected","withdrawn","suspended"]},`+
				`"objectId":{"type":"string","maxLength":64,"description":"对象稳定 ID"},"recordId":`+uuidT+`,`+limit),
			objOut(`"items":{"type":"array","items":`+instItem+`}`+pageOut, "items", "hasMore"), e.capListInstances(app), ex("我发起的", `{}`)),
		e.spec(app, "approval.get", q, core, "审批详情", "返回审批实例详情：审批定义的步骤（名称、审批方式、审批人描述、状态）、当前步骤、任务（含意见与决定时间）与关联记录摘要。只有发起人、审批人、应用负责人与业务管理员可见。",
			objIn(`"id":`+uuidT, "id"), objOut(`"instance":`+instItem+`,"steps":{"type":"array","items":`+stepItem+`},"tasks":{"type":"array","items":`+taskItem+`},"record":{"type":["object","null"]},`+
				`"returnTargets":{"type":"array","description":"当前用户的待办可退回到的步骤（initiator 为发起人）","items":{"type":"object","properties":{"step":{"type":"string"},"title":{"type":"string"}},"required":["step"]}},`+
				`"returns":{"type":"array","items":{"type":"object","properties":{"at":{"type":"string"},"by":{"type":"string"},"fromStep":{"type":"string"},"toStep":{"type":"string"},"comment":{"type":"string"}}}},`+
				`"fieldSchema":{"type":["object","null"],"description":"当前用户待办步骤可填写字段的 JSON Schema（required 为必填）"}`, "instance", "steps", "tasks"),
			e.capGet(app), ex("查看实例", `{"id":"`+exInstance+`"}`)),
		e.spec(app, "approval.decide", mut, core, "审批决定", "审批人对自己的待办任务作出决定：approve 同意或 reject 拒绝，可附意见。",
			objIn(`"taskId":`+uuidT+`,"decision":{"type":"string","enum":["approve","reject"]},"comment":{"type":"string","maxLength":2000},`+
				`"fieldValues":{"type":"object","description":"同意时填写的字段（步骤的 editableFields）"},`+idemProp, "taskId", "decision"),
			statusOut, e.capDecide(app), ex("同意", `{"taskId":"`+exTask+`","decision":"approve","comment":"同意"}`)),
		e.spec(app, "approval.return_to", mut, ext, "退回", "审批人把审批退回到之前已完成的步骤（step 为步骤名）或发起人（step 为 initiator），被退回的步骤重新审批。只有审批定义允许退回（onReject.to: any_previous）时可用。",
			objIn(`"taskId":`+uuidT+`,"step":{"type":"string","maxLength":200},"comment":{"type":"string","maxLength":2000},`+idemProp, "taskId", "step"),
			statusOut, e.capReturnTo(app), ex("退回发起人", `{"taskId":"`+exTask+`","step":"initiator","comment":"请补充发票"}`)),
		e.spec(app, "approval.withdraw", mut, core, "撤回审批", "发起人在任何审批人作出决定之前撤回审批。",
			objIn(`"id":`+uuidT+`,`+idemProp, "id"), statusOut, e.capWithdraw(app), ex("撤回", `{"id":"`+exInstance+`"}`)),
		e.spec(app, "approval.transfer", mut, ext, "转交审批", "审批人把自己的待办任务转交给另一个用户（不能转给发起人）。",
			objIn(`"taskId":`+uuidT+`,"to":`+uuidT+`,"comment":{"type":"string","maxLength":2000},`+idemProp, "taskId", "to"),
			statusOut, e.capTransfer(app), ex("转交", `{"taskId":"`+exTask+`","to":"`+exUser+`"}`)),
		e.spec(app, "approval.add_signer", mut, ext, "加签", "当前步骤的审批人在当前步骤之后插入一个临时审批步骤（不能加签发起人）；mode 为 all（全部同意，默认）或 any（任一人同意）。",
			objIn(`"taskId":`+uuidT+`,"assignees":{"type":"array","minItems":1,"maxItems":20,"items":`+uuidT+`},"mode":{"type":"string","enum":["all","any"],"default":"all"},"comment":{"type":"string","maxLength":2000},`+idemProp, "taskId", "assignees"),
			statusOut, e.capAddSigner(app), ex("加签", `{"taskId":"`+exTask+`","assignees":["`+exUser+`"]}`)),
		e.spec(app, "approval.reassign", mut, ext, "指定审批人", "应用负责人或业务管理员为因审批人为空而挂起的实例指定审批人（不能指定发起人）。",
			objIn(`"id":`+uuidT+`,"assignees":{"type":"array","minItems":1,"maxItems":50,"items":`+uuidT+`},`+idemProp, "id", "assignees"),
			statusOut, e.capReassign(app), ex("指定审批人", `{"id":"`+exInstance+`","assignees":["`+exUser+`"]}`)),
		e.spec(app, "job.get", q, core, "任务详情", "查看本人提交的应用后台任务（导入、导出、批量操作）的状态、进度与结果；应用负责人、业务管理员可查看本应用全部任务。",
			objIn(`"id":`+uuidT, "id"), objOut(jobProps, "id", "status"), e.capJobGet(app), ex("查看任务", `{"id":"`+exJob+`"}`)),
		e.spec(app, "job.cancel", mut, core, "取消任务", "取消本人提交的排队中或运行中的应用后台任务；应用负责人、业务管理员可取消本应用全部任务。",
			objIn(`"id":`+uuidT+`,`+idemProp, "id"), statusOut, e.capJobCancel(app), ex("取消任务", `{"id":"`+exJob+`"}`)),
		e.spec(app, "flow.list", q, ext, "流程实例列表", "应用负责人、开发者、业务管理员查看流程实例，可按状态与流程名过滤。",
			objIn(`"status":{"type":"string","enum":["running","waiting","completed","faulted","cancelled"]},"workflow":{"type":"string","maxLength":64},`+limit),
			objOut(`"items":{"type":"array","items":`+flowItem+`}`, "items"), e.capFlowList(app), ex("出错的实例", `{"status":"faulted"}`)),
		e.spec(app, "flow.get", q, ext, "流程实例详情", "应用负责人、开发者、业务管理员查看流程实例的输入、当前位置、等待条件、错误与步骤记录。",
			objIn(`"id":`+uuidT, "id"), objOut(`"instance":`+flowItem+`,"steps":{"type":"array"}`, "instance", "steps"), e.capFlowGet(app),
			ex("查看实例", `{"id":"`+exInstance+`"}`)),
		e.spec(app, "flow.cancel", mut, ext, "取消流程实例", "应用负责人或业务管理员取消运行中或等待中的流程实例。",
			objIn(`"id":`+uuidT+`,`+idemProp, "id"), statusOut, e.capFlowCancel(app), ex("取消实例", `{"id":"`+exInstance+`"}`)),
	}
	specs = append(specs, e.InboundCapabilities(app)...) // 入站接口与日志（inbound_specs.go）
	specs = append(specs, e.slaGetSpec(app))             // 服务时限（sla_specs.go）
	for i := range specs {
		switch specs[i].ID {
		case appKey(app) + ".job.cancel", appKey(app) + ".flow.cancel":
			specs[i].Annotations = contract.Annotations{Destructive: true}
		}
		// 审批决定/退回/撤回/转交/加签/指定审批人只能由人操作：拒绝 AI/自动化通道（审计第十轮：AI 不得代批；
		// Agent 工具集与 CallableCapabilities 也会过滤这些能力）。
		if approvalHumanOnlyCapability(specs[i].ID) {
			specs[i].Authorize = func(_ context.Context, p *contract.Principal, _ json.RawMessage) error {
				if p != nil {
					switch p.Channel {
					case contract.ChannelAgent, contract.ChannelAssistant, contract.ChannelWorkflow:
						return contract.Errorf(contract.CodeForbidden, "AI 或自动化通道不能代替用户处理审批")
					}
				}
				return nil
			}
		}
	}
	return specs
}

// approvalHumanOnlyCapability 报告是否是必须由人发起的审批操作能力（审批人决定/退回/转交/加签/指定审批人、发起人撤回）。
func approvalHumanOnlyCapability(id string) bool {
	for _, suffix := range []string{".approval.decide", ".approval.return_to", ".approval.withdraw",
		".approval.transfer", ".approval.add_signer", ".approval.reassign"} {
		if strings.HasSuffix(id, suffix) {
			return true
		}
	}
	return false
}

const jobProps = `"id":{"type":"string"},"kind":{"type":"string"},"status":{"type":"string"},"attempts":{"type":"integer"},"lastError":{"type":"string"},` +
	`"progress":{},"result":{},"createdAt":{"type":"string"},"finishedAt":{"type":["string","null"]}`

const flowItem = `{"type":"object","properties":{"id":{"type":"string"},"workflow":{"type":"string"},"status":{"type":"string"},"position":{"type":"string"},` +
	`"waitingFor":{},"error":{},"input":{},"startedAt":{"type":"string"},"updatedAt":{"type":"string"}},"required":["id","status"]}`

func (e *Engine) isAppAdmin(ctx context.Context, p *contract.Principal, app string) (bool, error) {
	if p.IsSystem() {
		return true, nil
	}
	if e.d.Directory == nil {
		return false, nil
	}
	return e.d.Directory.IsAppAdmin(ctx, app, p.UserID)
}

func nullUUID(u *uuid.UUID) any {
	if u == nil {
		return nil
	}
	return u.String()
}

func (e *Engine) approvalName(ctx context.Context, app string, r *approvalRow) string {
	if defs, err := e.d.Defs.Version(ctx, app, r.DSLVersion); err == nil {
		if a := e.approvalDef(defs, r); a != nil {
			return a.Name
		}
	}
	return r.ApprovalID
}

func (e *Engine) instanceOut(ctx context.Context, app string, r *approvalRow) map[string]any {
	var fin any
	if r.FinishedAt != nil {
		fin = r.FinishedAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{"id": r.ID.String(), "approval": e.approvalName(ctx, app, r), "title": r.Purpose.Title, "status": r.Status,
		"currentStep": r.CurrentStep, "initiatorId": r.InitiatorID.String(), "objectId": r.ObjectID, "recordId": nullUUID(r.RecordID),
		"createdAt": r.CreatedAt.UTC().Format(time.RFC3339), "finishedAt": fin}
}

func taskOut(t *taskRow, inst map[string]any) map[string]any {
	var decided any
	if t.DecidedAt != nil {
		decided = t.DecidedAt.UTC().Format(time.RFC3339)
	}
	m := map[string]any{"taskId": t.ID.String(), "instanceId": t.InstanceID.String(), "step": t.Step, "status": t.Status,
		"createdAt": t.CreatedAt.UTC().Format(time.RFC3339), "decidedAt": decided, "assigneeId": t.Assignee.String(),
		"substitutedFor": nullUUID(t.SubstitutedFor)}
	if t.Comment != nil {
		m["comment"] = *t.Comment
	}
	kind := t.Kind
	if kind == "" {
		kind = TaskKindApprove
	}
	m["kind"] = kind
	if t.Branch != "" {
		m["branch"] = t.Branch
	}
	m["delegatedFrom"] = nullUUID(t.DelegatedFrom)
	if t.FieldValues != nil {
		m["fieldValues"] = t.FieldValues
	}
	if t.ReadAt != nil {
		m["readAt"] = t.ReadAt.UTC().Format(time.RFC3339)
	}
	if kind == TaskKindCC {
		m["status"] = "pending" // 抄送：pending 未读，read 已读
		if t.ReadAt != nil {
			m["status"] = "read"
		}
	}
	if t.SupersededAt != nil {
		m["superseded"] = true
	}
	if inst != nil {
		for _, k := range []string{"approval", "title", "initiatorId", "objectId", "recordId"} {
			m[k] = inst[k]
		}
	}
	return m
}

func (e *Engine) readApp(ctx context.Context, app string, p *contract.Principal, fn func(ctx context.Context, tx pgx.Tx, n store.AppNames) error) error {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return err
	}
	return store.InTx(ctx, e.d.DB, store.TxOptions{Role: n.RWRole, Session: userSession(p), ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error { return fn(ctx, tx, n) })
}

// listPage 是游标分页的请求参数与结果组装（第 7.2.2 节同一游标格式）。
type listPage struct {
	digest string
	limit  int
	pos    *cursorPos
}

func (e *Engine) newListPage(digest string, limit int, cursor string) (*listPage, error) {
	if limit <= 0 {
		limit = 50
	}
	pg := &listPage{digest: digest, limit: limit}
	if cursor != "" {
		pos, err := decodeListCursor(e.d.Signer, cursor, digest)
		if err != nil {
			return nil, err
		}
		pg.pos = pos
	}
	return pg, nil
}

// args 返回 $4 / $5（游标位置；第一页为 NULL）。
func (pg *listPage) args() (any, any) {
	if pg.pos == nil {
		return nil, nil
	}
	return pg.pos.At, pg.pos.ID
}

// out 组装 {items, hasMore, nextCursor?}：n 为本次查到的行数（最多 limit + 1），last 返回第 limit 行的排序位置。
func (e *Engine) pageOut(pg *listPage, items []map[string]any, n int, last func() (time.Time, uuid.UUID)) map[string]any {
	out := map[string]any{"items": items, "hasMore": n > pg.limit}
	if n > pg.limit && e.d.Signer != nil {
		at, id := last()
		if tok, err := encodeListCursor(e.d.Signer, pg.digest, at, id); err == nil {
			out["nextCursor"] = tok
		}
	}
	return out
}

func (e *Engine) capListTasks(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct {
			Status, Kind, ObjectID, Cursor string
			Delegated                      bool
			Limit                          int
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		query := "task_list_pending"
		switch {
		case in.Delegated:
			query = "task_list_delegated"
		case in.Kind == TaskKindCC:
			query = "task_list_cc"
		case in.Status == "done":
			query = "task_list_done"
		}
		pg, err := e.newListPage(query+"|"+in.ObjectID, in.Limit, in.Cursor)
		if err != nil {
			return nil, err
		}
		items := []map[string]any{}
		var tasks []*taskRow
		err = e.readApp(ctx, app, c.Principal, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			at, id := pg.args()
			rows, err := tx.Query(ctx, sqlq(query, n), c.Principal.UserID, in.ObjectID, pg.limit+1, at, id)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				t, r, err := scanTaskWithInstance(rows)
				if err != nil {
					return err
				}
				tasks = append(tasks, t)
				if len(tasks) <= pg.limit {
					items = append(items, taskOut(t, e.instanceOut(ctx, app, r)))
				}
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
		return e.pageOut(pg, items, len(tasks), func() (time.Time, uuid.UUID) {
			t := tasks[pg.limit-1]
			return t.CreatedAt, t.ID
		}), nil
	}
}

func scanTaskWithInstance(rows pgx.Rows) (*taskRow, *approvalRow, error) {
	var t taskRow
	var r approvalRow
	var purpose, frozen, fv []byte
	if err := rows.Scan(append(t.fields(&fv), &r.ID, &r.ApprovalID, &r.DSLVersion, &r.ObjectID, &r.RecordID, &purpose, &frozen, &r.InitiatorID, &r.Status,
		&r.CurrentStep, &r.CreatedAt, &r.FinishedAt, &r.ExecutedAt)...); err != nil {
		return nil, nil, err
	}
	_ = json.Unmarshal(purpose, &r.Purpose)
	if len(fv) > 0 {
		_ = json.Unmarshal(fv, &t.FieldValues)
	}
	return &t, &r, nil
}

func (e *Engine) capListInstances(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct {
			Role, Status, ObjectID, Cursor string
			RecordID                       *uuid.UUID
			Limit                          int
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if in.RecordID != nil && in.ObjectID == "" {
			return nil, contract.Errorf(contract.CodeInvalidInput, "按记录过滤时必须同时给出 objectId")
		}
		query := "approval_list_initiated"
		switch in.Role {
		case "involved":
			query = "approval_list_involved"
		case "all":
			ok, err := e.isAppAdmin(ctx, c.Principal, app)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, contract.Errorf(contract.CodeForbidden, "查看全部审批实例需要应用负责人或业务管理员")
			}
			query = "approval_list_all"
		}
		rec := ""
		if in.RecordID != nil {
			rec = in.RecordID.String()
		}
		pg, err := e.newListPage(query+"|"+in.Status+"|"+in.ObjectID+"|"+rec, in.Limit, in.Cursor)
		if err != nil {
			return nil, err
		}
		items := []map[string]any{}
		var rs []*approvalRow
		err = e.readApp(ctx, app, c.Principal, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			at, id := pg.args()
			rows, err := tx.Query(ctx, sqlq(query, n), c.Principal.UserID, in.Status, pg.limit+1, at, id, in.ObjectID, in.RecordID)
			if err != nil {
				return err
			}
			for rows.Next() {
				r, err := scanApproval(rows)
				if err != nil {
					rows.Close()
					return err
				}
				rs = append(rs, r)
			}
			rows.Close()
			for i, r := range rs {
				if i < pg.limit {
					items = append(items, e.instanceOut(ctx, app, r))
				}
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
		return e.pageOut(pg, items, len(rs), func() (time.Time, uuid.UUID) {
			r := rs[pg.limit-1]
			return r.CreatedAt, r.ID
		}), nil
	}
}

func (e *Engine) capGet(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct{ ID uuid.UUID }
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		admin, err := e.isAppAdmin(ctx, c.Principal, app)
		if err != nil {
			return nil, err
		}
		var row *approvalRow
		var tasks []*taskRow
		err = e.readApp(ctx, app, c.Principal, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			var err error
			row, err = scanApproval(tx.QueryRow(ctx, sqlq("approval_get", n), in.ID))
			if errors.Is(err, pgx.ErrNoRows) {
				return contract.Errorf(contract.CodeNotFound, "审批实例不存在")
			}
			if err != nil {
				return err
			}
			rows, err := tx.Query(ctx, sqlq("task_list", n), in.ID)
			if err != nil {
				return err
			}
			list, err := scanTasks(rows)
			for i := range list {
				tasks = append(tasks, &list[i])
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		view := RecordView("")
		switch {
		case admin:
			view = ViewAdmin
		case row.InitiatorID == c.Principal.UserID:
			view = ViewSelf
		}
		ccUnread := false
		for _, t := range tasks {
			if t.Kind == TaskKindCC && t.Assignee == c.Principal.UserID {
				ccUnread = ccUnread || t.ReadAt == nil
				if view == "" || view == ViewTitle {
					view = ViewSelf // 抄送人按自身读权限查看记录
				}
				continue
			}
			if t.DelegatedFrom != nil && *t.DelegatedFrom == c.Principal.UserID && view == "" {
				view = ViewTitle // 委托人查看进度
			}
			if t.Assignee == c.Principal.UserID {
				if t.Status == TaskPending && row.Status == ApprovalRunning {
					if view != ViewAdmin {
						view = ViewAssignee
					}
				} else if view == "" {
					view = ViewTitle
				}
			}
		}
		if view == "" {
			return nil, contract.Errorf(contract.CodeNotFound, "审批实例不存在")
		}
		out := []map[string]any{}
		for _, t := range tasks {
			out = append(out, taskOut(t, nil))
		}
		var rec any
		if e.d.Records != nil && row.RecordID != nil && row.ObjectID != nil {
			m, err := e.d.Records.ApprovalRecord(ctx, c.Principal, app, *row.ObjectID, *row.RecordID, view)
			if err != nil && contract.AsError(err).Code != contract.CodeNotFound && contract.AsError(err).Code != contract.CodeForbidden {
				return nil, err
			}
			if m != nil {
				rec = m
			}
		}
		if ccUnread {
			if err := appTxAs(ctx, e.d.DB, app, c.Principal, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
				if _, err := tx.Exec(ctx, sqlq("task_cc_read", n), row.ID, c.Principal.UserID, e.d.Now()); err != nil {
					return err
				}
				return e.syncTodos(ctx, tx, n, row.ID)
			}); err != nil {
				return nil, err
			}
		}
		var steps []map[string]any
		result := map[string]any{"instance": e.instanceOut(ctx, app, row), "tasks": out, "record": rec}
		if def, err := e.approvalDefsFor(ctx, app, row); err == nil {
			steps = approvalSteps(def, row, tasks)
			targets, schema, err := e.myTaskExtras(ctx, app, c.Principal, def, row, tasks)
			if err != nil {
				return nil, err
			}
			result["returnTargets"] = targets
			if schema != nil {
				result["fieldSchema"] = schema
			}
		} else {
			steps = []map[string]any{}
		}
		result["steps"] = steps
		rs := []map[string]any{}
		for _, r := range row.Purpose.Returns {
			m := map[string]any{"at": r.At.UTC().Format(time.RFC3339), "by": r.By, "fromStep": r.FromStep, "toStep": r.ToStep}
			if r.Comment != "" {
				m["comment"] = r.Comment
			}
			rs = append(rs, m)
		}
		result["returns"] = rs
		return result, nil
	}
}

func (e *Engine) instanceStatus(ctx context.Context, app string, p *contract.Principal, id uuid.UUID, byTask bool) (any, error) {
	var st string
	err := e.readApp(ctx, app, p, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		q := "approval_status"
		if byTask {
			q = "approval_status_by_task"
		}
		return tx.QueryRow(ctx, sqlq(q, n), id).Scan(&st)
	})
	return map[string]any{"status": st}, err
}

func (e *Engine) capDecide(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct {
			TaskID      uuid.UUID `json:"taskId"`
			Decision    string
			Comment     string
			FieldValues map[string]any `json:"fieldValues"`
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if err := e.DecideWith(ctx, c.Principal, app, DecideInput{TaskID: in.TaskID, Approve: in.Decision == "approve", Comment: in.Comment,
			FieldValues: in.FieldValues}); err != nil {
			return nil, err
		}
		return e.instanceStatus(ctx, app, c.Principal, in.TaskID, true)
	}
}

func (e *Engine) capWithdraw(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct{ ID uuid.UUID }
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if err := e.Withdraw(ctx, c.Principal, app, in.ID); err != nil {
			return nil, err
		}
		return map[string]any{"status": ApprovalWithdrawn}, nil
	}
}

func (e *Engine) capTransfer(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct {
			TaskID  uuid.UUID `json:"taskId"`
			To      uuid.UUID
			Comment string
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if err := e.Transfer(ctx, c.Principal, app, in.TaskID, in.To, in.Comment); err != nil {
			return nil, err
		}
		return e.instanceStatus(ctx, app, c.Principal, in.TaskID, true)
	}
}

func (e *Engine) capReassign(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct {
			ID        uuid.UUID
			Assignees []uuid.UUID
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if err := e.Reassign(ctx, c.Principal, app, in.ID, in.Assignees); err != nil {
			return nil, err
		}
		return e.instanceStatus(ctx, app, c.Principal, in.ID, false)
	}
}

// ownJob 读取任务并检查所有权：app_key = 该应用，且 created_by = 当前用户或应用 admin（第 11.1 节）。
func (e *Engine) ownJob(ctx context.Context, app string, p *contract.Principal, id uuid.UUID) (*queue.Job, error) {
	j, err := e.q.Get(ctx, id)
	if errors.Is(err, queue.ErrNotFound) || (err == nil && j.Ref() != app) {
		return nil, contract.Errorf(contract.CodeNotFound, "任务不存在")
	}
	if err != nil {
		return nil, err
	}
	if j.CreatedBy != p.UserID {
		ok, err := e.isAppAdmin(ctx, p, app)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, contract.Errorf(contract.CodeNotFound, "任务不存在")
		}
	}
	return j, nil
}

func jobOut(j *queue.Job) map[string]any {
	var fin any
	if j.FinishedAt != nil {
		fin = j.FinishedAt.UTC().Format(time.RFC3339)
	}
	raw := func(b json.RawMessage) any {
		if len(b) == 0 {
			return nil
		}
		return b
	}
	return map[string]any{"id": j.ID.String(), "kind": j.Kind, "status": j.Status, "attempts": j.Attempts, "lastError": j.LastError,
		"progress": raw(j.Progress), "result": raw(j.Result), "createdAt": j.CreatedAt.UTC().Format(time.RFC3339), "finishedAt": fin}
}

func (e *Engine) capJobGet(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct{ ID uuid.UUID }
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		j, err := e.ownJob(ctx, app, c.Principal, in.ID)
		if err != nil {
			return nil, err
		}
		return jobOut(j), nil
	}
}

func (e *Engine) capJobCancel(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct{ ID uuid.UUID }
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if _, err := e.ownJob(ctx, app, c.Principal, in.ID); err != nil {
			return nil, err
		}
		if _, err := e.q.Cancel(ctx, in.ID); err != nil {
			return nil, err
		}
		j, err := e.q.Get(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": j.Status}, nil
	}
}

// DeveloperDirectory 是 Directory 的可选扩展：IsAppDeveloper 报告用户是否为应用开发者（rol_developer，第 8.3.1 节）。
// 实现了它时，应用开发者可以查看流程实例（flow.list / get）。
type DeveloperDirectory interface {
	IsAppDeveloper(ctx context.Context, app string, userID uuid.UUID) (bool, error)
}

// requireFlowViewer 要求能查看流程实例：负责人、业务管理员或开发者（第 8.3.1 节）。
func (e *Engine) requireFlowViewer(ctx context.Context, p *contract.Principal, app string) error {
	ok, err := e.isAppAdmin(ctx, p, app)
	if err != nil || ok {
		return err
	}
	if dd, is := e.d.Directory.(DeveloperDirectory); is && p != nil {
		dev, err := dd.IsAppDeveloper(ctx, app, p.UserID)
		if err != nil {
			return err
		}
		if dev {
			return nil
		}
	}
	return contract.Errorf(contract.CodeForbidden, "查看流程需要应用负责人、开发者或业务管理员")
}

func (e *Engine) requireAdminCap(ctx context.Context, p *contract.Principal, app string) error {
	ok, err := e.isAppAdmin(ctx, p, app)
	if err != nil {
		return err
	}
	if !ok {
		return contract.Errorf(contract.CodeForbidden, "需要应用负责人或业务管理员")
	}
	return nil
}

func (e *Engine) flowOut(ctx context.Context, app string, r *instanceRow) map[string]any {
	name := r.WorkflowID
	if defs, err := e.d.Defs.Version(ctx, app, r.DSLVersion); err == nil {
		if wf := defs.Workflows[r.WorkflowID]; wf != nil {
			name = wf.Name
		}
	}
	raw := func(b json.RawMessage) any {
		if len(b) == 0 {
			return nil
		}
		return b
	}
	return map[string]any{"id": r.ID.String(), "workflow": name, "status": r.Status, "position": r.Position, "waitingFor": r.WaitingFor,
		"error": raw(r.Error), "input": raw(r.Input), "startedAt": r.StartedAt.UTC().Format(time.RFC3339), "updatedAt": r.UpdatedAt.UTC().Format(time.RFC3339)}
}

func (e *Engine) capFlowList(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		if err := e.requireFlowViewer(ctx, c.Principal, app); err != nil {
			return nil, err
		}
		var in struct {
			Status, Workflow string
			Limit            int
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if in.Limit <= 0 {
			in.Limit = 50
		}
		wfID := ""
		if in.Workflow != "" {
			defs, err := e.d.Defs.Current(ctx, app)
			if err == nil {
				if wf := defs.WorkflowByName(in.Workflow); wf != nil {
					wfID = wf.ID
				}
			}
			if wfID == "" {
				return map[string]any{"items": []any{}}, nil
			}
		}
		items := []map[string]any{}
		err := e.readApp(ctx, app, c.Principal, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			rows, err := tx.Query(ctx, sqlq("instance_list", n), in.Status, wfID, in.Limit)
			if err != nil {
				return err
			}
			var rs []*instanceRow
			for rows.Next() {
				r, err := scanInstance(rows)
				if err != nil {
					rows.Close()
					return err
				}
				rs = append(rs, r)
			}
			rows.Close()
			for _, r := range rs {
				items = append(items, e.flowOut(ctx, app, r))
			}
			return rows.Err()
		})
		return map[string]any{"items": items}, err
	}
}

func (e *Engine) capFlowGet(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		if err := e.requireFlowViewer(ctx, c.Principal, app); err != nil {
			return nil, err
		}
		var in struct{ ID uuid.UUID }
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		var out map[string]any
		steps := []map[string]any{}
		err := e.readApp(ctx, app, c.Principal, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			r, err := getInstance(ctx, tx, n, in.ID)
			if err != nil {
				return err
			}
			if r == nil {
				return contract.Errorf(contract.CodeNotFound, "流程实例不存在")
			}
			out = e.flowOut(ctx, app, r)
			rows, err := tx.Query(ctx, sqlq("step_list", n), in.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var seq int
				var pos, st string
				var started time.Time
				var fin *time.Time
				var ferr []byte
				if err := rows.Scan(&seq, &pos, &st, &started, &fin, &ferr); err != nil {
					return err
				}
				s := map[string]any{"seq": seq, "position": pos, "status": st, "startedAt": started.UTC().Format(time.RFC3339)}
				if len(ferr) > 0 {
					s["error"] = json.RawMessage(ferr)
				}
				steps = append(steps, s)
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"instance": out, "steps": steps}, nil
	}
}

// CancelFlow 取消运行中或等待中的流程实例；排队中的推进任务按序号校验后成为空操作。
func (e *Engine) CancelFlow(ctx context.Context, p *contract.Principal, app string, id uuid.UUID) (string, error) {
	var st string
	err := appTxAs(ctx, e.d.DB, app, p, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		r, err := lockInstance(ctx, tx, n, id)
		if err != nil {
			return err
		}
		if r == nil {
			return contract.Errorf(contract.CodeNotFound, "流程实例不存在")
		}
		st = r.Status
		if r.Status != FlowRunning && r.Status != FlowWaiting {
			return nil
		}
		st = FlowCancelled
		return e.cancelInstance(ctx, tx, n, app, r, true)
	})
	return st, err
}

// cancelInstance 取消实例：级联取消它正在等待的子流程（run: workflow）；notifyParent 时推进等待它的父实例，
// 父实例的 run: workflow 任务因此得到错误（可被 try 捕获）。
func (e *Engine) cancelInstance(ctx context.Context, tx pgx.Tx, n store.AppNames, app string, r *instanceRow, notifyParent bool) error {
	if _, err := tx.Exec(ctx, sqlq("instance_cancel", n), r.ID); err != nil {
		return err
	}
	if s, ok := r.WaitingFor["subflow"].(string); ok && r.Status == FlowWaiting {
		if cid, err := uuid.Parse(s); err == nil {
			child, err := lockInstance(ctx, tx, n, cid)
			if err != nil {
				return err
			}
			if child != nil && (child.Status == FlowRunning || child.Status == FlowWaiting) {
				if err := e.cancelInstance(ctx, tx, n, app, child, false); err != nil {
					return err
				}
			}
		}
	}
	if !notifyParent {
		return nil
	}
	return notifyParentOf(ctx, tx, n, app, r.State)
}

// notifyParentOf 推进等待该实例（run: workflow）的父实例；rawState 为子实例的 flow_instance.state。
func notifyParentOf(ctx context.Context, tx pgx.Tx, n store.AppNames, app string, rawState []byte) error {
	var st struct {
		Parent *uuid.UUID `json:"parent"`
	}
	_ = json.Unmarshal(rawState, &st)
	if st.Parent == nil {
		return nil
	}
	seq, err := nextSeq(ctx, tx, n, *st.Parent)
	if err != nil {
		return err
	}
	return enqueueStep(ctx, tx, app, *st.Parent, seq, nil, "", time.Time{})
}

func (e *Engine) capFlowCancel(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		if err := e.requireAdminCap(ctx, c.Principal, app); err != nil {
			return nil, err
		}
		var in struct{ ID uuid.UUID }
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		st, err := e.CancelFlow(ctx, c.Principal, app, in.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": st}, nil
	}
}

func (e *Engine) capReturnTo(app string) capHandler {
	return func(ctx context.Context, c *contract.Call) (any, error) {
		var in struct {
			TaskID  uuid.UUID `json:"taskId"`
			Step    string
			Comment string
		}
		if err := decodeArgs(c, &in); err != nil {
			return nil, err
		}
		if err := e.ReturnTo(ctx, c.Principal, app, in.TaskID, in.Step, in.Comment); err != nil {
			return nil, err
		}
		return e.instanceStatus(ctx, app, c.Principal, in.TaskID, true)
	}
}

// ApproverFieldSchemas 提供审批人可填写字段的 JSON Schema（data 实现，可选）：Deps.Records 实现它时 approval.get 返回 fieldSchema。
type ApproverFieldSchemas interface {
	ApproverFieldSchema(ctx context.Context, app, objectID string, fields, required []string) (map[string]any, error)
}

// myTaskExtras 返回当前用户在当前步骤的待办可退回的目标与可填写字段的 schema（approval.get）。
func (e *Engine) myTaskExtras(ctx context.Context, app string, p *contract.Principal, def *ApprovalDef, row *approvalRow, tasks []*taskRow) ([]map[string]any, map[string]any, error) {
	targets := []map[string]any{}
	if row.Status != ApprovalRunning || row.CurrentStep == nil {
		return targets, nil, nil
	}
	mine := false
	for _, t := range tasks {
		if t.Assignee == p.UserID && t.Status == TaskPending && t.Kind != TaskKindCC && t.Step == *row.CurrentStep {
			mine = true
		}
	}
	if !mine {
		return targets, nil, nil
	}
	steps := effectiveSteps(def, row)
	idx := stepIndex(steps, *row.CurrentStep)
	if def.AllowReturn {
		targets = append(targets, map[string]any{"step": "initiator", "title": "发起人"})
		done := map[string]bool{}
		for _, t := range tasks {
			if t.Kind != TaskKindCC && t.SupersededAt == nil && t.Status == TaskApproved {
				done[t.Step] = true
			}
		}
		for i := 0; i < idx; i++ {
			if done[steps[i].Name] {
				targets = append(targets, map[string]any{"step": steps[i].Name, "title": steps[i].Title})
			}
		}
	}
	var schema map[string]any
	if idx >= 0 && len(steps[idx].EditableFields) > 0 && row.ObjectID != nil {
		if fs, ok := e.d.Records.(ApproverFieldSchemas); ok {
			var err error
			if schema, err = fs.ApproverFieldSchema(ctx, app, *row.ObjectID, steps[idx].EditableFields, steps[idx].ApproverRequired); err != nil {
				return nil, nil, err
			}
		}
	}
	return targets, schema, nil
}
