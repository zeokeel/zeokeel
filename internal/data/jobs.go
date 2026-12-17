package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 批量操作（第 7.11 节）与导入导出（第 7.12 节）的任务（P1）。能力 handler 在写入事务中校验、预扣额度并入队
// （platform.job，第 11.1.3 节的入队语句；rw 持有 platform.job 的 INSERT），worker 调用 RunJob 执行。

// 任务类型（platform.job.kind）。
const (
	KindBulkUpdate     = "data.bulk_update"
	KindBulkTransition = "data.bulk_transition"
	KindBulkDelete     = "data.bulk_delete"
	KindImport         = "data.import"
	KindExport         = "data.export"
)

// ErrJobCancelled 表示任务在检查点发现已被取消或租约丢失（Job.Progress 返回 false），已停止。
var ErrJobCancelled = errors.New("任务已取消")

const (
	defaultBatch      = 100    // 每个事务处理的记录数（第 7.11 节）
	maxBulkIDs        = 1000   // ids 最多 1000 个
	defaultBulkMax    = 10000  // quota.bulk_max
	defaultExportRows = 100000 // quota.export_rows_per_day
	maxFailures       = 1000   // result 中的失败明细上限（result ≤ 1 MB）
)

// Job 是交给 RunJob 执行的任务（platform.job 的一行）。
type Job struct {
	ID      uuid.UUID
	Kind    string
	Payload json.RawMessage
	// Progress 在每批次后调用（写 platform.job.progress 并续约）；返回 false 表示任务已取消或租约丢失，处理器停止。
	Progress func(ctx context.Context, done, total int64) (bool, error)
}

// jobPayload 是任务的 payload。
type jobPayload struct {
	Object     string           `json:"object"` // 对象稳定 ID
	Capability string           `json:"capability"`
	UserID     uuid.UUID        `json:"user_id"`
	ClientID   string           `json:"client_id"`
	Channel    contract.Channel `json:"channel"`
	IDs        []string         `json:"ids,omitempty"`
	Filter     json.RawMessage  `json:"filter,omitempty"`
	Values     map[string]any   `json:"values,omitempty"`
	Transition string           `json:"transition,omitempty"`
	Input      map[string]any   `json:"input,omitempty"`
	// 导入
	FileID       string            `json:"file_id,omitempty"`
	Format       string            `json:"format,omitempty"`
	Mapping      map[string]string `json:"mapping,omitempty"`
	UpsertKey    string            `json:"upsert_key,omitempty"`
	Mode         string            `json:"mode,omitempty"` // precheck | execute
	NoAutomation bool              `json:"no_automation,omitempty"`
	// 导出
	Sort     []query.SortItem `json:"sort,omitempty"`
	Fields   []string         `json:"fields,omitempty"`
	QuotaDay string           `json:"quota_day,omitempty"`
	RawIDs   bool             `json:"raw_ids,omitempty"` // 人员、部门、关联输出 ID（第 7.12.2 节）
	Reserved int64            `json:"reserved,omitempty"`
}

// jobOut 是任务型能力的输出：任务 ID 与匹配的记录数。
type jobOut struct {
	JobID   string `json:"jobId"`
	Matched int64  `json:"matched"`
}

func jobOutputSchema() json.RawMessage {
	return mustJSON(obj{"type": "object", "properties": obj{
		"jobId":   obj{"type": "string", "format": "uuid", "description": "用 job.get 查看进度与结果"},
		"matched": obj{"type": "integer", "description": "受影响的记录数（导入为 0）"},
	}, "required": []string{"jobId"}})
}

// failure 是一条失败明细。
type failure struct {
	ID          string                `json:"id,omitempty"`
	Row         int                   `json:"row,omitempty"`
	Code        string                `json:"code"`
	Message     string                `json:"message"`
	FieldErrors []contract.FieldError `json:"fieldErrors,omitempty"`
}

// jobResult 是批量与导入任务的 result。
type jobResult struct {
	Mode      string            `json:"mode,omitempty"`
	Total     int64             `json:"total"`
	Succeeded int64             `json:"succeeded"`
	Created   *int64            `json:"created,omitempty"`
	Updated   *int64            `json:"updated,omitempty"`
	Failed    []failure         `json:"failed"`
	Truncated bool              `json:"failedTruncated,omitempty"`
	Headers   []string          `json:"headers,omitempty"`
	Mapping   map[string]string `json:"mapping,omitempty"`
}

