status: done

# PARITY — packages/schedule/schedule

DSH: `packages/schedule/schedule` (`@deepseek-ai/dsh-schedule` v0.2.3-alpha.3). Row registered
(`@deepseek-ai/dsh-schedule` → `Plugin`), service `schedule`, Remote namespace `schedule`.

## 文件对照

| DSH | Go | 说明 |
| --- | --- | --- |
| `src/index.ts` | `index.go` | `ScheduleService`（create/list/catalog/view/history/run/edit/deleteInactive/submit/deliveryLimits）、9 个 Remote 方法、`schedule/changed`、`workspace/session-activity` 与 `workspace/session-stop` 贡献、`Config`（schemastery，三项与 DSH 同形） |
| `src/domain.ts` | `domain.go` | 记录解码、选择器校验、occurrence 选择、提醒 framing |
| `src/types.ts` | `types.go` | 全部线上/盘面类型（字段名、JSON tag、写出顺序） |
| `src/storage.ts` | `storage.go` | `ScheduleTask` (v2 兼容 v1)、`scheduleDomain`、`defaultSessionId` |
| `src/update.ts` | `update.go` | `createScheduleRecord` / `updateScheduleRecord` / `timingOf` |
| `src/runtime.ts` | `runtime.go` | `ScheduleRuntime`：due 扫描、批量投递、admission floor、恢复、`new`/`new_once` 建会话 |
| `src/delivery-history.ts` | `delivery_history.go` | `appendDelivery` / `deliveryHistoryPage` |
| `src/time-source.ts` | `time_source.go` | `TimeSource`（分段 timer + 合并信号）+ `Clock` seam |
| `src/cleanup-failure.ts` | `cleanup_failure.go` | `rethrowAfterCleanup` |
| `src/source-error.ts` | `source_error.go` | `SourceError` + 全部 `SourceErrorCode` |
| `src/source-types.ts` | `source_error.go` | `AutomationCandidate` / `SourceErrorCode` |
| `src/client.ts` | —（不移植，纯类型 re-export） | `export type * from './types.ts'`；Go 侧类型本身已导出 |
| `tests/cron.spec.ts` | `cron_test.go` | 全部用例（NaN/0.5 输入不可表示，见偏离 1） |
| `tests/daily.spec.ts`, `tests/weekly.spec.ts` | `daily_weekly_test.go` | 主要用例（含 New York/Lord Howe/Apia 的 gap 与 overlap、latest-only、pinned target、解码拒绝） |
| `tests/rrule.spec.ts` | `rrule_test.go` | 全部用例 |
| `tests/update.spec.ts` + `rule-edits.ts` | `update_test.go` | 全部用例（7×7 交叉替换、resume、错误保持） |
| `tests/storage-evolution.spec.ts` | `storage_test.go` | 全部用例（真 JSON 后端 + 磁盘字节断言） |
| `tests/malformed-unit.spec.ts` | `storage_test.go` | 两个用例（`malformed-medium` / `invalid-record`） |
| `tests/delivery-history.spec.ts` | `delivery_history_test.go` | 纯函数部分（分页/游标/保留窗口与 cap） |
| `tests/time-source.spec.ts` | `service_test.go` | 三个用例 |
| `tests/management.spec.ts` 的管理面 | `service_test.go` | create/list/view/catalog/edit/deleteInactive/history/deliveryLimits/run miss/source 边界 |
| `tests/domain.spec.ts`（其余部分） | `domain_test.go` | after/every/at/title/framing/defaultSessionId |
| `tests/harness.ts` | `journey_harness_test.go` | `harness()`（真 Session + 记录式 Agent）、`agentFor`、`seededTask`/`boundTask`、`seedTasks`/`taskTable`、`storedSession`、`gatedScheduleBackend` 的 Go 等价物 |
| `tests/subagent-ownership.spec.ts` | `subagent_ownership_test.go` | 全部 10 例（活跃/持久化子代理归属、拒绝创建/改绑、仍可列出与删除、不读 header 的分支） |
| `tests/target-recovery.spec.ts` | `subagent_ownership_test.go` | 全部 1 例（保留身份创建失败后重试同一 Session） |
| `tests/target-restart.spec.ts` | `subagent_ownership_test.go` | 全部 1 例（真实 JSON 任务文件跨重启逐字节一致、不激活 Session） |
| `tests/targets.spec.ts` | `targets_test.go` | 全部 31 个 `it`（参数化展开后 41 例）：指定/预留/每轮新建目标、投递下限、手动执行、归档目标、Workspace 归属与标题命名 |
| `tests/recurrence.spec.ts` | `cleanup_recurrence_test.go` | 全部 1 例（fast-check 属性测试改为 300 次确定性 LCG 采样） |
| `tests/cleanup-failure.spec.ts` | `cleanup_recurrence_test.go` | 全部 2 例 |
| `tests/runtime.spec.ts` | `runtime_test.go` | 全部 30 个 `it`（参数化展开后 38 例）：时间准入失败、解析中断/关闭、历史追加与回拨单调、批量分组、回拨重装、持久化失败、定时器所有权、串行化拒绝、处置排空 |
| `tests/domain-restart.spec.ts` | `domain_restart_test.go` | 全部 18 例（真 JSON 文件跨 open/close 重开、v1 只读不改写、记录/回执/时区别名校验、非法行在 open 时拒绝） |
| `tests/recovery.spec.ts` | `recovery_test.go` | 6 个 `it`（3 + 3 + 14 + 2 + 1 + 1 例）：损坏 store/任务文件拒绝且不改写、历史畸形拒绝、历史只读、显式激活 |
| `tests/delete-inactive.spec.ts` | `delete_inactive_test.go` | 5 个 `it`：跨 Session 清理、零清理不通知、单批批量 + 幂等（规模缩小，见偏离 9）、批量失败、unknown-state 隔离 |
| `tests/management.spec.ts` 的通知分支 | `management_notice_test.go` | 2 例：活跃 involved Session 的 change 通知（未确认 flush、注入失败、actor 不通知）、Session-bound 任务的更新/删除通知 |
| `tests/delivery.spec.ts` | `loop_delivery_test.go` | 全部 1 例（真 AgentLoop + 真 inbox splice + 真 flush） |
| `tests/change-notice.spec.ts` | `loop_delivery_test.go` | 全部 2 例（空闲期通知进入下一步、运行中新增一步） |
| `tests/execution.spec.ts` | `execution_test.go` | 全部 3 例（重启后复用仍在队列的投递、恢复批次全体保位、Goal 轮进行中合并手动执行） |
| `tests/serial-delivery.spec.ts` | `serial_delivery_test.go` | 全部 1 例（创建监听器未完成前入队但不开启 turn） |
| `tests/plugin.spec.ts` | `plugin_test.go`（夹具 `lifecycle_harness_test.go`） | 全部 24 个 `it`（参数化展开后 31 例）：管理面 + 保留投递 + 激活/关闭；生命周期族用"provider 行进出"与"Schedule 行卸载/重挂载"两个 Go 插件行表达 |
| `tests/source-delivery.spec.ts` | `source_delivery_test.go`（夹具同上） | 28 个 `it` 中 22 个：投递选择/共享准入/10 MiB 上限/下限共享与延后/多次 floor/身份恢复/忙碌槽位/管理写排队/预留与回执/失败不前进/删除闸门/调用者卸载/停止前排空/关闭前排空；其余 6 条见未移植 |
| `tests/expected/loader-composition.expected.e2e.ts` | `composition_e2e_test.go` 的 `TestCompositionSourceInstancesThroughTheLoader` | 真 `third_party/loader` 行图（生产行 + 两个 fixture 行）：两个 producer 实例各自投递、收据/历史/视图、Session 日志里每个回执对应唯一一条 user message、模型请求读到同一身份、owner fiber 卸载后拒绝新观测且日志不变、盘面保持定时 occurrence |
| `tests/expected/source-controller-lifecycle.expected.e2e.ts` | `composition_e2e_test.go` 的 `TestCompositionSourceControllerLifecycle` | 8 个场景（`new_once`/`new` × `before`/`after` × `keep`/`dispose`）：keep 落收据且只一条输入；dispose 拒绝且不改任务、`new` 保留预约、替换 provider 重试成功（创建次数 +1）后仍可改/删 |
| `tests/fixtures/**` | `composition_e2e_test.go` 内的 fixture 行 | Node driver 与 TS fixtures 由 Go 插件行（`compositionWorldRow`/`compositionOwnerRow`/`testControllerRow`）与同表断言替代 |

