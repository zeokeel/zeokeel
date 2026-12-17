package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// MCP Tasks 扩展（io.modelcontextprotocol/tasks，规格第 10.10.3 节，M5）。go-sdk v1.9.1 不支持，且未知方法
// 在进入 SDK 中间件之前就被拒绝，因此适配器在 HTTP 层（认证与 scope 检查之后、交给 SDK 之前）自行处理：
// 带 task 参数的 job 能力 tools/call、tasks/get、tasks/result、tasks/cancel。task ID 即任务 ID（platform.job.id）。
const (
	extTasks           = "io.modelcontextprotocol/tasks"
	metaRelatedTask    = "io.modelcontextprotocol/related-task"
	taskPollInterval   = 2 * time.Second
	taskTTL            = 7 * 24 * time.Hour // succeeded / cancelled 任务的保留期（第 11.1.2 节）
	codeHeaderMismatch = -32020
)

// JobStatus 是 platform.job.status（第 11.1.1 节）。
type JobStatus string

const (
	JobQueued    JobStatus = "queued"
	JobRunning   JobStatus = "running"
	JobSucceeded JobStatus = "succeeded"
	JobFailed    JobStatus = "failed"
	JobCancelled JobStatus = "cancelled"
)

func (s JobStatus) terminal() bool { return s == JobSucceeded || s == JobFailed || s == JobCancelled }

// taskStatus 把任务状态映射为 MCP task 状态。
func (s JobStatus) taskStatus() string {
	switch s {
	case JobSucceeded:
		return "completed"
	case JobFailed:
		return "failed"
	case JobCancelled:
		return "cancelled"
	}
	return "working"
}

// JobProgress 是 platform.job.progress。
type JobProgress struct {
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
	Message string `json:"message,omitempty"`
}

// Job 是一个应用任务的视图（<app>.job.get 的结果）。
type Job struct {
	ID        string
	Status    JobStatus
	Progress  *JobProgress
	Result    *contract.Result // Status = succeeded
	Error     *contract.Error  // Status = failed（可为空）
	CreatedAt time.Time
	UpdatedAt time.Time
}

// JobService 读取与取消应用任务。cmd/zeokeel 用调用管道实现：分别调用 <app>.job.get / <app>.job.cancel
// （所有权检查见第 11.1.1 节）。不存在或无权访问返回 contract.CodeNotFound / CodeForbidden；
// 取消已结束的任务返回 contract.CodeConflict。
type JobService interface {
	GetJob(ctx context.Context, p *contract.Principal, app, jobID string) (*Job, error)
	CancelJob(ctx context.Context, p *contract.Principal, app, jobID string) (*Job, error)
}

// tasksEnabled 报告端点是否提供 Tasks 扩展（应用端点且配置了 JobService）。
func (h *Handler) tasksEnabled(app string) bool { return app != "" && h.opts.Jobs != nil }

func tasksCapability() map[string]any {
	return map[string]any{"cancel": map[string]any{}, "requests": map[string]any{"tools": map[string]any{"call": map[string]any{}}}}
}

type taskJSON struct {
	TaskID        string         `json:"taskId"`
	Status        string         `json:"status"`
	StatusMessage string         `json:"statusMessage,omitempty"`
	CreatedAt     string         `json:"createdAt"`
	LastUpdatedAt string         `json:"lastUpdatedAt"`
	TTL           int64          `json:"ttl"`
	PollInterval  int64          `json:"pollInterval"`
	Meta          map[string]any `json:"_meta,omitempty"`
}

func (h *Handler) taskOf(j *Job) *taskJSON {
	t := &taskJSON{TaskID: j.ID, Status: j.Status.taskStatus(), CreatedAt: j.CreatedAt.UTC().Format(time.RFC3339),
		LastUpdatedAt: j.UpdatedAt.UTC().Format(time.RFC3339), TTL: taskTTL.Milliseconds(), PollInterval: taskPollInterval.Milliseconds()}
	if p := j.Progress; p != nil {
		t.StatusMessage = fmt.Sprintf("已完成 %d/%d", p.Done, p.Total)
		if p.Message != "" {
			t.StatusMessage = fmt.Sprintf("%s（%d/%d）", p.Message, p.Done, p.Total)
		}
		t.Meta = map[string]any{reverseGroup(h.opts.APIGroup) + "/progress": p}
	}
	if j.Status == JobFailed && j.Error != nil {
		t.StatusMessage = j.Error.Message
	}
	return t
}