func (r *jobResult) fail(f failure) {
	if len(r.Failed) >= maxFailures {
		r.Truncated = true
		return
	}
	r.Failed = append(r.Failed, f)
}

func failureOf(err error) failure {
	ce := contract.AsError(err)
	f := failure{Code: string(ce.Code), Message: ce.Message, FieldErrors: ce.FieldErrors}
	if ce.Code == contract.CodeInternal {
		f.Message = "内部错误"
	}
	return f
}

// ---- 提交 ----

// enqueue 在写入事务中入队（第 11.1.3 节）并 NOTIFY zeokeel_jobs。
func (s *Service) enqueue(ctx context.Context, w *wctx, kind, queue string, p *jobPayload) (uuid.UUID, error) {
	id := s.d.NewID()
	pr := w.call.Principal
	p.Object, p.Capability, p.UserID, p.ClientID, p.Channel = w.o.ID, w.call.CapabilityID, pr.UserID, pr.ClientID, pr.Channel
	if err := sealJobPayload(w.o, p); err != nil {
		return uuid.Nil, err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return uuid.Nil, err
	}
	key := w.call.IdempotencyKey
	if key == "" {
		key = w.call.RequestID
	}
	if key == "" {
		key = id.String()
	}
	unique := kind + ":" + pr.UserID.String() + ":" + w.call.CapabilityID + ":" + key
	if w.app.Env.IsTest() {
		unique = "test:" + unique // 测试环境任务：env = 'test'，unique_key 带 test: 前缀（第 4.5.7 节）
	}
	_, err = w.tx.Exec(ctx, `INSERT INTO platform.job (id, queue, kind, app_key, payload, priority, run_at, max_attempts,
                          status, unique_key, created_by, created_at, env)
VALUES ($1, $2, $3, $4, $5, 0, now(), 3, 'queued', $6, $7, now(), $8)
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued','running')
DO NOTHING`, id, queue, kind, w.app.Key, b, unique, pr.UserID, w.app.Env.String())
	if err != nil {
		return uuid.Nil, fmt.Errorf("入队: %w", err)
	}
	if _, err := w.tx.Exec(ctx, "SELECT pg_notify($1, $2)", store.ChannelJobs, queue); err != nil {
		return uuid.Nil, fmt.Errorf("通知任务队列: %w", err)
	}
	return id, nil
}

// requireAction 检查用户存在授予 action 的条目（能力级授权，行级在执行时逐条判定）。
func (s *Service) requireAction(ctx context.Context, w *wctx, action string) ([]model.Entry, error) {
	es, err := s.d.Decider.Entries(ctx, w.app.Ref(), w.subj, w.o.Name, action, "t")
	if err != nil {
		return nil, err
	}
	if len(es) == 0 {
		return nil, contract.Errorf(contract.CodeForbidden, "无权对%s执行 %s", w.o.Title, action)
	}
	return es, nil
}

// countMatching 按当前用户的读权限计数（查询编译器，第 7.4 节）。
func (s *Service) countMatching(ctx context.Context, w *wctx, filter json.RawMessage) (int64, error) {
	var f *query.Filter
	if len(filter) > 0 && string(filter) != "null" {
		f = &query.Filter{}
		if err := json.Unmarshal(filter, f); err != nil {
			return 0, contract.Wrap(contract.CodeInvalidInput, err, "filter 格式错误")
		}
	}
	plan, err := query.CompileAggregate(ctx, w.env, w.o, &query.AggRequest{Filter: f, Metrics: []query.Metric{{Fn: "count", As: "n"}}})
	if err != nil {
		return 0, err
	}
	rows, err := w.tx.Query(ctx, plan.SQL, plan.Args...)
	if err != nil {
		return 0, fmt.Errorf("计数: %w", err)
	}
	res, err := plan.Collect(rows)
	if err != nil {
		return 0, err
	}
	if len(res.Items) == 0 {
		return 0, nil
	}
	return strconv.ParseInt(fmt.Sprint(res.Items[0]["n"]), 10, 64)
}

