package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/auth"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/httpapi"
	"github.com/zeokeel/zeokeel/internal/mcpserver"
	"github.com/zeokeel/zeokeel/internal/oauth"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/exec"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/web"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// dataModel 返回应用当前快照中的数据模型。
func (w *wiring) dataModel(ctx context.Context, app string) (*model.App, error) {
	s, err := w.snaps.Get(ctx, app)
	if err != nil {
		return nil, err
	}
	return snapshot.ArtifactOf[*model.App](s, adapt.ArtifactDataModel)
}

// oauthConsent 返回已装配的 oauth.Server（挂载路由前为 nil）。
func (w *wiring) oauthConsent() oauthConsent {
	if w.oauth == nil {
		return nil
	}
	return w.oauth
}

// roleIDs 返回用户在应用中的有效角色（MCP 能力视图的 AuthzKey）。
func (w *wiring) roleIDs(ctx context.Context, app string, user uuid.UUID) ([]string, error) {
	sub, err := w.subjects.Subject(ctx, app, user)
	if err != nil {
		return nil, err
	}
	return sub.RoleIDs, nil
}

// objectNames 返回应用当前数据模型中的对象名集合。
func (w *wiring) objectNames(app string) map[string]bool {
	m, err := w.dataModel(context.Background(), app)
	if err != nil {
		return nil
	}
	out := make(map[string]bool, len(m.Objects))
	for _, o := range m.Objects {
		out[o.Name] = true
	}
	return out
}

// lateData 在请求时取得 data.Service（files / search 先于 data 构造）。
func (w *wiring) lateData() lateDataVis {
	return lateDataVis{func() dataVisibility {
		if w.data == nil {
			return nil
		}
		return w.data
	}}
}

// quotas 读取 quota.bulk_max / quota.export_rows_per_day（0 表示用 data 的默认值）。启动时读取一次，
// 设置变更后由 settingsChanged 重新读取并经 data.Service.SetQuotas 生效（第 8.12 节）。
func (w *wiring) quotas(ctx context.Context) (bulkMax, exportRows int) {
	_ = w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		all, err := store.ListSettings(ctx, tx)
		if err != nil {
			return err
		}
		for k, p := range map[string]*int{"quota.bulk_max": &bulkMax, "quota.export_rows_per_day": &exportRows} {
			var v int
			if raw, ok := all[k]; ok && json.Unmarshal(raw, &v) == nil && v > 0 {
				*p = v
			}
		}
		return nil
	})
	return bulkMax, exportRows
}

// exportRoleQuotas 读取按角色覆盖的导出额度 quota.export_rows_per_day.roles（第 8.12 节）；未设置或无法解析时为 nil。
func (w *wiring) exportRoleQuotas(ctx context.Context) map[string]map[string]int {
	var m map[string]map[string]int
	_ = w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		all, err := store.ListSettings(ctx, tx)
		if err != nil {
			return err
		}
		if m, err = platform.ParseExportRoleQuotas(all[platform.SettingExportRowsByRole]); err != nil {
			w.log().Warn("忽略无法解析的设置", "key", platform.SettingExportRowsByRole, "err", err)
			m = nil
		}
		return nil
	})
	return m
}

// rates 读取 ratelimit.read_rps / write_rps（第 8.12 节），缺省为默认值。
func (w *wiring) rates(ctx context.Context) (float64, float64) {
	read, write := float64(registry.DefaultReadRPS), float64(registry.DefaultWriteRPS)
	_ = w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		all, err := store.ListSettings(ctx, tx)
		if err != nil {
			return err
		}
		for k, p := range map[string]*float64{"ratelimit.read_rps": &read, "ratelimit.write_rps": &write} {
			var v float64
			if raw, ok := all[k]; ok && json.Unmarshal(raw, &v) == nil && v > 0 {
				*p = v
			}
		}
		return nil
	})
	return read, write
}

// 第 8 步：listen 连接与事件分发。
func (w *wiring) startListener(ctx context.Context, env *serveEnv) error {
	w.listener = store.NewListener(w.pools.ListenConnConfig(), store.ListenerHandler{
		OnNotify:    w.onNotify,
		OnReconnect: w.onReconnect,
		OnError:     func(err error) { env.log.Warn("listen 连接", "err", err) },
	})
	env.spawn("listener", w.listener.Run)
	// Agent 任务事件流改由 agent_task_event 通知唤醒，兜底轮询 5 秒（ADR-201）。
	if w.platform != nil {
		w.platform.EnableAgentEventNotify(0)
	}
	env.ready.addCheck("listener", func(context.Context) error {
		if d := w.listener.DisconnectedFor(); d > 30*time.Second {
			return fmt.Errorf("listen 连接已断开 %s", d.Truncate(time.Second))
		}
		return nil
	})
	return nil
}

