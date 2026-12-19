package browser

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/run"
)

// StartSessionRequest 是创建浏览器桥会话的参数。
type StartSessionRequest struct {
	UserID uuid.UUID
	TaskID string
	// BlockedHosts 是平台设置 browser.site_blocklist 的归一化快照；nil 时使用 Options.BlockedHosts（两者都无则拒绝创建）。
	BlockedHosts []string
	// TTL 覆盖默认会话有效期（0 使用 Options.SessionTTL）。
	TTL time.Duration
}

// SessionInfo 是 StartSession 的结果；Token 只返回一次，ConnectURL 只含公开的 sessionId。
type SessionInfo struct {
	SessionID  string
	Token      string
	ConnectURL string
	ExpiresAt  time.Time
}

// EvaluateRequest 是平台/Agent 侧发起一次页面脚本执行的参数。
type EvaluateRequest struct {
	SessionID string
	// UserID 是调用者（必须是会话所有者；只有本人可操作自己的浏览器会话）。
	UserID uuid.UUID
	// TaskID 可选：覆盖会话绑定的 taskId（写入审计/活动）；为空时使用会话创建时的 taskId。
	TaskID string
	// RequestID 可选：为空时由 Bridge 生成；会话内去重（重复返回 duplicate_request）。
	RequestID string
	// TabID 必须是正整数（不允许回退到活动标签页）。
	TabID int
	// ExpectedOrigin 是平台授权的来源（http/https，不带路径/查询/片段）；末尾斜杠与默认端口会被归一化。
	ExpectedOrigin string
	// Script 是要在页面执行的完整 JS（≤2MB UTF-8；平台自行计算 SHA-256 并保存全文供审计）。
	Script string
	// TimeoutMS 是单次执行超时（1–30000 毫秒；0 取默认 30000）。
	TimeoutMS int
	// Purpose 是给员工看的业务说明（Agent 工具传入，如"读取客户列表"）；进确认卡，不影响执行。
	Purpose string
	// Granted：调用方已取得员工对该站点的授权（助理任务在对话中询问，ADR-293）；桥不再询问 Confirmer，
	// 仍先写 browser_grant 审计（reason = task_grant）再执行。
	Granted bool
}

// EvaluateResult 是一次成功执行的结果（失败以 *Error 返回）。
type EvaluateResult struct {
	RequestID    string
	Value        json.RawMessage
	TypeName     string
	URL          string
	Title        string
	TabID        int
	ScriptSHA256 string
	DurationMS   int
	At           time.Time
}

// ---------------------------------------------------------------------------
// Evaluate：平台/Agent 侧发起一次页面脚本执行
// ---------------------------------------------------------------------------

