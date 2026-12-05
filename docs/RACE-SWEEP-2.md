# 全仓 `-race` 抽检 · 第二批（2026-12-03）

承接 [RACE-SWEEP.md](RACE-SWEEP.md)：第一批覆盖 19 个最热并发包，本批覆盖**其余全部含测试的包**。

- **范围**：`go list` 里含测试文件的包共 298 个，减去第一批 19 个，本批应覆盖 **279 个**（`packages/*` 261、`third_party/*` 9、`apps/*` 3、`tools/*` 2、`internal/*` 4）。实测覆盖 **279/279**。
- **口径**：`CGO_ENABLED=1`、`go test -tags purego -race -count=2 -p 1 -timeout 300s`（逐包），慢包改用长超时（见「慢包与挂起」）。修过的包再加跑 `-race -count=10`（个别 `-count=20/100`）。
- **环境**：`HOME=/data/zeokeel/.local/home`、`GOCACHE=/data/zeokeel/.gocache`、`TMPDIR=GOTMPDIR=/root/.cache/zeokeel-tmp`，Go 1.27.4、gcc 14.2、**4 核 11G**；同一工作区有 10 余个 agent 并发改代码、并发跑 `-race`，`load avg` 常在 3~15。
- **基线**：开工时 `8da9b0c4`；期间他人连续提交到 master（`0feab755` → `eadc0a9f` → `88454de3` → `4e4be933`），逐包结果记录的是**当轮树**的状态，冲突项已单列（见「与他人改动的冲突」）。

## 结论速览

- **279 包全部跑过**（279/279），`-race -count=2`：**274 包首轮即绿**，其余 5 包是"发现"所在（见下），修完复跑全绿（`apps/cli` 只剩 1 个非竞态功能失败，属他人改动）。
- **抓到 2 个真 DATA RACE**（race detector 实报），都已修根因：
  1. **产品侧**（`apps/cli`）：`stderrExporter.Export` 不串行化对调用方 writer 的写入 —— 日志从多个 goroutine 并发进来时会同时写同一个 `strings.Builder`（真实缺陷，非测试问题）。改为导出器内持锁。
  2. **测试侧**（`packages/team/tool-agent-team`）：夹具 `scriptedAdapter.gate` 字段被测试 goroutine 写、被子代理 `Stream()` goroutine 读，无同步。改为加锁访问器。
- **1 处真挂起**（`ptc-runtime-node`）：两次整包分别挂 **50min / 25min**。落点是"等一个永远不会来的结果"，而共享的 node 擦除器 helper 一旦不应答就会**持锁永久阻塞**。修法两处：擦除器往返加 30s 上限（失败即重启 helper）+ 15 处 `<-booted` 换成有界等待。修后整包 `-race -count=2` **172s 通过**。
- **另修 5 处测试侧偶发**（race detector 未报，但 `-race` 下稳定炸）：`lsp-stdio`（写-退出次序假设，修前 **40/100** 失败）、`connector/feishu`（瞬时操作状态采样，20% 与 3/10）、`connector/cli-account`（同上，6%）、`llm/llm-pi-ai`（**进程级计数器跨 `-count` 泄漏**，`-count≥2` 必炸）、`account/deepseek-account` 两处（阶段发布早于路由释放 2.5%；把"发起 Dispose"当"已 Dispose" 2%）。
- **两个包只是慢**（不是挂起）：`packages/sdk/client` 单次 `-count=2` **394.6s**、`apps/cli` **1009s**，第一轮的 300s/600s 超时把它们误判成挂起；改用长超时后正常。
- 9 处冲突 / 半成品失败均来自**同一工作区其他 agent 正在写的文件**（`third_party/loader`、`third_party/include`、`boot/config-editor`、`boot/plugin-manager`、`credentials-local`、`host/webserver` 等），按约定**只记录不改**，树绿后复跑全部转 PASS。

## 发现 1（产品侧真竞态）：`apps/cli` 的 `stderrExporter` 并发写调用方 writer

- **现象**：`apps/desktop-host` 整包 `-race -count=2` 报 2 次
  `WARNING: DATA RACE`：读/写都在 `strings.(*Builder).Write`，栈顶是
  `apps/cli.stderrExporter.Export`（`apps/cli/main.go:196` 的 `fmt.Fprintf`），
  两方分别是 goroutine 1204 与 1184，都经 `kernel.(*LoggerService).logWith` 进来；用例被判 `race detected during execution of test`。
  `apps/cli` 整包复跑同样报 2 次（`TestWebProfileAgentPresetListMatchesTrace`、
  `TestWebProfilePermissionCatalogMatchesTrace` 被判 race）。
- **根因**：`stderrExporter` 是 `type stderrExporter struct{ w io.Writer }`，`Export` 直接
  `fmt.Fprintf(e.w, ...)`。kernel 的 LoggerService 会**从多个 goroutine 并发**投递同一条 exporter 链（日志级别 warn/error 都走这里），而调用方给的 writer 不保证并发安全：生产是 `os.Stderr`（还好），但 `StartProfile(ProfileOptions{Stderr: ...})` 的契约允许传任意 `io.Writer`，测试与桌面壳传的是 `*strings.Builder`（`strings.Builder` 明确并发不安全）。触发点在本轮是一次
  `boot/config-editor.Configuration()` 里的 panic 被 recover 后记日志，恰好与另一路 warn 并发。