## 对外 Go API

- `ServiceName = "schedule"`、`Key`（`*ScheduleService`）、`PackageName`。
- 导出量：`ScheduleDomain`、`ScheduleTask`、`ScheduleTaskSchema`、`DefaultSessionID`、`Config`/`ConfigSchema`、
  `DefaultListLimit`/`MaxListLimit`、`MinEveryIntervalSeconds`/`MaxTitleLength`、`RequiredTitleMessage`、
  `SubagentSessionRefusal`、`EvChanged`/`EvResolveAgent`、`RemoteMethods`、`Activate`/`ActivateWith`。
- domain 层公开：`DecodeScheduleRecord`、`Create*ScheduleRecord`（after/at/every/daily/weekly/cron/rrule）、
  `UpdateScheduleRecord`、`UpdateRRuleScheduleRecord`、`NormalizeRRule`、`Resolve*Occurrence`、
  `Http*`-无关的 `Parse*Input`/`CanonicalizeTimeZone`/`CanonicalizeCronExpression`/`NormalizeWeekdays`、
  `FormatScheduleLocalTime`、`RenderReminderFraming`/`RenderRecurringReminderBatchFraming`、`ScheduleTitle`、
  `ScheduleInputError`（`Code`/`Message`/`Cause`）、`ScheduleLogError`。
