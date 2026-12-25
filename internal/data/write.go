package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/calc"
	"github.com/zeokeel/zeokeel/internal/data/history"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/query"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// maxCascade 是一次删除最多级联软删除的记录数（第 7.8 节）。
const maxCascade = 1000

// mutationOut 是写能力的输出：只含标识性字段（第 10.7 节）。
type mutationOut struct {
	ID                 string         `json:"id"`
	RowVersion         int64          `json:"row_version,omitempty"`
	Status             string         `json:"status,omitempty"`
	ApprovalInstanceID string         `json:"approvalInstanceId,omitempty"`
	Warnings           []calc.Warning `json:"warnings,omitempty"`
	Cascaded           []cascadedRef  `json:"cascaded,omitempty"`
}

type cascadedRef struct {
	Object string `json:"object"`
	ID     string `json:"id"`
}

// wctx 是一次写调用在事务中的上下文。
type wctx struct {
	*reqCtx
	tx   pgx.Tx
	o    *model.Object
	calc *calc.Calc
	now  time.Time // 事务时间（transaction_timestamp）
	user uuid.UUID // 调用者（会话用户）
	// actor 是 updated_by、created_by 与历史的操作人：通常等于 user；审批通过后的执行为发起人（第 7.5 节）。
	actor uuid.UUID
	euser *expr.User
	ids   []uuid.UUID // 审计 record_ids
	// sysDepth 是 systemContext 的嵌套深度：只有最外层切换与恢复会话变量。
	sysDepth int
	// noAutomation 为 true 时事件带扩展属性 zeokeelnoautomation（导入选择不触发自动化，第 7.12 节）。
	noAutomation bool
	// noEvents 为 true 时不写 outbox（测试环境示例数据 runAutomations = false，第 6.20.5 节）。
	noEvents bool
	// audit 是审计 args 中追加的内容（审批通过后的执行记录 system 与审批实例 ID）。
	audit map[string]any
	// auditObject 是 o 为空（应用级能力，如评论）时审计的对象稳定 ID。
	auditObject string
	// noLock 为 true 时第 2 步不加行锁（只读事务中的权限判定：history、shares）。
	noLock bool
	// skipLock 为 true 时第 6 步不检查审批锁（审批人填写字段，ADR-073）。
	skipLock bool
	// composed 非空时处于组成写（ADR-061）：正在写某父记录的明细，汇总延迟到明细全部写完后一次刷新。
	composed *composedCtx
	// refCache 是本事务中跨对象取值的缓存（ADR-062，refload.go）；写入目标记录时失效。
	refCache *refCache
	// refVisible 是本事务中 ref 目标对调用者可读性的缓存（第 8a 步，refcheck.go）：对象名 → 记录 ID → 是否可读。
	refVisible map[string]map[uuid.UUID]bool
	// postings 是过账 / 转换的运行状态（ADR-065、066），见 posting.go。
	postings *postingRun
}

var errSnapshotChanged = errors.New("应用快照已变化")

// writeFn 执行写入管道第 2–16 步。
type writeFn func(ctx context.Context, w *wctx) (any, error)

// write 执行写入管道的事务框架（第 7.5 节第 1、1b、17、18、19 步），快照变化时重新加载并整笔重试一次（第 6.10 节）。
func (s *Service) write(ctx context.Context, app *model.App, o *model.Object, call *contract.Call, fn writeFn) (*contract.Result, error) {
	return s.writeWith(ctx, app, o, call, nil, fn)
}

// sysRun 是审批通过后在系统上下文中的执行（第 7.5 节、第 11.5.2 节第 4 条）。
type sysRun struct {
	initiator  uuid.UUID
	instanceID uuid.UUID
	// claim 在快照检查之后、业务写入之前调用；返回 false 时直接提交、不做修改。
	claim func(ctx context.Context, tx pgx.Tx) (bool, error)
	// audit 非空时替代审计 args 中追加的审批信息；noEvents 为 true 时不写 outbox（示例数据，第 6.20.5 节）。
	audit    map[string]any
	noEvents bool
	// skipLock 为 true 时跳过第 6 步审批锁（审批人填写字段，ADR-073）。
	skipLock bool
}

func (s *Service) writeWith(ctx context.Context, app *model.App, o *model.Object, call *contract.Call, sys *sysRun, fn writeFn) (*contract.Result, error) {
	ctx = expr.WithDefaultCalendar(ctx, app.Calendar) // 工作日函数的应用默认日历（ADR-090）
	for attempt := 0; ; attempt++ {
		res, err := s.writeOnce(ctx, app, o, call, sys, fn)
		if !retrySnapshot(err) {
			return res, err
		}
		if attempt > 0 || s.d.Reload == nil {
			e := contract.Wrap(contract.CodeUnavailable, err, "应用正在切换版本，请重试")
			e.Retryable = true
			return nil, e
		}
		if app, err = s.d.Reload(ctx, app.Ref()); err != nil {
			return nil, fmt.Errorf("重新加载应用 %s: %w", app.Key, err)
		}
		if o != nil {
			if o = app.ObjectByID(o.ID); o == nil {
				return nil, contract.Errorf(contract.CodeNotFound, "对象已不存在")
			}
		}
	}
}

