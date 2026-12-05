status: skip

# @deepseek-ai/dsh-desktop-publisher → 不做（HANDOFF §7 D4）

DSH 的桌面发布器负责 Electron 三平台打包与签名，并且指向 DeepSeek 的更新服务；ZeoKeel 的发布形态是
Wails 桌面壳 + 单文件二进制（PLAN.md §0），打包签名与自动更新按阶段 4 / M6 另做（D16：更新源为
GitHub Releases；D24：CI 与签名在 Linux 上完成）。本包不移植。
