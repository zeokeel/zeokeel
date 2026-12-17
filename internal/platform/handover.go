package platform

import (
	"context"
	_ "embed"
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

// 离职交接（第 9.7 节，ADR-076）：把一个人在各应用中负责的记录、待办审批与收到的分享转给接收人。
// platform.user.handover 写入 platform.handover 并入队后台任务 platform.handover；任务逐应用经 RecordHandover
// （cmd/zeokeel 以 data 与 workflow 实现，platform → data / workflow 注入边，第 3.3 节）执行，进度与结果写 report。

// JobKindHandover 是离职交接任务的处理器名（queue = maintenance）。
const JobKindHandover = "platform.handover"

// HandoverBatch 是负责人转移的每批条数（每批一个事务）。
const HandoverBatch = 500

// 交接状态（platform.handover.status 与报告中每个应用的状态）。
const (
	HandoverQueued    = "queued"
	HandoverRunning   = "running"
	HandoverSucceeded = "succeeded"
	HandoverFailed    = "failed"
)

// handoverTaskReason 是交接转交待办的审批意见；delegateTaskReason 是委托转交的意见。
const (
	handoverTaskReason = "离职交接"
	delegateTaskReason = "审批委托"
)

// HandoverCounts 是一个应用中待交接的数量（预览与报告的 total）。
type HandoverCounts struct {
	Records int `json:"records"`
	Tasks   int `json:"tasks"`
	Shares  int `json:"shares"`
}

// RecordHandover 执行一个应用内的交接（cmd/zeokeel 注入）。所有方法都必须可重复执行（重试时幂等）。
type RecordHandover interface {
	// Counts 统计 from 负责的记录、待办审批与收到的分享。
	Counts(ctx context.Context, app string, from uuid.UUID) (HandoverCounts, error)
	// TransferOwnership 以系统身份把最多 batch 条 owner_id = from 的记录改为 to（一个事务，逐条写历史 assign 与事件）；
	// done 表示已没有剩余。
	TransferOwnership(ctx context.Context, app string, from, to uuid.UUID, batch int) (moved int, done bool, err error)
	// TransferTasks 把 from 的待办审批转交给 to（审批意见 reason）；不能转交的（如 to 是发起人）列入 skipped。
	TransferTasks(ctx context.Context, app string, from, to uuid.UUID, reason string) (moved int, skipped []string, err error)
	// TransferShares 把分享给 from 的记录改为分享给 to。
	TransferShares(ctx context.Context, app string, from, to uuid.UUID) (int, error)
	// TransferRoleBindings 把 from 的直接角色绑定复制给 to（from 的绑定保留）。
	TransferRoleBindings(ctx context.Context, app string, from, to uuid.UUID) (int, error)
	// StaticAssigneeRefs 列出 DSL 中写死 user 的审批人与 from 的角色绑定等需要管理员修正的引用（可读文案）。
	StaticAssigneeRefs(ctx context.Context, app string, user uuid.UUID) ([]string, error)
}

// HandoverScope 是交接范围（platform.handover.scope）。
type HandoverScope struct {
	Owner        bool     `json:"owner"`
	Tasks        bool     `json:"tasks"`
	Shares       bool     `json:"shares"`
	RoleBindings bool     `json:"roleBindings"`
	Apps         []string `json:"apps,omitempty"` // 为空表示全部应用
}

// HandoverMoved 是负责人转移的进度。
type HandoverMoved struct {
	Moved int `json:"moved"`
	Total int `json:"total"`
}

// HandoverAppReport 是一个应用的交接结果。
type HandoverAppReport struct {
	App          string        `json:"app"`
	Title        string        `json:"title"`
	Status       string        `json:"status"`
	Records      HandoverMoved `json:"records"`
	Tasks        int           `json:"tasks"`
	Shares       int           `json:"shares"`
	RoleBindings int           `json:"roleBindings"`
	SkippedTasks []string      `json:"skippedTasks,omitempty"`
	StaticRefs   []string      `json:"staticRefs"`
	Error        string        `json:"error,omitempty"`
}

// HandoverReport 是 platform.handover.report。
type HandoverReport struct {
	Apps []HandoverAppReport `json:"apps"`
}

type handoverOut struct {
	ID         uuid.UUID       `json:"id"`
	FromUser   uuid.UUID       `json:"fromUser"`
	ToUser     uuid.UUID       `json:"toUser"`
	Scope      HandoverScope   `json:"scope"`
	Status     string          `json:"status"`
	JobID      *uuid.UUID      `json:"jobId"`
	Report     *HandoverReport `json:"report"`
	CreatedBy  uuid.UUID       `json:"createdBy"`
	CreatedAt  time.Time       `json:"createdAt"`
	FinishedAt *time.Time      `json:"finishedAt"`
}

const handoverScopeSchema = `{"type":"object","properties":{"owner":{"type":"boolean","default":true,"description":"转移记录负责人"},` +
	`"tasks":{"type":"boolean","default":true,"description":"转交待办审批"},"shares":{"type":"boolean","default":true,"description":"转移收到的记录分享"},` +
	`"roleBindings":{"type":"boolean","default":false,"description":"把应用角色复制给接收人"}},"additionalProperties":false}`

const handoverAppsSchema = `{"type":"array","items":{"type":"string","maxLength":24},"maxItems":100,"description":"只交接这些应用；省略为全部应用"}`

const handoverReportSchema = `{"type":["object","null"],"properties":{"apps":{"type":"array","items":{"type":"object","properties":{` +
	`"app":{"type":"string"},"title":{"type":"string"},"status":{"type":"string"},"records":{"type":"object","properties":{"moved":{"type":"integer"},"total":{"type":"integer"}}},` +
	`"tasks":{"type":"integer"},"shares":{"type":"integer"},"roleBindings":{"type":"integer"},"skippedTasks":{"type":"array","items":{"type":"string"}},` +
	`"staticRefs":{"type":"array","items":{"type":"string"}},"error":{"type":"string"}}}}}}`

const handoverStatusEnum = `{"type":"string","enum":["queued","running","succeeded","failed"]}`

var handoverOutSchema = outSchema(`"id":{"type":"string","format":"uuid"},"fromUser":{"type":"string","format":"uuid"},"toUser":{"type":"string","format":"uuid"},`+
	`"scope":{"type":"object"},"status":`+handoverStatusEnum+`,"jobId":{"type":["string","null"],"format":"uuid"},"report":`+handoverReportSchema+`,`+
	`"createdBy":{"type":"string","format":"uuid"},"createdAt":`+dateTime+`,"finishedAt":`+nullDateStr, "id", "fromUser", "toUser", "status", "createdAt")

func (s *Service) handoverSpecs() []contract.CapabilitySpec {
	uid := uuidType
	start := mutationSpec("platform.user.handover", "离职交接",
		"把一个人在各应用中负责的记录、待办审批与收到的记录分享转给接收人（后台任务，每批 500 条，可在交接详情查看进度与报告）。"+
			"可选把其应用角色复制给接收人；流程中写死此人为审批人的规则不会自动修改，会在报告中列出。",
		contract.RiskHigh, false,
		prop("userId", uid)+","+prop("toUserId", uid)+","+prop("scope", handoverScopeSchema)+","+prop("apps", handoverAppsSchema),
		outSchema(`"id":{"type":"string","format":"uuid"},"jobId":{"type":"string","format":"uuid"}`, "id", "jobId"),
		[]string{"userId", "toUserId"}, s.handoverStart,
		ex("把赵六的工作交给张三", `{"userId":"`+exUserZhao+`","toUserId":"`+exUserZhang+`"}`, ""))
	start.Kind = contract.KindJob
	preview := querySpec("platform.handover.preview", "交接预览",
		"列出交接前各应用中此人负责的记录数、待办审批数、收到的分享数，以及流程中写死此人的规则；不做任何修改。",
		prop("userId", uid)+","+prop("apps", handoverAppsSchema),
		outSchema(`"apps":{"type":"array","items":{"type":"object","properties":{"app":{"type":"string"},"title":{"type":"string"},`+
			`"records":{"type":"integer"},"tasks":{"type":"integer"},"shares":{"type":"integer"},"staticRefs":{"type":"array","items":{"type":"string"}}}}}`, "apps"),
		s.handoverPreview, ex("预览赵六的交接", `{"userId":"`+exUserZhao+`"}`, ""))
	preview.Input = json.RawMessage(objSchema(prop("userId", uid)+","+prop("apps", handoverAppsSchema), "userId"))
	get := querySpec("platform.handover.get", "交接详情", "读取一次离职交接的状态、进度与逐应用的报告。",
		prop("id", uid), handoverOutSchema, s.handoverGet, ex("查看交接进度", `{"id":"`+exHandover+`"}`, ""))
	get.Input = json.RawMessage(objSchema(prop("id", uid), "id"))
	list := querySpec("platform.handover.list", "交接记录", "列出离职交接记录，新的在前；可按交出人过滤。",
		prop("userId", uid)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":200,"default":50}`),
		outSchema(`"items":{"type":"array","items":`+handoverOutSchema+`}`, "items"), s.handoverList, ex("全部交接记录", `{}`, ""))
	return []contract.CapabilitySpec{start, preview, get, list}
}

func (s *Service) requireHandover() error {
	if s.d.Handover == nil {
		return contract.Errorf(contract.CodeUnavailable, "交接服务未启用")
	}
	return nil
}

// handoverApps 返回参与交接的应用（active；apps 非空时只取其中的），按 key 排序。
func handoverApps(ctx context.Context, tx pgx.Tx, only []string) ([][2]string, error) {
	rows, err := tx.Query(ctx, handoverQ("handover_apps"), only)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]string, error) {
		var a [2]string
		err := r.Scan(&a[0], &a[1])
		return a, err
	})
}

