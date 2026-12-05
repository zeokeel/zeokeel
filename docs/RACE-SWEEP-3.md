# 焦点 `-race` 复检 · 第三批（2026-12-04）

承接 [RACE-SWEEP.md](RACE-SWEEP.md)（第一批 19 包）与 [RACE-SWEEP-2.md](RACE-SWEEP-2.md)（第二批 279 包）：
前两批是"全仓扫一遍"，本批针对**本轮新增大批测试的包**做**加深复检** —— 借 `-count=10`（慢包 5/3）
把 `-count=2` 抓不到的竞态、丢唤醒、丢失效、以及"失败被挂起掩盖"的问题逼出来。

- **范围**：`git log --since=8.hours --name-only | sort | uniq -c | sort -rn` 的前 25 个目录，加上指定纳入的
  `core/agent-loop`、`core/session`、`api/session-controller`、`api/gateway`、`subagent/*`、`sdk/*`、
  `session/session-persistence-sqlite`、`boot/app-boot`、`boot/config-editor`、`third_party/{loader,include}`、
  `apps/cli`、`document/*`、`attachment/attachment-local`、`schedule/*`、`team/*`、`workflow/*`、
  `ptc-runtime/*`、`subprocess/*`、`sandbox/*`、`test-support/*`；另按"12 小时内测试改动 ≥10 文件"补入
  `llm/llm-deepseek`、`llm/token-meter`、`compaction/compaction-basic`、`account/deepseek-account`、
  `shell/tool-bash`，以及被 `sdk/server` 用例打出来的 `goal/goal-round-driver`。
  **实测覆盖 60 个含测试的包**（首批 54 + 补充 6）。
- **口径**：`CGO_ENABLED=1`；首轮 `go test -tags purego -race -count=2 -p 1`（慢包给长超时，见「慢包」）；
  热包加深到 `-count=10`（≥300s 的包用 `-count=5/3`）；修过的包用 `-count=10`/`-count=100~4000` 定点复验。
- **环境**：`HOME=/data/zeokeel/.local/home`、`GOTMPDIR=TMPDIR=/root/.cache/zeokeel-tmp`、
  `GOCACHE=/data/zeokeel/.gocache`，Go 1.27.4、**4 核 11G**；同一工作区十余个 agent 并发改代码、并发跑
  `-race`（`load avg` 4~17）。基线 `30641769`，期间他人持续提交（`1d1167bd`、`483c91b1` 等），
  逐包结果记录的是**当轮树**的状态。

## 结论速览

- **60 包全部跑过**。首轮 `-race -count=2`：**58 包一次绿**；2 包当场红 —— `core/agent-loop`（他人
  `dbg5_test.go` 瞬时存在导致 build failed）、`workflow/workflow-ptc`（**整包挂 9m29s**）。加深轮再暴露
  4 包：`sdk/server`（**race detector 实报 1 次 DATA RACE**）、`api/session-controller`、`subprocess-local`、
  `llm/llm-pi-ai`。
- **抓到 1 个真 DATA RACE（产品侧）**，已修根因：`goal/goal-round-driver` 的 `roundAttempt.phase/stale/
  cancelled` 在 `d.mu` 之外被读，卸载路径在锁内写 —— 由新增的 `sdk/server` 用例稳定打出。
- **另修 4 个产品侧真缺陷**（race detector 未报，但 `-count=10/100` 下稳定/高概率复现，全部是 Go 移植
  丢了 TS 的时序保证）：
  1. `llm/llm-pi-ai`：OAuth 回调页在"报告结果 → 调用方关闭 server"的窗口里被丢弃，浏览器拿到 EOF
     （**修前 38/4000，修后 0/4000**）。
  2. `subprocess/subprocess-local`：scope 的"未启动"判定在**另一个 goroutine** 里落账，下一次启动仍信任
     失败判定（**修前 2/100，修后 0/100**）。
  3. `subprocess/subprocess-local`：SIGTERM 可能被"范围已退出"观测吞掉（JS 靠微任务保证 TERM 先发，
     Go 的 goroutine 没有该保证）（**修前 4/300，修后 0/300**）。
  4. `api/session-controller`：状态监听在"读完 → 等下一次变更"之间**丢失失效**，`observeState` 永不发布新
     状态；取消还被当成错误返回（**修前 9/100，修后 0/100**）。