// Evaluate 向指定会话的扩展下发一条 evaluate 指令并等待结果（第 20.6.5 节）。
//
// 安全边界（服务端强制，与扩展侧互为纵深）：
//   - 调用者必须是会话所有者；
//   - expectedOrigin 必须是合法 http(s) 来源且不在站点黑名单（硬禁止协议直接被拒绝）；
//   - 首次对某个 origin 执行需经 Confirmer 做域级授权（写入 browser_grant 审计后才生效）；
//   - 同一 tab 同时只允许一个动作；requestId 在会话内去重；
//   - 扩展上报的 activity/result/error/confirm_request 与在途请求的 tabId、脚本 SHA-256、URL 来源逐项校验；
//   - 逐次确认通过 Confirmer 决策，未注入确认器、拒绝、超时或错误一律 allow=false，绝不自动放行；
//   - 每条动作写平台审计（完整脚本 + 独立 SHA-256 + URL + 结果 + 用户 + 任务）；审计失败则 fail-closed；
//   - 协议违规（非法消息、SHA/来源/tab 不一致、未知 requestId）吊销会话并断开连接；普通断线/停止清空授权与在途请求。
func (b *Bridge) Evaluate(ctx context.Context, in EvaluateRequest) (*EvaluateResult, error) {
	started := time.Now()

	// 1. 会话、过期与所有权。
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, &Error{Code: CodeSessionClosed, Message: "浏览器桥已关闭"}
	}
	if b.disabled {
		b.mu.Unlock()
		return nil, &Error{Code: CodeDisabled, Message: "管理员已关闭浏览器连接功能"}
	}
	s := b.sessions[in.SessionID]
	if s == nil {
		b.mu.Unlock()
		return nil, &Error{Code: CodeSessionNotFound, Message: "浏览器会话不存在或已过期"}
	}
	if !time.Now().Before(s.expiresAt) {
		c := b.removeSessionLocked(s, CodeSessionExpired, "浏览器会话已过期")
		b.mu.Unlock()
		if c != nil {
			c.shutdown(true)
		}
		return nil, &Error{Code: CodeSessionExpired, Message: "浏览器会话已过期"}
	}
	if in.UserID != s.userID {
		b.mu.Unlock()
		return nil, &Error{Code: CodeForbidden, Message: "只有会话所有者可以操作该浏览器会话"}
	}
	blocked := append([]string(nil), s.blockedHosts...)
	sessionTaskID := s.taskID
	b.mu.Unlock()

	// 2. 输入校验（不通过时不留审计/活动）。
	requestID := in.RequestID
	if requestID == "" {
		id, err := newRequestID()
		if err != nil {
			return nil, &Error{Code: CodeInternal, Message: "生成 requestId 失败", Err: err}
		}
		requestID = id
	} else if _, err := NormalizeRequestID(requestID); err != nil {
		return nil, &Error{Code: CodeInvalidRequest, Message: err.Error()}
	}
	if in.TabID <= 0 {
		return nil, &Error{Code: CodeInvalidRequest, Message: "tabId 必须是正整数（不允许回退到活动标签页）"}
	}
	origin := NormalizeOrigin(in.ExpectedOrigin)
	if origin == "" {
		return nil, &Error{Code: CodeInvalidRequest, Message: "expectedOrigin 必须是 http(s) 来源（不带路径、查询或片段）"}
	}
	if err := ValidateScript(in.Script); err != nil {
		return nil, &Error{Code: CodeInvalidRequest, Message: err.Error()}
	}
	timeoutMS, err := ValidateTimeoutMS(in.TimeoutMS)
	if err != nil {
		return nil, &Error{Code: CodeInvalidRequest, Message: err.Error()}
	}
	taskID := in.TaskID
	if taskID != "" {
		if err := validateTaskID(taskID); err != nil {
			return nil, &Error{Code: CodeInvalidRequest, Message: err.Error()}
		}
	} else {
		taskID = sessionTaskID
	}
	b.mu.Lock()
	serr := s.stoppedErrLocked(taskID)
	if serr == nil {
		s.noteTaskLocked(taskID)
	}
	b.mu.Unlock()
	if serr != nil {
		return nil, serr
	}
	sha := ScriptSHA256(in.Script)
	reqCtx, reqCancel := context.WithCancel(ctx)
	defer reqCancel()
	req := &requestState{
		requestID:      requestID,
		tabID:          in.TabID,
		expectedOrigin: origin,
		script:         in.Script,
		scriptSHA:      sha,
		timeoutMS:      timeoutMS,
		taskID:         taskID,
		purpose:        truncateText(strings.TrimSpace(in.Purpose), 200),
		startedAt:      started,
		done:           make(chan reqOutcome, 1),
		ctx:            reqCtx,
		cancel:         reqCancel,
	}

	// 3. 站点边界（硬禁止已在 NormalizeOrigin 拒绝；黑名单在此拒绝并写拒绝审计，与扩展侧校验互为纵深）。
	if !IsAllowedPageURL(origin, blocked) {
		cause := &Error{Code: CodeSiteForbidden, Message: "目标站点在浏览器站点黑名单中，禁止操作", URL: origin, TabID: in.TabID, ScriptSHA256: sha}
		return nil, b.recordDeniedAction(ctx, s, req, cause)
	}

	// 4. 连接检查与在途请求登记（去重 + 同 tab 互斥）。
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, &Error{Code: CodeSessionClosed, Message: "浏览器桥已关闭"}
	}
	if b.sessions[in.SessionID] != s || s.closed {
		b.mu.Unlock()
		return nil, &Error{Code: CodeSessionNotFound, Message: "浏览器会话不存在或已过期"}
	}
	if !time.Now().Before(s.expiresAt) {
		c := b.removeSessionLocked(s, CodeSessionExpired, "浏览器会话已过期")
		b.mu.Unlock()
		if c != nil {
			c.shutdown(true)
		}
		return nil, &Error{Code: CodeSessionExpired, Message: "浏览器会话已过期"}
	}
	c := s.conn
	if c == nil {
		b.mu.Unlock()
		return nil, &Error{Code: CodeNotConnected, Message: "浏览器扩展尚未连接或连接已断开"}
	}
	if _, dup := s.requests[requestID]; dup {
		b.mu.Unlock()
		return nil, &Error{Code: CodeDuplicateRequest, Message: "该 requestId 正在执行"}
	}
	if _, dup := s.seenRequests[requestID]; dup {
		b.mu.Unlock()
		return nil, &Error{Code: CodeDuplicateRequest, Message: "该 requestId 已被处理"}
	}
	if busy, ok := s.tabBusy[in.TabID]; ok {
		b.mu.Unlock()
		return nil, &Error{Code: CodeTabBusy, Message: "该标签页正在执行另一个动作（requestId=" + busy + "）"}
	}
	req.conn = c
	s.requests[requestID] = req
	s.tabBusy[in.TabID] = requestID
	s.rememberRequestLocked(requestID)
	_, granted := s.grants[grantKey(taskID, origin)]
	b.mu.Unlock()

	// 5. 域级授权：首次对 origin 执行需单独确认一次；确认通过且审计成功后才写入会话授权。
	if !granted {
		creq := ConfirmationRequest{
			Kind: ConfirmDomainGrant, UserID: s.userID, TaskID: taskID, SessionID: s.id, Origin: origin,
			RequestID: requestID, TabID: in.TabID, URL: origin, Script: in.Script, ScriptSHA256: sha,
			Deadline: time.Now().Add(b.opts.GrantTimeout), Purpose: req.purpose,
		}
		allow, reason := in.Granted, "task_grant"
		if !allow {
			allow, reason = b.askConfirmer(reqCtx, creq)
		}
		if !allow {
			b.releaseAfterAbort(s, req)
			b.addActivity(ActivityEntry{
				At: time.Now(), UserID: s.userID, SessionID: s.id, Action: "grant", URL: origin, Origin: origin,
				TaskID: taskID, ScriptSHA256: sha, ScriptSummary: summarizeScript(in.Script), Outcome: OutcomeDenied,
				Result: mustMarshalJSON(map[string]any{"granted": false, "origin": origin, "reason": reason}),
			})
			code := CodeDomainNotGranted
			msg := "域级授权未通过（" + confirmReasonText(reason) + "）"
			if reason == "cancelled" {
				code = CodeCancelled
				msg = "调用方已取消域级授权确认"
			}
			return nil, b.recordDeniedAction(ctx, s, req, &Error{Code: code, Message: msg, URL: origin, TabID: in.TabID, ScriptSHA256: sha})
		}
		grantAt := time.Now()
		// 授权审计前先确认会话/连接仍然有效：断线/停止/过期发生在等待确认期间时不得写“授权成功”审计（审计阻断项）。
		b.mu.Lock()
		stillActive := !b.closed && b.sessions[s.id] == s && s.conn == c && !s.closed && time.Now().Before(s.expiresAt)
		b.mu.Unlock()
		if !stillActive {
			b.releaseAfterAbort(s, req)
			b.addActivity(ActivityEntry{
				At: grantAt, UserID: s.userID, SessionID: s.id, Action: "grant", URL: origin, Origin: origin,
				TaskID: taskID, ScriptSHA256: sha, ScriptSummary: summarizeScript(in.Script), Outcome: OutcomeDenied,
				Result: mustMarshalJSON(map[string]any{"granted": false, "origin": origin, "reason": "session_closed"}),
			})
			return nil, b.recordDeniedAction(ctx, s, req, &Error{Code: CodeSessionClosed, Message: "浏览器会话已关闭或连接已断开", URL: origin, TabID: in.TabID, ScriptSHA256: sha})
		}
		grantRec := AuditRecord{
			Kind: AuditKindGrant, Action: "grant", Outcome: OutcomeOK, At: grantAt, UserID: s.userID, TaskID: taskID,
			SessionID: s.id, Origin: origin, URL: origin, RequestID: requestID,
			Script: in.Script, ScriptSHA256: sha, GrantedAt: grantAt,
			Result: mustMarshalJSON(grantResult(origin, grantAt, in.Granted)),
		}
		if err := b.opts.Auditor.WriteBrowserAudit(ctx, grantRec); err != nil {
			b.logger.Error("写入浏览器域级授权审计失败", "error", err, "origin", origin)
			b.releaseAfterAbort(s, req)
			cause := &Error{Code: CodeAuditFailed, Message: "写入浏览器授权审计失败", URL: origin, TabID: in.TabID, ScriptSHA256: sha, Err: err}
			return nil, b.recordDeniedAction(ctx, s, req, cause)
		}
		// 审计成功后再写入授权；期间会话可能被停止、断开或过期，此时不授权。
		b.mu.Lock()
		active := !b.closed && b.sessions[s.id] == s && s.conn == c && !s.closed && time.Now().Before(s.expiresAt)
		if active {
			s.grants[grantKey(taskID, origin)] = grantAt
		}
		b.mu.Unlock()
		if !active {
			b.releaseAfterAbort(s, req)
			b.addActivity(ActivityEntry{
				At: time.Now(), UserID: s.userID, SessionID: s.id, Action: "grant", URL: origin, Origin: origin,
				TaskID: taskID, ScriptSHA256: sha, ScriptSummary: summarizeScript(in.Script), Outcome: OutcomeDenied,
				Result: mustMarshalJSON(map[string]any{"granted": false, "origin": origin, "reason": "session_closed"}),
			})
			return nil, b.recordDeniedAction(ctx, s, req, &Error{Code: CodeSessionClosed, Message: "浏览器会话已关闭或连接已断开", URL: origin, TabID: in.TabID, ScriptSHA256: sha})
		}
		b.addActivity(ActivityEntry{
			At: grantAt, UserID: s.userID, SessionID: s.id, Action: "grant", URL: origin, Origin: origin,
			TaskID: taskID, ScriptSHA256: sha, ScriptSummary: summarizeScript(in.Script), Outcome: OutcomeOK,
			Result: mustMarshalJSON(map[string]any{"granted": true, "origin": origin, "grantedAt": grantAt}),
		})
	}

	// 6. 下发 evaluate。
	frame := evaluateMessage{Type: "evaluate", RequestID: requestID, TabID: in.TabID, ExpectedOrigin: origin, Script: in.Script, TimeoutMS: timeoutMS}
	// 标签页保护记录（ADR-192）：下发即登记，脚本结束后扩展在保护期内发出的 confirm_request 以此校验。
	b.mu.Lock()
	if s.conn == c && !s.closed {
		if s.guards == nil {
			s.guards = make(map[int]*tabGuard)
		}
		s.guards[in.TabID] = &tabGuard{requestID: requestID, script: in.Script, scriptSHA: sha, origin: origin, taskID: taskID, purpose: req.purpose}
	}
	b.mu.Unlock()
	if err := c.sendJSON(frame); err != nil {
		c.shutdown(false)
		b.releaseAfterAbort(s, req)
		return nil, b.recordDeniedAction(ctx, s, req, &Error{Code: CodeSessionClosed, Message: "向浏览器扩展下发 evaluate 失败", URL: origin, TabID: in.TabID, ScriptSHA256: sha, Err: err})
	}

	// 7. 等待结果：扩展 result/error、调用方取消或桥接层兜底超时（timeoutMs + ResultGrace）。
	// 协议 v1 没有 cancel 指令，取消/兜底超时通过关闭连接让扩展终止在途脚本（fail-closed）。
	timeout := time.Duration(timeoutMS)*time.Millisecond + b.opts.ResultGrace
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var out reqOutcome
	select {
	case out = <-req.done:
	case <-ctx.Done():
		cancelled := &Error{Code: CodeCancelled, Message: "调用方已取消执行", URL: origin, TabID: in.TabID, ScriptSHA256: sha}
		if b.completeRequest(s, req, reqOutcome{err: cancelled}) {
			c.shutdown(true)
			out = reqOutcome{err: cancelled}
		} else {
			out = <-req.done
		}
	case <-timer.C:
		timedOut := &Error{Code: CodeTimeout, Message: "脚本执行超时（桥接层未在时限内收到结果）", URL: origin, TabID: in.TabID, ScriptSHA256: sha}
		if b.completeRequest(s, req, reqOutcome{err: timedOut}) {
			c.shutdown(true)
			out = reqOutcome{err: timedOut}
		} else {
			out = <-req.done
		}
	}
	return b.finishEvaluate(ctx, s, req, out)
}