type bulkReq struct {
	IDs        []string        `json:"ids"`
	Filter     json.RawMessage `json:"filter"`
	Values     map[string]any  `json:"values"`
	Transition string          `json:"transition"`
	Input      map[string]any  `json:"input"`
}

func (s *Service) handleBulk(app *model.App, o *model.Object, verb contract.Verb) handler {
	return func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		var req bulkReq
		d := json.NewDecoder(bytes.NewReader(orEmpty(call.Args)))
		d.UseNumber()
		if err := d.Decode(&req); err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误："+err.Error())
		}
		hasFilter := len(req.Filter) > 0 && string(req.Filter) != "null"
		if (len(req.IDs) > 0) == hasFilter {
			return nil, contract.Errorf(contract.CodeInvalidInput, "ids 与 filter 必须给出其中一个")
		}
		if len(req.IDs) > maxBulkIDs {
			return nil, contract.Errorf(contract.CodeInvalidInput, "ids 最多 %d 个", maxBulkIDs)
		}
		for _, id := range req.IDs {
			if _, err := uuid.Parse(id); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "ids 中的 %s 不是合法的 UUID", id)
			}
		}
		return s.write(ctx, app, o, call, func(ctx context.Context, w *wctx) (any, error) {
			p := &jobPayload{IDs: req.IDs, Filter: req.Filter}
			var kind string
			switch verb {
			case contract.VerbBulkUpdate:
				kind = KindBulkUpdate
				es, err := s.requireAction(ctx, w, "update")
				if err != nil {
					return nil, err
				}
				if len(req.Values) == 0 {
					return nil, contract.Errorf(contract.CodeInvalidInput, "values 不能为空")
				}
				normalizeAliases(w.o, req.Values)
				if err := checkFields(w.o, req.Values, writable(w.o, es), false); err != nil {
					return nil, err
				}
				p.Values = req.Values
			case contract.VerbBulkTransition:
				kind = KindBulkTransition
				t := w.o.Transition(req.Transition)
				if t == nil {
					return nil, contract.Errorf(contract.CodeInvalidInput, "对象 %s 没有流转 %s", w.o.Name, req.Transition)
				}
				if _, err := s.requireAction(ctx, w, t.Name); err != nil {
					return nil, err
				}
				if !hasRole(w.subj, t.Roles) {
					return nil, contract.Errorf(contract.CodeForbidden, "只有角色 %v 可以执行%s", t.Roles, title(t))
				}
				if err := s.validateInput(t, req.Input); err != nil {
					return nil, err
				}
				p.Transition, p.Input = t.Name, req.Input
			case contract.VerbBulkDelete:
				kind = KindBulkDelete
				if _, err := s.requireAction(ctx, w, "delete"); err != nil {
					return nil, err
				}
			}
			matched := int64(len(req.IDs))
			if hasFilter {
				n, err := s.countMatching(ctx, w, req.Filter)
				if err != nil {
					return nil, err
				}
				matched = n
			}
			if max := s.bulkMax(); matched > max {
				return nil, contract.Errorf(contract.CodeInvalidInput, "一次最多处理 %d 条记录，当前条件匹配 %d 条，请缩小范围", max, matched)
			}
			id, err := s.enqueue(ctx, w, kind, "default", p)
			if err != nil {
				return nil, err
			}
			return &jobOut{JobID: id.String(), Matched: matched}, nil
		})
	}
}

func (s *Service) batchSize() int {
	if s.batch > 0 {
		return s.batch
	}
	return defaultBatch
}

// ---- 执行 ----