func userExists(ctx context.Context, tx pgx.Tx, id uuid.UUID, activeOnly bool) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, handoverQ("handover_user_ok"), id, activeOnly, contract.SystemUserID).Scan(&ok)
	return ok, err
}

func (s *Service) handoverPreview(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID uuid.UUID `json:"userId"`
		Apps   []string  `json:"apps"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.requireHandover(); err != nil {
		return nil, err
	}
	var apps [][2]string
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		ok, err := userExists(ctx, tx, in.UserID, false)
		if err != nil {
			return err
		}
		if !ok {
			return validation("userId", reasonNotFound, "用户不存在")
		}
		apps, err = handoverApps(ctx, tx, in.Apps)
		return err
	})
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for _, a := range apps {
		n, err := s.d.Handover.Counts(ctx, a[0], in.UserID)
		if err != nil {
			return nil, fmt.Errorf("统计应用 %s: %w", a[0], err)
		}
		refs, err := s.d.Handover.StaticAssigneeRefs(ctx, a[0], in.UserID)
		if err != nil {
			return nil, fmt.Errorf("检查应用 %s 的流程: %w", a[0], err)
		}
		if refs == nil {
			refs = []string{}
		}
		items = append(items, map[string]any{"app": a[0], "title": a[1], "records": n.Records, "tasks": n.Tasks, "shares": n.Shares, "staticRefs": refs})
	}
	return result(map[string]any{"apps": items}), nil
}

func (s *Service) handoverStart(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID   uuid.UUID      `json:"userId"`
		ToUserID uuid.UUID      `json:"toUserId"`
		Scope    *HandoverScope `json:"scope"`
		Apps     []string       `json:"apps"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if err := s.requireHandover(); err != nil {
		return nil, err
	}
	scope := HandoverScope{Owner: true, Tasks: true, Shares: true}
	if in.Scope != nil {
		// 省略的键取默认值：重新按默认值解码一次
		var raw struct {
			Scope json.RawMessage `json:"scope"`
		}
		_ = json.Unmarshal(c.Args, &raw)
		if err := json.Unmarshal(raw.Scope, &scope); err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "scope 格式错误")
		}
	}
	scope.Apps = in.Apps
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		id, jobID, err := s.createHandover(ctx, tx, in.UserID, in.ToUserID, scope, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": id, "jobId": jobID}}, nil
	})
}

