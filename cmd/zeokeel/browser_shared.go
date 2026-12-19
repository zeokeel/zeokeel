package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/browser"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/run"
)

// 浏览器连接多实例共享（ADR-294）：连接码、在线状态、待确认与跨实例动作中继都在平台库。
// 浏览器插件只连到某一个实例（承接实例）；其他实例收到针对该连接的动作时写入 browser_relay，
// 承接实例每 0.5 秒领取执行并回写结果。未注入 shared（单测）时退回进程内存（单实例语义）。

// browserSharedStore 是 *platform.Service 的共享状态方法子集（测试可替换）。
type browserSharedStore interface {
	BrowserPresence(ctx context.Context, userID uuid.UUID) ([]platform.BrowserConnection, error)
	InsertBrowserConfirmation(ctx context.Context, id string, userID uuid.UUID, kind string, detail json.RawMessage, createdAt, expiresAt time.Time) error
	PendingBrowserConfirmations(ctx context.Context, userID uuid.UUID) ([]platform.SharedBrowserConfirmation, error)
	BrowserConfirmationState(ctx context.Context, id string) (string, error)
	ExpireBrowserConfirmation(ctx context.Context, id string) error
	DecideSharedBrowserConfirmation(ctx context.Context, userID uuid.UUID, id string, allow bool) (string, bool, error)
	EnqueueBrowserRelay(ctx context.Context, r platform.BrowserRelayRequest) (uuid.UUID, error)
	ClaimBrowserRelays(ctx context.Context, instance string) ([]platform.BrowserRelayRequest, error)
	FinishBrowserRelay(ctx context.Context, id uuid.UUID, result json.RawMessage) error
	BrowserRelayResult(ctx context.Context, id uuid.UUID) (json.RawMessage, bool, error)
	PurgeBrowserShared(ctx context.Context) error
}

var _ browserSharedStore = (*platform.Service)(nil)

func (r *browserRuntime) poll() time.Duration {
	if r.pollEvery > 0 {
		return r.pollEvery
	}
	return 500 * time.Millisecond
}

// ---- 待确认 ----

// sharedConfirm 把确认写入平台库并轮询结果；到期 / 取消一律拒绝并标记过期（绝不自动放行）。
func (r *browserRuntime) sharedConfirm(ctx context.Context, req browser.ConfirmationRequest) (bool, error) {
	now := time.Now()
	exp := req.Deadline
	if exp.IsZero() {
		exp = now.Add(20 * time.Second)
	}
	if !exp.After(now) {
		return false, browser.ErrConfirmationExpired
	}
	pageURL := req.URL
	if pageURL == "" {
		pageURL = req.Origin
	}
	id := "bc_" + uuid.Must(uuid.NewV7()).String()
	detail, _ := json.Marshal(platform.BrowserConfirmation{
		Kind: req.Kind, UserID: req.UserID, SessionID: req.SessionID, TaskID: req.TaskID, Origin: req.Origin, URL: pageURL,
		Method: req.Method, ResourceType: req.ResourceType, TabID: req.TabID, Script: req.Script, ScriptSHA256: req.ScriptSHA256,
		Purpose: req.Purpose, AfterScript: req.AfterScript,
	})
	if err := r.shared.InsertBrowserConfirmation(ctx, id, req.UserID, req.Kind, detail, now, exp); err != nil {
		return false, err
	}
	wait, cancel := context.WithDeadline(ctx, exp)
	defer cancel()
	t := time.NewTicker(r.poll())
	defer t.Stop()
	for {
		select {
		case <-wait.Done():
			ectx, ecancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = r.shared.ExpireBrowserConfirmation(ectx, id)
			// 截止前一刻员工可能刚好允许：以库中最终状态为准。
			st, _ := r.shared.BrowserConfirmationState(ectx, id)
			ecancel()
			return st == "allowed", nil
		case <-t.C:
			st, err := r.shared.BrowserConfirmationState(wait, id)
			if err != nil {
				continue
			}
			switch st {
			case "allowed":
				return true, nil
			case "denied", "expired":
				return false, nil
			}
		}
	}
}

