package platform

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 批量确认（第 23.5.4.1 节，ADR-387、388）：一批对外动作只确认一次。
//   - pending_confirmation.kind = batch，args 冻结整批 items，args_hash 为规范化后的 SHA-256，执行前复核；
//   - 执行器按名称在进程内注册（RegisterBatchExecutor），不是能力、不经 registry；
//   - 同意后在后台逐项执行，每项完成即写回 item_results（界面据此显示进度），全部结束后回灌 Agent 任务一次；
//   - 会话内免确认：同意时勾选则把 ruleKey 记在对话上，之后同键的批量确认直接执行（decided_via = rule）。

//go:embed confirm_batch.sql
var confirmBatchSQLText string

var confirmBatchSQL = parseNamedSQL(confirmBatchSQLText)

func batchQ(name string) string { return namedQ(confirmBatchSQL, "confirm_batch.sql", name) }

const (
	// ConfirmationKindSingle / ConfirmationKindBatch 是 pending_confirmation.kind。
	ConfirmationKindSingle = "single"
	ConfirmationKindBatch  = "batch"

	// 决定来源（pending_confirmation.decided_via，ADR-389）。
	DecidedViaUI     = "ui"
	DecidedViaWechat = "wechat"
	DecidedViaRule   = "rule"

	batchCapabilityPrefix = "platform.batch."
	batchMaxItems         = 200
	batchItemTimeout      = 2 * time.Minute
	batchStaleAfter       = 5 * time.Minute
	batchMaxInstruction   = 2000
)

// 逐项结果状态。
const (
	BatchItemPending = "pending"
	BatchItemDone    = "done"
	BatchItemFailed  = "failed"
)

// BatchItem 是批量确认中的一项：Target / Content / Diff 供确认卡展示，Payload 是执行器的冻结参数（不展示）。
type BatchItem struct {
	Target  string          `json:"target"`
	Content string          `json:"content"`
	Diff    string          `json:"diff,omitempty"`
	Payload json.RawMessage `json:"payload"`
}

// BatchRun 是执行器执行某一项时的上下文。
type BatchRun struct {
	ConfirmationID uuid.UUID
	UserID         uuid.UUID
	TaskID         uuid.UUID
	Index          int
	Via            string // ui | wechat | rule
}

// BatchExecutor 逐项执行冻结的批量确认；返回的错误消息即该项的失败原因（业务语言，员工可见）。
type BatchExecutor interface {
	ExecuteBatchItem(ctx context.Context, run BatchRun, item BatchItem) error
}

// BatchConfirmationInput 是创建批量确认的入参。
type BatchConfirmationInput struct {
	UserID   uuid.UUID
	TaskID   uuid.UUID // 发起的 Agent 任务（确认冻结 client_id = agent:<任务>）
	Executor string
	Title    string // "通过飞书发送 12 条消息"
	Action   string // 动作词，按钮与进度用："发送"；空时为 "执行"
	Identity string // "以你本人的名义发送"
	Note     string // 卡片底部小字，如 "钉钉以本人身份发出的消息不能撤回"
	// RuleKey 非空时确认卡提供 "这次对话里，再发给这些人不用问我"；键由执行器一方计算（连接器 + 目标集合）。
	RuleKey   string
	RuleLabel string
	// AutoApprove 为 true 时不等员工确认，直接按规则执行（助理免确认，ADR-500；记为 decided_via = rule）。
	AutoApprove bool
	Items       []BatchItem
}

// BatchCreated 是创建结果：Ruled 时已按会话规则直接执行，Status 为逐项结果。
type BatchCreated struct {
	ConfirmationID uuid.UUID
	Ruled          bool
	Status         *BatchStatus
}

// BatchItemResult 是一项的执行结果。
type BatchItemResult struct {
	Index  int        `json:"index"`
	Target string     `json:"target,omitempty"`
	Status string     `json:"status"`
	Error  string     `json:"error,omitempty"`
	At     *time.Time `json:"at,omitempty"`
}

// BatchStatus 是批量确认的状态与逐项结果。
type BatchStatus struct {
	ID         uuid.UUID          `json:"id"`
	Status     ConfirmationStatus `json:"status"`
	DecidedVia string             `json:"decidedVia,omitempty"`
	Total      int                `json:"total"`
	Succeeded  int                `json:"succeeded"`
	Failed     int                `json:"failed"`
	Items      []BatchItemResult  `json:"items"`
}