// taskScopes 返回 tasks/* 需要的 scope：get / result 按 <app>.job.get，cancel 按 <app>.job.cancel。
func (ts *toolset) taskScopes(method string) ([]string, bool) {
	switch method {
	case "tasks/get", "tasks/result":
		if t, ok := ts.byCap[ts.app+".job.get"]; ok {
			return scopesOf(t, ts.baseScope), true
		}
		return []string{ts.baseScope}, true
	case "tasks/cancel":
		if t, ok := ts.byCap[ts.app+".job.cancel"]; ok {
			return scopesOf(t, ts.baseScope), true
		}
		return []string{"app:" + ts.app + ":write"}, true
	}
	return nil, false
}

type rpcMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Task      json.RawMessage `json:"task"`
		TaskID    *string         `json:"taskId"`
	} `json:"params"`
}

func writeRPC(w http.ResponseWriter, status int, id json.RawMessage, result any, rpcErr *jsonrpc.Error) {
	msg := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		e := map[string]any{"code": rpcErr.Code, "message": rpcErr.Message}
		if len(rpcErr.Data) > 0 {
			e["data"] = rpcErr.Data
		}
		msg["error"] = e
	} else {
		msg["result"] = result
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(msg)
}

// serveTask 处理 Tasks 扩展的请求；返回 false 时交给 SDK。只处理单条（非批量）请求。
func (h *Handler) serveTask(w http.ResponseWriter, r *http.Request, rc *requestCtx, m *rpcMessage) bool {
	if m == nil || !h.tasksEnabled(rc.app) || len(m.ID) == 0 {
		return false
	}
	switch m.Method {
	case "tasks/get", "tasks/result", "tasks/cancel":
	case "tools/call":
		if len(m.Params.Task) == 0 || string(m.Params.Task) == "null" {
			return false
		}
	default:
		return false
	}
	// 请求头与请求体一致性（2026-07-28；不一致时与 SDK 相同返回 400 + -32020）。
	if hm := r.Header.Get("Mcp-Method"); hm != "" && hm != m.Method {
		writeRPC(w, http.StatusBadRequest, m.ID, nil, &jsonrpc.Error{Code: codeHeaderMismatch, Message: "Mcp-Method 请求头与请求体不一致"})
		return true
	}
	if m.Method == "tools/call" {
		return h.createTask(w, r, rc, m)
	}
	if m.Params.TaskID == nil || *m.Params.TaskID == "" {
		writeRPC(w, http.StatusOK, m.ID, nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "缺少 taskId"})
		return true
	}
	ctx, id := r.Context(), *m.Params.TaskID
	var (
		result any
		err    error
	)
	switch m.Method {
	case "tasks/get":
		var j *Job
		if j, err = h.opts.Jobs.GetJob(ctx, rc.principal, rc.app, id); err == nil {
			result = h.taskOf(j)
		}
	case "tasks/cancel":
		var j *Job
		if j, err = h.opts.Jobs.CancelJob(ctx, rc.principal, rc.app, id); err == nil {
			result = h.taskOf(j)
		}
	case "tasks/result":
		result, err = h.taskResult(ctx, rc, id)
		if ctx.Err() != nil {
			return true // 客户端断开即取消（第 10.10.1 节）
		}
	}
	if err != nil {
		writeRPC(w, http.StatusOK, m.ID, nil, taskError(err))
		return true
	}
	writeRPC(w, http.StatusOK, m.ID, result, nil)
	return true
}

func taskError(err error) *jsonrpc.Error {
	e := contract.AsError(err)
	switch e.Code {
	case contract.CodeNotFound, contract.CodeForbidden:
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "任务不存在"}
	case contract.CodeConflict:
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "任务已结束，不能取消"}
	case contract.CodeInvalidInput:
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: e.Message}
	}
	data, _ := json.Marshal(e)
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: e.Message, Data: data}
}