// RunJob 执行 data 的任务（KindBulkUpdate、KindBulkTransition、KindBulkDelete、KindImport、KindExport），
// 由 workflow 的任务队列调用（cmd/zeokeel 以 queue.Handler 适配，Progress 对应 UpdateProgress）。
// 返回 platform.job.result。以提交人的当前权限执行；每 100 条一个事务、每条记录一个 SAVEPOINT（第 7.11 节）；
// 每条使用幂等键 job:<任务 ID>:<记录 ID 或导入行号>，任务重复执行不会重复写入。
func (s *Service) RunJob(ctx context.Context, app *model.App, j Job) (json.RawMessage, error) {
	var p jobPayload
	d := json.NewDecoder(bytes.NewReader(j.Payload))
	d.UseNumber()
	if err := d.Decode(&p); err != nil {
		return nil, fmt.Errorf("解析任务 payload: %w", err)
	}
	o := app.ObjectByID(p.Object)
	if o == nil {
		return nil, contract.Errorf(contract.CodeNotFound, "对象已不存在")
	}
	if err := openJobPayload(o, &p); err != nil {
		return nil, err
	}
	var res any
	var err error
	switch j.Kind {
	case KindBulkUpdate, KindBulkTransition, KindBulkDelete:
		res, err = s.runBulk(ctx, app, o, j, &p)
	case KindImport:
		if p.Mode == "template" {
			res, err = s.runImportTemplate(ctx, app, o, &p)
		} else {
			res, err = s.runImport(ctx, app, o, j, &p)
		}
	case KindExport:
		res, err = s.runExport(ctx, app, o, j, &p)
	default:
		return nil, fmt.Errorf("未知的任务类型 %s", j.Kind)
	}
	var b json.RawMessage
	if res != nil {
		b, _ = json.Marshal(res)
	}
	return b, err
}

func (p *jobPayload) principal() *contract.Principal {
	return &contract.Principal{UserID: p.UserID, ClientID: p.ClientID, Channel: p.Channel}
}

// resolveIDs 返回批量操作的记录：ids，或按 filter 以提交人的读权限查询（最多 bulkMax 条）。
func (s *Service) resolveIDs(ctx context.Context, app *model.App, o *model.Object, p *jobPayload) ([]string, error) {
	if len(p.IDs) > 0 {
		return p.IDs, nil
	}
	var f query.Filter
	if err := json.Unmarshal(p.Filter, &f); err != nil {
		return nil, contract.Wrap(contract.CodeInvalidInput, err, "filter 格式错误")
	}
	rc, err := s.newReqCtx(ctx, app, &contract.Call{Principal: p.principal(), CapabilityID: p.Capability})
	if err != nil {
		return nil, err
	}
	var ids []string
	var cursor *string
	for {
		plan, err := query.CompileQuery(ctx, rc.env, o, &query.Request{Filter: &f, Fields: []string{"id"}, Limit: 200, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		var page *query.Page
		if err := s.readTx(ctx, rc, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, plan.SQL, plan.Args...)
			if err != nil {
				return err
			}
			page, err = plan.Collect(rows)
			return err
		}); err != nil {
			return nil, err
		}
		for _, it := range page.Items {
			ids = append(ids, fmt.Sprint(it["id"]))
		}
		if !page.HasMore || int64(len(ids)) >= s.bulkMax() {
			break
		}
		next := page.NextCursor
		cursor = &next
	}
	if int64(len(ids)) > s.bulkMax() {
		ids = ids[:s.bulkMax()]
	}
	return ids, nil
}

func (s *Service) runBulk(ctx context.Context, app *model.App, o *model.Object, j Job, p *jobPayload) (*jobResult, error) {
	ids, err := s.resolveIDs(ctx, app, o, p)
	if err != nil {
		return nil, err
	}
	items := make([]jobItem, len(ids))
	for i, id := range ids {
		items[i] = jobItem{key: id}
	}
	res := &jobResult{Total: int64(len(items)), Failed: []failure{}}
	err = s.runItems(ctx, app, o, j, p, items, false, res, func(ctx context.Context, w *wctx, it jobItem) (string, error) {
		id, err := uuid.Parse(it.key)
		if err != nil {
			return "", contract.Errorf(contract.CodeInvalidInput, "不是合法的 UUID")
		}
		switch j.Kind {
		case KindBulkUpdate:
			vals := map[string]any{}
			for k, v := range p.Values {
				vals[k] = v
			}
			_, err = s.opUpdate(ctx, w, id, nil, vals)
		case KindBulkTransition:
			t := w.o.Transition(p.Transition)
			if t == nil {
				return "", contract.Errorf(contract.CodeNotFound, "流转 %s 已不存在", p.Transition)
			}
			_, err = s.opTransition(ctx, w, t, id, nil, &transitionReq{fields: map[string]any{}, input: p.Input, args: map[string]any{}}, false)
		case KindBulkDelete:
			_, err = s.opDelete(ctx, w, id, nil)
		}
		return "", err
	}, func(it jobItem, f failure) failure { f.ID = it.key; return f })
	return res, err
}