// batchArgs 是冻结在 pending_confirmation.args 里的整批内容。
type batchArgs struct {
	Executor  string      `json:"executor"`
	Title     string      `json:"title"`
	Action    string      `json:"action,omitempty"`
	Identity  string      `json:"identity,omitempty"`
	Note      string      `json:"note,omitempty"`
	RuleKey   string      `json:"ruleKey,omitempty"`
	RuleLabel string      `json:"ruleLabel,omitempty"`
	Items     []BatchItem `json:"items"`
}

// batchRule 是对话上的一条会话内免确认规则。
type batchRule struct {
	Key   string    `json:"key"`
	Label string    `json:"label,omitempty"`
	At    time.Time `json:"at"`
}

type batchExecutors struct {
	mu sync.RWMutex
	m  map[string]BatchExecutor
}

// RegisterBatchExecutor 注册批量确认执行器（启动时调用；同名覆盖）。
func (s *Service) RegisterBatchExecutor(name string, ex BatchExecutor) {
	s.batch.mu.Lock()
	defer s.batch.mu.Unlock()
	if s.batch.m == nil {
		s.batch.m = map[string]BatchExecutor{}
	}
	s.batch.m[name] = ex
}

func (s *Service) batchExecutor(name string) BatchExecutor {
	s.batch.mu.RLock()
	defer s.batch.mu.RUnlock()
	return s.batch.m[name]
}

// BatchConfirmationRequired 是工具调用遇到批量确认时返回给 Agent 循环的错误：
// 与 registry 的 confirmation_required 相同（details.confirmationId），任务据此进入等待（ADR-295）。
func BatchConfirmationRequired(id uuid.UUID) error {
	e := contract.Errorf(contract.CodeConfirmationRequired, "需要员工确认这一批操作")
	e.Details = map[string]any{"confirmationId": id.String()}
	return e
}

// canonicalJSON 规范化 JSON（对象键排序、去空白、数字原样），使写入 jsonb 再读出后哈希不变。
func canonicalJSON(raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage(`{}`), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	b, err := json.Marshal(v)
	return b, err
}

// batchHash 返回整批内容的规范化哈希。
func batchHash(a batchArgs) (string, []byte, error) {
	cp := a
	cp.Items = make([]BatchItem, len(a.Items))
	for i, it := range a.Items {
		p, err := canonicalJSON(it.Payload)
		if err != nil {
			return "", nil, fmt.Errorf("第 %d 项执行参数不是合法 JSON: %w", i+1, err)
		}
		it.Payload = p
		cp.Items[i] = it
	}
	b, err := json.Marshal(cp)
	if err != nil {
		return "", nil, err
	}
	return hashOf(b), b, nil
}

func parseBatchArgs(raw json.RawMessage) (batchArgs, error) {
	var a batchArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, fmt.Errorf("解析批量确认内容: %w", err)
	}
	return a, nil
}

// IsBatchCapability 报告确认的能力 ID 是否是批量确认。
func IsBatchCapability(capID string) bool { return strings.HasPrefix(capID, batchCapabilityPrefix) }

// batchTitleFromPreview 取预览第一段（批量确认的标题）。
func batchTitleFromPreview(preview string) string {
	title, _, _ := strings.Cut(strings.TrimSpace(preview), "\n")
	return strings.TrimSpace(title)
}

// batchPreview 是批量确认的预览：第一段标题，之后是名单摘要（"待我处理"、通知与微信摘要使用）。
func batchPreview(a batchArgs) string {
	names := make([]string, 0, 3)
	for i, it := range a.Items {
		if i >= 3 {
			break
		}
		names = append(names, it.Target)
	}
	who := strings.Join(names, "、")
	if len(a.Items) > 3 {
		who += fmt.Sprintf(" 等 %d 项", len(a.Items))
	}
	return a.Title + "\n\n对象：" + who
}

func (a batchArgs) action() string {
	if strings.TrimSpace(a.Action) != "" {
		return a.Action
	}
	return "执行"
}