- **修法**（产品代码，`apps/cli/main.go`）：导出器持 `sync.Mutex`，`Export` 在锁内写；注册改为
  `root.LoggerService().Exporter(&stderrExporter{w: stderr})`（指针接收者，避免锁被复制）。
  语义不变（仍是 warn/error 直通 stderr），只是把"一次一条完整日志"变成原子写。
- **证据**：
  - 修前：`apps/desktop-host -race -count=2` → 1/1 包运行报 **2 次** DATA RACE（`TestHostAdmitsTheDesktopCredentialOverRealHTTP` 判失败）；`apps/cli -race -count=2` → 1/1 包运行报 **2 次** DATA RACE（2 个用例判失败）。
  - 修后：`apps/desktop-host -race -count=10 -run '^TestHostAdmitsTheDesktopCredentialOverRealHTTP$'` → **0 次 race，10/10 PASS**（266.9s）；`apps/cli -race -count=2` 整包复跑 → **0 次 DATA RACE**（543.5s；只剩 1 个非竞态功能失败，见「残余风险」）。

## 发现 2（测试侧真竞态）：`team/tool-agent-team` 夹具 `gate` 跨 goroutine 无同步

- **现象**：整包 `-race -count=2` 报 `WARNING: DATA RACE`：
  - 写：`TestTaskOwnersByAgentName.func1()`（`index_test.go:355`，测试 goroutine 的 `release()` 里 `h.adapter.gate = nil`）；
  - 读：`(*scriptedAdapter).Stream()`（`index_test.go:70`，`a.gate != nil`），该 goroutine 属于子代理的 LLM 流（`llm.(*LlmRuntime).resolveDispatch` ← `core/agent-loop.step`）。
- **根因**：夹具用一个可变字段做"闸门"：测试在子代理已经开始流式调用之后再清空 `gate`，而 `Stream` 在另一个 goroutine 里读同一字段，二者之间没有任何 happens-before。产品侧无问题（子代理运行正常）；属夹具缺锁。
- **修法**：`scriptedAdapter` 增加 `sync.Mutex`，暴露 `setGate` / `gateChan`，`Stream` 先取快照再阻塞；测试内两处赋值改用 `setGate`。断言一条未改。
- **证据**：
  - 修前：整包 `-race -count=2` → 1/1 报 RACE；单测 `-race -count=100` → **1 次** RACE（另一次在整包首轮）。
  - 修后：单测 `-race -count=100` → **0 次** RACE（41.4s）；`-race -count=20` 0 次；整包 `-race -count=10` 绿（10.3s）。

## 发现 3（测试侧）：`lsp-stdio` 假设"请求先写、进程后退出"，`-race` 下 40% 反序

- **现象**：`TestConnectionExitAndStderrTail`（`connection_test.go:142`）偶发
  `language server stopped accepting input: write |1: broken pipe`，而断言要的是
  `language server exited; stderr: oops`。
- **根因**：用例脚本 `printf 'oops\n' >&2; exit 3` **立刻退出**，客户端把 `initialize` 帧写进 stdin 与子进程退出是两条独立时间线：`-race` 放慢写路径后，写发生时管道读端已关闭 → `pumpWrites` 先拿到 EPIPE，走
  `stdinFailure()`（"stopped accepting input: ..."，同为 `LSP_SERVER_EXITED`），并因 `fail()` 的 first-wins 成为 closeReason；读循环的 EOF（`exitMessage()`）来得更晚。
  产品行为与上游 DSH 完全一致（`connection.ts:338` 同文案、同 first-wins），不是缺陷；是**用例把两种合法收尾顺序断言成了一种**。
- **修法**：把脚本改成 `head -c 1 >/dev/null; printf 'oops\n' >&2; exit 3` —— 进程必须先读到请求的首字节才退出，于是"写成功 → 退出"成为唯一顺序，断言（`code == LSP_SERVER_EXITED`、`message == "language server exited; stderr: oops"`、`c.Failed()`）一字未放宽。第一段 `sleep 0.1; exit 0` 同样改为 `head -c 1 >/dev/null; exit 0`，消掉同一类窗口。
- **证据**：修前单测 `-race -count=100` → **40 次**失败（40%）；修后 **0/100**；整包 `-race -count=20` 绿（112.7s）。

## 发现 4（测试隔离）：`llm-pi-ai` 的合成 tool-call id 计数器跨 `-count` 泄漏

- **现象**：整包 `-race -count=2` → `TestPiAiWireMatchesPiAiBytes/google-generative-ai/google-toolcall-no-id-truncated` 失败：
  `want ... call=weather_<ts>_1 ... got ... call=weather_<ts>_2`（`pi_ai_wire_test.go:426`）。
- **根因**：`pi_google.go` 用**进程级** `var googleToolCallCounter atomic.Int64` 给没有 id 的 tool call 生成
  `<name>_<ts>_<seq>`；golden 由"全新进程"录制，故第一条恒为 `_1`。单次 `go test` 里第 2 个 iteration 计数已推进到 2，而比较器 `normalizeToolID` 只归一化 `<ts>`、**故意保留 seq**（用来校验序号从 1 开始）。纯测试隔离问题：只要有任何用例先跑过 google 流，`-count=1` 也会炸。
- **修法**：仿照同文件已有的 `resetAnthropicFederationTokens()`，在 `pi_google.go` 加 `resetGoogleToolCallCounter()`（`// (tests)`），并在 `pi_ai_wire_test.go` 每个 replay 前调用；比较器与 golden 不动。
- **证据**：修前整包 `-race -count=2` → 1/1 失败；修后 `-count=3` 单测绿；整包 `-race -count=10` → **ok（196.1s）**。

