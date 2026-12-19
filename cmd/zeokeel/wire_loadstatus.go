package main

import (
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema"
)

// 应用加载问题（ADR-468）：putApp 逐个校验能力，无效的只丢弃该能力；结果记入 registry.LoadStatusBook，
// 经 loadStatusSource 注入 schema（<app>.dsl.load_status）与 testenv（testenv.get），经 registryAppStates 注入
// 注册表第 ① 步（not_found 的 details.appLoadError）。

// loadBook 返回本实例的能力加载记录（首次使用时创建）。
func (w *wiring) loadBook() *registry.LoadStatusBook {
	w.loadsOnce.Do(func() { w.loads = registry.NewLoadStatusBook() })
	return w.loads
}

// registerAppCapabilities 丢弃 ac 中无效的能力后调用 put 注册，并把结果记入 book。put 失败（工具名冲突等
// 集合级错误）时 OK = false，注册表保留原有能力。
func registerAppCapabilities(ac registry.AppCapabilities, put func(registry.AppCapabilities) error,
	book *registry.LoadStatusBook, now time.Time) registry.LoadStatus {
	valid, dropped := registry.SplitValid(ac)
	st := registry.LoadStatus{App: ac.App, Env: ac.Env, SnapshotNo: ac.SnapshotNo, At: now, Dropped: dropped}
	if err := put(valid); err != nil {
		st.Error = registry.OneLine(err.Error(), 800)
	} else {
		st.OK, st.Capabilities = true, len(valid.Specs)
	}
	if book != nil {
		book.Record(st)
	}
	return st
}

// loadStatusSource 把注册表的加载记录适配为 schema.LoadStatusSource。
type loadStatusSource struct{ book *registry.LoadStatusBook }

func (s loadStatusSource) CapabilityLoadStatus(app string, env contract.Env) (schema.CapabilityLoadStatus, bool) {
	if s.book == nil {
		return schema.CapabilityLoadStatus{}, false
	}
	st, ok := s.book.Get(app, env)
	if !ok {
		return schema.CapabilityLoadStatus{}, false
	}
	label := "prod"
	if st.Env.IsTest() {
		label = "test"
	}
	out := schema.CapabilityLoadStatus{Env: label, SnapshotNo: st.SnapshotNo, LoadedAt: st.At, OK: st.OK,
		Capabilities: st.Capabilities, Error: st.Error, Summary: st.Summary(), Dropped: []schema.CapabilityLoadIssue{}}
	for _, d := range st.Dropped {
		out.Dropped = append(out.Dropped, schema.CapabilityLoadIssue{Capability: d.Capability, Reason: d.Reason})
	}
	return out, true
}

// AppLoadError 实现 registry.AppLoadErrors（第 ① 步 not_found 的 details.appLoadError）。
func (a registryAppStates) AppLoadError(app string, env contract.Env) string {
	if a.loads == nil {
		return ""
	}
	return a.loads.AppLoadError(app, env)
}

// forgetLoads 删除应用两个环境的加载记录（应用删除后）。
func (w *wiring) forgetLoads(app string) {
	w.loadBook().Remove(app, contract.EnvProd)
	w.loadBook().Remove(app, contract.EnvTest)
}