- **修 1 处挂起（测试侧，但把整包从"永久挂死"变成"可诊断失败"）**：`ptc-runtime-node` 的
  `TestInitializationTimeoutAndAbortDiscardPartialState` 在 `<-entered` 上无上限等待；run 若在程序启动前
  就失败，整包挂死（本轮两次 **2156s / 420s**，第二轮以来第三次同点挂起）。改为"等钩子 **或** 等 run
  结束，结束时用真实错误 `t.Fatal`"。
- **2 个包是他人正在改的**（按约定只记录、未改动）：`workflow/workflow-ptc`（owner 已在重写用例，见
  附录 A）、`core/agent-loop`（owner 已换成缓冲 chan，复跑 count=10 绿）。
- 残余 2 项非竞态问题（`sdk/server` 的已知 goal-driver 交错、`ptc-runtime-node` 的负载敏感超时）见
  「残余风险」，都不在本批改动范围内。
- **入库**：本批 6 处修复随同工作区的其它提交落地 —— 发现 3/4 在 `589fdb9f`，发现 1/2/5/6 在 `10c58949`
  （该提交是他人对全工作区的收口提交，把本批的 `goal-round-driver`、`pi_oauth`、`state_controller`、
  `initialization_test` 改动一并带上）。

## 发现 1（产品侧真 DATA RACE）：`goal/goal-round-driver` 的 attempt 字段无锁读

- **现象**：`packages/sdk/server -race -count=10` 报 1 次 `WARNING: DATA RACE`：
  - **写**：`goal-round-driver.(*driver).close.1()` → `index.go:832`（`attempt.stale = true`，锁内），
    goroutine 1984，栈顶来自 `kernel.(*Fiber).Dispose` ← `TestQueryActivityCorrelatesProviderLossBeforeTheCommandResponse`
    的收尾；
  - **读**：`goal-round-driver.(*driver).validReservation()` → `index.go:403`（`attempt.phase != phaseClaimed || attempt.stale`），
    goroutine 1990，来自 `agent.OnWaterfallWithOptions` ← `preStep`。
- **根因**：`validReservation` 在 `d.mu` 下**只**取了 `state.attempt` 指针与 `state.stopping`，随后在锁外读
  `attempt.phase` / `attempt.stale`；`onIdle` 同样在锁外读 `attempt.phase` / `attempt.cancelled`。而这三
  个字段是全项目唯一可变的部分（`close`/`dropAttempt`/收件箱事件都在 `d.mu` 内写）。`roundIdentity`、
  `messageID`、`content` 建后不变，所以只有这三处需要快照。属**产品侧真实竞态**（卸载与 pre-step 并发）。
- **修法**（`packages/goal/goal-round-driver/index.go`）：两处都在锁内把可变字段快照成局部变量（`phase`、
  `stale`、`cancelled`），之后只用快照；断言语义不变。
- **证据**：
  - 修前：`sdk/server -race -count=10` → 1 次 DATA RACE（120s，`sdk/server` 判 FAIL）。
  - 修后：`goal/goal-round-driver -race -count=10` → **ok（5s，10/10）**；`sdk/server -race -count=10` →
    **0 次 DATA RACE**（66s；仅剩 1 个非竞态失败，见「残余风险」）。

## 发现 2（产品侧）：`llm/llm-pi-ai` 的 OAuth 回调页缓冲未落地，浏览器拿到 EOF

- **现象**：`-race -count=10` 整包偶发 `TestOAuthAnthropicBrowserCallback` 失败：
  `pi_oauth_test.go:612: callback: Get "http://127.0.0.1:53692/callback?...": EOF`。
- **根因**：回调 handler 在**自己内部**调用 `finish(result)` 报告结果，随后流程侧（`anthropicLogin` 的
  `defer callback.close()`）立刻 `server.Close()`。net/http 会缓冲 handler 写入、在 handler 返回后才 flush，
  所以 `Close()` 一旦落在"finish 之后、handler 返回之前"的窗口，缓冲页被丢弃、连接被关 —— 客户端看到 EOF
  而不是 200 页。`finish` 也是 handler 的最后一条语句，窗口极小但真实（≈1%）。DSH 里 `res.end` 是即时提交
  的，Go 侧需要显式 flush 才等价。
