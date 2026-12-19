package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	browserext "github.com/zeokeel/zeokeel/browser-extension"
	"github.com/zeokeel/zeokeel/internal/browser"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 浏览器长期配对、全局开关、Agent 浏览器工具与插件安装包下载的装配（第 20.6.5 节，ADR-191～194）。

var _ platform.BrowserDevices = (*browserRuntime)(nil)

// browserDeviceStore 把 platform.Service 的设备表方法适配为 browser.DeviceStore。
type browserDeviceStore struct{ svc *platform.Service }

func (s browserDeviceStore) CreateDevice(ctx context.Context, reg browser.DeviceRegistration) (browser.Device, error) {
	d, err := s.svc.CreateBrowserDevice(ctx, platform.BrowserDeviceRegistration{
		UserID: reg.UserID, Name: reg.Name, Browser: reg.Browser, ExtVersion: reg.ExtVersion, TokenHash: reg.TokenHash, Replaces: reg.Replaces,
	})
	if err != nil {
		return browser.Device{}, err
	}
	return browser.Device{ID: d.ID, UserID: d.UserID, UserName: d.UserName, Name: d.Name, Browser: d.Browser}, nil
}

func (s browserDeviceStore) LookupDevice(ctx context.Context, hash [32]byte) (browser.Device, error) {
	d, err := s.svc.LookupBrowserDevice(ctx, hash)
	if errors.Is(err, platform.ErrBrowserDeviceNotFound) {
		return browser.Device{}, browser.ErrDeviceNotFound
	}
	if err != nil {
		return browser.Device{}, err
	}
	return browser.Device{ID: d.ID, UserID: d.UserID, UserName: d.UserName, Name: d.Name, Browser: d.Browser}, nil
}

func (s browserDeviceStore) TouchDevice(ctx context.Context, id uuid.UUID, at time.Time, extVersion string) error {
	return s.svc.TouchBrowserDevice(ctx, id, at, extVersion)
}

// browserActionErr 把桥错误映射为平台可识别的 BrowserActionError（保留错误码给 Agent 工具做业务化提示）。
func browserActionErr(err error) error {
	if err == nil {
		return nil
	}
	var be *browser.Error
	if errors.As(err, &be) {
		return &platform.BrowserActionError{Code: be.Code, Message: be.Message}
	}
	return err
}

func (r *browserRuntime) StartPairing(ctx context.Context, userID uuid.UUID) (platform.BrowserPairing, error) {
	b := r.bridge.Load()
	if b == nil {
		return platform.BrowserPairing{}, errBrowserBridgeNotReady
	}
	p, err := b.StartPairing(ctx, userID)
	if err != nil {
		return platform.BrowserPairing{}, browserActionErr(err)
	}
	return platform.BrowserPairing{Code: p.Code, ExpiresAt: p.ExpiresAt, BridgeURL: p.BridgeURL}, nil
}

func (r *browserRuntime) BrowserConnections(ctx context.Context, userID uuid.UUID) []platform.BrowserConnection {
	if r.shared != nil && !r.disabled.Load() {
		// 全部实例上的在线连接（ADR-294）；读库失败时退回本实例。
		if cs, err := r.shared.BrowserPresence(ctx, userID); err == nil {
			return cs
		}
	}
	b := r.bridge.Load()
	if b == nil {
		return nil
	}
	conns := b.Connections(userID)
	out := make([]platform.BrowserConnection, 0, len(conns))
	for _, c := range conns {
		out = append(out, platform.BrowserConnection{SessionID: c.SessionID, UserID: c.UserID, DeviceID: c.DeviceID, DeviceName: c.DeviceName,
			Browser: c.Browser, ExtVersion: c.ExtVersion, ConnectedAt: c.ConnectedAt})
	}
	return out
}

func (r *browserRuntime) DisconnectBrowserDevice(ctx context.Context, deviceID uuid.UUID) {
	if b := r.bridge.Load(); b != nil {
		b.DisconnectDevice(deviceID)
	}
	if r.shared == nil {
		return
	}
	// 设备连在其他实例上：写中继请求即可，不等结果（ADR-294）。
	for _, inst := range r.otherInstances(ctx, uuid.Nil, deviceID) {
		raw, _ := json.Marshal(browserRelayCall{Kind: "disconnect_device", DeviceID: deviceID})
		_, _ = r.shared.EnqueueBrowserRelay(ctx, platform.BrowserRelayRequest{Instance: inst, Kind: "disconnect_device",
			Request: raw, Deadline: time.Now().Add(time.Minute)})
	}
}

// otherInstances 返回承接该员工（或该设备）连接的其他实例。
func (r *browserRuntime) otherInstances(ctx context.Context, userID, deviceID uuid.UUID) []string {
	cs, err := r.shared.BrowserPresence(ctx, userID)
	if err != nil {
		return nil
	}
	seen := map[string]bool{r.instance: true, "": true}
	var out []string
	for _, c := range cs {
		if deviceID != uuid.Nil && c.DeviceID != deviceID {
			continue
		}
		if !seen[c.Instance] {
			seen[c.Instance] = true
			out = append(out, c.Instance)
		}
	}
	return out
}

func (r *browserRuntime) SetBrowserEnabled(_ context.Context, enabled bool) {
	if b := r.bridge.Load(); b != nil {
		b.SetEnabled(enabled)
	}
}

func (r *browserRuntime) ListBrowserTabs(ctx context.Context, userID uuid.UUID, sessionID string) ([]platform.BrowserTab, error) {
	if inst := r.routeRemote(ctx, userID, sessionID); inst != "" {
		var out []platform.BrowserTab
		err := r.relay(ctx, inst, browserRelayCall{Kind: "tabs", SessionID: sessionID, UserID: userID}, time.Now().Add(15*time.Second), &out)
		return out, err
	}
	return r.localTabs(ctx, userID, sessionID)
}