// retrySnapshot 报告错误是否应触发 "重新加载 + 整笔重试一次"（第 6.10 节第 4、5 条）。
func retrySnapshot(err error) bool {
	if errors.Is(err, errSnapshotChanged) {
		return true
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "42703", "42P01", "0A000", "42804":
			return true
		}
	}
	return false
}

func (s *Service) writeOnce(ctx context.Context, app *model.App, o *model.Object, call *contract.Call, sys *sysRun, fn writeFn) (*contract.Result, error) {
	var rc *reqCtx
	var err error
	euser := (*expr.User)(nil)
	if sys != nil {
		rc = s.systemReqCtx(app, call)
		if s.d.Decider != nil {
			if is, err := s.d.Decider.Subject(ctx, app.Ref(), &contract.Principal{UserID: sys.initiator, Channel: contract.ChannelWorkflow}); err == nil {
				euser = &expr.User{ID: is.UserID, Roles: is.RoleNames, Departments: is.DeptIDs, PrimaryDepartment: is.PrimaryDept, Level: is.Level,
					Company: is.PrimaryCompany, Companies: is.CompanyIDs}
			}
		}
	} else if rc, err = s.newReqCtx(ctx, app, call); err != nil {
		return nil, err
	}
	start := s.d.Now()
	var res *contract.Result
	err = store.InTx(ctx, s.d.DB, store.TxOptions{Role: app.RWRole(), Session: rc.session()}, func(ctx context.Context, tx pgx.Tx) error {
		res = nil
		var snap int64
		var now time.Time
		if err := tx.QueryRow(ctx, "SELECT snapshot_no, transaction_timestamp() FROM "+query.Ident(app.SysSchema(), "current_state")).Scan(&snap, &now); err != nil {
			return fmt.Errorf("读取 snapshot_no: %w", err)
		}
		if snap != app.SnapshotNo {
			return errSnapshotChanged
		}
		if sys != nil && sys.claim != nil {
			ok, err := sys.claim(ctx, tx)
			if err != nil || !ok {
				return err
			}
		}
		if call.IdempotencyKey != "" {
			replayed, err := s.idemPlaceholder(ctx, tx, app, call)
			if err != nil || replayed != nil {
				res = replayed
				return err
			}
		}
		p := call.Principal
		w := &wctx{reqCtx: rc, tx: tx, o: o, calc: calc.New(s.d.Expr, app.Location()), now: now, user: p.UserID, actor: p.UserID,
			euser: &expr.User{ID: rc.subj.UserID, Roles: rc.subj.RoleNames, Departments: rc.subj.DeptIDs, PrimaryDepartment: rc.subj.PrimaryDept, Level: rc.subj.Level,
				Company: rc.subj.PrimaryCompany, Companies: rc.subj.CompanyIDs}}
		if sys != nil {
			w.actor = sys.initiator
			w.sysDepth = 1 // 会话已是系统上下文，不再切换与恢复
			w.audit = map[string]any{"approvalInstanceId": sys.instanceID.String(), "initiator": sys.initiator.String()}
			if sys.audit != nil {
				w.audit = sys.audit
			}
			w.noEvents = sys.noEvents
			w.skipLock = sys.skipLock
			if euser != nil {
				w.euser = euser
			}
		}
		out, err := fn(ctx, w)
		if err != nil {
			return err
		}
		if err := s.writeAudit(ctx, w, out, int(s.d.Now().Sub(start).Milliseconds())); err != nil {
			return err
		}
		if call.IdempotencyKey != "" {
			b, err := json.Marshal(out)
			if err != nil {
				return fmt.Errorf("编码幂等结果: %w", err)
			}
			if _, err := tx.Exec(ctx, "UPDATE "+query.Ident(app.SysSchema(), "idempotency")+` SET status = 'done', result = $5
 WHERE principal_id = $1 AND client_id = $2 AND capability_id = $3 AND key = $4`,
				p.UserID, p.ClientID, call.CapabilityID, call.IdempotencyKey, b); err != nil {
				return fmt.Errorf("幂等行置为 done: %w", err)
			}
		}
		res = &contract.Result{Value: out}
		return nil
	})
	if retrySnapshot(err) {
		return nil, err
	}
	if err != nil {
		return nil, mapDBError(err)
	}
	return res, nil
}

