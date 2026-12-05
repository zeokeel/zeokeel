// Package registry 是编译期插件注册表：DSH 的 Loader 在运行时按包名 import 插件，
// Go 只能在编译期把实现登记进来。这是 DSH 没有的一层（见 docs/CONVENTIONS.md §2）。
//
// 每个移植包在 init() 里调用 Register，键是 DSH 的 Loader 行名：官方 npm 包名，
// 或带子路径的入口（如 "@deepseek-ai/dsh-tool-subagent/model-selection-settings"）。
// 装配入口（apps/*）用空白 import 把需要的包编译进来。
package registry

import (
	"fmt"
	"sort"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// Factory 为一行 Loader 条目创建插件实例。配置由 Loader 解析后以 cordis.Value 传给 Activate。
type Factory func() cordis.Plugin

var (
	mu        sync.RWMutex
	factories = map[string]Factory{}
)

// Register 登记一个 Loader 行名的 Go 实现。重复登记同一个名字会 panic（编译期装配错误）。
func Register(name string, factory Factory) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := factories[name]; dup {
		panic(fmt.Sprintf("registry: %s registered twice", name))
	}
	factories[name] = factory
}

// Lookup 返回行名对应的实现。
func Lookup(name string) (Factory, bool) {
	mu.RLock()
	defer mu.RUnlock()
	f, ok := factories[name]
	return f, ok
}

// Names 返回所有已登记的行名（排序）。
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	names := make([]string, 0, len(factories))
	for n := range factories {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// browserOnlyPlugin is the Host face of a browser-only DSH package: its Host
// entry is an empty `export function apply() {}` with no Config, inject or
// service, so DSH mounts the row as an active fiber that does nothing.
type browserOnlyPlugin struct{ name string }

func (p browserOnlyPlugin) Name() string { return p.name }

func (browserOnlyPlugin) Activate(cordis.Context, cordis.Value) error { return nil }

// RegisterBrowserOnly registers each package name with a no-op plugin
// (Go-only): the row starts a fiber like DSH's empty `apply`, instead of
// staying unresolved. Their browser halves are served by client-modules as
// for any started row with a `dsh.client` manifest.
func RegisterBrowserOnly(names ...string) {
	for _, name := range names {
		Register(name, func() cordis.Plugin { return browserOnlyPlugin{name: name} })
	}
}
