status: skip

# @deepseek-ai/cordis → 不做（由 zeokeel-kernel 取代，CONVENTIONS.md §1）

DSH 的 Cordis 内核（Context 树、fiber、服务、事件、waterfall）在 ZeoKeel 用独立仓库的
**github.com/zeokeel/zeokeel-kernel** 实现（纯 Go、零依赖），语义对齐见内核仓库的 CORE-001…051 与
`third_party/*` 各包的对照测试。本目录不需要 Go 代码。

影响：内核改动走 zeokeel-kernel 的 PR + 打 tag（HANDOFF §7 D18），不在本仓库。