// finishEvaluate 等在途确认记录、释放请求槽、写动作审计与活动，并返回结果或错误。
func (b *Bridge) finishEvaluate(ctx context.Context, s *session, req *requestState, out reqOutcome) (*EvaluateResult, error) {
	// 先等在途逐次确认协程记录完决策（超时/取消/断线时它们会很快返回并记为拒绝）。
	waitGroupTimeout(&req.confWG, b.opts.ConfirmTimeout+2*time.Second)

	b.mu.Lock()
	confirmations := append([]ConfirmationAudit(nil), req.confirmations...)
	c := req.conn
	b.releaseRequestLocked(s, req)
	b.mu.Unlock()

	ended := time.Now()
	duration := int(ended.Sub(req.startedAt).Milliseconds())
	if duration < 0 {
		duration = 0
	}
	var (
		res        *EvaluateResult
		cause      *Error
		actualURL  string
		outcome    string
		resultJSON json.RawMessage
	)
	if out.result != nil {
		actualURL = out.result.URL
		outcome = OutcomeOK
		resultJSON = buildSuccessResult(out.result.Value, out.result.TypeName, out.result.URL, out.result.Title, out.result.TabID, req.scriptSHA, duration, ended)
		res = &EvaluateResult{
			RequestID: req.requestID, Value: out.result.Value, TypeName: out.result.TypeName, URL: out.result.URL,
			Title: out.result.Title, TabID: out.result.TabID, ScriptSHA256: req.scriptSHA, DurationMS: duration, At: ended,
		}
	} else {
		cause = out.err
		if cause == nil {
			cause = &Error{Code: CodeEvaluationFailed, Message: "未知执行错误"}
		}
		actualURL = cause.URL
		if actualURL == "" {
			actualURL = req.startURL
		}
		if actualURL == "" {
			actualURL = req.expectedOrigin
		}
		outcome = auditOutcomeForError(cause.Code)
		resultJSON = buildErrorResult(cause.Code, cause.Message, actualURL, req.tabID, req.scriptSHA, duration, ended)
	}
	rec := b.actionAuditRecord(s, req, actualURL, outcome, resultJSON, errorCodeOf(cause), errorMessageOf(cause), ended, duration, confirmations)
	if err := b.opts.Auditor.WriteBrowserAudit(ctx, rec); err != nil {
		b.logger.Error("写入浏览器动作审计失败", "error", err, "requestId", req.requestID)
		// fail-closed：未成功审计的动作不能向调用方报告成功，并断开连接避免继续产生未审计动作。
		if c != nil {
			c.shutdown(true)
		}
		failed := &Error{Code: CodeAuditFailed, Message: "写入浏览器动作审计失败", URL: actualURL, TabID: req.tabID, ScriptSHA256: req.scriptSHA, DurationMS: duration, At: ended, Err: err}
		failedJSON := buildErrorResult(CodeAuditFailed, failed.Message, actualURL, req.tabID, req.scriptSHA, duration, ended)
		failedRec := rec
		failedRec.Outcome = OutcomeError
		failedRec.ErrorCode = CodeAuditFailed
		failedRec.ErrorMessage = failed.Message
		failedRec.Result = failedJSON
		b.addActivity(b.activityEntry(failedRec, truncateActivityResult(failedJSON, b.opts.MaxActivityResultBytes)))
		return nil, failed
	}
	b.addActivity(b.activityEntry(rec, truncateActivityResult(resultJSON, b.opts.MaxActivityResultBytes)))
	if res != nil {
		return res, nil
	}
	cause.URL = actualURL
	cause.TabID = req.tabID
	cause.ScriptSHA256 = req.scriptSHA
	cause.DurationMS = duration
	cause.At = ended
	return nil, cause
}