// createHandover 校验并写入交接、入队任务（调用方的平台事务）。
func (s *Service) createHandover(ctx context.Context, tx pgx.Tx, from, to uuid.UUID, scope HandoverScope, by uuid.UUID) (uuid.UUID, uuid.UUID, error) {
	if from == to {
		return uuid.Nil, uuid.Nil, validation("toUserId", reasonInvalid, "接收人不能是本人")
	}
	if !scope.Owner && !scope.Tasks && !scope.Shares && !scope.RoleBindings {
		return uuid.Nil, uuid.Nil, validation("scope", reasonInvalid, "请至少选择一项交接内容")
	}
	if ok, err := userExists(ctx, tx, from, false); err != nil {
		return uuid.Nil, uuid.Nil, err
	} else if !ok {
		return uuid.Nil, uuid.Nil, validation("userId", reasonNotFound, "用户不存在")
	}
	if ok, err := userExists(ctx, tx, to, true); err != nil {
		return uuid.Nil, uuid.Nil, err
	} else if !ok {
		return uuid.Nil, uuid.Nil, validation("toUserId", reasonNotFound, "接收人不存在或已停用")
	}
	var running uuid.UUID
	err := tx.QueryRow(ctx, handoverQ("handover_running"), from).Scan(&running)
	if err == nil {
		e := contract.Errorf(contract.CodeConflict, "此人有一个交接正在进行，请等它完成后再发起")
		e.Details = map[string]any{"handoverId": running.String()}
		return uuid.Nil, uuid.Nil, e
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, uuid.Nil, err
	}
	id, jobID, now := s.d.NewID(), s.d.NewID(), s.d.Now()
	sc, _ := json.Marshal(scope)
	if _, err := tx.Exec(ctx, handoverQ("handover_insert"), id, from, to, sc, jobID, by, now); err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("写入交接: %w", err)
	}
	payload, _ := json.Marshal(map[string]any{"handoverId": id})
	if _, err := tx.Exec(ctx, enqueueJobSQL, jobID, "maintenance", JobKindHandover, nil, payload, 0, now, 3, nil, by); err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("入队交接任务: %w", err)
	}
	if err := store.Notify(ctx, tx, store.ChannelJobs, "maintenance"); err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	return id, jobID, nil
}

