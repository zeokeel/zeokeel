package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// 结构化页面动作（第 21.10.2 节，ADR-471）：协议 v1 的 pageAction / pageActionResult 帧，插件用 chrome.debugger（CDP）执行。
//
//   - 只读动作（read / screenshot / wait / scroll）只写活动时间线；
//   - 写操作（click / type / select / press）由平台计算动作摘要（digest）并登记标签页保护记录：动作引发的提交/修改请求
//     按第 20.6.5 节逐次确认（插件 confirm_request 引用本次 requestId 与摘要，走保护期确认路径），动作本身写平台审计；
//   - back / close 写平台审计（close 只能关闭助理打开的标签页，插件端校验）。

// PageAction 名称。
const (
	PageActionRead       = "read"
	PageActionScreenshot = "screenshot"
	PageActionWait       = "wait"
	PageActionClick      = "click"
	PageActionType       = "type"
	PageActionSelect     = "select"
	PageActionPress      = "press"
	PageActionScroll     = "scroll"
	PageActionBack       = "back"
	PageActionClose      = "close"

	maxPageActionArgsBytes = 64 * 1024
)

// bounded: 只读常量表，初始化后不再写入。
var pageActions = map[string]struct {
	write   bool
	audit   bool
	timeout time.Duration
}{
	PageActionRead:       {timeout: 30 * time.Second},
	PageActionScreenshot: {timeout: 70 * time.Second},
	PageActionWait:       {timeout: 45 * time.Second},
	PageActionScroll:     {timeout: 30 * time.Second},
	PageActionClick:      {write: true, audit: true, timeout: 60 * time.Second},
	PageActionType:       {write: true, audit: true, timeout: 60 * time.Second},
	PageActionSelect:     {write: true, audit: true, timeout: 60 * time.Second},
	PageActionPress:      {write: true, audit: true, timeout: 60 * time.Second},
	PageActionBack:       {audit: true, timeout: 30 * time.Second},
	PageActionClose:      {audit: true, timeout: 30 * time.Second},
}

// IsPageWriteAction 报告动作是否为写操作（需要站点授权，引发的提交请求逐次确认）。
func IsPageWriteAction(action string) bool { return pageActions[action].write }

// PageActionRequest 是一次结构化页面动作。
type PageActionRequest struct {
	UserID         uuid.UUID
	SessionID      string
	TaskID         string
	TabID          int
	ExpectedOrigin string
	Action         string
	// Args 是动作参数（JSON 对象，插件按动作校验：ref / text / value / key / mode / for …）。
	Args json.RawMessage
	// Purpose 是给员工看的说明（写操作引发的请求确认卡片显示），如「点击「提交」」。
	Purpose string
}

// PageActionResult 是动作结果：Data 为插件返回的 data 对象。
type PageActionResult struct {
	Data       json.RawMessage
	URL        string
	Title      string
	DurationMS int
}

// pageActionSummary 是写入审计与确认卡片的动作描述（type 的文字只记长度，避免把口令写进审计）。
func pageActionSummary(action string, args json.RawMessage) string {
	var m map[string]any
	_ = json.Unmarshal(args, &m)
	if action == PageActionType {
		if t, ok := m["text"].(string); ok {
			m["text"] = fmt.Sprintf("<%d 个字符>", utf8.RuneCountInString(t))
		}
	}
	b, _ := json.Marshal(m)
	return "page." + action + " " + string(b)
}