// jobItem 是任务中的一条：key 用于幂等键与失败明细；values 为导入的一行。
type jobItem struct {
	key    string
	row    int
	values map[string]any
	// errs 是导入时解析人员、部门、关联失败的字段错误（第 7.12.1 节）；非空时该行失败。
	errs []contract.FieldError
}

// runItems 分批执行 items：每批一个事务（第 1 步：角色、会话变量、snapshot_no 检查），每条一个 SAVEPOINT，
// 逐条执行写入管道第 2–17 步（op 与审计），单条失败回滚到 SAVEPOINT 并记录原因。dryRun 为 true 时每批回滚（导入预检）。
// op 返回 "created" / "updated" 等计数标签。
func (s *Service) runItems(ctx context.Context, app *model.App, o *model.Object, j Job, p *jobPayload, items []jobItem, dryRun bool,
	res *jobResult, op func(ctx context.Context, w *wctx, it jobItem) (string, error), annotate func(jobItem, failure) failure) error {
	call := &contract.Call{Principal: p.principal(), CapabilityID: p.Capability, RequestID: "job:" + j.ID.String()}
	rc, err := s.newReqCtx(ctx, app, call)
	if err != nil {
		return err
	}
	errDry := errors.New("预检回滚")
	var created, updated int64
	total := int64(len(items))
	for start := 0; start < len(items); start += s.batchSize() {
		batch := items[start:min(start+s.batchSize(), len(items))]
		var succ, cr, up int64
		var fails []failure
		err := store.InTx(ctx, s.d.DB, store.TxOptions{Role: app.RWRole(), Session: rc.session()}, func(ctx context.Context, tx pgx.Tx) error {
			succ, cr, up, fails = 0, 0, 0, nil
			var snap int64
			var now time.Time
			if err := tx.QueryRow(ctx, "SELECT snapshot_no, transaction_timestamp() FROM "+query.Ident(app.SysSchema(), "current_state")).Scan(&snap, &now); err != nil {
				return fmt.Errorf("读取 snapshot_no: %w", err)
			}
			if snap != app.SnapshotNo {
				e := contract.Errorf(contract.CodeUnavailable, "应用正在切换版本")
				e.Retryable = true
				return e
			}
			for _, it := range batch {
				label, ferr := s.runOne(ctx, tx, rc, o, now, j, p, it, op)
				if ferr != nil {
					if isFatal(ferr) {
						return ferr
					}
					fails = append(fails, annotate(it, failureOf(ferr)))
					continue
				}
				succ++
				switch label {
				case "created":
					cr++
				case "updated":
					up++
				}
			}
			if dryRun {
				return errDry
			}
			return nil
		})
		if err != nil && !errors.Is(err, errDry) {
			return mapDBError(err)
		}
		res.Succeeded += succ
		created += cr
		updated += up
		for _, f := range fails {
			res.fail(f)
		}
		if p.Mode != "" {
			res.Created, res.Updated = &created, &updated
		}
		if j.Progress != nil {
			ok, err := j.Progress(ctx, int64(start+len(batch)), total)
			if err != nil {
				return err
			}
			if !ok {
				return ErrJobCancelled
			}
		}
	}
	if p.Mode != "" {
		res.Created, res.Updated = &created, &updated
	}
	return nil
}

// isFatal 报告错误使整个批次失败（快照变化、连接错误等），而不是单条记录失败。
func isFatal(err error) bool {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code == contract.CodeUnavailable && ce.Retryable
	}
	return retrySnapshot(err)
}