//go:embed handover.sql
var handoverSQLText string

var handoverSQL = parseNamedSQL(handoverSQLText)

// handoverQ 返回 handover.sql 中的语句。
func handoverQ(name string) string { return namedQ(handoverSQL, "handover.sql", name) }

func scanHandover(row pgx.Row) (*handoverOut, error) {
	var h handoverOut
	var scope, report []byte
	if err := row.Scan(&h.ID, &h.FromUser, &h.ToUser, &scope, &h.Status, &h.JobID, &report, &h.CreatedBy, &h.CreatedAt, &h.FinishedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(scope, &h.Scope); err != nil {
		return nil, fmt.Errorf("解析交接范围: %w", err)
	}
	if len(report) > 0 {
		h.Report = &HandoverReport{}
		if err := json.Unmarshal(report, h.Report); err != nil {
			return nil, fmt.Errorf("解析交接报告: %w", err)
		}
	}
	return &h, nil
}

func (s *Service) handoverGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	var h *handoverOut
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		h, err = scanHandover(tx.QueryRow(ctx, handoverQ("handover_get"), id))
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("交接记录")
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(h), nil
}

func (s *Service) handoverList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		UserID *uuid.UUID `json:"userId"`
		Limit  int        `json:"limit"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.Limit <= 0 {
		in.Limit = 50
	}
	items := []*handoverOut{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, handoverQ("handover_list"), in.UserID, in.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			h, err := scanHandover(rows)
			if err != nil {
				return err
			}
			items = append(items, h)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

// HandleHandoverJob 执行 platform.handover 任务：逐应用转移负责人（每批 HandoverBatch 条一个事务）、待办、分享、
// 角色绑定，每完成一步更新报告并写审计。任一应用失败时交接置为 failed 并返回错误（任务按队列规则重试，重试幂等）。
func (s *Service) HandleHandoverJob(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var p struct {
		HandoverID uuid.UUID `json:"handoverId"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, fmt.Errorf("platform.handover payload 无效: %w", err)
	}
	if err := s.requireHandover(); err != nil {
		return nil, err
	}
	var h *handoverOut
	var apps [][2]string
	err := s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		h, err = scanHandover(tx.QueryRow(ctx, handoverQ("handover_get_for_update"), p.HandoverID))
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("交接记录")
		}
		if err != nil {
			return err
		}
		if apps, err = handoverApps(ctx, tx, h.Scope.Apps); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, handoverQ("handover_start"), h.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	rep := &HandoverReport{Apps: []HandoverAppReport{}}
	prev := map[string]HandoverAppReport{}
	if h.Report != nil {
		for _, a := range h.Report.Apps {
			prev[a.App] = a
		}
	}
	for _, a := range apps {
		rep.Apps = append(rep.Apps, HandoverAppReport{App: a[0], Title: a[1], Status: HandoverQueued, StaticRefs: []string{}})
	}
	var failed []string
	for i := range rep.Apps {
		ar := &rep.Apps[i]
		if pr, ok := prev[ar.App]; ok && pr.Status == HandoverSucceeded {
			rep.Apps[i] = pr // 重试时已完成的应用不再执行
			continue
		}
		if err := s.handoverApp(ctx, h, ar, func() error { return s.saveHandoverReport(ctx, h.ID, rep, "") }); err != nil {
			ar.Status, ar.Error = HandoverFailed, err.Error()
			failed = append(failed, ar.App)
		} else {
			ar.Status = HandoverSucceeded
		}
		if err := s.saveHandoverReport(ctx, h.ID, rep, ""); err != nil {
			return nil, err
		}
		s.handoverAudit(ctx, h, ar)
	}
	final := HandoverSucceeded
	if len(failed) > 0 {
		final = HandoverFailed
	}
	if err := s.saveHandoverReport(ctx, h.ID, rep, final); err != nil {
		return nil, err
	}
	out, _ := json.Marshal(rep)
	if len(failed) > 0 {
		return out, fmt.Errorf("应用 %v 交接失败，详见交接报告", failed)
	}
	return out, nil
}