- Remote（namespace `schedule`，全部 direct/unary）：`deliveryLimits`、`create`、`list`、`catalog`、`view`、
  `history`、`run`、`deleteInactive`、`edit`；`create`/`edit`/`run` 声明 `signal`。
- 事件：`schedule/changed`（emit）；`schedule/resolve-agent`（async waterfall，terminal 由服务提供）。

## 偏离

1. **时间与定时器是显式 seam（`Clock`）**。DSH 的 spec 用 vitest fake timers 冻结真实时间；Go 没有等价物，
   所以 `NewScheduleRuntime`/`ActivateWith` 接受 `Clock`（`Now`/`AfterFunc`）。生产用 `SystemClock`，
   测试用可控 fake；`Runtime` 之外没有别处读墙钟。行为不变。
2. **epoch 是 `int64`**（同 packages/util/time 偏离 1）：DSH 传 `NaN`/分数的 `Date.parse` 结果在 Go 里不可表示，
   相应 spec 参数（`NaN`、`0.5`）无法构造，其余断言保留。
3. **`scheduleTaskSchema` 的 transform 顺序**：Go 用 `ScheduleTask` 结构体字段顺序写出（record、involvedSessionIds、
   status、createdAt、updatedAt、pendingDelivery、target、lastDelivery、deliveryHistory），与 DSH 的 zod
   transform/`revisedTask` 展开顺序等价可达但不必逐字节一致；同一行在 DSH 侧经 schema 重新解析，键序不可观测。
   文件级格式（`unit`/`global`/`tables`、2 空格缩进、尾换行）与 storage-json 后端完全一致，测试断言磁盘字节不变。
4. **`Session controller` 注入路径**：DSH `ctx.inject(['sessionController'])` 拿服务实例；Go 内核的
   `Provide`/`Get` 是类型化的，因此服务用 `GetNamed("sessionController")` + 本地接口断言获取 provider，
   并额外提供 `ActivateOptions.Controller` 供测试替换（DSH 的 harness 直接替换服务）。