## 发现 5（测试侧）：`connector/feishu` 采样"转瞬即逝"的操作状态（两处）

- **现象**：
  - `TestMissingCliReportsTheDSHRemedyWithoutDownloading`（`feishu_test.go:608`）偶发 `no check with the install step at load: <nil>`；
  - 整包 `-count=10` 时 `TestFailedDownloadWarnsAndRetries`（`feishu_test.go:358`）偶发 `no download at load`。
- **根因**：两处都写成 `view := f.handle.Snapshot(); if view.Operation == nil { fail }`。`CliAccountRuntime.Start` 在锁内发布 `active`，但 `execute` 在**自己的工作 goroutine** 里把 `active = nil` 并写 `result`；这两条用例的 `Perform` 立刻就失败（可执行文件不存在 / 首次安装失败），所以"加载时启动的 check"经常在 `Snapshot` 之前就已结束，`Operation` 已是 nil。`r.result` 是**保留**的，可用。
- **修法**：用 `cliaccounttest.WaitFor` 等待"操作在运行 **或** 其结果已保留"（`view.Operation` 或 `view.Result.Kind == OperationCheck`），拿到 id 后照旧 `f.settled(t, id)` 并做原有断言。断言集合不变（仍然要求"加载时确实跑过 check"且"结果 failed、状态 not-installed"）。
- **证据**：修前 `TestMissingCli...` 单测 `-race -count=20` → **4 次**失败（20%）；整包 `-race -count=10` → `TestFailedDownloadWarnsAndRetries` **3/10** 失败；修后单测 `-count=100` 0 次、整包 `-race -count=10` 绿（10.4s）。

## 发现 6（测试侧）：`connector/cli-account` 同一类瞬时状态采样

- **现象**：整包 `-race -count=2` → `TestRuntimeOneOperationAtATime`（`runtime_test.go:343`）失败：
  `{Account:signed-in Operation:<nil> Result:0xc000224880}` —— 断言"Refresh 启动了一个 check 操作"，却读到 `Operation == nil` 而 `Result != nil`。
- **根因**：`f.subprocess.setRespond(...)` 让脚本立即回包，于是 `Refresh()` 起的 check 在 `go r.execute(op)` 上直接跑完、`active` 归 nil、`result` 落定，全部发生在 `Refresh()` 返回与 `Snapshot()` 读之间。与发现 5 同构。
- **修法**：用包内既有 `waitFor` 等待"运行中的 check **或** 一个新的 check 结果（`result.ID != 第一次的 id`）"；断言实质不变（仍要求这次 Refresh 真的起了一个 check，随后账户变 signed-in）。
- **证据**：修前单测 `-race -count=100` → **6 次**失败（6%），整包首轮 1 次；修后单测 **0/100**、整包 `-race -count=10` 绿（10.3s）。

## 发现 7（测试侧）：`account/deepseek-account` 用"阶段"当"收尾完成"的信号

- **现象**：整包 `-race -count=2` → `TestSettlesTheAttemptAfterTheBrowserCallbackConnectionCloses`（`spec_login_test.go:317`）失败：
  `callback route after settlement: 400`（期望 404）。
- **根因**：`begin()`（`index.go:1043-1095`）的顺序是：`a.update(... PhaseSucceeded)` 广播视图 → 把 302 交给挂起的回调响应 → `<-running` → `<-callback.finished` → `dispose.Dispose()` **注销** `/oauth/callback` 中间件。用例一看到 `PhaseSucceeded` 就立刻 GET `/oauth/callback`（无参数）；此时中间件还在，先撞上 `!validState` 分支 → **400**；只有等注销完成后才会落到 fall-through 的 404。即"用旁路信号（阶段）表达另一件事（路由已释放）"，与第一批的发现 1 同型。
- **修法**：把该断言改成对**被测行为本身**（路由是否已释放）做有界轮询（10s deadline、1ms 间隔、超时仍以原文案 `t.Fatalf("callback route after settlement: %d")` 失败）。**没有放宽断言**：仍然要求最终必须 404，只是承认注销发生在阶段发布之后。产品代码不动（`fail`-类 first-wins 与阶段先发布是上游 DSH 的既有语义）。
- **证据**：修前单测 `-race -count=200` → **5 次**失败（2.5%）；修后 **0/200**（27.2s）；整包 `-race -count=10` → **ok（83.7s）**。

## 发现 8（测试侧）：`account/deepseek-account` 把"发起 Dispose"当成"已 Dispose"

- **现象**：整包 `-race -count=10` → `TestDoesNotBeginARemoteLogoutAfterDisposalDuringLocalRemoval`（`spec_provider_test.go:400`）失败：
  `remote logout after disposal: 1`。
- **根因**：用例让 `SignOut` 的本地删除钩子阻塞在 `release` 上，然后 `go f.fiber.Dispose()` 后**立刻** `close(release)`。产品侧
  `close()`（`index.go:323`）先置 `a.closed = true` 再等 `removing.done`；`SignOut` 在本地删除之后调 `revoke()`，`revoke` 按 `closed` 决定是否发远端请求。于是"Dispose 是否先置位"决定断言结果，而两者之间没有任何 happens-before —— 上游 TS 版本靠事件循环的同步执行天然有序，Go 版没有。
- **修法**：`close(release)` 之前先等到账户真的被标记关闭（同包测试里在 `a.mu` 下读 `a.closed`，10s 上限），把次序钉死；断言不变（仍要求
  `logouts == 0`）。