// handoverApp 执行一个应用的交接；save 在每批之后保存进度。
func (s *Service) handoverApp(ctx context.Context, h *handoverOut, ar *HandoverAppReport, save func() error) error {
	hv, app := s.d.Handover, ar.App
	ar.Status = HandoverRunning
	n, err := hv.Counts(ctx, app, h.FromUser)
	if err != nil {
		return fmt.Errorf("统计: %w", err)
	}
	ar.Records.Total = n.Records
	if err := save(); err != nil {
		return err
	}
	if h.Scope.Owner {
		for {
			moved, done, err := hv.TransferOwnership(ctx, app, h.FromUser, h.ToUser, HandoverBatch)
			if err != nil {
				return fmt.Errorf("转移记录负责人: %w", err)
			}
			ar.Records.Moved += moved
			if ar.Records.Moved > ar.Records.Total {
				ar.Records.Total = ar.Records.Moved
			}
			if err := save(); err != nil {
				return err
			}
			if done || moved == 0 {
				break
			}
		}
	}
	if h.Scope.Tasks {
		moved, skipped, err := hv.TransferTasks(ctx, app, h.FromUser, h.ToUser, handoverTaskReason)
		if err != nil {
			return fmt.Errorf("转交待办审批: %w", err)
		}
		ar.Tasks, ar.SkippedTasks = ar.Tasks+moved, skipped
	}
	if h.Scope.Shares {
		moved, err := hv.TransferShares(ctx, app, h.FromUser, h.ToUser)
		if err != nil {
			return fmt.Errorf("转移记录分享: %w", err)
		}
		ar.Shares += moved
	}
	if h.Scope.RoleBindings {
		moved, err := hv.TransferRoleBindings(ctx, app, h.FromUser, h.ToUser)
		if err != nil {
			return fmt.Errorf("复制应用角色: %w", err)
		}
		ar.RoleBindings += moved
	}
	refs, err := hv.StaticAssigneeRefs(ctx, app, h.FromUser)
	if err != nil {
		return fmt.Errorf("检查流程中的审批人: %w", err)
	}
	if refs != nil {
		ar.StaticRefs = refs
	}
	return nil
}