5. **`create.cwd`/`agentPreset` 用 `*string`**：Go 结构体无法区分"未给"与"给了空串"，而 DSH 明确拒绝后者
   （`target create cwd and agentPreset must be non-empty when present.`）。Wire 形状不变（`omitempty`）。
6. **`localeCompare` → `strings.Compare`**：`compareEntries` 对 ISO 时间戳与 `schedule-<uuid>` 排序，
   两种排序在 ASCII 上一致。
7. **Workspace 与 Session 标题是显式 seam（`WorkspaceGateway`/`TitleGateway`）**：DSH 的 spec 用普通对象替换
   `workspaceRegistry` 与 `sessionTitle`；Go 的服务键是类型化的，`*workspace.WorkspaceRegistry`、`*SessionTitleService`
   无法替换。因此 `ScheduleRuntime.SetWorkspaces/SetTitles` 接受窄接口（生产 path 默认从 ctx 取真实服务，
   经 `workspaceAdapter` 适配），与偏离 4 的 `Controller` 同一模式。行为不变。
8. **大批量 delete-inactive 用例的规模缩小**：DSH 用 5000+5000 行、24 轮 × 100 行重播；JSON 后端每次
   写都重写整个 unit（本机 `dsync` 约 4 MB/s），故 Go 用例取 300+300 行、6 轮 × 20 行，**批量不变式**
   （一次 `deleteRecords` 带走全部 ended 行、active 行不受影响、每轮一次 `schedule/changed`）逐条保留。
   另：`runtime.spec` 的「时间回调保持 pending」用例把 `transact` 计数放宽为「不并发 + 有推进」，
   因为 Go 的空闲边界唤醒是 goroutine，可能并入合并后的第二次回调而非另起一次（DSH 的微任务顺序固定）。
9. **`removeRows` 的 labeled 分支不可达**：DSH 在 `catch (error)` 里区分 `error instanceof Error`；
   Go 的 `error` 总是 error，非 `Error` 的拒绝不可构造，故该分支保留但恒不触发（对应上面未移植的第 3 条）。
10. **通知告警文案**：DSH 用 `inspect(error)`（`Error: <message>`），Go 侧统一用 `%v`，因此
   `schedule: could not notify Session "x": <message>` 少一个 `Error: ` 前缀；断言按包含匹配。
11. **`AbortSignal` → 未接线的 `context.Context`**：Remote 方法声明 `signal`（线上形状一致），但
   `Create`/`Edit`/`Run` 只在 FIFO 入队后检查一次（DSH 也是），本移植未把内核取消信号继续传入
   `sessionPersistence.Stat` 的读取（DSH 传 `{signal}`）。
12. **`lastDelivery.targetSessionId` 恒在线上**：DSH 的 `ScheduleDeliveryReceipt` 把该字段定为必填，
   v1 收据缺它就由 schema transform 用任务的 target 补齐；Go 侧同样在读取时补齐
   （`storage.go` 的 `normalize`），所以 Wire 结构体去掉了 `omitempty`，缺值不可能被静默省略。
   v2 文件里记录的仍是 v1 形状，写入侧不变。
13. **服务句柄不随访问者绑定**：DSH 的 `ctx.schedule` 是 accessor-scoped，`submit` 里的
    `this.ctx.fiber.assertActive()` 观察**调用者** fiber（所以被卸载的 consumer 提交得到 `INACTIVE_EFFECT`，
    而 UNLOADING 期间仍可提交）；Go 的服务是共享指针，`Submit` 断言**服务自身** fiber。`source_delivery_test.go`
    用 `sourceConsumer` fixture 在自己的 Context 上做同一断言来保留这两个观察，`Submit` 自身只断言服务 fiber
    （`TestSourceRefusesACapturedStoppedService`）。