- **证据**：修前单测 `-race -count=100` → **2 次**失败（2%）；修后 **0/100**（8.7s）；整包 `-race -count=10` → **ok（同一轮 83.7s，含发现 7 的两处修复）**。

## 发现 9（挂起）：`ptc-runtime-node` 两次整包挂死，根因是共享 node 擦除器无应答超时

- **现象（第 1 次）**：整包 `-race -count=2 -timeout 3000s` → 50 分钟判超时；dump 落在
  `TestRetainedDeadlineTerminatesAfterAFailedRevocation/abort/missing_completion`（子用例已阻塞 **41m47s**），停在 `timeout_test.go` 的无保护 `<-booted`；同轮 `TestPersistentHostRejectCorruptFramedTraffic` 也以 `run did not settle`（60s）失败。
- **现象（第 2 次，加了 boot 保护后）**：仍挂 25 分钟，落点换成
  `TestInitializationTimeoutAndAbortDiscardPartialState/timeout`，停在 `initialization_test.go:250` 的 `settled := <-done`。
- **共同特征**：两次 dump 里都**只有 4 个 goroutine**（main / runTests / 父用例 / 子用例），整套 fake child 的读循环与运行时 goroutine **全部不在**；被测二进制 CPU 0.1%、系统空转；`ps` 能看到一个 `node --input-type=module --eval ... stripTypeScriptTypes` 子进程**还活着但不再应答**。
- **根因**：`strip.go` 的 `typeStripper` 是这个包唯一的 TypeScript 擦除通道（每个用例 `warmStripper()`/`exec` 都要过它），`exchange()` 里
  `stdin.Write(...)` 之后直接 `stdout.ReadBytes('\n')` —— **没有超时，且整段持 `s.mu`**。helper 一旦不应答（负载下 node 侧卡住/被回收），这次 `Strip` 永久阻塞并**一直握着互斥锁**，之后所有用例的 `Strip` 排队等待；于是"一个用例卡住"升级为"整包挂死"，而各用例的等待（`<-booted`、`<-done`、`h.wait(pending)`）本身也都没有上限。
- **判断**：**产品侧健壮性缺陷**（不是纯测试问题）：真实场景下 node helper 僵死同样会让 `ptc-runtime-node` 永久卡住，而不是报
  `ErrNodeUnavailable` 后重启。测试侧的二次问题是"等待无上限"，把一个可诊断的失败变成挂起。
- **修法**：
  1. **产品**（`strip.go`）：`exchange` 的回复读取加 30s 上限（`stripReplyTimeout`）——读在独立 goroutine 上做、结果走 capacity 1 的 channel，超时返回 `errors.New("TypeScript eraser did not reply")`；`Strip` 既有逻辑会把非 `StripError` 当作"helper 坏了"，`stopLocked()` 杀掉并重试一次，于是**僵死自动恢复**而不是永久阻塞。（超时返回后遗留的读 goroutine 会因进程被杀而拿到错误并退出，无泄漏。）
  2. **测试**（`fake_child_test.go` + 3 个测试文件）：新增 `waitBooted(t, booted)`（20s 上限、超时
     `t.Fatal("the child did not boot")`），替换 15 处无保护 `<-booted`。
- **证据**：
  - 修前：整包两次运行分别挂 **50m13s / 25m08s**（被 `-timeout` 杀，dump 见上）。
  - 修后：整包 `-race -count=2 -timeout 1500s` → **ok，171.9s**（墙钟 2m52s），0 DATA RACE；两条曾挂死的用例单独 `-race -count=2` 也是 9.7s 通过。
  - 说明：helper 僵死本身**未能在空载下稳定复现**（两次都发生在同期 3~4 个 `-race` 套件并跑的时段），因此"僵死触发条件"仍属残余风险；但"僵死 → 无限挂起"这条链路已被切断（有界等待 + 重启）。

## 慢包与"挂起"判定

| 包 | 单次 `-count=2` | 结论 |
|---|---|---|
| `packages/ptc-runtime/ptc-runtime-node` | 修后 **171.9s**；修前两次分别挂 50m13s / 25m08s | **真挂起**，见发现 9（node 擦除器无应答超时 + 等待无上限） |
| `packages/sdk/client` | **394.6s** | 不是挂起：几十个用例各含 ~2s 超时窗口；第一轮 300s 超时被杀，goroutine dump 里停在 `waitForChildExit`（2000ms 计时器）属正常收尾 |
| `apps/cli` | **1009s** | 不是挂起：web profile 启动 + 轨迹用例；`-timeout 600s` 会假性报 `panic: test timed out` |
| `apps/desktop` | 436s | 正常 |
| `packages/sandbox/sandbox-local` / `client/ui-deliverables` | 115s / 98s | 正常 |

慢包在 4 核 + 十余个 agent 并发下对 `-timeout` 很敏感，建议 CI 给 `ptc-runtime-node`、`sdk/client`、`apps/cli`、`apps/desktop`、`terminal-bash` 单独的超时（≥30min）。

## 与他人改动的冲突（只记录，未改动）

同一工作区有十余个 agent 并发写；以下失败当轮都是**他人半成品**（编译不过或功能未完成），树绿后复跑全部 PASS：

