package main

import (
	"context"
	"fmt"
	"time"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 第 7 步：能力注册表（平台能力 + 每个已加载应用的能力）。
func (w *wiring) buildRegistry(ctx context.Context, env *serveEnv) error {
	cfg := env.cfg
	read, write := w.rates(ctx)
	w.limiter = registry.NewMemoryLimiter(read, write)
	w.callLog = registry.NewAsyncCallLog(callLogSink{w.platform}, registry.AsyncCallLogOptions{
		OnError: func(err error) { env.log.Warn("写调用日志失败", "err", err) },
	})
	env.spawn("call-log", w.callLog.Run)
	env.spawn("rate-limiter-sweep", func(ctx context.Context) error {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				w.limiter.Sweep()
			}
		}
	})
	env.spawn("migration-gauges", func(ctx context.Context) error {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				updateMigrationGauges(ctx, env.metrics, w.loadedApps(ctx), w.schema.ListMigrations)
				updateAgentGauges(ctx, env.metrics, w.platform.AgentMetricGauges) // 任务数与运行时数（ADR-248）
			}
		}
	})
	reg, err := registry.New(registry.Deps{
		Apps: registryAppStates{src: w.states, testStage: w.testEnvMCPStage, loads: w.loadBook()}, Decider: w.decider, Confirmations: confirmStore{w.platform},
		Limiter: w.limiter, ServiceAccounts: w.platform, CallLog: w.callLog, Logger: env.log,
		Risk:      w.schema,                 // dsl.publish / migration.resume / abort 的实际风险取迁移计划（第 6.15 节）
		Approvals: w.wf,                     // Confirm = approval 的能力创建审批实例（第 10.6.4 节）
		Sealer:    keyringSealer{w.keyring}, // 一次性输入在待确认记录中加密（wire_platform.go）
		Prechecks: w.platform,               // 确认前校验（platform.settings.update 的取值校验，第 10.5 节）
	}, registryOptions(cfg, w.apiGroup))
	if err != nil {
		return err
	}
	w.regMu.Lock()
	w.reg = reg
	w.regMu.Unlock()
	if err := w.initExt(ctx, env); err != nil { // wire_ext_setup.go
		return err
	}
	if err := reg.SetPlatform(w.platformSpecs()); err != nil {
		return fmt.Errorf("平台能力: %w", err)
	}
	w.snaps.OnChange(func(app string, s *snapshot.Snapshot) { w.putApp(app, s) })
	for _, app := range w.loadedApps(ctx) {
		if s := w.snaps.Current(app); s != nil {
			w.putApp(app, s)
		}
	}
	// 企业分词词典与业务词（wire_dict.go）：启动时一次性加载，初次加载的应用不算 "业务词增加"
	if err := w.syncDict(ctx); err != nil {
		env.log.Warn("加载企业分词词典", "err", err)
	}
	if w.dict != nil {
		w.dict.clearGrown()
	}
	return nil
}

func (w *wiring) loadedApps(ctx context.Context) []string {
	keys, err := w.activeApps(ctx)
	if err != nil {
		w.log().Warn("读取应用列表", "err", err)
	}
	refs, err := w.testEnvApps(ctx) // 测试环境 "<key>@test"（wire_testenv.go）
	if err != nil {
		w.log().Warn("读取测试环境列表", "err", err)
	}
	return append(keys, refs...)
}

// platformSpecs 返回平台能力（含授权页 consent.get / decide，由 platform 经 ConsentBackend 提供）。
func (w *wiring) platformSpecs() []contract.CapabilitySpec {
	specs := append(w.platform.Specs(), w.extPlatformSpecs(context.Background())...)
	specs = append(specs, w.botChannelSpecs()...)  // platform.bot.channel.connection.*（wire_botchannel.go）
	return append(specs, w.globalSearchSpecs()...) // platform.search（wire_todo.go，ADR-094）
}

// appStateEvents 是应用状态缓存（*platform.AppStates）。
type appStateEvents interface{ HandleEvent(ev store.Event) }

// mcpSnapshotNotifier 是 MCP 服务器（*mcpserver.Handler）的快照变化通知。
type mcpSnapshotNotifier interface {
	SnapshotChanged(ctx context.Context, app string, snapshot int64)
}

// putAppNotify 是 putApp 的通知接线：正式版立即使应用状态缓存失效（MCP 阶段取自快照，事件先于快照重载到达，
// 快照替换后再失效一次）；返回的函数在注册表更新后调用，使 MCP 服务器缓存失效并推送 tools/list_changed。
// 测试环境（ref = "<key>@test"）不动正式版的状态缓存，MCP 通知带测试环境引用（只影响测试端点）。mcp 为 nil 时不通知。
func putAppNotify(states appStateEvents, mcp mcpSnapshotNotifier, ref string, no int64) (after func()) {
	app, env := store.SplitAppRef(ref)
	if !env.IsTest() && states != nil {
		states.HandleEvent(store.Event{Type: store.EventSnapshotChanged, App: app})
	}
	return func() {
		if mcp != nil {
			mcp.SnapshotChanged(context.Background(), ref, no)
		}
	}
}

