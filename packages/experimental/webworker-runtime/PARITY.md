status: skip

# @deepseek-ai/dsh-experimental-webworker-runtime → 不做（HANDOFF §7 D4）

把整个 harness 插件树放进一个专用 Web Worker：内存 VFS、CommonJS 包装的模块 transform/loader、postMessage 隧道、Node 兼容层，让宿主 TS 树在浏览器里原样运行。

为什么不移植：D4；它存在的意义正是"没有 Go 宿主时也能跑"，与 ZeoKeel"Go 宿主进程 + 原样使用 DSH 前端产物"的目标正好相反；13659 行宿主 TS 也不在 v1 范围内。

影响：没有浏览器内宿主运行时，`webworker-packer` 随之不做。