14. **内核在 dispatch 边界吞掉监听器 panic**：`schedule/changed` 监听器抛错由内核 `callSyncListener` 捕获并以
    `log/slog` error 上报，Go `emitChanged` 的 `recover` 分支因此不可达。断言改为「任务与定时器不受影响 +
    内核日志含 panic 详情」（`plugin_test.go` 用 `log/slog` handler 采集），DSH 的 warn 文案不可构造。
15. **`*storagedomain.Domain.Close` 恒返回 nil**：它吞掉 backend unit 的关闭错误，所以 DSH
    「关闭失败的告警不得替换 key mismatch 诊断」用例在 Go 侧不可构造；key mismatch 本身由
    `TestPluginRejectsAPersistedTaskWhoseKeyDisagrees` 覆盖。
16. **fake clock 一次性跳到目标时刻**：vitest 的 fake timers 逐 timer 推进（每个 timer 在自身到期时刻触发，
    `Date.now()` 也是该时刻）；Go 的 `fakeClock.Advance` 先跳到目标再按 deadline 顺序触发。需要「每次投递
    各自的 deliveredAt」的用例（pre-existing bindings）因此拆成两次 `advance`，断言一条不减。
17. **`Edit` 没有取消信号**：见偏离 11；DSH「取消已入队的管理编辑」用例不可构造。

## 未移植

无（余下的 spy 拦截式断言与两个环境的 e2e 见下节，逐条给出等价证据）。

## 剩余断言（测试机制差异 / 环境限制，行为在别处已覆盖）

DSH 的这些用例用 `vi.spyOn` 拦截**模块内部私有对象**（`agents.withoutInitiator`、
`ScheduleRuntime.prototype.dispose`、`facility.open`、`ctx.plugin` 返回的可 inspect 句柄、
`child.dispose`/`domain.close`、`controllerChild.await`、`providerClosed`）。Go 侧这些是具体类型或
直接的同步调用，没有可插入的拦截点；同一行为由下列用例在模块边界固定：

- `tests/recovery.spec.ts` 的第 5 例 `create/delete 结果在祖先卸载前已落地` **已直接移植**：
  `recovery_landing_test.go` 处置服务行并拆掉整个 Context，再在同目录重开，create 与 delete 都已在盘面；
  DSH 靠 `agents.withoutInitiator` 的 spy 把祖先处置挂起，Go 用"行卸载 + Context 拆除"给出同一观察。
  余下 2 例（`启动派发准入失败只告警一次`、`storage 在 owner 开始卸载后才打开则不启动派发`）
  是 spy 拦截点：`runtime_test.go` 的处置/告警用例 + `serial_delivery_test.go` 固定同一结果。
- `tests/runtime.spec.ts` 的 1 例（`root shutdown 关闭 AgentRegistry 准入后排队的时间回调被拒`）：
  `TestSourceRefusesACapturedStoppedService`（`source_delivery_test.go`）与
  `runtime_test.go` 的处置排空用例覆盖同一收敛。
- `tests/source-delivery.spec.ts` 的 6 例（构造即用的服务在域打开前拒绝提交、已入队管理编辑的取消、
  绕过 controller 绑定的 join 收敛、借用 provider 在 create/resolve/flush 回执期间被持有、域关闭拒绝时
  回收 controller 子 fiber、storage 关闭期间拒绝新提交）：前两项是 Go 形状差异（同步
  `NewScheduleService`、无 `AbortSignal`，偏离 11/17），其余是上述 spy 拦截点（偏离 13–17）；
  行为由 `TestSourceUnloadsAnUnusedProvider…`、`TestSourceDrainsAcceptedWork…`、
  `TestSourceFinishesQueuedDeliveries…` 与 `plugin_test.go` 覆盖。
- `tests/delete-inactive.perf.ts`：性能基准脚本，不是行为 spec；批量不变式由缩小规模的
  `delete_inactive_test.go` 固定（偏离 8）。