// putApp 把应用快照中的能力放入注册表（快照替换后调用）。ref 为应用 key 或测试环境 "<key>@test"（放入注册表的测试分区）。
func (w *wiring) putApp(ref string, s *snapshot.Snapshot) {
	reg := w.registry()
	if reg == nil {
		return
	}
	app, env := store.SplitAppRef(ref)
	w.pools.ResetDescribeCache()
	var notifier mcpSnapshotNotifier
	if h := w.mcp.Load(); h != nil {
		notifier = h
	}
	defer putAppNotify(w.states, notifier, ref, s.No)()
	// 各领域能力的 ID 按应用 key，处理函数按引用 ref 绑定到对应环境（第 6.20.3 节）。
	ac := registry.AppCapabilities{App: app, Env: env, SnapshotNo: s.No, Specs: w.roles.Specs(ref)}
	if !env.IsTest() {
		ac.Specs = append(w.schema.AppSpecs(app), ac.Specs...) // dsl.* / migration.* 只在正式版
	}
	ac.Specs = append(ac.Specs, w.testEnvAppSpecs(app, env)...) // <app>.testenv.*（只在正式版，wire_testenv.go）
	if m, err := snapshot.ArtifactOf[*model.App](s, adapt.ArtifactDataModel); err == nil {
		specs, err := w.data.AppCapabilities(m)
		if err != nil {
			w.log().Error("生成对象能力失败", "app", app, "err", err)
		} else {
			ac.Specs = append(ac.Specs, specs...)
		}
		ac.Aliases = aliasMap(app, m)
		if w.files != nil && hasFileFields(m) {
			ac.Specs = append(ac.Specs, w.files.Specs(ref)...)
		}
	}
	if a, err := snapshot.ArtifactOf[*dsl.App](s, schema.ArtifactDSL); err == nil {
		if w.dict != nil && !env.IsTest() {
			w.dict.setApp(app, businessWords(a)) // 分词器在事件处理后更新（dictAppChanged）
		}
		ac.ToolNames = toolNames(a)
		if w.search != nil && hasSearch(a) {
			ac.Specs = append(ac.Specs, searchSpecTier(w.searchSpec(ref), a)) // wire_search.go
		}
		ac.Specs = append(ac.Specs, w.workflowSpecs(ref, a)...)
		ac.Specs = append(ac.Specs, w.manifestSpecs(a, s.No)...) // wire_manifest.go
	}
	ac.Specs = append(ac.Specs, w.extAppSpecs(ref, s)...) // wire_ext_setup.go
	if !env.IsTest() {
		ac.Specs = append(ac.Specs, w.platformAppSpecs(app)...) // wire_platform.go（secret.* 只在正式版）
	}
	ac.ToolNames = filterToolNames(ac.ToolNames, ac.Specs)
	// 逐个校验：无效的能力只丢弃该能力并记入加载记录，不拖垮整个应用（ADR-468，wire_loadstatus.go）
	st := registerAppCapabilities(ac, reg.PutApp, w.loadBook(), time.Now())
	for _, d := range st.Dropped {
		w.log().Error("能力定义无效，已丢弃", "app", ref, "snapshot", s.No, "capability", d.Capability, "reason", d.Reason)
	}
	if !st.OK {
		w.log().Error("注册应用能力失败，保留原能力", "app", ref, "snapshot", s.No, "err", st.Error)
		return
	}
	w.log().Info("应用能力已更新", "app", ref, "snapshot", s.No, "capabilities", st.Capabilities, "dropped", len(st.Dropped))
}

// aliasMap 返回别名保留期内的字段映射（create / update 的顶层参数，第 10.4.3 节）。
func aliasMap(app string, m *model.App) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, o := range m.Objects {
		if len(o.Aliases) == 0 {
			continue
		}
		for _, verb := range []string{"create", "update"} {
			out[app+"."+o.Name+"."+verb] = o.Aliases
		}
	}
	return out
}

func toolNames(a *dsl.App) map[string]string {
	out := map[string]string{}
	for _, t := range a.Tools() {
		if t.Capability != "" && t.Name != "" {
			out[t.Capability] = t.Name
		}
	}
	return out
}

// filterToolNames 只保留已注册能力的工具名：dsl.App.Tools() 列出每个应用固定生成的全部能力，
// 其中尚未实现的（P1 或其他模块未接入）不能出现在 mcp.names 映射中。
func filterToolNames(names map[string]string, specs []contract.CapabilitySpec) map[string]string {
	have := map[string]bool{}
	for _, s := range specs {
		have[s.ID] = true
	}
	out := map[string]string{}
	for id, n := range names {
		if have[id] {
			out[id] = n
		}
	}
	return out
}

func hasFileFields(m *model.App) bool {
	for _, o := range m.Objects {
		for _, f := range o.Fields {
			if f.Type == model.TypeFile || f.Type == model.TypeMultifile {
				return true
			}
		}
	}
	return false
}

func hasSearch(a *dsl.App) bool {
	for _, o := range a.Objects {
		if len(o.SearchFields()) > 0 { // 含标题与编号字段兜底（ADR-103）
			return true
		}
	}
	return false
}