- **修法**（`packages/llm/llm-pi-ai/pi_oauth.go`）：`writeOAuthPage` 末尾 `http.Flusher.Flush()`。7 个
  调用点统一受益；语义（页面内容/状态码）不变。
- **证据**：
  - 修前：单测 `-race -count=4000` → **38 次**失败（≈1%）；整包 `-count=10` → 1 次失败。
  - 修后：单测 `-race -count=4000` → **0 次**（46.6s）；整包 `-race -count=10` → **ok，0 race（85s）**。

## 发现 3（产品侧）：`subprocess-local` 的 scope 未启动判定晚于结局发布

- **现象**：`-race -count=10` 整包 `TestScopeReprobesAfterALaunchThatNeverStarted` 偶发：
  `decision after the failed launch &{Kind:scope Reason:manager-confirmed LiteralArgv:[--expand-environment=no] Generation:1 Probe:}`
  —— 期望 `Probe=scope-not-started` + `Generation=2`，实得"仍然信任上一次成功探测"的 `Generation=1`。
- **根因**：`Spawn` 之后用 `go func(){ handle.Done(); ScopeNotStarted(generation) }()` 落账。调用方（用例、
  以及真实的"失败后立刻重试"路径）在 `Done()` 返回后**没有任何 happens-before** 与此 goroutine 对齐，
  于是下一次 `Select()` 仍看到 `available`、不重新探测。用 `promise` 的结算点做同步落账即可：`Done()` 的
  等待方一旦返回，判定必然已写入。
- **修法**（`packages/subprocess/subprocess-local/`）：`promise` 增加 `beforeSettle` 观察者（在 `close(done)`
  之前、由结算 goroutine 执行）；`bindManagedProcess` / `newLocalTerminalHandle` 接收该回调并在构造时装配；
  `index.go` 用 `scopeStartRecorder(generation)` 取代 `watchLinuxScopeStart` 的 goroutine。产品语义不变，
  只是把"事后异步"变成"结算时同步"。
- **证据**：
  - 修前：单测 `-race -count=100` → **2 次**失败；整包 `-count=10` → 1 次。另一路 agent 用脚本化
    systemd-run/systemctl 端到端回归独立复现 **8/30**（同一根因、同一结论）。
  - 修后：单测 `-race -count=100` → **0/100（37.3s）**；该修复与另一路 agent 的回归用例一起以
    **`589fdb9f`** 入库（`promise` 的 pre-settle 观察者 + `newObservedPromise` + `linux_scope_verdict_test.go`），
    入库后 `-count=50` / `-race -count=20` 全绿。

## 发现 4（产品侧）：`subprocess-local` 的 SIGTERM 会被"范围已退出"观测吞掉

- **现象**：`-race -count=10` 整包 `TestCancelsEscalationWhenTheRangeVanishesBeforeCollectedPipesDrain` 偶发
  `spawn_injected_test.go:553: []` —— 一次信号都没发出（用例要求恰好一次 SIGTERM、且没有 SIGKILL）。
- **根因**：`terminateWithReason` 的顺序是 `observeRangeExit()`（起 goroutine 等 owner 退出）→ `kill(SIGTERM)`；
  `kill` 会先看 `rangeExitObserved`，已观测到退出就**不发信号**。DSH 的同一段代码靠 `await` 的微任务语义
  保证 `kill('SIGTERM')` 一定先于观测体执行，Go 的 goroutine 没有这个顺序 —— 于是"范围瞬间消失"时 TERM
  被自己的观测吞掉（只该取消**升级**，不该取消 TERM 本身）。
- **修法**（`spawn.go`）：决策仍由锁内的 `rangeExitObserved || terminationStarted` 检查做，随后**无条件**投递
  `Owner.Signal(SIGTERM, reason)`，再启动退出观测、再按 `!rangeExitObserved` 决定是否arm SIGKILL 计时器。
  即：TERM 是本次调用的请求，升级才是可被取消的部分。
- **证据**：
  - 修前：单测 `-race -count=300` → **4 次**失败（≈1.3%）。
  - 修后：单测 `-race -count=300` → **0/300（55.8s）**；整包 `-race -count=5` → ok（83s）。
  - 该处与发现 3 同批入库（`589fdb9f`），两处都在 `packages/subprocess/subprocess-local`。