// CreateBatchConfirmation 冻结并创建批量确认（第 23.5.4.1 节）。对话里已有同键规则时直接执行并返回逐项结果。
func (s *Service) CreateBatchConfirmation(ctx context.Context, in BatchConfirmationInput) (*BatchCreated, error) {
	in.Title = strings.TrimSpace(in.Title)
	switch {
	case s.batchExecutor(in.Executor) == nil:
		return nil, contract.Errorf(contract.CodeUnavailable, "这类批量操作暂不可用（执行器未启用）")
	case in.Title == "":
		return nil, validation("title", reasonRequired, "批量确认需要标题")
	case len(in.Items) == 0:
		return nil, validation("items", reasonRequired, "批量确认至少要有一项")
	case len(in.Items) > batchMaxItems:
		return nil, validation("items", reasonInvalid, fmt.Sprintf("一批最多 %d 项，请分批提交", batchMaxItems))
	}
	for i, it := range in.Items {
		if strings.TrimSpace(it.Target) == "" {
			return nil, validation(fmt.Sprintf("items[%d].target", i), reasonRequired, "每一项都要有对象名称")
		}
	}
	a := batchArgs{Executor: in.Executor, Title: in.Title, Action: strings.TrimSpace(in.Action), Identity: strings.TrimSpace(in.Identity),
		Note: strings.TrimSpace(in.Note), RuleKey: strings.TrimSpace(in.RuleKey), RuleLabel: strings.TrimSpace(in.RuleLabel), Items: in.Items}
	hash, body, err := batchHash(a)
	if err != nil {
		return nil, validation("items", reasonInvalid, err.Error())
	}
	id := s.d.NewID()
	now := s.d.Now()
	ruled := false
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, in.TaskID, true)
		if err != nil {
			return err
		}
		if task.UserID != in.UserID {
			return notFound("任务")
		}
		if task.State.IsTerminal() {
			return contract.Errorf(contract.CodeConflict, "任务已结束，不能再发起确认")
		}
		if a.RuleKey != "" && task.ConversationID != uuid.Nil {
			var raw []byte
			if err := tx.QueryRow(ctx, batchQ("conversation_batch_rules"), task.ConversationID, in.UserID).Scan(&raw); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("读取会话规则: %w", err)
			}
			ruled = batchRulesHave(raw, a.RuleKey)
		}
		if in.AutoApprove {
			ruled = true // 助理免确认（ADR-500）
		}
		status, via, decided := ConfirmationPending, any(nil), any(nil)
		if ruled {
			status, via, decided = ConfirmationApproved, DecidedViaRule, now
		}
		origin := any(nil)
		if task.Origin != "" {
			origin = string(task.Origin)
		}
		_, err = tx.Exec(ctx, batchQ("batch_insert"), id, in.UserID, "agent:"+in.TaskID.String(), batchCapabilityPrefix+in.Executor, body, hash,
			jsonStringBytes(batchPreview(a)), string(status), now, now.Add(WaitingConfirmationTTL), origin, via, decided)
		if err != nil {
			return fmt.Errorf("创建批量确认: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := &BatchCreated{ConfirmationID: id, Ruled: ruled}
	if ruled {
		conf, err := s.GetConfirmation(ctx, id)
		if err != nil {
			return nil, err
		}
		s.runBatch(ctx, conf, DecidedViaRule, nil, false)
		if out.Status, err = s.BatchConfirmationResults(ctx, id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func jsonStringBytes(v string) []byte {
	b, _ := json.Marshal(v)
	return b
}

func batchRulesHave(raw []byte, key string) bool {
	var rules []batchRule
	if len(raw) == 0 || json.Unmarshal(raw, &rules) != nil {
		return false
	}
	for _, r := range rules {
		if r.Key == key {
			return true
		}
	}
	return false
}

// rememberBatchRule 把规则记到确认所属任务的对话上（已存在时不重复）。
func (s *Service) rememberBatchRule(ctx context.Context, conf *PendingConfirmation, a batchArgs) error {
	taskID, ok := agentTaskIDFromClientID(conf.ClientID)
	if !ok || a.RuleKey == "" {
		return nil
	}
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		task, err := s.loadTaskTx(ctx, tx, taskID, false)
		if err != nil || task.ConversationID == uuid.Nil {
			return err
		}
		var raw []byte
		if err := tx.QueryRow(ctx, batchQ("conversation_batch_rules_lock"), task.ConversationID, conf.UserID).Scan(&raw); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("读取会话规则: %w", err)
		}
		if batchRulesHave(raw, a.RuleKey) {
			return nil
		}
		var rules []batchRule
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &rules)
		}
		rules = append(rules, batchRule{Key: a.RuleKey, Label: a.RuleLabel, At: s.d.Now().UTC()})
		b, _ := json.Marshal(rules)
		if _, err := tx.Exec(ctx, batchQ("conversation_batch_rules_set"), task.ConversationID, conf.UserID, string(b)); err != nil {
			return fmt.Errorf("保存会话规则: %w", err)
		}
		return nil
	})
}

