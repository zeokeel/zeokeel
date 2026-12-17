package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/httpapi"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// 入站接口与公开表单（ADR-081、082、086）：/hooks/* 与 /api/public/* 由 httpapi.External 处理，
// 业务逻辑在流程引擎，经 externalAdapter 注入（第 3.3 节注入边 httpapi → workflow）。

// externalEngine 是 *workflow.Engine 中入站与公开表单的方法。
type externalEngine interface {
	ReceiveInbound(ctx context.Context, env contract.Env, app, name string, r workflow.InboundRequest) (workflow.InboundResult, error)
	PublicFormInfo(ctx context.Context, app, form, ip string) (map[string]any, error)
	PublicCode(ctx context.Context, app, form string, raw json.RawMessage, ip string) (map[string]any, error)
	PublicUpload(ctx context.Context, app, form string, raw json.RawMessage, ip string) (map[string]any, error)
	PublicSubmit(ctx context.Context, app, form string, raw json.RawMessage, ip string) (map[string]any, error)
	PublicStatus(ctx context.Context, token, ip string) (map[string]any, error)
}

// externalAdapter 实现 httpapi.ExternalBackend。
type externalAdapter struct{ e externalEngine }

var _ httpapi.ExternalBackend = externalAdapter{}

func (a externalAdapter) Inbound(ctx context.Context, env contract.Env, app, name string, r *httpapi.InboundRequest) (*httpapi.InboundResponse, error) {
	res, err := a.e.ReceiveInbound(ctx, env, app, name, workflow.InboundRequest{Method: r.Method, ContentType: r.ContentType,
		RemoteIP: r.RemoteIP, Headers: r.Headers, Query: r.Query, Body: r.Body})
	if err != nil {
		return nil, err
	}
	return &httpapi.InboundResponse{Status: res.Status, Body: res.Body}, nil
}

func (a externalAdapter) PublicForm(ctx context.Context, app, form, ip string) (any, error) {
	return a.e.PublicFormInfo(ctx, app, form, ip)
}

func (a externalAdapter) PublicCode(ctx context.Context, app, form string, in json.RawMessage, ip string) (any, error) {
	return a.e.PublicCode(ctx, app, form, in, ip)
}

func (a externalAdapter) PublicUpload(ctx context.Context, app, form string, in json.RawMessage, ip string) (any, error) {
	return a.e.PublicUpload(ctx, app, form, in, ip)
}

func (a externalAdapter) PublicSubmit(ctx context.Context, app, form string, in json.RawMessage, ip string) (any, error) {
	return a.e.PublicSubmit(ctx, app, form, in, ip)
}

func (a externalAdapter) PublicStatus(ctx context.Context, token, ip string) (any, error) {
	return a.e.PublicStatus(ctx, token, ip)
}

// parsePrefixes 解析 server.trusted_proxies（CIDR 或单个地址；无效项忽略，配置校验已在启动时报错）。
func parsePrefixes(list []string) []netip.Prefix {
	var out []netip.Prefix
	for _, c := range list {
		if p, err := netip.ParsePrefix(c); err == nil {
			out = append(out, p.Masked())
		} else if a, err := netip.ParseAddr(c); err == nil {
			out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
		}
	}
	return out
}

// taskInboundLogCleanup 是入站日志保留期清理（每天 04:15，ADR-081 第 5 条）。
const taskInboundLogCleanup = "inbound_log_cleanup"

// externalHandler 创建 /hooks/* 与 /api/public/* 的处理器，并登记入站日志清理任务。
func (w *wiring) externalHandler(env *serveEnv) (http.Handler, error) {
	w.wf.AddSystemTask(workflow.SystemTask{Name: taskInboundLogCleanup, Cron: "15 4 * * *", Run: w.wf.CleanInboundLog})
	return httpapi.NewExternal(httpapi.ExternalOptions{Backend: externalAdapter{w.wf},
		TrustedProxies: parsePrefixes(env.cfg.Server.TrustedProxies), Logger: env.log})
}