// recordDeniedAction 写一条被拒绝/未执行动作的审计与活动（请求槽已由调用方释放或无需登记）。
// 审计写入失败同样返回 audit_failed（fail-closed）。
func (b *Bridge) recordDeniedAction(ctx context.Context, s *session, req *requestState, cause *Error) error {
	ended := time.Now()
	duration := int(ended.Sub(req.startedAt).Milliseconds())
	if duration < 0 {
		duration = 0
	}
	actualURL := cause.URL
	if actualURL == "" {
		actualURL = req.expectedOrigin
	}
	outcome := auditOutcomeForError(cause.Code)
	resultJSON := buildErrorResult(cause.Code, cause.Message, actualURL, req.tabID, req.scriptSHA, duration, ended)
	rec := b.actionAuditRecord(s, req, actualURL, outcome, resultJSON, errorCodeOf(cause), errorMessageOf(cause), ended, duration, nil)
	if err := b.opts.Auditor.WriteBrowserAudit(ctx, rec); err != nil {
		b.logger.Error("写入浏览器拒绝审计失败", "error", err, "requestId", req.requestID)
		failed := &Error{Code: CodeAuditFailed, Message: "写入浏览器动作审计失败", URL: actualURL, TabID: req.tabID, ScriptSHA256: req.scriptSHA, DurationMS: duration, At: ended, Err: err}
		failedJSON := buildErrorResult(CodeAuditFailed, failed.Message, actualURL, req.tabID, req.scriptSHA, duration, ended)
		failedRec := rec
		failedRec.Outcome = OutcomeError
		failedRec.ErrorCode = CodeAuditFailed
		failedRec.ErrorMessage = failed.Message
		failedRec.Result = failedJSON
		b.addActivity(b.activityEntry(failedRec, truncateActivityResult(failedJSON, b.opts.MaxActivityResultBytes)))
		return failed
	}
	b.addActivity(b.activityEntry(rec, truncateActivityResult(resultJSON, b.opts.MaxActivityResultBytes)))
	cause.URL = actualURL
	cause.TabID = req.tabID
	cause.ScriptSHA256 = req.scriptSHA
	cause.DurationMS = duration
	cause.At = ended
	return cause
}