## 发现 5（产品侧）：`api/session-controller` 的状态监听丢失一次失效

- **现象**：`-race -count=10` 整包 `TestObserveStateYieldsReplacementsAndEndsOnCancellation` 偶发两种失败：
  `state_spec_test.go:361: observeState never published the live replacement`（2s 内没等到 `Active&&Running`
  的新状态）与 `state_spec_test.go:353: observeState = context canceled`（取消被当成错误返回）。
- **根因**（对照 DSH `src/state/listener.ts:74-98`）：
  1. `ObserveState` 在 yield 之后**无条件** `waitChanged(signal, 0)`。DSH 只在"没有未决失效"时
     （`lastRevision === this.revision`）才 `await this.resolver.promise`。若失效落在"读完 → 等变更"之间，
     Go 版会等一个**未来的**变更，已到达的那次被丢弃 → 观察者永远看不到新状态。
  2. `waitChanged` 在注册 waiter 时**重新**取 revision，即便调用方已读到旧版也照等，同一窗口无法自愈。
  3. 取消路径把 `aborted(signal)` 当错误返回；DSH 的 async generator 是被 caller 关闭后**正常结束**。
- **修法**（`state_controller.go`）：
  - `nextVersioned` 返回"该状态被读到时的监听 revision"（原 `next` 保留 3 返回值，用例不动）；
  - `ObserveState` 按 DSH 语义跟踪 `lastRevision`：仅当 `lastRevision == currentRevision()` 时等待；
  - `waitChanged(signal, refresh, after)` 增加 `after` 参数：注册时若 `revision != after` **立即**返回 true
    （与 notify 同一把锁，天然无丢唤醒）；
  - `ObserveState` 在取消/关闭时返回 nil（正常结束）。
- **证据**：
  - 修前：单测 `-race -count=100` → **9 次**失败；整包 `-count=10` → 2 次。
  - 修后：单测 `-race -count=100` → **0/100**；整包 `-race -count=10` → **ok，142s，0 race**。

## 发现 6（测试侧挂起）：`ptc-runtime-node` 的 `<-entered` 无上限，失败被挂起掩盖

- **现象**：整包 `-race -count=3` 挂 **2156s**（35 分钟未完成）。SIGQUIT dump：整包只剩 4 个 goroutine，
  `TestPersistentHostRejectAdmissionWhenTheProviderUnloadsDuringCleanup` 停在 `persistent_host_test.go:217`
  的 `<-entered`（34 分钟），运行时/假子进程 goroutine 全部不在。第二次单独跑整包 `-count=1` 在 **420s**
  `-timeout` 处 dump，落点换成 `TestInitializationTimeoutAndAbortDiscardPartialState/abort` 的
  `initialization_test.go:250` 的 `<-entered` —— 与 RACE-SWEEP-2 发现 9 记载的"第二次挂 25 分钟，
  停在 initialization_test.go:250"是**同一个点**，上一批只补了共享 `<-booted`，漏了用例自己的 `<-entered`。
- **根因**：两处都是"等一个只在**程序真的跑起来**时才会关闭的夹具钩子"，且无上限。当 `h.exec` 在程序
  启动前就失败（或 boot 回调不再触发）时，消费 `done` 的 goroutine 已把结果放进**缓冲** channel 后退出，
  用例却永远等钩子 —— 断言层面的真实失败被升级成整包挂死，且 `-timeout` 的 dump 也看不出原因（因为
  等待方是唯一存活的 goroutine）。
- **修法**（`initialization_test.go`，无断言放宽）：
  ```go
  select {
  case <-entered:
  case settled := <-done:   // run 在程序启动前结束
      close(release)
      cancel()
      t.Fatalf("the program never started: %v", settled.err)
  }
  ```
  即"等钩子 **或** 等 run 结束"，结束时用 run 的真实错误失败。