// sysTx 以 system 用户执行平台事务（后台任务）。
func (s *Service) sysTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	sess := store.Session{UserID: contract.SystemUserID.String(), RequestID: s.d.NewID().String()}
	return store.InTx(ctx, s.d.DB, store.TxOptions{Role: store.RolePlatformRW, Session: sess}, fn)
}

// saveHandoverReport 保存报告；status 非空时同时设置最终状态与完成时间。
func (s *Service) saveHandoverReport(ctx context.Context, id uuid.UUID, rep *HandoverReport, status string) error {
	b, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	return s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if status == "" {
			_, err := tx.Exec(ctx, handoverQ("handover_report"), id, b)
			return err
		}
		_, err := tx.Exec(ctx, handoverQ("handover_finish"), id, b, status, s.d.Now())
		return err
	})
}

// handoverAudit 为一个应用的交接结果写平台审计（操作人为发起交接的人，失败只记日志）。
func (s *Service) handoverAudit(ctx context.Context, h *handoverOut, ar *HandoverAppReport) {
	c := &contract.Call{CapabilityID: "platform.user.handover", RequestID: s.d.NewID().String(),
		Principal: &contract.Principal{UserID: h.CreatedBy, Channel: contract.ChannelWorkflow}}
	args, _ := json.Marshal(map[string]any{"handoverId": h.ID, "userId": h.FromUser, "toUserId": h.ToUser, "app": ar.App, "source": "handover_job"})
	summary := map[string]any{"app": ar.App, "status": ar.Status, "records": ar.Records.Moved, "tasks": ar.Tasks, "shares": ar.Shares, "roleBindings": ar.RoleBindings}
	if ar.Error != "" {
		summary["error"] = ar.Error
	}
	err := s.sysTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return s.writeAudit(ctx, tx, c, auditOK, args, summary, 0)
	})
	if err != nil {
		s.d.Logger.ErrorContext(ctx, "写交接审计失败", "handover", h.ID, "app", ar.App, "err", err)
	}
}

// SyncDeparted 处理组织同步中离职的人员（orgsync.Departures，ADR-076）：handoverTo = manager 且有上级时以上级为
// 接收人创建交接（范围：负责人、待办、分享）；否则给平台管理员发站内通知，提醒发起交接。
func (s *Service) SyncDeparted(ctx context.Context, idpID uuid.UUID, users []DepartedUser, handoverTo string) ([]DepartedUser, error) {
	out := slices.Clone(users)
	var errs []error
	for i := range out {
		u := &out[i]
		err := s.syncWrite(ctx, "platform.user.handover", map[string]any{"userId": u.UserID, "idpId": idpID}, func(ctx context.Context, tx pgx.Tx) (any, error) {
			if handoverTo == HandoverToManager && u.ManagerID != nil {
				ok, err := userExists(ctx, tx, *u.ManagerID, true)
				if err != nil {
					return nil, err
				}
				if ok {
					id, jobID, err := s.createHandover(ctx, tx, u.UserID, *u.ManagerID, HandoverScope{Owner: true, Tasks: true, Shares: true}, contract.SystemUserID)
					var ce *contract.Error
					if errors.As(err, &ce) && ce.Code == contract.CodeConflict {
						return map[string]any{"skipped": "已有进行中的交接"}, nil
					}
					if err != nil {
						return nil, err
					}
					u.HandoverID = &id
					return map[string]any{"handoverId": id, "jobId": jobID}, nil
				}
			}
			body := fmt.Sprintf("组织同步停用了 %s，请在用户管理中为其发起离职交接，转移其负责的记录与待办审批。", u.Username)
			if _, err := tx.Exec(ctx, handoverQ("handover_notify_admins"), "人员离职待交接："+u.Username, body, s.d.Now()); err != nil {
				return nil, err
			}
			return map[string]any{"notified": "platform_admin"}, nil
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", u.Username, err))
		}
	}
	return out, errors.Join(errs...)
}