func (b *Bridge) actionAuditRecord(s *session, req *requestState, actualURL, outcome string, result json.RawMessage, errCode, errMsg string, ended time.Time, durationMS int, confirmations []ConfirmationAudit) AuditRecord {
	return AuditRecord{
		Kind: AuditKindAction, Action: "evaluate", Outcome: outcome, At: ended,
		UserID: s.userID, TaskID: req.taskID, SessionID: s.id, Origin: req.expectedOrigin, URL: actualURL,
		TabID: req.tabID, RequestID: req.requestID, Script: req.script, ScriptSHA256: req.scriptSHA,
		Result: result, ErrorCode: errCode, ErrorMessage: errMsg, DurationMS: durationMS, Confirmations: confirmations,
	}
}

func (b *Bridge) activityEntry(rec AuditRecord, result json.RawMessage) ActivityEntry {
	return ActivityEntry{
		At: rec.At, UserID: rec.UserID, SessionID: rec.SessionID, Action: rec.Action, URL: rec.URL, Origin: rec.Origin,
		Result: result, TaskID: rec.TaskID, ScriptSummary: summarizeScript(rec.Script), ScriptSHA256: rec.ScriptSHA256,
		Outcome: rec.Outcome, DurationMS: rec.DurationMS, TabID: rec.TabID,
	}
}

