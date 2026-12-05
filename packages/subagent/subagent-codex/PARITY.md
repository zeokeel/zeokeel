status: done

# PARITY — packages/subagent/subagent-codex

**状态：done（A 类 0 条；余项 = B 1 条环境门控 + C 2 条按产品决定不做；D 类 0）。** 宿主行为已
完整移植；A 类测试缺口随 2026-12-04 的逐阶段回滚与次序矩阵用例清零。余项逐条写在
`## 未移植用例（非宿主行为 / 环境与测试机制）`，每条注明类别（环境 D13 / 非宿主行为 / 不可表达）
与用户可见后果。

## 未移植用例（非宿主行为 / 环境与测试机制）

> 宿主行为（provider 行、app-server 协议、失败映射、无人值守应答、处置）已完整移植并逐条有 Go
> 用例，A 类测试缺口于 2026-12-04 清零。下表是本包 DSH spec 里没有逐条翻译的用例，按类别标注
> （环境 D13 / 非宿主行为 / 不可表达），每条注明用户可见后果：

- **环境（D13）：`tests/real-product.spec.ts`、`tests/real-deepseek.e2e.ts`** 需要真实的 `codex`
  app-server 与真实的 DeepSeek/OpenAI 凭据，本机无、且不访问外网。落地位置
  `real_app_server_test.go`（`TestRealCodexAppServer`：只有 `ZEOKEEL_REAL_CODEX=1` 且 PATH 上有
  `codex` 才运行，否则以环境原因跳过并写明缺什么；运行后断言真实 CLI 的 `--version` 与
  "initialize + ephemeral thread 创建后发布 run"，不把凭据/模型可用性当协议断言）。协议面本身由
  `codex_test.go` 的假 app-server 逐条覆盖。**用户可见后果**：没装 `codex` CLI 的机器上该 provider
  在启动时按 HANDOFF §7 D7 报"从 PATH 找不到 codex"（不随包附带、不下载）；装了 codex 的机器上走
  `codex app-server --stdio`，协议与 DSH 一致；本机证据是假 app-server + 逐条协议断言，真机 e2e 未跑。
- **非宿主行为：Node 侧 Responses 夹具**（`tests/deepseek-responses-bridge.ts`、
  `tests/responses-fixture.ts`、`tests/real-product-cleanup*.ts`）让真实 codex CLI 打到一个假 OpenAI
  端点；Go 宿主不带 Node bridge。**用户可见后果**：无——它们服务的协议面（握手、thread/turn 载荷、
  终态、失败分类）由 `codex_test.go` 的假 app-server 逐条覆盖，真实 CLI 由上面的环境门控用例覆盖。
- **非宿主行为（C 类第 2 条，按产品决定不做）：`tests/loader-composition.e2e.ts` 的 tsx/lib 双入口
  构建形态**——DSH 要验证同一行在 tsx 与 lib 两种产物下的 loader 组合，Go 只有一种编译产物。
  **用户可见后果**：无——本包 provider 行由真实组合挂载断言（`codex_test.go` 的行名/能力/config
  默认值，`spec_extra_test.go` 的 named 实例隔离与重名拒绝）。
- **不可表达（C 类第 1 条，按产品决定不做）：宿主 stderr 同步写失败的注入用例**——DSH 用同步
  `writeFileSync(2, buffer)`，可注入写失败并断言其包含关系；Go 用一条 goroutine
  `io.Copy(os.Stderr, stderr)`（偏差 2），没有可捕获的单次写侧接缝，改 `os.Stderr` 会与转发
  goroutine 竞争（`-race` 已证明）。**用户可见后果**：无——stderr 仍原样转发、不进答案、不改结算
  （`spec_more_test.go` 覆盖"不进答案/不改结算"，`spec_rollback_test.go` 的 `stderr-closed` 用例
  覆盖"启动期间 stderr 断掉仍照常发布并完成"）。

## 偏差

1. **app-server 可执行文件**：DSH 用 `process.execPath` + `@openai/codex` 包内包装脚本
   （`codexPackageBin`）。Go 宿主没有 Node 运行时与 npm 包树，按 HANDOFF §7 D7 的规则
   从用户 PATH 解析 `codex` CLI，argv 为 `codex app-server --stdio`；不下载、不随包附带。
   `CodexAppServerArgv` 是包级变量，仅供测试替换成假二进制。
2. **`child.stderr` 转发**：DSH 用同步 `writeFileSync(2, buffer)` 保序；Go 用一条 goroutine
   `io.Copy(os.Stderr, stderr)`（顺序由单 goroutine 保证，不阻塞事件循环）。
3. **`setImmediate` 让路点**：DSH 在若干失败/结算路径上用 `setImmediate` 让已入队的
   stderr 与帧先落地；Go 的管道读取天然按写序到达，故这些让路点（stderr、帧顺序）无需复刻。
   **例外（2026-12-04 修正）**：未发布启动失败的回滚要读进程事实，而 stdout EOF 总是先于进程
   退出可观察（DSH 正是靠一次 `setImmediate` 让"已退出"的 outcome 先落地）。Go 没有事件循环
   轮次，改为 `awaitOutcome`：仅在协议流已结束且未取消时等待 outcome watcher，上限
   `rollbackOutcomeYield`（100ms）；否则不等待。症状是 thread/start 期间子进程退出时诊断
   有时缺 `exit code`/`signal`（改前 5 次跑 4 次缺），现已稳定带上（见"本轮发现并修复"）。