// idemPlaceholder 是第 1b 步的幂等占位（第 10.7 节）。返回非空结果表示重放。
// 各应用系统表的占位 SQL 不同（<key>_sys.idempotency），行解释与重放语义统一由 internal/store 提供。
func (s *Service) idemPlaceholder(ctx context.Context, tx pgx.Tx, app *model.App, call *contract.Call) (*contract.Result, error) {
	p := call.Principal
	row, err := store.ScanIdemRow(tx.QueryRow(ctx, "INSERT INTO "+query.Ident(app.SysSchema(), "idempotency")+` AS i
       (principal_id, client_id, capability_id, key, args_hash, status, created_at)
VALUES ($1, $2, $3, $4, $5, 'pending', now())
ON CONFLICT (principal_id, client_id, capability_id, key) DO SELECT FOR UPDATE
RETURNING i.status, i.args_hash, i.confirmation_id, i.result, (old.key IS NULL) AS inserted`,
		p.UserID, p.ClientID, call.CapabilityID, call.IdempotencyKey, call.ArgsHash))
	if err != nil {
		return nil, fmt.Errorf("幂等占位: %w", err)
	}
	return store.HandleExistingIdem(call, row)
}

// writeAudit 在同一事务中写应用审计（第 7.5 节第 17 步、第 10.8 节）；敏感字段的参数值替换为 "***"。
func (s *Service) writeAudit(ctx context.Context, w *wctx, out any, durationMS int) error {
	args := redactArgs(w.o, w.call.Args)
	actAs := ""
	if w.call.Principal != nil {
		actAs = w.call.Principal.ActAs
	}
	if len(w.audit) > 0 || actAs != "" {
		var m map[string]any
		_ = json.Unmarshal(args, &m)
		if m == nil {
			m = map[string]any{}
		}
		for k, v := range w.audit {
			m[k] = v
		}
		if actAs != "" {
			m["actAs"] = actAs // 以角色视角试用（第 6.20.3 节）
		}
		args, _ = json.Marshal(m)
	}
	sum, err := json.Marshal(out)
	if err != nil {
		return fmt.Errorf("编码审计摘要: %w", err)
	}
	p := w.call.Principal
	var objectID *string
	if w.o != nil {
		objectID = &w.o.ID
	} else if w.auditObject != "" {
		objectID = &w.auditObject
	}
	// 接入应用审计哈希链（第 10.8.1 节）。
	chain, err := store.AppAuditChain(w.app.Ref())
	if err != nil {
		return err
	}
	uid, client, ch, trace := p.UserID, p.ClientID, string(p.Channel), w.call.RequestID
	_, err = store.AppendAudit(ctx, w.tx, chain, store.AuditEntry{ID: s.d.NewID(), At: w.now, UserID: &uid, ClientID: &client,
		Channel: &ch, CapabilityID: w.call.CapabilityID, Outcome: "ok", Args: args, ResultSummary: sum, TraceID: &trace,
		DurationMS: &durationMS, ObjectID: objectID, RecordIDs: w.ids})
	if err != nil {
		return fmt.Errorf("写应用审计: %w", err)
	}
	return nil
}

func redactArgs(o *model.Object, raw json.RawMessage) []byte {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return []byte(`{}`)
	}
	if o == nil {
		b, _ := json.Marshal(m)
		return b
	}
	for k := range m {
		if f := o.Field(k); f != nil && f.Sensitive {
			m[k] = "***"
		}
	}
	b, _ := json.Marshal(m)
	return b
}

// ---- 请求解析 ----

// writeReq 是 create / update 的参数：id、row_version 与字段值。
type writeReq struct {
	id         uuid.UUID
	rowVersion int64
	values     map[string]any
}

func parseWriteReq(call *contract.Call, withID bool) (*writeReq, error) {
	d := json.NewDecoder(bytes.NewReader(orEmpty(call.Args)))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误："+err.Error())
	}
	delete(m, "idempotency_key")
	r := &writeReq{values: m}
	if withID {
		s, _ := m["id"].(string)
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "id 不是合法的 UUID")
		}
		r.id = id
		delete(m, "id")
		if n, ok := m["row_version"].(json.Number); ok {
			if r.rowVersion, err = n.Int64(); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "row_version 不是整数")
			}
		}
		delete(m, "row_version")
	}
	return r, nil
}

// normalizeAliases 把别名保留期内的旧字段名映射为新名（第 10.4.3 节；registry 第 ④ 步已归一化，这里防御性重复）。
// 新旧名同时出现时以新名为准。
func normalizeAliases(o *model.Object, values map[string]any) {
	for old, cur := range o.Aliases {
		v, ok := values[old]
		if !ok || old == cur {
			continue
		}
		delete(values, old)
		if _, dup := values[cur]; !dup {
			values[cur] = v
		}
	}
}

func orEmpty(b json.RawMessage) []byte {
	if len(b) == 0 {
		return []byte(`{}`)
	}
	return b
}

// ---- 记录加载与权限 ----

// loaded 是第 2 步加载的现有记录。
type loaded struct {
	rec     map[string]any // JSON 表示
	allowed []model.Entry  // 授予本动作、行匹配且 when 为真的条目
	edit    bool           // 存在 edit 级共享
}