func errorCodeOf(e *Error) string {
	if e == nil {
		return ""
	}
	return e.Code
}

func errorMessageOf(e *Error) string {
	if e == nil {
		return ""
	}
	return e.Message
}

// auditOutcomeForError 把错误码映射为审计/活动 outcome：安全边界拒绝记 denied，其余执行错误记 error。
func auditOutcomeForError(code string) string {
	switch code {
	case CodeSiteForbidden, CodeDomainNotGranted, CodeOriginMismatch, CodeRequestDenied, CodeForbidden, CodeTabBusy, CodeDuplicateRequest:
		return OutcomeDenied
	}
	return OutcomeError
}

func confirmReasonText(reason string) string {
	switch reason {
	case "no_confirmer":
		return "未配置用户确认器，默认拒绝"
	case "denied":
		return "用户拒绝"
	case "timeout":
		return "确认超时"
	case "cancelled":
		return "确认已取消"
	case "error":
		return "确认服务出错"
	default:
		return reason
	}
}

// askConfirmer 调用注入的 Confirmer，任何异常/超时/未注入都按拒绝处理。返回 (allow, reason)。
func (b *Bridge) askConfirmer(parent context.Context, req ConfirmationRequest) (bool, string) {
	if b.opts.Confirmer == nil {
		return false, "no_confirmer"
	}
	timeout := b.opts.ConfirmTimeout
	if !req.Deadline.IsZero() {
		timeout = time.Until(req.Deadline)
		if timeout <= 0 {
			return false, "timeout"
		}
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	type outcome struct {
		allow bool
		err   error
	}
	ch := make(chan outcome, 1)
	run.Go(ctx, "browser-confirmer", func(ctx context.Context) error {
		allow, err := b.opts.Confirmer.Confirm(ctx, req)
		ch <- outcome{allow: allow, err: err}
		return nil
	}, func(name string, err error) {
		b.logger.Error("浏览器确认协程异常", "name", name, "error", err)
	})
	select {
	case <-ctx.Done():
		if parent.Err() != nil {
			return false, "cancelled"
		}
		return false, "timeout"
	case out := <-ch:
		if out.err != nil {
			// 确认中心在到期时返回 ErrConfirmationExpired；ctx 超时/取消返回对应 context 错误。
			// 统一映射为审计 reason：timeout（到期/超时）、cancelled（调用方取消）、error（其他错误）。
			switch {
			case errors.Is(out.err, ErrConfirmationExpired):
				return false, "timeout"
			case errors.Is(out.err, context.DeadlineExceeded):
				return false, "timeout"
			case errors.Is(out.err, context.Canceled):
				if parent.Err() != nil {
					return false, "cancelled"
				}
				return false, "timeout"
			default:
				return false, "error"
			}
		}
		if !out.allow {
			return false, "denied"
		}
		return true, "allowed"
	}
}

// waitGroupTimeout 最多等待 wg timeout。
func waitGroupTimeout(wg *sync.WaitGroup, timeout time.Duration) {
	done := make(chan struct{})
	run.Go(context.Background(), "browser-confirm-wait", func(context.Context) error {
		wg.Wait()
		close(done)
		return nil
	}, run.LogError)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}