func (w *wiring) onNotify(ctx context.Context, n store.Notification) {
	switch n.Channel {
	case store.ChannelJobs:
		if w.worker != nil {
			w.worker.Wake(n.Payload)
		}
	case store.ChannelOutbox:
		w.wakeOutbox(n.Payload)
	case store.ChannelEvents:
		ev, err := store.DecodeEvent(n.Payload)
		if err != nil {
			w.log().Warn("无法解码事件", "err", err)
			return
		}
		if ev.Type == store.EventAgentTaskEvent { // 只唤醒本实例的任务事件流订阅者（ADR-201）
			if w.platform != nil {
				w.platform.WakeAgentTaskEvents(ev.Key)
			}
			return
		}
		w.dispatchEvent(ctx, ev)
	}
}

// dispatchEvent 把 zeokeel_events 交给各模块（第 4.3 节）。
func (w *wiring) dispatchEvent(ctx context.Context, ev store.Event) {
	if ev.Env != "" { // 测试环境事件（v2）：只影响 "<key>@test" 的快照与注册表分区，以及应用状态中的测试环境状态与测试成员缓存
		switch ev.Type {
		case store.EventAppStatus:
			w.states.HandleEvent(ev) // test_env_status 变化（第 10.5 节第 ② 步）
		case store.EventRolesChanged:
			w.subjects.HandleEvent(ev) // 只失效 "<key>@test"（第 6.20.6 节）
		}
		if err := w.snaps.HandleEvent(ctx, ev); err != nil {
			w.log().Error("处理快照事件", "app", ev.Ref(), "err", err)
		}
		switch ev.Type {
		case store.EventDSLPublished, store.EventSnapshotChanged:
			if w.snaps.Current(ev.Ref()) == nil {
				w.loadApp(ctx, ev.Ref())
			}
		case store.EventAppStatus:
			w.testEnvEvent(ctx, ev) // wire_testenv.go
		}
		return
	}
	w.states.HandleEvent(ev)
	w.subjects.HandleEvent(ev)
	if w.oauth != nil {
		w.oauth.HandleEvent(ev)
	}
	if w.authSvc != nil {
		w.authSvc.HandleEvent(ev)
	}
	if err := w.snaps.HandleEvent(ctx, ev); err != nil {
		w.log().Error("处理快照事件", "app", ev.App, "err", err)
	}
	switch ev.Type {
	case store.EventDSLPublished, store.EventSnapshotChanged:
		if w.snaps.Current(ev.App) == nil {
			w.loadApp(ctx, ev.App)
		}
		if ev.Type == store.EventDSLPublished {
			w.onPublished(ctx, ev.App)
		}
		w.dictAppChanged(ctx, ev.App, ev.Type == store.EventDSLPublished) // wire_dict.go
	case store.EventAppStatus:
		switch ev.Status {
		case platform.AppActive:
			w.loadApp(ctx, ev.App)
			w.dictAppChanged(ctx, ev.App, false)
		case platform.AppDeleting, platform.AppDeleted:
			if w.dict != nil {
				w.dict.removeApp(ev.App)
			}
			if r := w.registry(); r != nil {
				r.RemoveApp(ev.App)
			}
			w.forgetLoads(ev.App) // 能力加载记录（ADR-468，wire_loadstatus.go）
			if w.wfDefs != nil {
				w.wfDefs.Forget(ev.App)
			}
			if ev.Status == platform.AppDeleting { // 确认卸载（第 6.19.2 节第 2 步，wire_appdelete.go）
				if err := w.ackAppUnloaded(ctx, ev.App); err != nil {
					w.log().Error("确认卸载应用", "app", ev.App, "err", err)
				}
			}
		}
	case store.EventCacheInvalidate:
		w.extEvent(ctx, ev)
		w.calendars.event(ev)
	case store.EventSettingsChanged:
		w.settingsChanged(ctx, ev.Key)
	}
}

// settingsChanged 重新读取运行时生效的平台设置（第 15.1.2 节）：调用频率、额度与企业分词词典。key 为空表示全部重新读取（重连后）。
func (w *wiring) settingsChanged(ctx context.Context, key string) {
	if w.limiter != nil && (key == "" || strings.HasPrefix(key, "ratelimit.")) {
		w.limiter.SetRates(w.rates(ctx))
	}
	if w.data != nil && (key == "" || strings.HasPrefix(key, "quota.")) {
		w.data.SetQuotas(w.quotas(ctx))
		w.data.SetExportRoleQuotas(w.exportRoleQuotas(ctx))
	}
	if key == "" || key == platform.SettingSearchCustomWords {
		if err := w.syncDict(ctx); err != nil { // wire_dict.go
			w.log().Warn("重新加载企业分词词典", "err", err)
		}
	}
}