// batchResults 合并冻结内容与已写回的结果，得到每一项的当前状态。
func batchResults(a batchArgs, raw json.RawMessage) []BatchItemResult {
	out := make([]BatchItemResult, len(a.Items))
	for i, it := range a.Items {
		out[i] = BatchItemResult{Index: i, Target: it.Target, Status: BatchItemPending}
	}
	var got []BatchItemResult
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &got)
	}
	for _, r := range got {
		if r.Index >= 0 && r.Index < len(out) {
			r.Target = out[r.Index].Target
			out[r.Index] = r
		}
	}
	return out
}

func countBatch(items []BatchItemResult) (succeeded, failed int) {
	for _, r := range items {
		switch r.Status {
		case BatchItemDone:
			succeeded++
		case BatchItemFailed:
			failed++
		}
	}
	return succeeded, failed
}

// BatchConfirmationResults 返回批量确认的状态与逐项结果。
func (s *Service) BatchConfirmationResults(ctx context.Context, id uuid.UUID) (*BatchStatus, error) {
	conf, err := s.GetConfirmation(ctx, id)
	if err != nil {
		return nil, err
	}
	if conf == nil || conf.Kind != ConfirmationKindBatch {
		return nil, notFound("批量确认")
	}
	a, err := parseBatchArgs(conf.Args)
	if err != nil {
		return nil, err
	}
	items := batchResults(a, conf.ItemResults)
	ok, bad := countBatch(items)
	return &BatchStatus{ID: conf.ID, Status: conf.EffectiveStatus(s.d.Now()), DecidedVia: conf.DecidedVia, Total: len(items),
		Succeeded: ok, Failed: bad, Items: items}, nil
}

// startBatch 在后台逐项执行（同意、重试后调用；请求结束不影响执行）。
func (s *Service) startBatch(ctx context.Context, conf *PendingConfirmation, via string, only []int, resume bool) {
	run.Go(context.WithoutCancel(ctx), "confirm-batch", func(c context.Context) error {
		s.runBatch(c, conf, via, only, resume)
		return nil
	}, func(name string, err error) {
		s.d.Logger.Error("批量确认执行异常", "confirmationId", conf.ID.String(), "error", err)
	})
}

// runBatch 逐项执行（only 为空表示全部尚未执行的项），写回结果、审计，结束后（resume 时）回灌 Agent 任务。
func (s *Service) runBatch(ctx context.Context, conf *PendingConfirmation, via string, only []int, resume bool) {
	a, perr := parseBatchArgs(conf.Args)
	taskID, isAgent := agentTaskIDFromClientID(conf.ClientID)
	abort := "" // 非空：不执行，未执行的项都按此原因失败
	if perr != nil {
		abort = "内容无法读取，没有执行"
	} else if h, _, err := batchHash(a); err != nil || h != conf.ArgsHash {
		abort = "内容与确认时不一致，没有执行"
	}
	var release func()
	if resume && isAgent && abort == "" {
		rel, err := s.reserveAgentExecution(ctx, taskID, conf.ID.String(), newAgentExecutionToken("confirmation", conf.ID.String(), s.d.Now()))
		if err != nil {
			abort = "任务已不在等待这项确认，没有执行"
		} else {
			release = rel
		}
	}
	if release != nil {
		defer release()
	}
	ex := s.batchExecutor(a.Executor)
	if abort == "" && ex == nil {
		abort = "这类批量操作暂不可用，没有执行"
	}
	pending := map[int]bool{}
	if len(only) > 0 {
		for _, i := range only {
			pending[i] = true
		}
	} else {
		for _, r := range batchResults(a, conf.ItemResults) {
			if r.Status == BatchItemPending {
				pending[r.Index] = true
			}
		}
	}
	for i, it := range a.Items {
		if !pending[i] {
			continue
		}
		status, msg := BatchItemDone, ""
		if abort != "" {
			status, msg = BatchItemFailed, abort
		} else {
			ictx, cancel := context.WithTimeout(ctx, batchItemTimeout)
			err := ex.ExecuteBatchItem(ictx, BatchRun{ConfirmationID: conf.ID, UserID: conf.UserID, TaskID: taskID, Index: i, Via: via}, it)
			cancel()
			if err != nil {
				status, msg = BatchItemFailed, batchErrorText(err)
			}
		}
		if err := s.recordBatchItem(ctx, conf, a, i, status, msg, via); err != nil {
			s.d.Logger.Warn("写回批量确认结果失败", "confirmationId", conf.ID.String(), "index", i, "error", err)
		}
	}
	st, agentResult, err := s.finishBatch(ctx, conf.ID)
	if err != nil {
		s.d.Logger.Warn("结束批量确认失败", "confirmationId", conf.ID.String(), "error", err)
		return
	}
	if resume && isAgent && st != nil {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		s.resumeAgentConfirmation(rctx, conf, agentResult, st.Succeeded == 0)
		cancel()
	}
	if via == DecidedViaWechat && st != nil {
		s.wechatBatchResult(ctx, conf, a, st)
	}
}

