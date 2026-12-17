package mcpserver

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const protocolMRTR = "2026-07-28"

// supportsURLElicitation 按请求读取客户端能力（规格第 10.10.1 节：不缓存到连接上）。
// req 为空（Tasks 适配器自行处理的请求）时视为不支持，确认降级为 isError 文本。
func supportsURLElicitation(req *mcp.CallToolRequest) bool {
	if req == nil || req.ProtocolVersion() < protocolMRTR {
		return false
	}
	caps := req.ClientCapabilities()
	return caps != nil && caps.Elicitation != nil && caps.Elicitation.URL != nil
}

// confirmationResult 返回确认指引（规格第 10.6.3 节第 2 步）：
// 客户端声明了 elicitation.url 时返回 MRTR input_required（URL elicitation + 签名的 requestState），否则返回 isError 文本。
func (h *Handler) confirmationResult(req *mcp.CallToolRequest, e *contract.Error) *mcp.CallToolResult {
	str := func(k string) string { s, _ := e.Details[k].(string); return s }
	confirmURL, idStr, expiresAt := str("confirmUrl"), str("confirmationId"), str("expiresAt")
	if id, err := uuid.Parse(idStr); err == nil && confirmURL != "" && h.codec != nil && supportsURLElicitation(req) {
		exp, err := time.Parse(time.RFC3339, expiresAt)
		if err != nil {
			exp = h.now().Add(10 * time.Minute)
		}
		if state, err := h.codec.encode(id, exp); err == nil {
			return &mcp.CallToolResult{
				InputRequests: mcp.InputRequestMap{"confirm": &mcp.ElicitParams{
					Mode:          "url",
					Message:       "该操作需要您在浏览器中确认",
					URL:           confirmURL,
					ElicitationID: idStr,
				}},
				RequestState: state,
			}
		}
	}
	return flatError("请在浏览器中打开链接确认", map[string]any{
		"code": contract.CodeConfirmationRequired, "confirmUrl": confirmURL, "confirmationId": idStr, "expiresAt": expiresAt,
	})
}

// retryConfirmation 处理带 requestState 的重试（规格第 10.6.3 节第 5 步）。
// 签名、exp、身份或能力任一不符时返回 ok=false，调用方按无 requestState 的新请求处理。
func (h *Handler) retryConfirmation(ctx context.Context, rc *requestCtx, req *mcp.CallToolRequest, t *ToolSpec) (*mcp.CallToolResult, bool, error) {
	state := req.Params.RequestState
	if state == "" || h.codec == nil || h.opts.Confirmations == nil {
		return nil, false, nil
	}
	id, err := h.codec.decode(state, h.now())
	if err != nil {
		return nil, false, nil
	}
	c, err := h.opts.Confirmations.GetConfirmation(ctx, id)
	if err != nil || c.UserID != rc.principal.UserID || c.ClientID != rc.principal.ClientID || c.CapabilityID != t.CapabilityID {
		return nil, false, nil
	}
	res, err := h.awaitConfirmation(ctx, rc, req, t, c)
	return res, true, err
}

// awaitConfirmation 在确认仍未决定时最多等待 ConfirmWait；带 progressToken 时每 ProgressEvery 发一次进度通知。
// 仍未决定时返回 confirmation_pending，不再次返回 URL elicitation。
func (h *Handler) awaitConfirmation(ctx context.Context, rc *requestCtx, req *mcp.CallToolRequest, t *ToolSpec, c *Confirmation) (*mcp.CallToolResult, error) {
	start := h.now()
	deadline := start.Add(h.opts.ConfirmWait)
	token := req.Params.GetProgressToken()
	lastProgress, sent := start, 0
	for {
		switch c.Status {
		case ConfirmationExecuted:
			app, snap := rc.origin(t)
			return mapResult(c.Result, app, snap, h.snapshotKey), nil
		case ConfirmationRejected:
			return errorResult(confirmationError(contract.CodeForbidden, "用户拒绝了该操作", c)), nil
		case ConfirmationExpired:
			return errorResult(confirmationError(contract.CodeConflict, "确认已过期，请重新发起", c)), nil
		case ConfirmationFailed:
			if c.Error != nil {
				return errorResult(c.Error), nil
			}
			return errorResult(confirmationError(contract.CodeInternal, "执行失败，请重新发起", c)), nil
		}
		now := h.now()
		if !now.Before(deadline) {
			return flatError("用户尚未在确认页做出决定，可稍后用 confirmation_get 查询结果", map[string]any{
				"code": contract.CodeConfirmationPending, "confirmationId": c.ID.String(),
			}), nil
		}
		if token != nil && now.Sub(lastProgress) >= h.opts.ProgressEvery {
			sent++
			lastProgress = now
			_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
				ProgressToken: token, Progress: float64(sent), Message: "等待用户在浏览器中确认",
			})
		}
		timer := time.NewTimer(min(h.opts.ConfirmPoll, deadline.Sub(now)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		next, err := h.opts.Confirmations.GetConfirmation(ctx, c.ID)
		if err != nil {
			return errorResult(contract.AsError(err)), nil
		}
		c = next
	}
}

func confirmationError(code contract.Code, msg string, c *Confirmation) *contract.Error {
	return &contract.Error{Code: code, Message: msg, Details: map[string]any{"confirmationId": c.ID.String(), "status": string(c.Status)}}
}