func (w *wiring) loadApp(ctx context.Context, app string) {
	s, err := w.snaps.Reload(ctx, app)
	if err != nil {
		w.log().Error("应用快照加载失败", "app", app, "err", err)
		return
	}
	if r := w.registry(); r != nil {
		if _, ok := r.Snapshot().AppSnapshotNo(app); !ok {
			w.putApp(app, s)
		}
	}
}

// onReconnect：可能错过了事件，全部缓存失效并重新加载快照（第 4.3 节）。
func (w *wiring) onReconnect(ctx context.Context) {
	if w.platform != nil {
		w.platform.WakeAllAgentTaskEvents() // 重连期间可能丢失 agent_task_event：唤醒全部订阅者按 since 补读
	}
	w.states.InvalidateAll()
	w.calendars.invalidate()
	w.subjects.InvalidateAll()
	if w.oauth != nil {
		w.oauth.InvalidateAll()
	}
	if w.authSvc != nil {
		w.authSvc.InvalidateAll()
	}
	for _, app := range w.loadedApps(ctx) {
		w.loadApp(ctx, app)
	}
	w.settingsChanged(ctx, "")
}

// 第 9 步：worker（任务队列）。
func (w *wiring) startWorkers(_ context.Context, env *serveEnv) error {
	c := env.cfg.Worker.Concurrency
	db := queue.NewDB(w.pools.Worker)
	w.worker = queue.NewWorker(db, queue.Config{
		Instance: w.instanceID, Logger: env.log, OnFinalFailure: w.wf.NotifyJobFailure,
		Concurrency: map[string]int{
			"default": c.Default, "outbox": c.Outbox, "workflow": c.Workflow, "webhook": c.Webhook,
			"backfill": c.Backfill, "import": c.Import, "maintenance": c.Maintenance,
		},
	})
	run := func(fn func(ctx context.Context, payload []byte) error) queue.Handler {
		return queue.Handler{Run: func(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
			return queue.Outcome{}, fn(ctx, j.Payload)
		}}
	}
	w.worker.Handle(schema.ProvisionJobKind, run(w.schema.HandleProvisionJob))
	w.worker.Handle(schema.ExportJobKind, w.exportJobHandler())  // wire_appbundle.go
	w.worker.Handle(importDataJobKind, w.importDataJobHandler()) // wire_appbundle_v2.go
	w.worker.Handle(appReindexJobKind, w.appReindexJobHandler()) // wire_appbundle_v2.go
	w.worker.Handle(exec.JobKind, run(w.schema.HandleMigrationJob))
	w.worker.Handle(schema.PurgeJobKind, run(w.schema.HandlePurgeJob)) // 经 SystemHooks.Trash 每天 03:00 入队
	w.registerTestEnvJobs()                                            // testenv.*（wire_testenv.go）
	w.registerAppDelete()                                              // app.delete（wire_appdelete.go）
	w.registerMaintenanceJobs()                                        // data.purge_deleted（wire_maintenance.go）
	w.registerHandoverJobs()                                           // platform.handover（wire_handover.go）
	w.registerKBJobs()                                                 // platform.kb_compile（wire_kb.go）
	dj := dataJobHandler{snapshot: w.dataModel, run: w.data.RunJob, progress: db, instance: w.instanceID}.handler()
	for _, k := range dataJobKinds {
		w.worker.Handle(k, dj)
	}
	w.startWorkflow(env) // 流程任务处理器、outbox 分发器、调度器、附件文本提取（wire_workflow.go、wire_fileextract.go）
	env.spawn("worker", w.worker.Run)
	w.setupAgentRuntime(env) // Agent 运行时 worker + 模型适配（agent_runtime.go；assistant.enabled 且 worker 角色时启动）
	setupWechat(w, env)      // 微信 ClawBot 渠道 worker（wire_wechat.go）
	setupBotChannels(w, env) // 机器人钉钉 / 飞书 / 企业微信渠道（wire_botchannel.go）
	return nil
}

