// DSH apps/desktop-host（@deepseek-ai/dsh-desktop-host）：桌面端与宿主之间的桥接层。
//
// DSH 的 Desktop Host 是一个私有 Node 模式子进程：Electron 主进程通过 child_process
// IPC 把启动凭据交给它，它启动 Desktop profile 的 Web 宿主，回报入口 URL 与启动注入，
// 并承载文件拖放、退出前检查、更新前任务检查、平台会话与插件操作诊断这些"只有桌面壳
// 才需要"的宿主侧能力。
//
// ZeoKeel 的宿主与壳在同一个进程里（PLAN.md §2.1），因此这里没有子进程：原来走 IPC
// 的那组消息变成 Go API（protocol.go 保留消息形状与校验，供测试与将来的进程外宿主
// 复用），每个模块与 DSH 文件一一对应。
package desktophost

// PackageName 是 DSH 中对应包的 package.json name。
const PackageName = "@deepseek-ai/dsh-desktop-host"

// RunID identifies one Host lifetime in plugin-operation diagnostics
// (DSH `PluginOperationRunId`; a UUIDv4 in the reference implementation).
type RunID = string