func (r *browserRuntime) sharedListConfirmations(ctx context.Context, userID uuid.UUID) ([]platform.BrowserConfirmation, error) {
	rows, err := r.shared.PendingBrowserConfirmations(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]platform.BrowserConfirmation, 0, len(rows))
	for _, row := range rows {
		var c platform.BrowserConfirmation
		if err := json.Unmarshal(row.Detail, &c); err != nil {
			continue
		}
		c.ID, c.Kind, c.UserID, c.CreatedAt, c.ExpiresAt = row.ID, row.Kind, userID, row.CreatedAt, row.ExpiresAt
		out = append(out, c)
	}
	return out, nil
}

// ---- 在线连接 ----

// sharedSessionInstance 返回承接该会话的实例（找不到返回空）。
func (r *browserRuntime) sharedSessionInstance(ctx context.Context, userID uuid.UUID, sessionID string) string {
	cs, err := r.shared.BrowserPresence(ctx, userID)
	if err != nil {
		return ""
	}
	for _, c := range cs {
		if c.SessionID == sessionID {
			return c.Instance
		}
	}
	return ""
}

// ---- 动作中继 ----

// browserRelayCall 是一次中继动作（JSON 写入 browser_relay.request）。
type browserRelayCall struct {
	Kind      string                    `json:"kind"`
	SessionID string                    `json:"sessionId"`
	UserID    uuid.UUID                 `json:"userId"`
	URL       string                    `json:"url,omitempty"`
	TaskID    string                    `json:"taskId,omitempty"`
	DeviceID  uuid.UUID                 `json:"deviceId,omitempty"`
	Evaluate  *platform.BrowserEvaluate `json:"evaluate,omitempty"`
	// PageAction 是结构化页面动作（ADR-471）。
	PageAction *platform.BrowserPageAction `json:"pageAction,omitempty"`
}

type browserRelayReply struct {
	Value json.RawMessage `json:"value,omitempty"`
	Code  string          `json:"code,omitempty"`
	Error string          `json:"error,omitempty"`
}

// routeRemote 判断动作是否需要转给其他实例：本实例承接该会话或未启用共享时返回空。
func (r *browserRuntime) routeRemote(ctx context.Context, userID uuid.UUID, sessionID string) string {
	if r.shared == nil {
		return ""
	}
	if b := r.bridge.Load(); b != nil && b.HasSession(sessionID) {
		return ""
	}
	inst := r.sharedSessionInstance(ctx, userID, sessionID)
	if inst == r.instance {
		return ""
	}
	return inst
}

// relay 把动作写给承接实例并等待结果（最长到 deadline）。
func (r *browserRuntime) relay(ctx context.Context, instance string, call browserRelayCall, deadline time.Time, out any) error {
	raw, _ := json.Marshal(call)
	id, err := r.shared.EnqueueBrowserRelay(ctx, platform.BrowserRelayRequest{Instance: instance, SessionID: call.SessionID,
		UserID: call.UserID, Kind: call.Kind, Request: raw, Deadline: deadline})
	if err != nil {
		return err
	}
	wait, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	t := time.NewTicker(r.poll())
	defer t.Stop()
	for {
		select {
		case <-wait.Done():
			return &platform.BrowserActionError{Code: browser.CodeTimeout, Message: "浏览器所在的平台节点没有及时响应，请稍后重试"}
		case <-t.C:
			res, done, err := r.shared.BrowserRelayResult(wait, id)
			if err != nil || !done {
				continue
			}
			var rep browserRelayReply
			if err := json.Unmarshal(res, &rep); err != nil {
				return fmt.Errorf("解析浏览器动作中继结果: %w", err)
			}
			if rep.Error != "" {
				return &platform.BrowserActionError{Code: rep.Code, Message: rep.Error}
			}
			if out != nil && len(rep.Value) > 0 {
				return json.Unmarshal(rep.Value, out)
			}
			return nil
		}
	}
}