4. **并发保护**：DSH 单线程事件循环；Go 在 wire 状态上加互斥量（`mu`），并把
   "取消/致命失败"表达为 `context` cause + `fatalCtx`，语义等价。
5. **`JsonRpcLineTransport`**：复用 `packages/sdk/protocol` 的 `LineTransport`（与 DSH
   同一套 JSON-RPC 帧规则）；`flush()` 映射为 `Flush()`。
6. **provider 注册随 fiber 释放**：DSH 在 `apply` 内注册、随 fiber 撤销；Go 的
   `RegisterProvider` 返回 disposer，本包把它挂到本行 ctx 的 effect 上（同 HMR 语义）。

## 本轮发现并修复的真缺陷

**未发布启动失败丢失进程事实**：`thread/start` 期间子进程退出时，wire 在 stdout EOF 即失败，
而进程 outcome 由另一条 goroutine 稍后才记录，回滚构造固定事实时常读到 nil，于是诊断里
`exit code: 23` 时有时无（改前 5 次只 1 次带上）。DSH 在同类路径上用 `setImmediate` 让已退出的
子进程先发布 outcome，Go 无事件循环轮次可借。现于 `run.go` 增加 `awaitOutcome`（仅当
`EndedBeforeTerminal` 且未取消时等待 outcome watcher，最多 100ms）；
`TestCodexStartupRollbackKeepsFixedFactsPerStage` 的 thread-exit 子用例断言
`stage: thread-start; ... exit code: 23` 稳定成立。

**无人值守诊断在 turn 提交边界会丢**：DSH 的请求处理是同步的，"关联检查算 provisional"与"记录诊断"
是相邻语句（原子）；Go 把两步拆成两次加锁，若请求处理 goroutine 恰好落在 turn id 提交前后
（`validateRunIDs` 已算出 `provisional=true`，而 `commitTurnID` 先完成了 pending 重放），诊断会
被塞进再也无人重放的 `pendingDiagnostic` 而丢失。表现为整包并发负载下
`TestUnattendedRequestsAnswerWithoutAuthority` 偶发 `diagnostic = ""`。现于
`recordRequestDiagnostic` 记录时复查 `hasTurn`（提交后一律直接记录），不改变判定顺序与文案。
回归用例 `TestCodexRecordsUnattendedDiagnosticAcrossTheCommitBoundary`（100 轮无屏障提交）在
人为放大该窗口后能稳定复现丢失、修复后稳定通过。

**同一 chunk 内的致命协议错误会输给 early terminal**：`RunTurn` 用 `select` 等
`turn/completion` 或 `fatalCtx`，两者在同一批帧里就绪时 Go 随机选一个——DSH 则是"unsupported
request 权威"，终止通知永远不能把该 run 变成成功。表现为：同一条读入里的
`future/request` + `item/completed` + `turn/completed` 大约一半的概率以 completed 结算（
`TestCodexKeepsAnUnsupportedRequestAuthoritativeOverAnEarlyTerminal` 反复跑可复现）。现于收到
completion 后复查 `fatalCause()` 并优先返回致命错误（`wire.go`），错误码/文案不变。

## 测试

`codex_test.go`：`TextTask` 准入；握手/线程/turn 的逐字载荷；答案相位排名；
失败分类表（字符串与对象错误、HTTP 状态）；五类无人值守请求的应答与诊断；
非法响应形态；真实子进程旅程（happy / max-tokens / 无答案 / 审批应答 / 提前退出 /
预取消 / 本地取消 + 幂等处置 / 不可用 cwd）；插件行注册、能力、HMR 释放与配置校验。

假二进制 = 测试二进制自身以 `-test.run=TestFakeCodexAppServerMain` 重执行（protocol
驱动方式与真实 `codex app-server --stdio` 一致：换行分隔 JSON-RPC 2.0）。

2026-12-04 新增文件（都是已完成项，不是缺口）：`spec_rollback_test.go` 覆盖 DSH
"rejects before spawn when pre-aborted and rolls back startup failures" 与 "rolls back an abort that
wins immediately after thread creation" 的逐阶段矩阵（spawn 失败/无 subprocess 服务/initialize
响应形态/thread 非 ephemeral/空 id/缺 thread 对象/thread 期间子进程退出/清理失败聚合 teardown/
清理期间取消/thread 创建期间取消/stderr 启动中断），DSH 侧由 `fakeChild()` + `vi.spyOn` 驱动，
Go 侧用假 app-server 加脚本化 `subprocess.Handle`；`spec_order_test.go` 覆盖次序矩阵
（较新的 request 诊断压过重放的旧 early item、未知请求与错关联的 -32603 与 run 失败、
早期 turn 身份冲突、错配 early item/provisional request 不留诊断、turn/start 之前的请求与
同 chunk 身份冲突），用 peer 的到达顺序复现 DSH 的 `vi.spyOn` 注入点；`real_app_server_test.go`
是环境（D13）门控用例（默认 skip，缺 `ZEOKEEL_REAL_CODEX=1` 与 PATH 上的 `codex`）。`spec_more_test.go` 覆盖"子进程 stderr 不进
答案/诊断且不改结算"（"forwards stderr without copying or classifying it" 的可观察半边）、同一
chunk 内 unsupported request 压过 early terminal、重叠 run 的 permission mode（`never` /
`danger-full-access` 的 `approvalPolicy`+`sandbox`）与 diagnostics 隔离；`spec_extra_test.go`
覆盖默认值与三种 permission mode 的配置面、空名/空 model/未知 mode 拒绝、named 实例互不影响、
重复 provider 名失败且不替换第一个实例。