// batchErrorText 把执行器错误转成员工可读的原因（contract.Error 取消息，其余取最外层文字）。
func batchErrorText(err error) string {
	var ce *contract.Error
	if errors.As(err, &ce) && ce.Message != "" {
		return truncRunes(ce.Message, 200)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "执行超时"
	}
	return truncRunes(err.Error(), 200)
}

// recordBatchItem 写回一项结果与审计（同一事务）。
func (s *Service) recordBatchItem(ctx context.Context, conf *PendingConfirmation, a batchArgs, index int, status, msg, via string) error {
	now := s.d.Now()
	return s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var raw []byte
		if err := tx.QueryRow(ctx, batchQ("batch_results_lock"), conf.ID).Scan(&raw); err != nil {
			return err
		}
		var got []BatchItemResult
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &got)
		}
		at := now.UTC()
		r := BatchItemResult{Index: index, Status: status, Error: msg, At: &at}
		replaced := false
		for i := range got {
			if got[i].Index == index {
				got[i], replaced = r, true
			}
		}
		if !replaced {
			got = append(got, r)
		}
		b, _ := json.Marshal(got)
		if _, err := tx.Exec(ctx, batchQ("batch_results_set"), conf.ID, string(b), now); err != nil {
			return err
		}
		am := map[string]any{
			"confirmationId": conf.ID, "executor": a.Executor, "index": index + 1, "target": a.Items[index].Target,
			"via": via, "status": status, "error": msg,
		}
		// 执行器可在 payload.audit 里放审计要点（如连接器名、命令词，不含正文），记入 detail（ADR-408）。
		var pa struct {
			Audit map[string]any `json:"audit"`
		}
		if json.Unmarshal(a.Items[index].Payload, &pa) == nil && len(pa.Audit) > 0 {
			am["detail"] = pa.Audit
		}
		args, _ := json.Marshal(am)
		ch := string(contract.ChannelAgent)
		client := conf.ClientID
		uid := conf.UserID
		outcome := "ok"
		if status != BatchItemDone {
			outcome = "error"
		}
		if _, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
			ID: s.d.NewID(), At: now, UserID: &uid, ClientID: &client, Channel: &ch, CapabilityID: "platform.confirmation.batch.execute",
			Outcome: outcome, Args: args, ResultSummary: args,
		}); err != nil {
			return fmt.Errorf("写批量执行审计: %w", err)
		}
		return nil
	})
}

// finishBatch 汇总并结束（approved → executed / failed），返回状态与回灌给助理的结果。
func (s *Service) finishBatch(ctx context.Context, id uuid.UUID) (*BatchStatus, json.RawMessage, error) {
	st, err := s.BatchConfirmationResults(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	final := ConfirmationExecuted
	if st.Succeeded == 0 {
		final = ConfirmationFailed
	}
	sum, _ := json.Marshal(map[string]any{"total": st.Total, "succeeded": st.Succeeded, "failed": st.Failed})
	agentResult := batchAgentResult(st)
	err = s.platformWrite(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, batchQ("batch_finish"), id, string(final), string(sum), string(agentResult), s.d.Now())
		return err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("结束批量确认: %w", err)
	}
	st.Status = final
	return st, agentResult, nil
}

// batchAgentResult 是回灌给助理的结果：成功 N 条、失败 M 条及原因（不含内容正文）。
func batchAgentResult(st *BatchStatus) json.RawMessage {
	items := make([]map[string]any, 0, len(st.Items))
	for _, r := range st.Items {
		m := map[string]any{"target": r.Target, "status": r.Status}
		if r.Error != "" {
			m["error"] = r.Error
		}
		items = append(items, m)
	}
	m := map[string]any{"total": st.Total, "succeeded": st.Succeeded, "failed": st.Failed, "items": items}
	if st.Succeeded == 0 {
		m = map[string]any{"error": map[string]any{"code": "batch_failed", "message": fmt.Sprintf("这一批 %d 项都没有执行成功", st.Total)},
			"total": st.Total, "succeeded": 0, "failed": st.Failed, "items": items}
	}
	b, _ := json.Marshal(m)
	return b
}