// execLocal 在本实例执行中继动作（测试可替换 localExec）。
func (r *browserRuntime) execLocal(ctx context.Context, c browserRelayCall) (json.RawMessage, error) {
	if r.localExec != nil {
		return r.localExec(ctx, c)
	}
	var v any
	var err error
	switch c.Kind {
	case "tabs":
		v, err = r.localTabs(ctx, c.UserID, c.SessionID)
	case "open":
		v, err = r.localOpen(ctx, c.UserID, c.SessionID, c.URL, c.TaskID)
	case "evaluate":
		if c.Evaluate == nil {
			return nil, errors.New("缺少脚本")
		}
		v, err = r.localEvaluate(ctx, *c.Evaluate)
	case "page_action":
		if c.PageAction == nil {
			return nil, errors.New("缺少页面动作")
		}
		v, err = r.localPageAction(ctx, *c.PageAction)
	case "stop_user":
		v, err = r.localStopUser(ctx, c.UserID)
	case "disconnect_device":
		if b := r.bridge.Load(); b != nil {
			v = b.DisconnectDevice(c.DeviceID)
		}
	default:
		return nil, fmt.Errorf("未知的浏览器中继动作 %q", c.Kind)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// handleRelay 执行一条领取到的中继请求并回写结果。
func (r *browserRuntime) handleRelay(ctx context.Context, req platform.BrowserRelayRequest) {
	var call browserRelayCall
	var rep browserRelayReply
	if err := json.Unmarshal(req.Request, &call); err != nil {
		rep.Code, rep.Error = browser.CodeInvalidMessage, "中继请求格式非法"
	} else {
		dctx, cancel := context.WithDeadline(ctx, req.Deadline)
		v, err := r.execLocal(dctx, call)
		cancel()
		if err != nil {
			var ae *platform.BrowserActionError
			if errors.As(err, &ae) {
				rep.Code, rep.Error = ae.Code, ae.Message
			} else {
				rep.Code, rep.Error = browser.CodeInternal, err.Error()
			}
		} else {
			rep.Value = v
		}
	}
	raw, _ := json.Marshal(rep)
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = r.shared.FinishBrowserRelay(fctx, req.ID, raw)
}

// relayLoop 领取发给本实例的中继请求（每 0.5 秒），每条单独执行；每分钟清理过期记录。
func (r *browserRuntime) relayLoop(ctx context.Context) error {
	t := time.NewTicker(r.poll())
	defer t.Stop()
	lastPurge := time.Now()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		reqs, err := r.shared.ClaimBrowserRelays(ctx, r.instance)
		if err != nil {
			continue
		}
		for _, req := range reqs {
			run.Go(ctx, "browser-relay", func(ctx context.Context) error {
				r.handleRelay(ctx, req)
				return nil
			}, func(string, error) {})
		}
		if time.Since(lastPurge) > time.Minute {
			lastPurge = time.Now()
			_ = r.shared.PurgeBrowserShared(ctx)
		}
	}
}

// ---- 共享存储适配（browser.PairingStore / browser.PresenceStore）----

type browserPairingStore struct{ svc *platform.Service }

func (s browserPairingStore) SavePairing(ctx context.Context, h [32]byte, user uuid.UUID, exp time.Time) error {
	return s.svc.SaveBrowserPairing(ctx, h, user, exp)
}

func (s browserPairingStore) TakePairing(ctx context.Context, h [32]byte) (uuid.UUID, time.Time, error) {
	u, exp, err := s.svc.TakeBrowserPairing(ctx, h)
	if errors.Is(err, platform.ErrBrowserPairingNotFound) {
		return uuid.Nil, time.Time{}, browser.ErrPairingNotFound
	}
	return u, exp, err
}

func (s browserPairingStore) ClearPairings(ctx context.Context) error {
	return s.svc.ClearBrowserPairings(ctx)
}

type browserPresenceStore struct{ svc *platform.Service }

func (s browserPresenceStore) SyncPresence(ctx context.Context, instance string, conns []browser.Connection, at time.Time) error {
	out := make([]platform.BrowserConnection, 0, len(conns))
	for _, c := range conns {
		out = append(out, platform.BrowserConnection{SessionID: c.SessionID, UserID: c.UserID, DeviceID: c.DeviceID,
			DeviceName: c.DeviceName, Browser: c.Browser, ExtVersion: c.ExtVersion, ConnectedAt: c.ConnectedAt})
	}
	return s.svc.SyncBrowserPresence(ctx, instance, out, at)
}