// load 执行第 2、3 步：按读行谓词 SELECT … FOR UPDATE，为每个授予 action 的条目投影 rows(e)；
// 记录不存在或不可读 → 404；无权执行 → 403。deleted 为 true 时只加载已删除的记录（restore）。
func (s *Service) load(ctx context.Context, w *wctx, id uuid.UUID, action string, deleted bool) (*loaded, error) {
	reads, err := s.d.Decider.Entries(ctx, w.app.Ref(), w.subj, w.o.Name, "read", "t")
	if err != nil {
		return nil, err
	}
	acts, err := s.d.Decider.Entries(ctx, w.app.Ref(), w.subj, w.o.Name, action, "t")
	if err != nil {
		return nil, err
	}
	b := query.NewBuilder(w.app, w.subj)
	cols := []string{"to_jsonb(t)"}
	for _, e := range acts {
		cols = append(cols, "("+b.Frag(e.Rows)+")")
	}
	editShare := action == "update" && len(reads) > 0
	if editShare {
		cols = append(cols, b.EditShare(w.o, "t"))
	}
	del := "t.deleted_at IS NULL"
	if deleted {
		del = "t.deleted_at IS NOT NULL"
	}
	sqlText := "SELECT " + strings.Join(cols, ", ") + " FROM " + query.Ident(w.app.Schema(), w.o.Name) + " t WHERE t.id = " + b.Param(id) +
		" AND " + del + " AND " + b.Rows(w.o, "t", reads)
	if !w.noLock {
		sqlText += " FOR UPDATE OF t"
	}
	dest := make([]any, len(cols))
	var raw []byte
	dest[0] = &raw
	flags := make([]bool, len(cols)-1)
	for i := range flags {
		dest[i+1] = &flags[i]
	}
	if err := w.tx.QueryRow(ctx, sqlText, b.Args()...).Scan(dest...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, contract.Errorf(contract.CodeNotFound, "记录不存在或无权读取")
		}
		return nil, fmt.Errorf("加载记录: %w", err)
	}
	rec, err := query.RecordJSON(w.o, raw)
	if err != nil {
		return nil, err
	}
	if err := s.loadLinks(ctx, w.tx, w.app, w.o, id, rec); err != nil {
		return nil, err
	}
	l := &loaded{rec: rec}
	for i, e := range acts {
		if !flags[i] {
			continue
		}
		ok, err := s.when(ctx, w, e, rec)
		if err != nil {
			return nil, err
		}
		if ok {
			l.allowed = append(l.allowed, e)
		}
	}
	if editShare && flags[len(flags)-1] && len(l.allowed) == 0 {
		l.edit = true
		l.allowed = reads // edit 共享的可写字段按读条目计算（第 8.9 节）
	}
	if len(l.allowed) == 0 {
		return nil, contract.Errorf(contract.CodeForbidden, "无权对该记录执行 %s", action)
	}
	w.ids = append(w.ids, id)
	return l, nil
}

// when 求值条目的 when 条件（第 8.4 节）；没有条件时为真。
func (s *Service) when(ctx context.Context, w *wctx, e model.Entry, rec map[string]any) (bool, error) {
	if e.When == nil {
		return true, nil
	}
	self, err := w.calc.Self(w.o, rec)
	if err != nil {
		return false, err
	}
	ok, err := e.When.EvalBool(ctx, expr.Activation{Self: self, User: w.euser, Now: w.now, Org: s.d.Org})
	if err != nil {
		return false, nil // 求值出错视为不满足
	}
	return ok, nil
}

// writable 返回可写字段集合：⋃ (全部字段 − deny(e) − readOnly(e))（第 8.8 节写规则第 3、4 条）。
func writable(o *model.Object, entries []model.Entry) map[string]bool {
	out := map[string]bool{}
	for _, e := range entries {
		for _, f := range o.Fields {
			if !slices.Contains(e.Deny, f.Name) && !slices.Contains(e.ReadOnly, f.Name) {
				out[f.Name] = true
			}
		}
	}
	return out
}