- **证据**：
  - 修前：整包 `-race -count=3` → **挂 2156s**（无 dump 可取）；整包 `-race -count=1` → **挂到 420s `-timeout`**。
  - 修后：整包 `-race -count=2` → **369.976s 跑完、不再挂起**；同一 `-count=3`（修前挂 2156s 的口径）
    → **325s 跑完、不挂**，只剩 2 个"node 侧没应答"型失败（`host_failures_test.go:612: binding calls: 0`、
    `persistent_host_test.go:334: run did not settle` 60s），即**失败不再被挂起掩盖**。

## 慢包与"挂起"判定

| 包 | 单次 `-count=2` | 结论 |
|---|---|---|
| `apps/cli` | **493s** | 正常（web profile 启动 + 轨迹用例），需长超时 |
| `session/session-persistence-sqlite` | **471s** | 正常（CGO + 真实 SQLite） |
| `sdk/client` | **406s** | 正常（几十个 ~2s 超时窗口） |
| `ptc-runtime/ptc-runtime-node` | 243s（修后 369s@count=2 含失败用例） | 见发现 6；`-timeout` 必须 ≥600s |
| `attachment/attachment-local` | **301s** | 正常 |
| `sandbox/sandbox-local` / `apps/desktop` / `schedule/schedule` | 118s / 99s / 82s | 正常 |
| `workflow/workflow-ptc` | **572s（挂死）** | 见附录 A，他人正在改 |

## 残余风险

1. **`sdk/server` 的 `TestQueryActivityWaitsForReferenceInputBehindMaintenance` 仍 1/10 偶发**
   （`query_activity_specs_test.go:770`）：`goal-round-driver` 在 `/goal clear` 与维护释放之间撤回排队目标，
   于是多产生一条 `aborted` completion。这是该用例自己在注释与 PARITY 里登记的**未移植交错**（fallback 分支
   会 `t.Skip`），其"无 reference 输入时应只有 1 条 completion"的断言与撤回路径本身互斥。属 goal-driver 的
   能力缺口，不是本次竞态，未改断言。
2. **`ptc-runtime-node` 在重负载下仍会撞封顶超时**：`TestPersistentHostKeepTheCompletionWhenTaggedOutputOverflowsBesideIt`
   与 `TestPersistentHostDiscardUnsolicitedIdleTraffic/0` 报 `run did not settle`（各 60s），
   `TestRetainedDeadlineTerminatesAfterAFailedRevocation/abort/rejection` 报 `Kind:timeout`（100ms 先到）。
   单独跑该用例 **3/3 PASS（1.9s）**，整包并发时失败 → **顺序/负载敏感**，与发现 6 的挂起是两回事；
   建议给这些用例换上"等待启动再计时"的锚点，或给 CI 单跑。
3. **`subagent/subagent` 一次 `-count=5` 跑 35 分钟未完成**（`go test` 管道未吐出 dump，无法定位），
   随后 `-count=2`（34s）、`-count=5`（83.5s）均 PASS。该包本轮被他人持续改（新增
   `sibling_messages_race_test.go`、`archive_admission_lifetime_test.go` 等），建议 owner 在树稳定后
   补一轮 `-race -count=10` 确认。
4. **`apps/desktop` 当轮 build failed**（`session-query/session-log-export` 正被他人改，import 未就绪），
   树绿后 `-count=5` PASS（251s）。
5. 本批 `-count=10` 只给热包；`-count≥2` 恰好能暴露"进程级全局状态"与"丢唤醒"型问题，建议把
   `-race -count=2` 作为 CI 常态、核心包再加 `-count=10`。

## 附录 A：与他人正在改的包（只记录，未改动）

