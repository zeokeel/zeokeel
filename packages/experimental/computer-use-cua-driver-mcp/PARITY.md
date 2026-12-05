status: done

# PARITY — packages/experimental/computer-use-cua-driver-mcp

DSH: `packages/experimental/computer-use-cua-driver-mcp`
(`@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp` v0.2.3-alpha.3).
Loader 行名 `@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp` → `&Plugin{}`，
`inject = ['computerUse','tools']`（`Inject()` 返回 `computeruse.ServiceName`、`"tools"`），
`ConfigSchema` 走 `PluginConfigSchema`；独占注册名 `cua-driver-mcp`，MCP serverName 同名
（工具公开名 `mcp__cua-driver-mcp__<rawName>`）。

## 文件对照

| DSH file | Go file |
| --- | --- |
| `src/index.ts`（`name`、`inject`、`Config`、`apply`） | `index.go`（`Name`、`Inject`、`Config`/`ReconnectConfig`、`ReconnectSchema`、`ConfigSchema`、`ParseConfig`、`connection`、`Plugin.Activate`） |
| `@deepseek-ai/dsh-mcp-client` 的 `Config()` 与 `apply` | 复用 `packages/mcp/mcp-client`：`ctx.Plugin(mcpclient.Plugin{}, <stdio 配置>)` 挂子 fiber |
| `@deepseek-ai/dsh-computer-use` 的 `register` | 复用 `packages/computer-use/computer-use` 的 `Register(ctx, name)` |
| `tests/lifecycle.spec.ts` | `index_test.go`：`TestReservesComputerUseAndAdmitsInstalledDriverScreenshots`（独占/配置默认值）、`TestSecondProviderIsRejectedWhileTheDriverHoldsTheReservation`、`TestFailedInitializationReleasesOwnershipAndTools`、`TestRejectsInvalidExecutableAndConnectionOptionsBeforeAcquiringADriver` |
| `tests/composition.spec.ts` | `composition_test.go`：真实 stdio 驱动子进程 + 真实 AgentLoop（`agent-loop-testkit`）+ 脚本模型 —— 上游 schema 原样进请求、截图经真实附件存储成为持久图片、第二个请求带图片引用而非 base64、会话 tool/result 不含 base64；`index_test.go` 另有重连保持独占与失败回滚的组合用例 |
| `tests/fixtures/driver.mjs` | `index_test.go` 里的 `TestMain`/`serveDriverFixture`：本测试二进制自我 re-exec 的 MCP stdio 假驱动（`cua-driver-fixture` 哨兵参数） |
| `tests/installed-driver.e2e.ts` | `TestInstalledDriverE2E`（`ZEOKEEL_COMPUTER_USE_MCP_EXECUTABLE` 门控；参数走 `ZEOKEEL_COMPUTER_USE_MCP_ARGS`） |

## 偏差

1. **命令解析是配置项 / PATH 查找（不是 Node 的 `process.execPath` 生态）**：DSH 只把 `command`
   交给 SDK 的 `spawn`；Go 用 `os/exec` 直接执行配置里的 `command`（缺省 `cua-driver`），
   在 PATH 里找不到时子进程启动失败，激活错误按 MCP 客户端原文
   `mcp-client(cua-driver-mcp): initial connection or tool synchronization failed: …` 报出。
   为什么只能这样：Go 没有 Node 模块解析，也没有随包附带的 npm 运行时（D9/D24）。
   用户可见后果：错误里是 `fork/exec …: no such file or directory`，而不是 npm 的
   `ENOENT` 包装；请安装 Cua Driver（见上游安装指南）或把 `command` 配成绝对路径。
   同时，DSH 的 MCP SDK 让 stdio 子进程继承宿主环境，而本仓库的 stdio 传输只给子进程
   **配置里列出的**环境（`config.env`，缺省为空），因此本包在连接配置里显式传入宿主环境
   （`environ()`），让真实 `cua-driver` 仍能拿到 `PATH`/`HOME`。用户可见后果：子进程环境
   在“宿主环境 + 配置”这一点上与 DSH 等价；若将来给本包加 `env` 配置项，应以宿主环境为底再覆盖。
2. **激活是同步事务，不是 `await child.await()` 的异步窗口**：DSH 在 `apply` 里
   `ctx.plugin(McpClient, …)` 后 `await`，期间注册已占位、工具尚未出现；Go 的 `Activate`
   直接等到子 fiber settle（`failOnStartupError: true` 让 mcp-client 阻塞到首个连接结果），
   失败即返回错误，由内核按注册逆序回滚。用户可见后果：不存在“已占位但工具还没好”的中间
   状态，也就无法在激活过程中观察到第二个 provider 被拒（DSH 的 lifecycle 用例正是这样断言的）。
3. **回收顺序用内核的 effect 栈表达**：DSH 用一个生成器 effect 的 `yield` 顺序保证
   “子连接拆除 → 释放独占注册”。Go 依赖 effect 逆序（独占注册先注册、子 fiber 后注册），
   语义相同但不需要生成器。用户可见后果：无；卸载时注册一直保留到连接关闭。
4. **`reconnect` 的部分对象**：DSH `Partial<ReconnectConfig>` 里未给出的键交给 MCP 客户端
   默认值。Go 的 `ReconnectConfig` 用指针字段表达“未设置”，`connection()` 只转发显式给出的键，
   其余由 `mcpclient.ReconnectSchema` 填默认（`enabled:true, 500/30000/10`）。
5. **测试替身下移一层**：DSH 用 `vi.mock('@deepseek-ai/dsh-mcp-client')` 制造 start/close 屏障；
   Go 没有模块级 mock，改为真实的 `mcp-client` + 自我 re-exec 的 stdio 假驱动（等价于 DSH
   的 `composition.spec.ts`），屏障类断言（“child 关闭前注册仍存在”）以
   “卸载后注册释放、工具清空”表达。
6. **配置解码**：DSH 的 `Config` 是 `z.object`，未知键被 zod 丢弃；Go 走 `schemastery`
   校验 + `Decode`，未给出的 `command`/`args` 填默认（与 DSH `.default()` 一致）。schema 的
   JSON 形状（含 `pattern: "[^\\s]"`、`args` 默认 `["mcp"]`、`toolCallTimeoutMs.min(1)`、
   `reconnect.maxAttempts.step(1)`）与 DSH 逐字段相同。

## 未移植（非宿主行为）

- `locale/*.json`、`README.md`/`README.zh.md`/`README.i18n.yaml`、`tsconfig.json`：文档与打包产物，
  前端/文档侧资产，不是宿主行为。
- `tests/*.e2e.ts` 对**真实已安装** Cua Driver 的兼容性用例：Go 侧写成
  `TestInstalledDriverE2E`，默认按环境变量跳过（本机无 GUI、无 Cua Driver 二进制），
  逻辑与 DSH 相同（发现工具、`check_permissions` 不提示、验证回收）。