// checkFields 执行第 5 步：请求中的字段必须存在且可写；系统列、公式、汇总、自动编号、状态机字段永远不可写。
func checkFields(o *model.Object, values map[string]any, allowed map[string]bool, create bool) error {
	var bad []string
	for k := range values {
		f := o.Field(k)
		if f == nil || f.Name != k {
			return contract.Errorf(contract.CodeInvalidInput, "对象 %s 没有可写字段 %s", o.Name, k)
		}
		never := f.System || f.Computed() || (o.StateMachine != nil && o.StateMachine.Field == k) || (f.ReadOnly && !create) ||
			(f.Lookup != nil && !f.Lookup.Editable) // 不可编辑的带值字段是快照（ADR-064）
		if never || !allowed[k] {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		e := contract.Errorf(contract.CodeForbidden, "无权写入字段: %s", strings.Join(bad, ", "))
		e.Details = map[string]any{"fields": bad}
		return e
	}
	return nil
}

// checkLock 执行第 6 步审批锁检查。
func (s *Service) checkLock(ctx context.Context, w *wctx, id uuid.UUID) error {
	if s.d.Approvals == nil || w.skipLock {
		return nil
	}
	locked, err := s.d.Approvals.Locked(ctx, w.tx, w.app, w.o.ID, id)
	if err != nil {
		return err
	}
	if locked {
		return contract.Errorf(contract.CodeRecordLocked, "记录处于审批中，暂不能修改")
	}
	return nil
}

func checkVersion(l *loaded, want int64) error {
	if cur, _ := l.rec["row_version"].(int64); cur != want {
		e := contract.Errorf(contract.CodeConflict, "记录已被修改（当前 row_version = %d），请重新读取后再试", cur)
		e.Details = map[string]any{"row_version": cur}
		return e
	}
	return nil
}

// ---- 计算与校验 ----

// compute 执行第 9、10、10a、10b 步：公式、校验（可用跨对象变量）与对象级约束。
func (s *Service) compute(ctx context.Context, w *wctx, rec, old map[string]any, create bool) ([]calc.Warning, error) {
	warns, err := w.calc.Formulas(ctx, w.o, rec, w.euser, w.now)
	if err != nil {
		return nil, err
	}
	if err := s.validateRec(ctx, w, w.o, rec, old, create); err != nil {
		return nil, err
	}
	return warns, nil
}

// autonumbers 为自动编号字段取号（第 7.10 节）。
func (s *Service) autonumbers(ctx context.Context, w *wctx, rec map[string]any) error {
	local := w.now.In(w.app.Location())
	for _, f := range w.o.Fields {
		if f.Autonumber == nil {
			continue
		}
		var seq int64
		if err := w.tx.QueryRow(ctx, "INSERT INTO "+query.Ident(w.app.SysSchema(), "counter")+` AS c (field_id, scope_key, next_value)
VALUES ($1, $2, 1)
ON CONFLICT (field_id, scope_key) DO UPDATE SET next_value = c.next_value + 1
RETURNING next_value`, f.ID, calc.ScopeKey(f.Autonumber.Reset, local)).Scan(&seq); err != nil {
			return fmt.Errorf("取号 %s: %w", f.Name, err)
		}
		rec[f.Name] = calc.FormatAutonumber(f.Autonumber.Format, local, seq)
	}
	return nil
}

// columns 返回有物理列的业务字段名（按定义顺序）。
func columns(o *model.Object) []string {
	var out []string
	for _, f := range o.Fields {
		if f.Type.HasColumn() && f.Rollup == nil {
			out = append(out, f.Name)
		}
	}
	return out
}

// ---- 写入 ----

// insert 执行第 11 步 INSERT … RETURNING。
func (s *Service) insert(ctx context.Context, w *wctx, id uuid.UUID, rec map[string]any) (map[string]any, error) {
	cols, payload, err := sealedPayload(w.o, columns(w.o), rec)
	if err != nil {
		return nil, err
	}
	tbl := query.Ident(w.app.Schema(), w.o.Name)
	sel := make([]string, len(cols))
	for i, c := range cols {
		cols[i] = query.Ident(c)
		sel[i] = "r." + cols[i]
	}
	sqlText := "INSERT INTO " + tbl + " AS t (id, created_at, created_by, updated_at, updated_by, owner_id, row_version, _calc_rev, " + strings.Join(cols, ", ") +
		") SELECT $1, now(), $2, now(), $2, $3, 1, $4, " + strings.Join(sel, ", ") +
		" FROM jsonb_populate_record(NULL::" + tbl + ", $5) r RETURNING to_jsonb(t)"
	var raw []byte
	if err := w.tx.QueryRow(ctx, sqlText, id, w.actor, rec["owner_id"], w.o.CalcRev, payload).Scan(&raw); err != nil {
		return nil, fmt.Errorf("插入记录: %w", err)
	}
	return query.RecordJSON(w.o, raw)
}

// update 执行第 11 步 UPDATE … RETURNING old.*, new.*。set 是要修改的业务列（取自 rec），extra 是额外的 SET 子句。
func (s *Service) update(ctx context.Context, w *wctx, o *model.Object, id uuid.UUID, rec map[string]any, set []string, extra string, actor uuid.UUID, calcRev bool) (old, cur map[string]any, err error) {
	set, payload, err := sealedPayload(o, set, rec)
	if err != nil {
		return nil, nil, err
	}
	tbl := query.Ident(w.app.Schema(), o.Name)
	parts := []string{"row_version = t.row_version + 1", "updated_at = now()", "updated_by = $2"}
	args := []any{id, actor}
	if calcRev {
		args = append(args, o.CalcRev)
		parts = append(parts, fmt.Sprintf("_calc_rev = $%d", len(args)))
	}
	if len(set) > 0 {
		cols := make([]string, len(set))
		sel := make([]string, len(set))
		for i, c := range set {
			cols[i] = query.Ident(c)
			sel[i] = "r." + cols[i]
		}
		args = append(args, payload)
		parts = append(parts, "("+strings.Join(cols, ", ")+") = (SELECT "+strings.Join(sel, ", ")+" FROM jsonb_populate_record(NULL::"+tbl+fmt.Sprintf(", $%d) r)", len(args)))
	}
	if extra != "" {
		parts = append(parts, extra)
	}
	sqlText := "UPDATE " + tbl + " AS t SET " + strings.Join(parts, ", ") + " WHERE t.id = $1 RETURNING to_jsonb(old), to_jsonb(new)"
	var ob, nb []byte
	if err := w.tx.QueryRow(ctx, sqlText, args...).Scan(&ob, &nb); err != nil {
		return nil, nil, fmt.Errorf("更新记录: %w", err)
	}
	w.refCache.invalidate(o, id)
	if old, err = query.RecordJSON(o, ob); err != nil {
		return nil, nil, err
	}
	cur, err = query.RecordJSON(o, nb)
	return old, cur, err
}

// changedColumns 返回 rec 与 old 不同的业务列。
func changedColumns(o *model.Object, old, rec map[string]any) []string {
	var out []string
	for _, c := range columns(o) {
		a, _ := json.Marshal(old[c])
		b, _ := json.Marshal(rec[c])
		if string(a) != string(b) {
			out = append(out, c)
		}
	}
	return out
}

// ---- 历史与事件 ----

// evt 是一次记录变更的历史与事件（第 15、16 步）。
type evt struct {
	action     string // 历史 action
	event      string // 事件 record.<event>
	id         uuid.UUID
	old, cur   map[string]any
	actor      uuid.UUID
	transition string         // 流转名（历史 transition 列）
	data       map[string]any // 事件 data 的附加内容（流转的 transition、from、to、input）
	// changes 非空时代替 old → cur 的全部差异（汇总重算只含汇总与重算的公式字段）。
	changes map[string][2]any
}

// record 执行第 15、16 步：写变更历史（对象启用历史时）与 outbox 事件。
func (s *Service) record(ctx context.Context, w *wctx, o *model.Object, ev evt) error {
	ch := ev.changes
	if ch == nil {
		ch = history.Changes(o, ev.old, ev.cur, !s.d.ShowSensitiveHistory)
	}
	if o.History && len(ch) > 0 {
		if err := history.Insert(ctx, w.tx, w.app.SysSchema(), history.Entry{ID: s.d.NewID(), ObjectID: o.ID, RecordID: ev.id, At: w.now,
			ActorID: ev.actor, ClientID: w.call.Principal.ClientID, Action: ev.action, Transition: ev.transition, Changes: ch, TraceID: w.call.RequestID}); err != nil {
			return err
		}
	}
	data := map[string]any{"actor": map[string]any{"id": ev.actor.String(), "clientId": w.call.Principal.ClientID}}
	switch ev.event {
	case "updated":
		data["record"] = maskEncrypted(o, ev.cur)
		if ev.changes != nil {
			data["changes"] = history.ByName(o, unmasked(o, ev.changes, ev.old, ev.cur))
		} else {
			data["changes"] = history.ByName(o, history.Changes(o, ev.old, ev.cur, false))
		}
	case "deleted":
		data["record"] = maskEncrypted(o, ev.old)
	default:
		data["record"] = maskEncrypted(o, ev.cur)
	}
	for k, v := range ev.data {
		data[k] = v
	}
	return s.emit(ctx, w, o, "record."+ev.event, data)
}

// unmasked 返回 ch 涉及字段的未掩码新旧值（事件中的 changes 不掩码）。
func unmasked(o *model.Object, ch map[string][2]any, old, cur map[string]any) map[string][2]any {
	full := history.Changes(o, old, cur, false)
	out := map[string][2]any{}
	for k := range ch {
		if v, ok := full[k]; ok {
			out[k] = v
		}
	}
	return out
}

// emit 写 outbox 并 NOTIFY store.ChannelOutbox（第 5.7.2 节、第 11.2 节）。
func (s *Service) emit(ctx context.Context, w *wctx, o *model.Object, typ string, data map[string]any) error {
	if w.noEvents {
		return nil
	}
	id := s.d.NewID()
	ev := map[string]any{
		"specversion":     "1.0",
		"id":              id.String(),
		"source":          "zeokeel://" + w.app.DeploymentID + "/" + w.app.Key,
		"type":            reverseGroup(w.app.APIGroup) + "." + typ,
		"subject":         w.app.Key + "/" + o.Name,
		"time":            w.now.UTC().Format(time.RFC3339Nano),
		"datacontenttype": "application/json",
		"data":            data,
	}
	if w.noAutomation {
		ev["zeokeelnoautomation"] = true
	}
	// 流程链深度（第 5.7.2、11.4.3 节）：由流程发起的调用在 ctx 中带深度，写入扩展属性；用户直接操作不带（视为 0）。
	if d := contract.ChainDepth(ctx); d > 0 {
		ev["zeokeeldepth"] = d
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("编码事件: %w", err)
	}
	// 写 outbox 与 NOTIFY 合成一条语句（ADR-537）；NOTIFY 随事务提交送达。
	if _, err := w.tx.Exec(ctx, "WITH o AS (INSERT INTO "+query.Ident(w.app.SysSchema(), "outbox")+" (id, event, created_at) VALUES ($1, $2, $3) RETURNING 1)"+
		" SELECT pg_notify($4, $5) FROM o", id, b, w.now, store.ChannelOutbox, w.app.Ref()); err != nil {
		return fmt.Errorf("写 outbox: %w", err)
	}
	return nil
}

// reverseGroup 把 API 组名按 "." 分段逆序拼接（第 00 章）。
func reverseGroup(g string) string {
	parts := strings.Split(g, ".")
	slices.Reverse(parts)
	return strings.Join(parts, ".")
}

// systemContext 在同一事务中临时切换为系统上下文（第 7.3 节），fn 结束后恢复当前用户的会话变量。
func (s *Service) systemContext(ctx context.Context, w *wctx, fn func() error) error {
	set := func(user string, roles, depts []string) error { return setSession(ctx, w.tx, user, roles, depts) }
	if w.sysDepth > 0 {
		w.sysDepth++
		defer func() { w.sysDepth-- }()
		return fn()
	}
	if err := set(contract.SystemUserID.String(), []string{store.RoleAdminID}, nil); err != nil {
		return fmt.Errorf("切换系统上下文: %w", err)
	}
	w.sysDepth++
	ferr := fn()
	w.sysDepth--
	sess := w.session()
	if err := set(sess.UserID, sess.RoleIDs, sess.DeptIDs); err != nil {
		return errors.Join(ferr, fmt.Errorf("恢复会话变量: %w", err))
	}
	return ferr
}

// setSession 设置事务级会话变量 zeokeel.user_id / role_ids / dept_ids（第 7.3 节第 4 步）。
func setSession(ctx context.Context, tx pgx.Tx, user string, roles, depts []string) error {
	_, err := tx.Exec(ctx, `SELECT set_config('`+brand.SessionVar("user_id")+`', $1, true), set_config('`+brand.SessionVar("role_ids")+`', $2, true), set_config('`+brand.SessionVar("dept_ids")+`', $3, true)`,
		user, arrayLiteral(roles), arrayLiteral(depts))
	return err
}

func arrayLiteral(v []string) string {
	q := make([]string, len(v))
	for i, s := range v {
		q[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
	}
	return "{" + strings.Join(q, ",") + "}"
}

// checkRestrict 检查 onDelete = restrict 的引用（第 7.8 节）：存在未删除的子记录时拒绝，返回子对象和数量。
// 在系统上下文中计数（子记录可能对当前用户不可见）。
func (s *Service) checkRestrict(ctx context.Context, w *wctx, o *model.Object, ids []uuid.UUID) error {
	var msgs []string
	details := map[string]any{}
	err := s.systemContext(ctx, w, func() error {
		for _, rf := range w.app.Referencing(o.Name) {
			if onDelete(rf) != "restrict" {
				continue
			}
			var n int64
			if err := w.tx.QueryRow(ctx, "SELECT count(*) FROM "+query.Ident(w.app.Schema(), rf.Object.Name)+" c WHERE c."+query.Ident(rf.Field.Name)+
				" = ANY($1) AND c.deleted_at IS NULL", ids).Scan(&n); err != nil {
				return fmt.Errorf("检查引用 %s.%s: %w", rf.Object.Name, rf.Field.Name, err)
			}
			if n > 0 {
				msgs = append(msgs, fmt.Sprintf("%s（%s）%d 条", rf.Object.Title, rf.Object.Name, n))
				details[rf.Object.Name+"."+rf.Field.Name] = n
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(msgs) > 0 {
		e := contract.Errorf(contract.CodeRuleViolated, "存在引用该记录的未删除数据：%s", strings.Join(msgs, "，"))
		e.Details = map[string]any{"references": details}
		return e
	}
	return nil
}

func onDelete(rf model.RefField) string {
	if rf.Field.Ref == nil || rf.Field.Ref.OnDelete == "" {
		return "restrict"
	}
	return rf.Field.Ref.OnDelete
}

// onDelete 执行第 14 步删除语义：setNull 在系统上下文中置空（actor 为 system）；cascade 递归软删除（最多 1000 条）。
func (s *Service) onDelete(ctx context.Context, w *wctx, o *model.Object, ids []uuid.UUID) ([]cascadedRef, error) {
	var cascaded []cascadedRef
	type level struct {
		o   *model.Object
		ids []uuid.UUID
	}
	queue := []level{{o, ids}}
	err := s.systemContext(ctx, w, func() error {
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, rf := range w.app.Referencing(cur.o.Name) {
				child := rf.Object
				switch onDelete(rf) {
				case "setNull":
					rows, err := s.childIDs(ctx, w, child, rf.Field, cur.ids)
					if err != nil {
						return err
					}
					for _, id := range rows {
						old, nw, err := s.update(ctx, w, child, id, map[string]any{}, []string{rf.Field.Name}, "", contract.SystemUserID, false)
						if err != nil {
							return err
						}
						if err := s.afterWrite(ctx, w, child, evt{action: "update", event: "updated", id: id, old: old, cur: nw, actor: contract.SystemUserID}); err != nil {
							return err
						}
					}
				case "cascade":
					rows, err := s.childIDs(ctx, w, child, rf.Field, cur.ids)
					if err != nil {
						return err
					}
					// 组成明细随父记录删除：不计入级联上限（行数受 maxItems 约束）、不列入 cascaded，
					// 对正在删除的父记录的汇总直接丢弃（ADR-060）
					comp := child.Parent != nil && child.Parent.Parent == cur.o && child.Parent.FK == rf.Field.Name
					if !comp && len(cascaded)+len(rows) > maxCascade {
						return contract.Errorf(contract.CodeRuleViolated, "级联删除超过 %d 条，请使用批量删除", maxCascade)
					}
					if err := s.checkRestrict(ctx, w, child, rows); err != nil {
						return err
					}
					saved := w.composed
					if comp {
						ids := map[uuid.UUID]bool{}
						for _, pid := range cur.ids {
							ids[pid] = true
						}
						w.composed = &composedCtx{parent: cur.o, ids: ids, deferred: map[*model.Field]bool{}, drop: true}
					}
					err = s.cascadeDelete(ctx, w, child, rows, comp, &cascaded)
					w.composed = saved
					if err != nil {
						return err
					}
					if len(rows) > 0 {
						queue = append(queue, level{child, rows})
					}
				}
			}
		}
		return nil
	})
	return cascaded, err
}

// cascadeDelete 软删除级联的子记录 rows；comp 为 true（组成明细）时不列入 cascaded。
func (s *Service) cascadeDelete(ctx context.Context, w *wctx, child *model.Object, rows []uuid.UUID, comp bool, cascaded *[]cascadedRef) error {
	for _, id := range rows {
		old, nw, err := s.update(ctx, w, child, id, nil, nil, "deleted_at = now(), deleted_by = $2", w.actor, false)
		if err != nil {
			return err
		}
		if err := s.afterWrite(ctx, w, child, evt{action: "delete", event: "deleted", id: id, old: old, cur: nw, actor: w.actor}); err != nil {
			return err
		}
		if !comp {
			*cascaded = append(*cascaded, cascadedRef{Object: child.Name, ID: id.String()})
		}
	}
	return nil
}

// childIDs 返回引用 ids 的未删除子记录（按 ID 升序加锁，避免死锁）。
func (s *Service) childIDs(ctx context.Context, w *wctx, child *model.Object, f *model.Field, ids []uuid.UUID) ([]uuid.UUID, error) {
	rows, err := w.tx.Query(ctx, "SELECT c.id FROM "+query.Ident(w.app.Schema(), child.Name)+" c WHERE c."+query.Ident(f.Name)+
		" = ANY($1) AND c.deleted_at IS NULL ORDER BY c.id FOR UPDATE", ids)
	if err != nil {
		return nil, fmt.Errorf("查询子记录 %s: %w", child.Name, err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// checkParents 检查恢复的记录引用的父记录未被删除（第 7.8 节），在系统上下文中查询。
func (s *Service) checkParents(ctx context.Context, w *wctx, rec map[string]any) error {
	var bad []string
	err := s.systemContext(ctx, w, func() error {
		for _, f := range w.o.Fields {
			if f.Type != model.TypeRef || f.Ref == nil || f.Ref.CrossApp() || rec[f.Name] == nil {
				continue // 跨应用引用不检查目标记录（第 5.5.3 节）
			}
			parent := w.app.Object(f.Ref.Object)
			if parent == nil {
				continue
			}
			var deleted bool
			err := w.tx.QueryRow(ctx, "SELECT p.deleted_at IS NOT NULL FROM "+query.Ident(w.app.Schema(), parent.Name)+" p WHERE p.id = $1",
				fmt.Sprint(rec[f.Name])).Scan(&deleted)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("检查父记录 %s: %w", f.Name, err)
			}
			if deleted {
				bad = append(bad, f.Name)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(bad) > 0 {
		return contract.Errorf(contract.CodeRuleViolated, "引用的父记录已删除，请先恢复：%s", strings.Join(bad, ", "))
	}
	return nil
}