| 包 | 当轮症状 | 归属/处理 |
|---|---|---|
| `workflow/workflow-ptc` | 整包挂 **9m29s**：`TestCancellationWaitsForALateProviderPublication` 在 `host_lifecycle_spec_test.go:654` 的 `t.Fatal("the pending start's signal did not abort")` 之后，`t.Cleanup` → `DisposeAll` → `subagent.(*Manager).Drain` 等一个永远不会返回的 `Provider.Start`（provider 阻塞在 `<-release`，用例失败后没机会 `close`）——**失败被 teardown 挂起掩盖**。复跑 `-count=10` 又有 2 个偶发：`TestTheRunEmitsLifecycleEventsInOrder`（`workflow/start` 事件落到 `agent-start/agent-end` 之后）、`TestRunIDsAreUniqueAndMetaIsTheRunsOwn`。 | owner 已在提交 `483c91b1`（"修 workflow 用例被挂起掩盖的断言失败"）与工作区重写该用例：`release` 注册为 cleanup、用 `published`/`disposed` 断言因果链而非采样窗口。**未改动**。 |
| `core/agent-loop` | 首轮 build failed（他人 `dbg5_test.go` 瞬时存在，`vet: open ... no such file`）；加深轮 `-count=10` 挂 **17m50s** 于 `TestCancelAfterAWakingSendClosesAStepLessTurn`（`cancel_spec_test.go:521` 的 `<-claimed` 永久阻塞：无缓冲 chan + `select/default` 丢唤醒）。 | owner 改成缓冲 chan 并把等待锚点前移到 `OnPreStep`，随后 `-count=10` → **PASS 348s**。**未改动**。 |

## 附录 B：逐包结果（60 个含测试的包）

口径：首轮 `-race -count=2 -p 1`；括号内为加深轮/修复后口径。`race=N` 指 race detector 实报次数。

| 包 | 首轮结果 | 耗时 | 加深/修复后 |
|---|---|---|---|
| `apps/cli` | PASS | 493s | — |
| `apps/desktop` | PASS（build failed→树绿后 PASS） | 99s | `-count=5` PASS 251s |
| `apps/desktop-host` | PASS | 39s | — |
| `packages/acp/acp` | PASS | 12s | `-count=10` PASS 93s |
| `packages/account/deepseek-account` | — | — | `-count=10` PASS 159s |
| `packages/api/gateway` | PASS | 4s | — |
| `packages/api/session-controller` | PASS | 14s | **`-count=10` FAIL（发现 5）→ 修复后 PASS 142s** |
| `packages/attachment/attachment-local` | PASS | 301s | — |
| `packages/boot/app-boot` | PASS | 7s | `-count=10` PASS 32s |
| `packages/boot/config-editor` | PASS | 9s | — |
| `packages/boot/plugin-manager` | PASS | 5s | `-count=10` PASS 25s |
| `packages/compaction/compaction-basic` | — | — | `-count=10` PASS 74s |
| `packages/core/agent-loop` | FAIL（他人半成品 build failed） | 7s | 附录 A：owner 修后 `-count=10` PASS 348s |
| `packages/core/session` | PASS | 12s | `-count=10` PASS 60s |
| `packages/document/office-kit` | PASS | 14s | — |
| `packages/document/tool-document` | PASS | 13s | `-count=10` PASS 107s |
| `packages/extensions/cordis-host-runner` | PASS | 5s | — |
| `packages/goal/goal-round-driver` | — | — | **`-count=10` PASS 5s（发现 1 修复后）** |
| `packages/llm/llm-deepseek` | — | — | `-count=10` PASS 66s |
| `packages/llm/llm-pi-ai` | PASS | 21s | **`-count=10` FAIL（发现 2）→ 修复后 PASS 85s** |
| `packages/llm/token-meter` | — | — | `-count=10` PASS 42s |
| `packages/ptc-runtime/ptc-runtime` | PASS | 1s | — |
| `packages/ptc-runtime/ptc-runtime-node` | PASS（当轮未撞挂死） | 243s | **`-count=3` 挂 2156s / `-count=1` 挂 420s（发现 6）→ 修复后 `-count=3` 325s、`-count=2` 370s 均不挂** |
| `packages/sandbox/sandbox` | PASS | 3s | — |
| `packages/sandbox/sandbox-local` | PASS | 118s | `-count=5` PASS 264s |
| `packages/sandbox/sandbox-policy` | PASS | 4s | — |
| `packages/sandbox/sandbox-windows-acl` | PASS | 3s | — |
| `packages/schedule/schedule` | PASS | 82s | `-count=5` PASS 240s |
| `packages/sdk/client` | PASS | 406s | `-count=3` PASS 598s |
| `packages/sdk/protocol` | PASS | 3s | — |
| `packages/sdk/server` | PASS | 14s | **`-count=10` race=1（发现 1）→ goal-driver 修复后 0 race（66s）** |
| `packages/session/session-persistence-jsonl` | PASS | 68s | `-count=5` PASS 142s |
| `packages/session/session-persistence-sqlite` | PASS | 471s | — |
| `packages/shell/tool-bash` | — | — | `-count=10` PASS 100s |
| `packages/ssh/ssh` | PASS | 48s | — |
| `packages/subagent/subagent` | PASS | 25s | `-count=5` PASS 83.5s（另有一次 35min 无 dump，见残余风险 3） |
| `packages/subagent/subagent-acp` | PASS | 44s | `-count=5` PASS 92s |
| `packages/subagent/subagent-claude-code` | PASS | 20s | — |
| `packages/subagent/subagent-codex` | PASS | 6s | — |
| `packages/subagent/subagent-dsh-sdk` | PASS | 31s | — |
| `packages/subagent/tool-subagent` | PASS | 7s | `-count=10` PASS 75s |
| `packages/subagent/tool-subagent-control` | PASS | 26s | — |
| `packages/subprocess/subprocess` | PASS | 2s | — |
| `packages/subprocess/subprocess-local` | PASS | 19s | **`-count=10` FAIL（发现 3/4）→ 修复后 `-count=10` PASS 135s、0 race（入库 `589fdb9f`）** |
| `packages/subprocess/win32-process` | PASS | 2s | — |
| `packages/team/agent-team` | PASS | 3s | — |
| `packages/team/tool-agent-team` | PASS | 7s | — |
| `packages/test-support/agent-loop-testkit` | PASS | 2s | — |
| `packages/test-support/llm-mock-server` | PASS | 4s | — |
| `packages/test-support/llm-replay` | PASS | 3s | — |
| `packages/test-support/loader-smoke` | PASS | 12s | — |
| `packages/test-support/m2-journey` | PASS | 9s | — |
| `packages/test-support/remote-mock` | PASS | 4s | — |
| `packages/test-support/session-snapshot` | PASS | 3s | — |
| `packages/test-support/tool-testkit` | PASS | 2s | — |
| `packages/workflow/tool-workflow` | PASS | 3s | — |
| `packages/workflow/workflow` | PASS | 2s | — |
| `packages/workflow/workflow-ptc` | **FAIL（挂死 572s）** | 572s | 附录 A：owner 正在改，未改动 |
| `third_party/include` | PASS | 4s | — |
| `third_party/loader` | PASS | 16s | — |