// AgentConfirmationModifiedResult 是员工要求修改（作废本确认）时回灌给模型的结果。
func AgentConfirmationModifiedResult(instruction string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{
		"code":    "confirmation_modified",
		"message": "员工没有同意这项操作，给了新的指示：" + instruction + "。请按新指示调整后再请员工确认，不要直接执行原来的内容。",
	}})
	return b
}

// retryFailedBatch 只重试失败项（ADR-387），不再回灌任务。
func (s *Service) confirmationRetryFailed(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	conf, err := s.loadOwnConfirmation(ctx, c)
	if err != nil {
		return nil, err
	}
	if conf.Kind != ConfirmationKindBatch {
		return nil, validation("id", reasonInvalid, "只有批量操作可以重试失败的项")
	}
	a, err := parseBatchArgs(conf.Args)
	if err != nil {
		return nil, err
	}
	var failed []int
	for _, r := range batchResults(a, conf.ItemResults) {
		if r.Status == BatchItemFailed {
			failed = append(failed, r.Index)
		}
	}
	if len(failed) == 0 || (conf.Status != ConfirmationExecuted && conf.Status != ConfirmationFailed) {
		return nil, contract.Errorf(contract.CodeConflict, "没有可以重试的失败项")
	}
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		tag, err := tx.Exec(ctx, batchQ("batch_retry"), conf.ID, s.d.Now())
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, contract.Errorf(contract.CodeConflict, "这批操作正在执行，请稍后再试")
		}
		return &outcome{Value: map[string]any{"id": conf.ID, "status": ConfirmationApproved, "retrying": len(failed)}}, nil
	})
	if err != nil || res.Replayed {
		return res, err
	}
	s.startBatch(ctx, conf, DecidedViaUI, failed, false)
	return res, nil
}

// finishInterruptedBatch 是清理任务对中断的批量确认的处理：未执行的项记 "执行中断"，然后按规则结束。
func (s *Service) finishInterruptedBatch(ctx context.Context, c *PendingConfirmation) (ConfirmationStatus, error) {
	a, err := parseBatchArgs(c.Args)
	if err != nil {
		return "", err
	}
	for _, r := range batchResults(a, c.ItemResults) {
		if r.Status == BatchItemPending {
			if err := s.recordBatchItem(ctx, c, a, r.Index, BatchItemFailed, "执行中断，可以重试失败的", c.DecidedVia); err != nil {
				return "", err
			}
		}
	}
	st, _, err := s.finishBatch(ctx, c.ID)
	if err != nil {
		return "", err
	}
	return st.Status, nil
}

// batchView 是确认页 / 对话卡片的批量详情（不含执行参数）。
func batchView(conf *PendingConfirmation) (string, map[string]any, error) {
	a, err := parseBatchArgs(conf.Args)
	if err != nil {
		return "", nil, err
	}
	main := mainBatchContent(a.Items)
	results := batchResults(a, conf.ItemResults)
	items := make([]map[string]any, 0, len(a.Items))
	differ := 0
	for i, it := range a.Items {
		d := it.Content != main
		if d {
			differ++
		}
		m := map[string]any{"index": i, "target": it.Target, "content": it.Content, "differs": d, "status": results[i].Status}
		if it.Diff != "" {
			m["diff"] = it.Diff
		}
		if results[i].Error != "" {
			m["error"] = results[i].Error
		}
		items = append(items, m)
	}
	ok, bad := countBatch(results)
	out := map[string]any{
		"action": a.action(), "total": len(a.Items), "mainContent": main, "differCount": differ, "items": items,
		"succeeded": ok, "failed": bad, "ruleAvailable": a.RuleKey != "",
	}
	for k, v := range map[string]string{"identity": a.Identity, "note": a.Note, "ruleLabel": a.RuleLabel} {
		if v != "" {
			out[k] = v
		}
	}
	return a.Title, out, nil
}

// mainBatchContent 取出现次数最多的内容（并列取先出现的）作为正文。
func mainBatchContent(items []BatchItem) string {
	count := map[string]int{}
	best, bestN := "", 0
	for _, it := range items {
		count[it.Content]++
	}
	for _, it := range items {
		if n := count[it.Content]; n > bestN {
			best, bestN = it.Content, n
		}
	}
	return best
}