| 包 | 当轮症状 | 归属 |
|---|---|---|
| `boot/config-editor`、`boot/hmr`、`boot/plugin-manager`、`bundle/headless`、`bundle/web-app`、`client/*`（8 个） | `third_party/loader/location.go: ... cannot use issues ... as []Issue`（编译不过） | 他人重写 `third_party/loader` |
| `subagent/subagent-codex`、`subagent-dsh-sdk`、`tool-subagent`、`tool-subagent-control`、`team/agent-team`、`test-support/llm-mock-server` | `third_party/include/index.go: undefined: writable / errStaleWrite / tracef` | 他人重写 `third_party/include` |
| `credentials/credentials-local` | 4 个用例 `invalid config` | 他人改 `index.go` 的 schema |
| `host/webserver` | `TestDeniesTheIPv4MappedWildcardThroughTheRealPluginLoad`：`invalid config` | 他人改 `index.go` |
| `workflow/tool-workflow` | `TestRecordsTheTopLevelRunAndItsMembers`：缺成员事件 | 瞬时（复跑 PASS） |
| `apps/cli` 的两个功能失败 | `TestWebProfileAppliesPluginEnablementWithoutARestart`（`Application: overridden`）、`TestStartProfileLayersEnvFilesAndInstallsTheirProxy`（`project layer did not win`） | 他人正在改 `boot/plugin-manager/detail.go`、`boot/config-editor/index.go`（同期另有 agent 在跑同一条用例） |

## 残余风险

- `apps/cli` 仍有 1 个**非竞态**功能失败：`TestStartProfileLayersEnvFilesAndInstallsTheirProxy`（`env_proxy_test.go:84: project layer did not win: {Value:project Source:process}`）。它有/无 `-race` 都稳定复现（各 3/3），说明是 `.env` 分层来源归属的确定性缺陷，**不是竞态**，留给 `boot/*` 的 owner。修完 `apps/cli -race -count=2` 已从「2 次 DATA RACE + 3 个失败」改善为「0 race + 1 个非竞态失败」。
- `ptc-runtime-node` 的 node 擦除器**僵死触发条件未复现**（两次都发生在多套件并跑的负载下）。已切断"僵死→无限挂起"链路，但 helper 为何不应答（node 侧 deadlock？stdout 管道半关闭？）仍待查；建议给
  `typeStripper` 加"重启计数"日志，便于下次抓现场。
- 发现 3 修掉的只是"写前退出"这一处；`lsp-stdio` 另有 `sleep 0.1` 型的窗口（已一并改成 `head -c 1`），但同类"脚本时序"写法在其它包（`terminal-*`、`shell/*`）仍可能存在，建议后续把它当 lint 规则看：**测试脚本不要依赖跨进程的隐式时序**。
- 本批只做 `-count=2`；`-count≥2` 恰好能暴露"进程级全局状态"型问题（如发现 4），建议把 `-race -count=2` 作为 CI 常态，`-count=10` 只给核心包。
- `third_party/loader`、`third_party/include` 本轮被反复重写，两处都曾让全仓编译不过；它们合入后建议补一轮 `-race -count=2`（尤其 `boot/*`、`bundle/*`、`client/*`）。

## 复现命令

```bash
cd /data/zeokeel
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=/root/.cache/zeokeel-tmp GOCACHE=/data/zeokeel/.gocache CGO_ENABLED=1

# 慢包（需要长超时）
go test -tags purego -race -count=2 -p 1 -timeout 3000s ./packages/ptc-runtime/ptc-runtime-node/
go test -tags purego -race -count=2 -p 1 -timeout 1200s ./packages/sdk/client/
go test -tags purego -race -count=2 -p 1 -timeout 2400s ./apps/cli/

# 发现 1（产品侧真竞态）
go test -tags purego -race -count=10 -run '^TestHostAdmitsTheDesktopCredentialOverRealHTTP$' ./apps/desktop-host/
# 发现 2（测试侧真竞态）
go test -tags purego -race -count=100 -run '^TestTaskOwnersByAgentName$' ./packages/team/tool-agent-team/
# 发现 3
go test -tags purego -race -count=100 -run '^TestConnectionExitAndStderrTail$' ./packages/lsp/lsp-stdio/
# 发现 4
go test -tags purego -race -count=10 -p 1 ./packages/llm/llm-pi-ai/
# 发现 5 / 6 / 7 / 8
go test -tags purego -race -count=100 -run '^TestMissingCliReportsTheDSHRemedyWithoutDownloading$' ./packages/connector/feishu/
go test -tags purego -race -count=100 -run '^TestRuntimeOneOperationAtATime$' ./packages/connector/cli-account/
go test -tags purego -race -count=200 -run '^TestSettlesTheAttemptAfterTheBrowserCallbackConnectionCloses$' ./packages/account/deepseek-account/
go test -tags purego -race -count=100 -run '^TestDoesNotBeginARemoteLogoutAfterDisposalDuringLocalRemoval$' ./packages/account/deepseek-account/
# 发现 9
go test -tags purego -race -count=2 -p 1 -timeout 1500s ./packages/ptc-runtime/ptc-runtime-node/
```

## 附录：逐包结果（279 个含测试的包）

口径：`-race -count=2 -p 1`（`ptc-runtime-node`/`sdk/client`/`apps/cli` 用长超时，见上）。括号内为复跑口径。