## 门槛

```bash
cd /data/zeokeel
export HOME=/data/zeokeel/.local/home GOCACHE=/data/zeokeel/.gocache \
       GOTMPDIR=/root/.cache/zeokeel-tmp TMPDIR=/root/.cache/zeokeel-tmp CGO_ENABLED=1
gofmt -l apps cmd internal packages third_party tools     # 空
go vet -tags purego ./apps/... ./packages/... ./third_party/... ./tools/... ./internal/... ./cmd/...
go run ./tools/dshinv -check                             # parity: ok（444 包…）
```

三项在收尾时均为干净（`vet` 曾因 `/tmp` tmpfs 满而报 `no space left on device`，改用
`TMPDIR=/root/.cache/zeokeel-tmp` 后通过 —— 与代码无关）。

## 复现命令

```bash
cd /data/zeokeel
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=/root/.cache/zeokeel-tmp GOCACHE=/data/zeokeel/.gocache CGO_ENABLED=1

# 发现 1（产品侧真竞态）
go test -tags purego -race -count=10 -p 1 ./packages/sdk/server/ ./packages/goal/goal-round-driver/
# 发现 2
go test -tags purego -race -count=4000 -run '^TestOAuthAnthropicBrowserCallback$' ./packages/llm/llm-pi-ai/
# 发现 3 / 4
go test -tags purego -race -count=100 -run '^TestScopeReprobesAfterALaunchThatNeverStarted$' ./packages/subprocess/subprocess-local/
go test -tags purego -race -count=300 -run '^TestCancelsEscalationWhenTheRangeVanishesBeforeCollectedPipesDrain$' ./packages/subprocess/subprocess-local/
# 发现 5
go test -tags purego -race -count=100 -run '^TestObserveStateYieldsReplacementsAndEndsOnCancellation$' ./packages/api/session-controller/
# 发现 6
go test -tags purego -race -count=2 -p 1 -timeout 1500s ./packages/ptc-runtime/ptc-runtime-node/
```