func (r *browserRuntime) localTabs(ctx context.Context, userID uuid.UUID, sessionID string) ([]platform.BrowserTab, error) {
	b := r.bridge.Load()
	if b == nil {
		return nil, errBrowserBridgeNotReady
	}
	tabs, err := b.ListTabs(ctx, userID, sessionID)
	if err != nil {
		return nil, browserActionErr(err)
	}
	out := make([]platform.BrowserTab, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, platform.BrowserTab{TabID: t.TabID, URL: t.URL, Title: t.Title, Active: t.Active})
	}
	return out, nil
}

func (r *browserRuntime) OpenBrowserTab(ctx context.Context, userID uuid.UUID, sessionID, rawURL, taskID string) (platform.BrowserTab, error) {
	if inst := r.routeRemote(ctx, userID, sessionID); inst != "" {
		var out platform.BrowserTab
		err := r.relay(ctx, inst, browserRelayCall{Kind: "open", SessionID: sessionID, UserID: userID, URL: rawURL, TaskID: taskID},
			time.Now().Add(30*time.Second), &out)
		return out, err
	}
	return r.localOpen(ctx, userID, sessionID, rawURL, taskID)
}

func (r *browserRuntime) localOpen(ctx context.Context, userID uuid.UUID, sessionID, rawURL, taskID string) (platform.BrowserTab, error) {
	b := r.bridge.Load()
	if b == nil {
		return platform.BrowserTab{}, errBrowserBridgeNotReady
	}
	t, err := b.OpenTab(ctx, browser.OpenTabRequest{UserID: userID, SessionID: sessionID, URL: rawURL, TaskID: taskID})
	if err != nil {
		return platform.BrowserTab{}, browserActionErr(err)
	}
	return platform.BrowserTab{TabID: t.TabID, URL: t.URL, Title: t.Title, Active: t.Active}, nil
}

func (r *browserRuntime) EvaluateBrowser(ctx context.Context, in platform.BrowserEvaluate) (platform.BrowserEvaluateResult, error) {
	if inst := r.routeRemote(ctx, in.UserID, in.SessionID); inst != "" {
		var out platform.BrowserEvaluateResult
		// 脚本超时 + 网络确认（20 秒）+ 余量。
		d := time.Duration(max(in.TimeoutMS, 1000))*time.Millisecond + 45*time.Second
		err := r.relay(ctx, inst, browserRelayCall{Kind: "evaluate", SessionID: in.SessionID, UserID: in.UserID, Evaluate: &in},
			time.Now().Add(d), &out)
		return out, err
	}
	return r.localEvaluate(ctx, in)
}

func (r *browserRuntime) localEvaluate(ctx context.Context, in platform.BrowserEvaluate) (platform.BrowserEvaluateResult, error) {
	b := r.bridge.Load()
	if b == nil {
		return platform.BrowserEvaluateResult{}, errBrowserBridgeNotReady
	}
	res, err := b.Evaluate(ctx, browser.EvaluateRequest{
		SessionID: in.SessionID, UserID: in.UserID, TaskID: in.TaskID, TabID: in.TabID, ExpectedOrigin: in.ExpectedOrigin,
		Script: in.Script, TimeoutMS: in.TimeoutMS, Purpose: in.Purpose, Granted: in.Granted,
	})
	if err != nil {
		return platform.BrowserEvaluateResult{}, browserActionErr(err)
	}
	return platform.BrowserEvaluateResult{Value: res.Value, URL: res.URL, Title: res.Title, DurationMS: res.DurationMS}, nil
}

// PageActionBrowser 执行结构化页面动作（ADR-471）；连接在其他实例上时经中继执行。
func (r *browserRuntime) PageActionBrowser(ctx context.Context, in platform.BrowserPageAction) (platform.BrowserPageActionResult, error) {
	if inst := r.routeRemote(ctx, in.UserID, in.SessionID); inst != "" {
		var out platform.BrowserPageActionResult
		// 动作上限（写操作含逐次确认 60 秒、截图 70 秒）+ 余量。
		err := r.relay(ctx, inst, browserRelayCall{Kind: "page_action", SessionID: in.SessionID, UserID: in.UserID, PageAction: &in},
			time.Now().Add(90*time.Second), &out)
		return out, err
	}
	return r.localPageAction(ctx, in)
}

func (r *browserRuntime) localPageAction(ctx context.Context, in platform.BrowserPageAction) (platform.BrowserPageActionResult, error) {
	b := r.bridge.Load()
	if b == nil {
		return platform.BrowserPageActionResult{}, errBrowserBridgeNotReady
	}
	res, err := b.PageAction(ctx, browser.PageActionRequest{
		UserID: in.UserID, SessionID: in.SessionID, TaskID: in.TaskID, TabID: in.TabID, ExpectedOrigin: in.ExpectedOrigin,
		Action: in.Action, Args: in.Args, Purpose: in.Purpose,
	})
	if err != nil {
		return platform.BrowserPageActionResult{}, browserActionErr(err)
	}
	return platform.BrowserPageActionResult{Data: res.Data, URL: res.URL, Title: res.Title, DurationMS: res.DurationMS}, nil
}

// browserExtensionHandler 提供平台内嵌的插件安装包（公开下载：安装包不含任何凭据，ADR-194）。
func browserExtensionHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "仅支持 GET", http.StatusMethodNotAllowed)
			return
		}
		b, err := browserext.Zip()
		if err != nil {
			http.Error(w, "插件安装包不可用", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="zeokeel-browser-`+browserext.Version()+`.zip"`)
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(b)
	})
}

func browserextVersion() string { return browserext.Version() }