// PageAction 在员工浏览器的标签页上执行一个结构化动作。
func (b *Bridge) PageAction(ctx context.Context, in PageActionRequest) (PageActionResult, error) {
	spec, ok := pageActions[in.Action]
	if !ok {
		return PageActionResult{}, &Error{Code: CodeInvalidRequest, Message: "未知的页面动作：" + in.Action}
	}
	if in.TabID <= 0 {
		return PageActionResult{}, &Error{Code: CodeInvalidRequest, Message: "tabId 必须是正整数"}
	}
	origin := NormalizeOrigin(in.ExpectedOrigin)
	if origin == "" {
		return PageActionResult{}, &Error{Code: CodeInvalidRequest, Message: "expectedOrigin 必须是 http(s) 来源（不带路径）"}
	}
	if err := validateTaskID(in.TaskID); err != nil {
		return PageActionResult{}, &Error{Code: CodeInvalidRequest, Message: err.Error()}
	}
	args := in.Args
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	var probe map[string]json.RawMessage
	if len(args) > maxPageActionArgsBytes || json.Unmarshal(args, &probe) != nil || probe == nil {
		return PageActionResult{}, &Error{Code: CodeInvalidRequest, Message: "args 必须是不超过 64KB 的 JSON 对象"}
	}
	reqID, err := newRequestID()
	if err != nil {
		return PageActionResult{}, &Error{Code: CodeInternal, Message: "生成 requestId 失败", Err: err}
	}
	summary := pageActionSummary(in.Action, args)
	digest := ScriptSHA256(summary)
	purpose := truncateText(in.Purpose, 200)

	b.mu.Lock()
	s, _, aerr := b.ownedConnLocked(in.UserID, in.SessionID)
	if aerr != nil {
		b.mu.Unlock()
		return PageActionResult{}, aerr
	}
	if !IsAllowedPageURL(origin+"/", s.blockedHosts) {
		b.mu.Unlock()
		return PageActionResult{}, &Error{Code: CodeSiteForbidden, Message: "该网站在浏览器站点黑名单中（或是平台自身页面），禁止操作", URL: origin}
	}
	if serr := s.stoppedErrLocked(in.TaskID); serr != nil {
		b.mu.Unlock()
		return PageActionResult{}, serr
	}
	s.noteTaskLocked(in.TaskID)
	if busy, ok := s.tabBusy[in.TabID]; ok {
		b.mu.Unlock()
		return PageActionResult{}, &Error{Code: CodeTabBusy, Message: "该标签页正在执行另一个动作（" + busy + "）", TabID: in.TabID}
	}
	s.tabBusy[in.TabID] = reqID
	if spec.write {
		// 动作引发的提交/修改请求与保护期内的残留请求一样，按本记录校验并逐次确认（ADR-192、ADR-471）。
		if s.guards == nil {
			s.guards = make(map[int]*tabGuard)
		}
		s.guards[in.TabID] = &tabGuard{requestID: reqID, script: summary, scriptSHA: digest, origin: origin, taskID: in.TaskID, purpose: purpose}
	}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if s.tabBusy[in.TabID] == reqID {
			delete(s.tabBusy, in.TabID)
		}
		b.mu.Unlock()
	}()

	frame := map[string]any{"tabId": in.TabID, "expectedOrigin": origin, "action": in.Action, "args": args}
	if spec.write {
		frame["digest"] = digest
	}
	started := time.Now()
	raw, _, callErr := b.simpleCallID(ctx, in.UserID, in.SessionID, "pageAction", reqID, frame, spec.timeout)
	ended := time.Now()

	var out PageActionResult
	if callErr == nil {
		var msg struct {
			Data       json.RawMessage `json:"data"`
			URL        string          `json:"url"`
			Title      string          `json:"title"`
			TabID      int             `json:"tabId"`
			DurationMS int             `json:"durationMs"`
		}
		if jerr := json.Unmarshal(raw, &msg); jerr != nil || (msg.TabID != 0 && msg.TabID != in.TabID) {
			callErr = &Error{Code: CodeInvalidMessage, Message: "插件返回的页面动作结果格式非法"}
		} else {
			if len(msg.Data) == 0 || string(msg.Data) == "null" {
				msg.Data = json.RawMessage(`{}`)
			}
			out = PageActionResult{Data: msg.Data, URL: truncateText(msg.URL, MaxRequestURLBytes), Title: truncateText(msg.Title, 300), DurationMS: msg.DurationMS}
		}
	}

	rec := AuditRecord{Kind: AuditKindAction, Action: "page_" + in.Action, At: ended, UserID: in.UserID, TaskID: in.TaskID,
		SessionID: in.SessionID, Origin: origin, URL: out.URL, TabID: in.TabID, RequestID: reqID, Script: summary, ScriptSHA256: digest,
		DurationMS: int(ended.Sub(started).Milliseconds())}
	if callErr != nil {
		var be *Error
		code := CodeInternal
		if errors.As(callErr, &be) {
			code = be.Code
		}
		rec.Outcome = auditOutcomeForError(code)
		rec.ErrorCode = code
		rec.ErrorMessage = errorMessageOf(be)
	} else {
		rec.Outcome = OutcomeOK
		rec.Result = mustMarshalJSON(map[string]any{"url": out.URL, "title": out.Title})
	}
	if spec.audit {
		if aerr := b.opts.Auditor.WriteBrowserAudit(ctx, rec); aerr != nil {
			b.logger.Error("写入浏览器页面动作审计失败", "action", in.Action, "error", aerr)
			return PageActionResult{}, &Error{Code: CodeAuditFailed, Message: "写入浏览器动作审计失败", Err: aerr}
		}
	}
	b.addActivity(b.activityEntry(rec, rec.Result))
	if callErr != nil {
		return PageActionResult{}, callErr
	}
	return out, nil
}