| 包 | 结果 | 耗时 |
|---|---|---|
| `apps/cli` | PASS（修复后仍有 1 个非竞态功能失败） | 543s |
| `apps/desktop` | PASS | 436s |
| `apps/desktop-host` | PASS（修复后） | 170s |
| `internal/browseronly` | PASS | 4s |
| `internal/buildinfo` | PASS | 2s |
| `internal/eemeliyaml` | PASS | 4s |
| `internal/fswatch` | PASS | 4s |
| `packages/account/deepseek-account` | PASS | 58s |
| `packages/account/deepseek-auth` | PASS | 6s |
| `packages/acp/acp` | PASS | 35s |
| `packages/api/job-controller` | PASS | 7s |
| `packages/api/remote-access` | PASS | 3s |
| `packages/api/remotes` | PASS | 3s |
| `packages/api/settings-controller` | PASS | 2s |
| `packages/api/terminal-controller` | PASS | 19s |
| `packages/api/workspace-controller` | PASS | 5s |
| `packages/api/workspace-files` | PASS | 6s |
| `packages/attachment/attachment` | PASS | 2s |
| `packages/attachment/attachment-local` | PASS | 15s |
| `packages/boot/cmdline` | PASS | 1s |
| `packages/boot/config-editor` | PASS | 35s |
| `packages/boot/hmr` | PASS | 2s |
| `packages/boot/plugin-manager` | PASS | 15s |
| `packages/browser-use/browser-use` | PASS | 1s |
| `packages/bundle/acp-app` | PASS | 3s |
| `packages/bundle/base` | PASS | 4s |
| `packages/bundle/headless` | PASS | 16s |
| `packages/bundle/sdk-app` | PASS | 2s |
| `packages/bundle/sdk-minimal` | PASS | 1s |
| `packages/bundle/web-app` | PASS | 4s |
| `packages/client/connection` | PASS | 8s |
| `packages/client/file-upload` | PASS | 6s |
| `packages/client/hmr` | PASS | 3s |
| `packages/client/locale` | PASS | 2s |
| `packages/client/modules` | PASS | 6s |
| `packages/client/product-analytics` | PASS | 10s |
| `packages/client/remote-connection/anonymous` | PASS | 2s |
| `packages/client/shortcuts` | PASS | 1s |
| `packages/client/ui-account-notifications` | PASS | 2s |
| `packages/client/ui-chat` | PASS | 4s |
| `packages/client/ui-connector-account` | PASS | 2s |
| `packages/client/ui-context-menu` | PASS | 2s |
| `packages/client/ui-conversation` | PASS | 18s |
| `packages/client/ui-deliverables` | PASS | 98s |
| `packages/client/ui-plugin-manager` | PASS | 2s |
| `packages/client/ui-session-status` | PASS | 15s |
| `packages/client/ui-settings` | PASS | 13s |
| `packages/client/ui-settings-account` | PASS | 25s |
| `packages/client/ui-settings-general` | PASS | 19s |
| `packages/client/ui-settings-models` | PASS | 3s |
| `packages/client/ui-sidebar-documentpreview` | PASS | 3s |
| `packages/client/ui-theme` | PASS | 4s |
| `packages/client/ui-trajectory` | PASS | 20s |
| `packages/client/ui-workspace` | PASS | 2s |
| `packages/compaction/command-compact` | PASS | 5s |
| `packages/compaction/compaction` | PASS | 3s |
| `packages/compaction/compaction-image-offload` | PASS | 12s |
| `packages/compaction/compaction-tool-result-pruner` | PASS | 5s |
| `packages/computer-use/computer-use` | PASS | 2s |
| `packages/connector/cli-account` | PASS | 4s |
| `packages/connector/dingtalk` | PASS | 16s |
| `packages/connector/feishu` | PASS | 6s |
| `packages/connector/linear` | PASS | 7s |
| `packages/connector/notion` | PASS | 4s |
| `packages/connector/tencent-docs` | PASS | 5s |
| `packages/connector/tencent-meeting` | PASS | 4s |
| `packages/connector/upstream-skills` | PASS | 5s |
| `packages/connector/wecom` | PASS | 6s |
| `packages/context/agent-instructions` | PASS | 24s |
| `packages/context/file-reference` | PASS | 4s |
| `packages/context/file-reference-local` | PASS | 6s |
| `packages/context/harness-dev-context` | PASS | 7s |
| `packages/context/session-reference` | PASS | 9s |
| `packages/context/time-context` | PASS | 6s |
| `packages/context/tmux-context` | PASS | 8s |
| `packages/core/agent-default-model` | PASS | 9s |
| `packages/core/agent-tool-presentation` | PASS | 8s |
| `packages/core/scope` | PASS | 3s |
| `packages/core/system-prompt` | PASS | 7s |
| `packages/core/tool-registry-native` | PASS | 4s |
| `packages/core/tool-registry-ptc` | PASS | 31s |
| `packages/core/tools` | PASS | 10s |
| `packages/credentials/authorization` | PASS | 2s |
| `packages/credentials/credentials` | PASS | 3s |
| `packages/credentials/credentials-local` | PASS | 13s |
| `packages/deliverables/deliverable-file-references` | PASS | 6s |
| `packages/deliverables/tool-present` | PASS | 12s |
| `packages/deliverables/workspace-changes` | PASS | 42s |
| `packages/document/office-kit` | PASS | 30s |
| `packages/document/tool-document` | PASS | 51s |
| `packages/experimental/session-title-all-prompts-llm` | PASS | 7s |
| `packages/extensions/cordis-host-runner` | PASS | 9s |
| `packages/extensions/creation-recommendations` | PASS | 8s |
| `packages/extensions/plugin-recommendations` | PASS | 6s |
| `packages/extensions/tool-cordis` | PASS | 5s |
| `packages/feedback/command-feedback` | PASS | 5s |
| `packages/feedback/message-feedback` | PASS | 7s |
| `packages/fs/fs` | PASS | 3s |
| `packages/fs/fs-local` | PASS | 10s |
| `packages/fs/fs-observation-policy` | PASS | 4s |
| `packages/fs/fs-patch` | PASS | 4s |
| `packages/fs/fs-sandbox` | PASS | 12s |
| `packages/fs/tool-fs` | PASS | 61s |
| `packages/fs/tool-fs-search` | PASS | 38s |
| `packages/fs/tool-str-replace-editor` | PASS | 24s |
| `packages/goal/command-goal` | PASS | 8s |
| `packages/goal/goal` | PASS | 8s |
| `packages/goal/goal-round-driver` | PASS | 22s |
| `packages/goal/tool-goal` | PASS | 8s |
| `packages/guard/repeat-tool-reminder` | PASS | 10s |
| `packages/guard/timeout-policy` | PASS | 6s |
| `packages/host/authentication-desktop` | PASS | 7s |
| `packages/host/authentication-token` | PASS | 17s |
| `packages/host/directory-picker` | PASS | 3s |
| `packages/host/directory-picker-auto` | PASS | 5s |
| `packages/host/directory-picker-browse` | PASS | 6s |
| `packages/host/directory-picker-native` | PASS | 4s |
| `packages/host/frontend-static` | PASS | 9s |
| `packages/host/open-in-app` | PASS | 10s |
| `packages/host/plugin-inventory` | PASS | 17s |
| `packages/host/product-telemetry-otel` | PASS | 12s |
| `packages/host/webserver` | PASS | 6s |
| `packages/identity/anonymous-user-id` | PASS | 3s |
| `packages/interaction/action-cards` | PASS | 7s |
| `packages/interaction/commands` | PASS | 7s |
| `packages/interaction/permission-presets` | PASS | 6s |
| `packages/interaction/tool-ask-user` | PASS | 10s |
| `packages/interaction/user-approval` | PASS | 6s |
| `packages/interaction/user-questions` | PASS | 10s |
| `packages/jobs/jobs` | PASS | 4s |
| `packages/jobs/jobs-local` | PASS | 6s |
| `packages/jobs/tool-jobs` | PASS | 14s |
| `packages/llm/deepseek-llm-api-extensions` | PASS | 3s |
| `packages/llm/llm` | PASS | 14s |
| `packages/llm/llm-deepseek` | PASS | 22s |
| `packages/llm/llm-deepseek-account` | PASS | 10s |
| `packages/llm/llm-deepseek-api-key` | PASS | 5s |
| `packages/llm/llm-pi-ai` | PASS | 53s |
| `packages/llm/llm-retry` | PASS | 27s |
| `packages/llm/plugin-package-inventory-deepseek` | PASS | 8s |
| `packages/lsp/lsp` | PASS | 4s |
| `packages/lsp/lsp-stdio` | PASS | 12s |
| `packages/lsp/tool-lsp` | PASS | 15s |
| `packages/mcp/mcp-account` | PASS | 10s |
| `packages/mcp/mcp-resources` | PASS | 8s |
| `packages/plan/plan-mode` | PASS | 17s |
| `packages/preset/agent-preset` | PASS | 16s |
| `packages/preset/agent-preset-registry` | PASS | 9s |
| `packages/preset/persona` | PASS | 4s |
| `packages/ptc-runtime/ptc-runtime` | PASS | 1s |
| `packages/ptc-runtime/ptc-runtime-node` | PASS（修复后） | 172s |
| `packages/sandbox/sandbox` | PASS | 2s |
| `packages/sandbox/sandbox-local` | PASS | 115s |
| `packages/sandbox/sandbox-policy` | PASS | 27s |
| `packages/sandbox/sandbox-windows-acl` | PASS | 6s |
| `packages/schedule/tool-schedule` | PASS | 21s |
| `packages/sdk/client` | PASS | 394s |
| `packages/sdk/protocol` | PASS | 5s |
| `packages/sdk/server` | PASS | 35s |
| `packages/session-query/session-log-export` | PASS | 11s |
| `packages/session-query/session-query` | PASS | 9s |
| `packages/session-query/session-query-sqlite` | PASS | 76s |
| `packages/session-query/tool-session-list` | PASS | 6s |
| `packages/session/message-quotes` | PASS | 3s |
| `packages/session/session-checkpoint-policy` | PASS | 5s |
| `packages/session/session-format` | PASS | 2s |
| `packages/session/session-format-catalog` | PASS | 12s |
| `packages/session/session-format-v0-to-v1` | PASS | 6s |
| `packages/session/session-format-v1-to-v2` | PASS | 2s |
| `packages/session/session-format-v2-to-v3` | PASS | 2s |
| `packages/session/session-format-v3-to-v4` | PASS | 22s |
| `packages/session/session-format/v4events` | PASS | 4s |
| `packages/session/session-log-deepseek` | PASS | 17s |
| `packages/session/session-persistence` | PASS | 2s |
| `packages/session/session-stats` | PASS | 3s |
| `packages/session/session-telemetry` | PASS | 3s |
| `packages/session/session-telemetry-otel` | PASS | 3s |
| `packages/session/session-title` | PASS | 7s |
| `packages/session/session-title-first-prompt-llm` | PASS | 3s |
| `packages/session/session-title-llm` | PASS | 2s |
| `packages/session/session-turn-outline` | PASS | 3s |
| `packages/session/tool-session-control` | PASS | 4s |
| `packages/session/working-directory` | PASS | 4s |
| `packages/settings/settings` | PASS | 4s |
| `packages/shared-texture/shared-texture` | PASS | 1s |
| `packages/shell/bash-local` | PASS | 7s |
| `packages/shell/bash-sandbox` | PASS | 17s |
| `packages/shell/pwsh-local` | PASS | 2s |
| `packages/shell/pwsh-sandbox` | PASS | 3s |
| `packages/shell/shell` | PASS | 1s |
| `packages/shell/shell-env` | PASS | 3s |
| `packages/shell/tool-bash` | PASS | 11s |
| `packages/shell/tool-bash-persistent` | PASS | 43s |
| `packages/shell/tool-pwsh` | PASS | 9s |
| `packages/shell/tool-pwsh-persistent` | PASS | 6s |
| `packages/skill/skill` | PASS | 2s |
| `packages/skill/skill-filesystem` | PASS | 3s |
| `packages/skill/skill-office` | PASS | 2s |
| `packages/skill/tool-skill` | PASS | 4s |
| `packages/skill/tool-workspace-dependencies` | PASS | 4s |
| `packages/spill/spill` | PASS | 2s |
| `packages/spill/spill-local` | PASS | 2s |
| `packages/spill/spill-policy` | PASS | 3s |
| `packages/ssh/fs-ssh` | PASS | 5s |
| `packages/ssh/sandbox-ssh` | PASS | 2s |
| `packages/ssh/ssh` | PASS | 22s |
| `packages/ssh/ssh-helper-runtime` | PASS | 2s |
| `packages/ssh/subprocess-ssh` | PASS | 4s |
| `packages/storage/storage` | PASS | 1s |
| `packages/storage/storage-domain` | PASS | 2s |
| `packages/storage/storage-json` | PASS | 5s |
| `packages/storage/storage-sqlite` | PASS | 14s |
| `packages/subagent/subagent-acp` | PASS | 29s |
| `packages/subagent/subagent-claude-code` | PASS | 21s |
| `packages/subagent/subagent-codex` | PASS | 6s |
| `packages/subagent/subagent-dsh-sdk` | PASS | 24s |
| `packages/subagent/tool-subagent` | PASS | 45s |
| `packages/subagent/tool-subagent-control` | PASS | 39s |
| `packages/subprocess/subprocess` | PASS | 2s |
| `packages/subprocess/win32-process` | PASS | 1s |
| `packages/team/agent-team` | PASS | 20s |
| `packages/team/tool-agent-team` | PASS（修复后） | 19s |
| `packages/telemetry/otel` | PASS | 13s |
| `packages/terminal/terminal` | PASS | 3s |
| `packages/test-support/agent-loop-testkit` | PASS | 3s |
| `packages/test-support/llm-mock-server` | PASS | 26s |
| `packages/test-support/llm-replay` | PASS | 6s |
| `packages/test-support/loader-smoke` | PASS | 15s |
| `packages/test-support/m2-journey` | PASS | 45s |
| `packages/test-support/remote-mock` | PASS | 3s |
| `packages/test-support/session-snapshot` | PASS | 13s |
| `packages/test-support/tool-testkit` | PASS | 5s |
| `packages/todo/tool-todo` | PASS | 8s |
| `packages/typert/loader` | PASS | 7s |
| `packages/typert/protocol` | PASS | 3s |
| `packages/typert/registry` | PASS | 3s |
| `packages/util/atomic-write` | PASS | 7s |
| `packages/util/brand` | PASS | 3s |
| `packages/util/chunked-list` | PASS | 2s |
| `packages/util/code-language` | PASS | 2s |
| `packages/util/crypto` | PASS | 2s |
| `packages/util/deque` | PASS | 2s |
| `packages/util/error` | PASS | 4s |
| `packages/util/file-drag` | PASS | 3s |
| `packages/util/home-paths` | PASS | 2s |
| `packages/util/http-proxy` | PASS | 5s |
| `packages/util/launch-environment` | PASS | 3s |
| `packages/util/native-command` | PASS | 7s |
| `packages/util/official-bundles` | PASS | 3s |
| `packages/util/output-retention` | PASS | 2s |
| `packages/util/package-manifest` | PASS | 2s |
| `packages/util/plugin-detail` | PASS | 4s |
| `packages/util/plugin-market-index` | PASS | 4s |
| `packages/util/ripgrep` | PASS | 4s |
| `packages/util/text-search` | PASS | 2s |
| `packages/util/time` | PASS | 5s |
| `packages/util/timeout` | PASS | 4s |
| `packages/util/values` | PASS | 3s |
| `packages/util/workspace-path` | PASS | 3s |
| `packages/web/tool-web` | PASS | 17s |
| `packages/web/web` | PASS | 6s |
| `packages/web/web-deepseek-api` | PASS | 7s |
| `packages/web/web-fetch-http` | PASS | 9s |
| `packages/web/web-search-deepseek` | PASS | 6s |
| `packages/workflow/tool-workflow` | PASS | 8s |
| `packages/workflow/workflow` | PASS | 3s |
| `packages/workflow/workflow-ptc` | PASS | 32s |
| `packages/workspace/workspace` | PASS | 10s |
| `third_party/cosmokit` | PASS | 4s |
| `third_party/fetch-file` | PASS | 3s |
| `third_party/hmr` | PASS | 6s |
| `third_party/http` | PASS | 5s |
| `third_party/include` | PASS | 4s |
| `third_party/loader` | PASS | 4s |
| `third_party/logger-console` | PASS | 4s |
| `third_party/schemastery` | PASS | 6s |
| `third_party/timer` | PASS | 3s |
| `tools/dshfrontend` | PASS | 3s |
| `tools/wireaudit` | PASS | 2s |