- `tests/expected/source-task-input-confinement.expected.e2e.ts`：需要 shipped CLI（`--profile headless`
  + patch 行图）、真实模型驱动的工具调用、真实写执行器与沙箱权限策略三者同时在场；
  Schedule 侧可断言的契约（source 输入就是一条普通 user message、模型读到的与日志逐字节同源、任务
  不被消费）由 `TestCompositionSourceInstancesThroughTheLoader` 与 `source_delivery_test.go` 覆盖，
  另三者分别属于 `apps/cli`、`packages/tool-fs`、`packages/sandbox/*` 的 e2e（环境限制）。

## 未移植（非宿主行为）

- `src/client.ts`（纯 `export type *`）、`tsconfig.json`、`README*.md`、`locale/*.json`（文案随前端产物）。
- TypeScript 的类型断言与 `Object.isFrozen` 冻结（Go 值语义）。

## 本轮修复的真缺陷（回归测试已覆盖）

1. **时间信号被关闭拒绝时不再告警**：`NewScheduleRuntime` 的时间回调原先对
   `SourceError{SOURCE_CLOSED}` 也走 `reportFailure`，而 DSH 明确吞掉这一种（关闭即无待扫）。
   `runtime_test.go` 的 `TestRuntimeContainsOnlyTypedTimeAdmissionShutdown` 三例（closed/other-code/foreign）
   固定了「closed 不告警、其余各告警一次」。
2. **持久读失败被静默吞掉**：`allTasks()` 原先吞掉 `tasks.Entries()` 的错误，域被 quarantine 后
   `Catalog`/`List`/`DeleteInactive` 会把「读不出来」报告成「没有任务」。现在错误向上传播
   （`DeleteInactive`/`List`/`stopSessionTasks`/workspace activity 均按 DSH 拒绝），并新增
   `CatalogChecked()` 供 Remote `catalog` 使用；同步访问器 `Catalog()` 保留并记录为返回空目录。
   `delete_inactive_test.go` 的 `TestDeleteInactiveQuarantinesTheDomainOnUnknownState` 覆盖。
3. **`status: null` 被静默读成 active**：`parseScheduleTask` 对 `"status": null` 的 `json.Unmarshal`
   不报错、保持默认值 active，DSH 的 enum 会拒绝。现在要求 JSON 字符串。
   `domain_restart_test.go` 的 `TestDomainRestartRejectsMalformedPersistedValues` 覆盖。
4. **历史布尔字段接受 null**：`earlierRecordsUnavailable`/`earlierRecordsPruned` 同样被 null 静默当作
   false；现在要求真正的 JSON 布尔（`parseStoredBoolean`）。
   `recovery_test.go` 的 `TestRecoveryRejectsMalformedEarlierHistory` 覆盖。
5. **测试侧共享状态竞态（`-race`）**：`execution_test.go`/`loop_delivery_test.go` 的用例把
   commit 回调写入的 `tasks`/`commits` 与测试 goroutine 的读取共用无锁副本；改为 `taskStore`
   （互斥量保护的提交与快照）。产品侧无需改动，`-race` 全绿。

## 验证

`gofmt -l` 干净；`CGO_ENABLED=0 go vet -tags purego ./packages/schedule/...` 干净；
`CGO_ENABLED=0 go test -tags purego -count=1 -p 1 ./packages/schedule/...` 与
`CGO_ENABLED=1 go test -tags purego -race -count=2 -p 1 ./packages/schedule/...` 全绿。

本轮补的三类 spec：`plugin_test.go`（24 `it`，展开后 31 例）、`source_delivery_test.go`（28 `it` 中 22 例）、
`composition_e2e_test.go`（2 个 loader 组合 e2e，覆盖 `expected/*.e2e.ts` 的 2/3 与第三个的 schedule 侧契约）。
服务生命周期夹具在 `lifecycle_harness_test.go`：`testControllerRow` 在运行中 provide/unprovide
`sessionController` 键，`testScheduleRow` 把服务挂在自己的 plugin fiber 上（`fiber.Dispose()` 即卸载），
`archiveSession` 走真实 Workspace registry 的 `StopActivity` 分发。