// 挂载 API 路由（第 10.12 节）：web 安全头包装整站。
func (w *wiring) mountRoutes(ctx context.Context, env *serveEnv) error {
	cfg := env.cfg
	pub := strings.TrimRight(cfg.Server.PublicURL, "/")
	version := readBuildInfo().Version
	var err error
	w.authSvc, err = auth.New(w.authOptions(env)) // wire_auth.go
	if err != nil {
		return err
	}
	w.oauth, err = oauth.New(oauth.Options{DB: w.pools.Runtime, Keyring: w.keyring, PublicURL: pub, Sessions: w.authSvc,
		TrustedProxies: parsePrefixes(cfg.Server.TrustedProxies), Outbound: env.outbound, Logger: env.log})
	if err != nil {
		return err
	}
	api, err := httpapi.New(httpapi.Options{Registry: w.reg, Sessions: w.authSvc, Tokens: w.oauth, PublicURL: pub, TrustedProxies: parsePrefixes(cfg.Server.TrustedProxies), Logger: env.log, Version: version, MaxBodyBytes: apiMaxBodyBytes})
	if err != nil {
		return err
	}
	mo := mcpserver.Options{
		PublicURL: pub, AllowedOrigins: cfg.Server.AllowedOrigins, APIGroup: w.apiGroup, Version: version,
		Tokens: w.oauth, Registry: mcpRegistry{reg: w.reg, states: registryAppStates{src: w.states, testStage: w.testEnvMCPStage}, exposure: w.exposure,
			roles: w.roleIDs, objects: w.objectNames, extras: w.mcpExtras},
		Confirmations: mcpConfirmations{s: w.platform, now: time.Now}, Signer: requestStateSigner{w.signer}, Logger: env.log,
		Jobs: mcpJobs{w.reg}, // <app>.job.get / cancel 由 workflow 提供
		Apps: mcpApps{w},     // 聚合端点 /mcp（wire_ext_setup.go）
	}
	// MCP Apps（第 12.8 节，wire_mcpapps.go）：页面未构建时为 nil，不提供该扩展。
	if pages := newMCPUIPages(web.MCPAppDist(), w.reg.Snapshot); pages != nil {
		mo.UIPages = pages
	}
	if w.seg != nil {
		mo.Analyzer = w.seg
	}
	mcp, err := mcpserver.New(mo)
	if err != nil {
		return err
	}
	w.mcp.Store(mcp)
	site, err := web.New(web.Options{FilesPublicURL: cfg.Files.PublicURL})
	if err != nil {
		return err
	}
	headers, err := web.SecurityHeaders(cfg.Files.PublicURL)
	if err != nil {
		return err
	}
	ext, err := w.externalHandler(env) // 入站接口与公开表单（wire_external.go）
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	w.authSvc.Register(mux)
	w.oauth.Register(mux)
	mux.Handle("/api/", api)
	mcpH := withRegistryRequestInfo(mcp) // 与访问日志同一请求 ID（ADR-467）
	mux.Handle("/mcp/", mcpH)
	mux.Handle("/mcp", mcpH) // 聚合端点（P2）
	mux.Handle("/files/", w.files.Handler())
	w.setupAssistantFiles(env.cfg.Runtime.Files.ZipMaxMB)
	// 工作区文件下载（ADR-299、300）
	mux.Handle("/agent/files/", w.platform.AgentFilesHandler())
	mux.Handle("/hooks/", ext)      // 入站接口（ADR-081）
	mux.Handle("/api/public/", ext) // 公开表单（ADR-086）
	if w.browser != nil {
		mux.Handle("/browser/bridge", w.browser.Handler()) // 浏览器插件 WSS BrowserBridge（第 20.6.5 节）
	}
	mux.Handle("/browser/extension.zip", browserExtensionHandler()) // 平台内嵌浏览器插件安装包（ADR-194）
	extDist := newBrowserExtDist(env.cfg.Browser.ExtensionKeyFile, env.cfg.Server.PublicURL)
	if extDist.key == nil && env.cfg.Browser.ExtensionKeyFile != "" {
		env.log.Error("浏览器插件签名包不可用", "reason", extDist.reason)
	}
	platform.BrowserExtensionDeploy = extDist.deployInfo()
	mux.Handle("/browser/ext/", extDist) // 企业统一部署：update.xml 与签名 crx（ADR-475）
	if bw := w.botWebHandler(ctx, env); bw != nil {
		mux.Handle("/bot/", bw) // 企业机器人网页嵌入与微信服务号回调（wire_botweb.go，ADR-409～411）
	}
	mux.Handle("/", site)
	env.mux.Handle("/", headers(mux))
	return nil
}

func (w *wiring) exposure(app string) string {
	if a := w.dslApp(app); a != nil && a.Application != nil {
		return a.Application.Spec.MCPExposure()
	}
	return ""
}