// runOne 在 SAVEPOINT 中执行一条：幂等占位（job:<任务 ID>:<记录 ID 或行号>）→ op → 审计 → 幂等置为 done。
func (s *Service) runOne(ctx context.Context, tx pgx.Tx, rc *reqCtx, o *model.Object, now time.Time, j Job, p *jobPayload, it jobItem,
	op func(ctx context.Context, w *wctx, it jobItem) (string, error)) (label string, err error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = sp.Rollback(ctx)
		}
	}()
	call := &contract.Call{Principal: rc.call.Principal, CapabilityID: p.Capability, RequestID: rc.call.RequestID,
		IdempotencyKey: "job:" + j.ID.String() + ":" + it.key, ArgsHash: it.key}
	call.Args, _ = json.Marshal(map[string]any{"job": j.ID.String(), "item": it.key, "values": it.values})
	replayed, err := s.idemPlaceholder(ctx, sp, rc.app, call)
	if err != nil {
		return "", err
	}
	if replayed != nil {
		if m, ok := replayed.Value.(map[string]any); ok {
			label, _ = m["label"].(string)
		}
		return label, sp.Commit(ctx)
	}
	src := *rc
	src.call = call
	w := &wctx{reqCtx: &src, tx: sp, o: o, calc: calc.New(s.d.Expr, rc.app.Location()), now: now, user: p.UserID, actor: p.UserID,
		noAutomation: p.NoAutomation,
		euser: &expr.User{ID: rc.subj.UserID, Roles: rc.subj.RoleNames, Departments: rc.subj.DeptIDs, PrimaryDepartment: rc.subj.PrimaryDept, Level: rc.subj.Level,
			Company: rc.subj.PrimaryCompany, Companies: rc.subj.CompanyIDs}}
	start := s.d.Now()
	label, err = op(ctx, w, it)
	if err != nil {
		return "", err
	}
	out := map[string]any{"label": label, "item": it.key}
	if err := s.writeAudit(ctx, w, out, int(s.d.Now().Sub(start).Milliseconds())); err != nil {
		return "", err
	}
	b, _ := json.Marshal(out)
	if _, err := sp.Exec(ctx, "UPDATE "+query.Ident(rc.app.SysSchema(), "idempotency")+` SET status = 'done', result = $5
 WHERE principal_id = $1 AND client_id = $2 AND capability_id = $3 AND key = $4`,
		p.UserID, p.ClientID, p.Capability, call.IdempotencyKey, b); err != nil {
		return "", fmt.Errorf("幂等行置为 done: %w", err)
	}
	return label, sp.Commit(ctx)
}

// bulkInputSchema 生成 bulk_update / bulk_transition / bulk_delete 的 inputSchema（第 7.11 节）。
func bulkInputSchema(o *model.Object, verb contract.Verb) json.RawMessage {
	props := obj{
		"ids":    obj{"type": "array", "minItems": 1, "maxItems": maxBulkIDs, "items": obj{"type": "string", "format": "uuid"}, "description": "记录 ID（与 filter 二选一）"},
		"filter": obj{"$ref": "#/$defs/node", "description": "过滤条件（与 ids 二选一），最多影响 10000 条"},
	}
	switch verb {
	case contract.VerbBulkUpdate:
		vals := updateProps(o)
		delete(vals, "id")
		delete(vals, "row_version")
		delete(vals, "idempotency_key")
		props["values"] = obj{"type": "object", "properties": vals, "additionalProperties": false, "minProperties": 1, "description": "要修改的字段"}
	case contract.VerbBulkTransition:
		t := obj{"type": "string", "description": "流转名"}
		if o.StateMachine != nil {
			var names []string
			for _, tr := range o.StateMachine.Transitions {
				names = append(names, tr.Name)
			}
			t["enum"] = names
		}
		props["transition"] = t
		props["input"] = obj{"type": "object", "description": "流转参数（transition.input）"}
	}
	props["idempotency_key"] = idempotencyProp
	req := []string{}
	switch verb {
	case contract.VerbBulkUpdate:
		req = []string{"values"}
	case contract.VerbBulkTransition:
		req = []string{"transition"}
	}
	return mustJSON(obj{"type": "object", "$defs": obj{"node": filterNodeSchema(filterFieldSchema(o), query.Ops, "node")},
		"properties": props, "required": req, "additionalProperties": false})
}