// taskResult 阻塞到任务结束（客户端断开即返回），返回底层 tools/call 的结果。
func (h *Handler) taskResult(ctx context.Context, rc *requestCtx, id string) (*mcp.CallToolResult, error) {
	for {
		j, err := h.opts.Jobs.GetJob(ctx, rc.principal, rc.app, id)
		if err != nil {
			return nil, err
		}
		if j.Status.terminal() {
			var res *mcp.CallToolResult
			switch j.Status {
			case JobSucceeded:
				res = mapResult(j.Result, rc.app, rc.view.SnapshotNo, h.snapshotKey)
			case JobFailed:
				e := j.Error
				if e == nil {
					e = contract.Errorf(contract.CodeInternal, "任务失败")
				}
				res = errorResult(e)
			default:
				res = errorResult(contract.Errorf(contract.CodeConflict, "任务已取消"))
			}
			if res.Meta == nil {
				res.Meta = mcp.Meta{}
			}
			res.Meta[metaRelatedTask] = map[string]any{"taskId": id}
			return res, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(h.opts.ConfirmPoll):
		}
	}
}

// createTask 处理带 task 参数的 tools/call：目标是 job 能力（直接或经 catalog_invoke）时创建任务并返回
// CreateTaskResult；否则交给 SDK 按普通调用处理（task 参数被忽略）。
func (h *Handler) createTask(w http.ResponseWriter, r *http.Request, rc *requestCtx, m *rpcMessage) bool {
	name, args := m.Params.Name, m.Params.Arguments
	viaCatalog := false
	t, ok := rc.tools.direct[name]
	if !ok && name == toolCatalogInvoke && rc.tools.progressive {
		var in struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(orEmpty(args), &in) != nil {
			return false
		}
		t, ok = rc.tools.catalog[in.Name]
		args, viaCatalog = in.Arguments, true
	}
	if !ok || t.Kind != contract.KindJob {
		return false
	}
	if hn := r.Header.Get("Mcp-Name"); r.Header.Get("Mcp-Method") != "" && decodeName(hn) != name {
		writeRPC(w, http.StatusBadRequest, m.ID, nil, &jsonrpc.Error{Code: codeHeaderMismatch, Message: "Mcp-Name 请求头与请求体不一致"})
		return true
	}
	if viaCatalog { // 直接调用的 scope 已由中间件检查；catalog_invoke 的目标在这里检查（与 catalogInvoke 相同）
		if required := scopesOf(t, rc.tools.baseScope); !scopeSatisfied(rc.principal.Scopes, required) {
			writeRPC(w, http.StatusOK, m.ID, errorResult(&contract.Error{Code: contract.CodeInsufficientScope,
				Message: fmt.Sprintf("令牌的 scope 不足，调用 %s 需要 %s", t.Name, weakestScope(required))}), nil)
			return true
		}
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	res, err := h.opts.Registry.Invoke(r.Context(), rc.principal, t.CapabilityID, args)
	if err != nil {
		e := contract.AsError(err)
		out := errorResult(e)
		if e.Code == contract.CodeConfirmationRequired {
			out = h.confirmationResult(nil, e)
		}
		writeRPC(w, http.StatusOK, m.ID, out, nil)
		return true
	}
	if v, ok := res.Value.(map[string]any); ok {
		if jobID, ok := v["jobId"].(string); ok && jobID != "" {
			if j, err := h.opts.Jobs.GetJob(r.Context(), rc.principal, rc.app, jobID); err == nil {
				writeRPC(w, http.StatusOK, m.ID, map[string]any{"task": h.taskOf(j)}, nil)
				return true
			}
		}
	}
	writeRPC(w, http.StatusOK, m.ID, mapResult(res, rc.app, rc.view.SnapshotNo, h.snapshotKey), nil)
	return true
}

// decodeName 解码 Base64 哨兵格式 "=?base64?…?="（SEP-2243）。
func decodeName(v string) string {
	if s, ok := strings.CutPrefix(v, "=?base64?"); ok {
		if s, ok = strings.CutSuffix(s, "?="); ok {
			if b, err := base64.StdEncoding.DecodeString(s); err == nil && utf8.Valid(b) {
				return string(b)
			}
		}
	}
	return v
}
