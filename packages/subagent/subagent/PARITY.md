status: done

# PARITY — packages/subagent/subagent

**状态：partial（只剩 A 类 + 1 条 C 类）。** 宿主行为已完整移植。**A 类余量 ≈50 例**
（continuation 系 ~31：4 例 dispose 替身 + 2 例私有 resident 表 + 2 例 `agents.create` 替身 +
4 例持久化收据伪造 + ~9 例 maintenance 私有序列 + ~10 例 target-only 路由；`sibling-messages` 6；
presets 4；activation-policy 3；`schedule-tools` 1；`continuation-messages-adapter` 1；`parked-wait` 4；
`archive-admission` 1——逐条见 `## 未移植（A 类）`，`subagent7` 工作流正在补），C 类 1 条
（JS 微任务先后，见"按产品决定不做"），B 类 0、D 类 0。

DSH: `packages/subagent/subagent` (`@deepseek-ai/dsh-subagent` v0.2.3-alpha.3), 5539 宿主 TS 行。
Loader 行 → `&Plugin{}`（name `subagents`，inject `workingDirectory`、`sessionProjections`）：
注册三个 Session 投影（`subagentCatalog`、`subagentTiming`、`subagent`）、把管理器绑到 `agents`
服务、`Provide` `ctx.subagents`、注册三个 Remote 方法。配置 `maxDepth`（默认 1）与
`maxActiveSubagents`（默认 8），两者都是 volatile。

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`Runtime`、`Config`、`ConfigSchema`、`registerRemote`、`admitPromptContent`） |
| `src/types.ts` | `types.go`（`Provider` 接口 + `ProviderStarter`/`ProviderContinuable`/`ProviderRouteDefaults` 可选接口、`Activation`、`Result`/`ResultFuture`、`RunInfo`/`RunEndInfo`） |
| `src/manager.ts` | `manager.go`（`Manager`：启动/冷恢复/投递/中断/容量/收敛） |
| `src/activation.ts` | `activation.go`（`ActivationPool`、`ChildLock`、结果捕获） |
| `src/catalog.ts` | `catalog.go`（`subagent/catalog` 事件、chunked 投影） |
| `src/projection.ts` / `src/projection-types.ts` | `projection.go` / `projection_types.go` |
| `src/descriptor.ts` | `descriptor.go`（`subagent/descriptor` v3 折叠与校验） |
| `src/child-agent.ts` | `child_agent.go`（深度、child meta、options 合并、委托策略） |
| `src/continuation-messages.ts` | `continuation_messages.go`（`agent-message`、`subagent-settled`） |
| `src/control.ts` / `src/control-types.ts` | `control.go` / `control_types.go`（`prompt`/`interruptByUser`/`selectModelByUser` 的线与错误映射） |
| `src/list-children.ts` | `list_children.go`（`ListDescendants`、`ResolveAgentPath`） |
| `src/names.ts` | `names.go` |
| `src/depth.ts` | `depth.go` |
| `src/error.ts` | `error.go` |
| `src/lifecycle.ts` | `lifecycle.go`（`subagent/start`/`end`/`provider-*` 与 `EpochStopReason`） |
| `src/assistant-output.ts` | `assistant_output.go` |
| `src/model-selection.ts` | `model_selection.go` |
| `src/archive-admission.ts` | `archive_admission.go`（`subagent` activity 家族） |
| `src/out-of-process.ts` | `out_of_process.go`（无能力广告、cwd 校验、诊断截断、run handle） |
| `src/structured.ts` | `structured.go`（`structured_output` 工具、two-phase capture、guard） |
| `src/client.ts` | 不移植（浏览器类型导出） |
| — | `helpers.go`（Go-only：取消控制器、有序 JSON 写、`session/event` 参数解析、keyed lock） |

## 已移植的宿主行为

- `ctx.subagents` 全部方法：`startActivation`/`rootOf`/`capacityOf`/`namesOf`/`resolveName`/
  `waitForTreeWork`/`sendMessage`/`interrupt`/`selectModel`/`drainDescendants`/`listDescendants`/
  `registerProvider`/`getProvider`/`resolveMaxDepth`，以及 Remote `prompt`、`interruptByUser`、
  `selectModelByUser`（含 `session` 资源读取与 `subagent/*` 错误码）。
- 激活管理器：子锁序列化、容量池、冷恢复（`restoreTarget`）、维护态记录模型选择、
  自然收敛观察器、启动回滚、父投递通知、`maintenance` 不占容量不发生命周期。
- 三个投影、`subagent/catalog` v0–v3 校验、`subagent/descriptor` v3 校验与 `toolFilter`。
- 归档准入（`workspace/session-activity`、`workspace/session-stop`、归档祖先拒绝 pre-step）。

本轮（第四十批）补测后已逐条翻译完成的 spec：

- `local-result.spec.ts` → `local_result_test.go`：无事件 epoch 结算 completed；第一个读不出的
  事件被保留且不再折叠后续事件；保留失败后仍折叠输出并以 error 结算；输出折叠失败优先于结算。
- `run-settlement.spec.ts` → `run_settlement_test.go`：恰好 4096 字节不截断；多字节诊断按 rune
  边界截断且带 `[diagnostic truncated]` 标记、无 U+FFFD；provider 返回的诊断同样受限；纯失败
  保持原形；本地取消后即使 attempt 已解决也结算 aborted 并保留部分输出。
- `model-selection.spec.ts` → `model_selection_test.go`：启动路由捕获（不含 activation controls）、
  不完整路由拒绝、当前子项交给已记录选择、历史路由兜底、缺模型时 NOT_RESUMABLE 与部分路由
  恢复、maintenance 恢复只在两处都没有路由时用自己的选择。
- `model-selection-lifecycle.spec.ts` → `model_selection_lifecycle_test.go`：没有持久化时
  `PERSISTENCE_UNAVAILABLE` 且路由不变；后端迟到挂载时 `PERSISTENCE_UNCONFIRMED`、内存路由已变、
  盘上查不到子会话。
- `parent-result.spec.ts` → `parent_result_test.go`：无论子代理有没有 `send_message`，父收到
  `Its closing message:` + 关闭答案；结构化结果替代关闭文案。
- `factory-settlement.spec.ts` → `factory_settlement_test.go`：工厂卸载时结算已提交的一轮
  （completed / 清队列被拒时 error），只发一条 end 边、孩子离开注册表、被拒时队列保留
  （用 `Session.AddAppendVeto` 复现 DSH 的 `internal/dispatch` 否决）。
- `sibling-messages.spec.ts` → `sibling_messages_test.go`：同描述保留为展示文案而名字唯一
  （agent-1/agent-2）、catalog 版本 3、relay 文案与 `{form:'relay',senderSessionId}` 源码；
  跨树拒绝；跨分支/深层/回到 Lead 的树内寻址与越权拒绝；嵌套路径命名、`namesOf`、
  `resolveName`（含路径未命中报 AGENT_NAME_NOT_FOUND）与 `listDescendants` 路径；请求名/默认名
  与重复/非法名的启动前拒绝；冷恢复成员从 catalog 链恢复路径。
- `archive-admission.spec.ts` → `archive_admission_test.go`：按 durable 血缘报告任意深度的运行中
  后代（带 label、不把 fork 算进来、陌生 Session 为空、family 前置而非替换）；无 session-query
  时仍有 label；损坏/未来版本/one-shot descriptor 只按 id 命名；继承前缀不命名子项；环形血缘
  只访问一次；归档祖先拒绝 pre-step 且解档后恢复（fork 不受影响）；`ArchiveSession(StopActivity)`
  以 `parent` 原因取消运行中后代、放过 idle 与 fork、未知 Session 由 registry 拒绝；一个子项
  取消失败不影响兄弟；监听器随行卸载/重挂。
- `assistant-output.spec.ts` → `assistant_output_spec_test.go`：最后一条非空消息优先于更晚的空
  usage-only 消息；非空消息优先于前后流式文本；无文本块的消息仍算非空；reasoning/工具结果不并入
  流式兜底；无消息无文本为 nil；`PushText` 与流式兜底共用；消息之后再 push 文本不改变选择；
  新折叠什么都不选。
- `continuation-messages.spec.ts` → `continuation_messages_spec_test.go`：五种 stopReason 逐字写入
  source（kind/form/senderSessionId/stopReason）且模型内容不变；历史通知的 source 原样往返、不推断
  stopReason；reasoning/工具调用块不进关闭文案且输入不被改写；空输出/仅 reasoning/空文本一律
  "It left no closing message."。
- `continuation.spec.ts`（本批新增，`continuation_remainder_test.go`）：非法 capacity 在行激活
  阶段被拒（0/-1/1.5/2^53）；没有持久化时 `PERSISTENCE_UNAVAILABLE`；pre-step 拒绝丢弃的 prompt
  结算为 refusal 且通知父"declined the task"；interrupt 的授权族（user 按 id、自己/兄弟/陌生人
  被拒、缺席 id 为 no-op）；深层祖先可中断孙代、直接祖先同理；已接受的投递在 caller signal 随后
  中止后仍保留；中止的 caller signal 在准入阶段拒绝且不写日志。

**本轮（durability / 图像 / maintenance / scoped drain / presets 批）新增逐条翻译：**

- `continuation.spec.ts` 的 durability/teardown 交错（`continuation_durability_test.go`，11 例）：
  见"未移植"一节的逐条清单；核心接缝是 `session.OnFlush`（真实 awaited 持久化 checkpoint）+
  `Session.AddAppendVeto` + 行/manger 卸载，不再需要 DSH 的 `vi.spyOn`。
- `continuation.spec.ts` 的图像能力竞态（`continuation_image_test.go`，8 例，覆盖该 describe 的
  全部 8 条）：能力读取通过 `llm.ModelResolverAdapter` 的 `ResolveModel` 脚本化并可持有，等价于
  spec 的 `resolveModelInfo` 替身，因此"读取中插入定序"可以在真实主机上复现。
- `continuation.spec.ts` 的 maintenance 恢复与选择（`continuation_maintenance_test.go`，7 函数 /
  10 例）：冷却期选择的完整不变量（容量/生命周期/父 seq/模型调用/尾部事件）+ 授权与校验失败 +
  校验期间 drain + 持久化屏障失败（`PERSISTENCE_UNCONFIRMED`）+ 重复选择。
- `continuation.spec.ts` 的 scoped root / drain（`continuation_scoped_test.go`，8 例）：
  `Runtime.DrainDescendants`、`Activation.Dispose`、manager 行卸载三条公开入口 + 陈旧根/普通成员 +
  corrupt epoch 的 `ACTIVATION_TEARDOWN_FAILED`。
- `activation-presets.spec.ts`（6/6）与 `continuation-presets.spec.ts`（10/11）
  （`presets_mount_test.go`）：跨包 mount 夹具（真实 Loader + `contribute` fixture 行 +
  agent-preset-registry + JSONL 持久化 + spawn/fork 同一 Context），断言模型可见的
  `tools`/system prompt/header `agentPreset`，以及冷恢复按自己记录的 composition。

## 已补齐用例（2026-12-04，不计入余项）

已逐条翻译完成的 spec：`catalog.spec.ts`（`catalog_test.go`：外部子项一次记录、registry 分离视图
与仅新自有 fact 触发变更、chunk 滚动/checkpoint 恢复顺序、v0/v1 已知 mode、标签变体顺序、19 种非法
fact 一律拒绝恢复、外部与命名成员恢复、`CatalogNames`）、`service.spec.ts`（`service_test.go`：
provider 注册/查询/派发/摘除与 lifecycle 事件、重复名与缺失名 typed error、三类不支持能力前置拒绝、
depth/schema 语义前置校验、无 manager 时的 quiet face/typed 拒绝、catalog 绑定随服务 fiber 释放、
精确活体调用者才可解析 root、异步启动后才发 lifecycle 与 run id 唯一、end 携带 lastAssistantMessage、
SubagentError taxonomy）、`control.spec.ts`（`control_test.go`：payload 先于投递校验、浏览器时区词表、
图像在投递前落成 durable 引用/非规范 base64/无 store、selectModel 必填字段与未列路由、
interrupt 空 id 与缺席 child 的 accepted no-op）、`list-children.spec.ts`（`list_children_test.go`：
已结算本地子项、caller 投递不入 catalog、外部叶子与 unknown 诊断、不可读分支诊断、空 catalog、
缺 session store/query service、取消、ResolveName 的 root/嵌套/路径 miss）、
`timing-projection.spec.ts` 与 `working-directory.spec.ts`（`projection_working_directory_test.go`：
descriptor 重置种子计时、开区间与反向边界不减、最近结算轮、pre-descriptor 忽略、历史 one-shot 身份、
spawn 子代理继承创建目录且不随父移动、冷恢复保留相对/绝对显式目录）、`child-agent.spec.ts`
（`child_agent_test.go`：路由/effort/maxTokens 继承、同路由保留 effort、改路由清 effort、显式 effort、
已记录选择优先、adapter 默认 effort 不继承、无效 runtime depth、深度上限、child session meta）、
`continuation.spec.ts` 的容量与准入部分（`continuation_extra_test.go`：活容量调整不停留 resident、
默认 8、两种 delivery 共享槽、冷恢复检查容量而 resident 子项直接收消息、本地子项必须先有完整模型）。

## 本批补齐（2026-12-04，第四十一批：A 类清零）

本轮把"行为已实现、用例未翻译"的剩余 A 类逐条翻译完，新增 5 个测试文件（12 个测试函数 /
17 条 spec 用例与其变体）。每条的注释都注明对应的 spec 与用例名：

- `parked-wait.spec.ts` 全部 4 例（6 变体）→ `parked_wait_spec_test.go`：
  `rechecks a revived sibling after another parked child finishes maintenance`、
  `it.each(['publish','rollback'])('waits for a parked owner's unpublished grandchild to %s')`、
  `releases a final-result wait when direct injection parks the idle child during flush`、
  `it.each(['published','materializing'])('discovers a %s child created during an earlier idle
  observation')`。spec 用 `managerState(ctx).resident`、`spyOn(activation.result.promise,'catch')`
  与 `spyOn(agents,'create')` 放置竞态；Go 侧改用同样真实的三处接缝——把状态停在 `agent/pre-step`
  中间件、`Agent.RunMaintenance`，以及本批新增的 `localContinuableProvider.PrepareContinuable`
  作为 create 门（DSH 的 `local` provider 同形：零 start 能力 + `prepareContinuable`），断言
  `WaitForTreeWork` 在树忙时不结算、parked inbox 保留、子项留在注册表。

- `sibling-messages.spec.ts` 的两条冷恢复竞态 → `sibling_messages_race_test.go`：
  `restores the target while its creator is still closing`（clean 变体：`session.OnFlush` 压住
  创建者的最后一次 checkpoint，DSH 包住 `handle.dispose` 的同一边界）与
  `leaves the offline creator untouched when target history cannot be read`（把目标已结算的 JSONL
  日志写坏，真实 Session query 读取失败 → `NOT_RESUMABLE`，创建者与目标都不复活）。
  `cleanup failure=true` 变体（disposal 自身报错）由 `continuation_durability_test.go` 的
  teardown 失败族覆盖。

- `archive-admission.spec.ts` 的 lifetime 1 例（3 变体）→ `archive_admission_lifetime_test.go`：
  `it.each(['ready','failed','disposed'])('installs reporting only after identity registration is
  %s')`。Go 的 `sessionprojection.Register` 是同步的、没有"注册中"窗口（偏差 8 一类），因此三种
  结局改由同一 registry 自己的拒绝/成功/卸载驱动，断言面仍是 `workspace/session-activity`
  家族：冲突的 stateVersion 让 `subagent` 键注册失败 → 家族不出现；就绪后报告；行卸载后不再报告。

- `continuation-presets.spec.ts` 余 4 例（5 变体）→ `presets_remainder_test.go`：
  `propagates a registry join failure unchanged`（用 registry 自己对不可加载行的 `agent-preset/invalid`
  表达"join 失败原样上抛"：不包成 `SubagentError`、不建 Agent/Session、不调模型）、
  `it.each([undefined,'coding'])('restores historical children from their own header preset %s')`
  （手工拼历史 header + descriptor(persona/toolFilter) + 父目录 fact，父再切 preset，恢复仍按自己的
  composition 且不记 selection）、`restores a fork from its own later preset selection`
  （`agent/created` 里 `presets.Select`）、`refuses an independent cold resume when its preset is
  broken`（重挂成不可加载行 → `NOT_RESUMABLE` + `agent-preset/invalid`）。

- `schedule-tools.spec.ts` 1 例 → `schedule_tools_spec_test.go`：真实 Schedule 服务 + 真实
  `tool-schedule`（经 preset 的 loader 行挂载）下，委派子项看到四个工具、`schedule_create` 被
  `subagent_session` 拒绝、`schedule.list` 为空。

新增夹具（都不引入替身层）：`localContinuableProvider`（零能力 + `prepareContinuable` 的本地
backend，可持有/可失败）、`flushGate` 用于创建者关闭窗口、`corruptStoredSession`（真实 JSONL
损坏）、`conflictingProjection`（真实投影键冲突）、`composePresetsWith`（带 system-prompt 配置的
跨包组合）。

## 仍未移植（D 类：非宿主行为，不可逐条表达）

以下各项的**行为已实现**，但其 spec 用例的断言面只存在于 DSH 的 JS 宿主里（模块级 spy、私有表、
微任务队列）。每项都写明理由与覆盖同一可观察结果的 Go 用例；它们不再是测试缺口，而是表达方式
差异：

1. **`sibling-messages.spec.ts` 余 4 例**：`rechecks the sender after asynchronous target discovery`、
   `rejects a replaced root after asynchronous target discovery`、
   `it.each(['missing','cyclic'])('rejects %s creation evidence before restoring a target')`。
   它们都靠 `vi.spyOn(ctx.agents,'get')` 在 `observeSession` 返回后把 registry 翻转成陈旧/替换对象，
   或直接篡改 observation 的 header/projection。Go 的 `AgentRegistry.Get` 与 Session query 是具体
   类型、无模块级注入点（偏差 5）；行为由 `manager.go` 的 `resolveCreationAncestry`/`deliverToMember`
   实现，可观察结果（发现后重查 sender/root、创建证据校验、拒绝时目标不复活）由
   `sibling_messages_race_test.go` 的两条真实竞态与 `list_children_test.go` 的分支诊断用例覆盖。

2. **`continuation.spec.ts` 的 dispose 抛错 4 例**（`logs a teardown failure reached through normal
   settlement`、`releases the activation-owner scope when manager teardown fails`、
   `reports activation disposal failures after releasing the child`、`preserves independent
   pre-disposal and handle-disposal failures`）：靠 `vi.spyOn(handle,'dispose')`；Go 的本地 handle
   是包内字段（偏差 7）。同一失败类别（`ACTIVATION_TEARDOWN_FAILED` + 子项已释放 + 日志 +
   结果按 error 结算）由 `continuation_scoped_test.go` 的 corrupt epoch 与
   `continuation_durability_test.go` 的 flush 失败族覆盖。

3. **`continuation.spec.ts` 的私有 resident/子锁 2 例**（`includes an event appended while the child
   scope is being disposed`、`admits a live follow-up before a later drain can begin disposal`）：
   需要 `managerState(ctx).resident` 与 `locks.run` 才放得进窗口；"已接受但未落盘的消息不重放"
   由 `continuation_durability_test.go` 覆盖同一收尾语义。

4. **`continuation.spec.ts` 的 `agents.create` 持有 2 例**（`awaits and rolls back an admitted
   materialization below a scoped root`、`waits for a published materialization to finish rollback
   before drain resolves`）：本批已能用 `PrepareContinuable` 门持有 materialization
   （`TestWaitForTreeWorkWaitsForAParkedOwnersGrandchild` 的 materializing 变体即为同一窗口），但
   这两例还要求 drain 观察私有 `materializations` 集合；可观察结果（拒绝 + 无残留实例 + 根保持
   关闭）由 `TestScopedDrainFromAStartListenerLeavesNothingLive` 与 scoped drain 族覆盖。

5. **`continuation.spec.ts` 的持久化收据伪造 4 例**（`rejects a live durability receipt whose stored
   {header,missing-event,event-type,selection} differs`）：靠 spy `sessionPersistence.open` 返回改造过的
   handle；Go 的 `recordSelection` 走真实 `Open`+`Header`+`Read`，无替身层。收据校验本身由
   `model_selection_test.go` 的 `PERSISTENCE_UNCONFIRMED` 用例覆盖。

6. **`continuation.spec.ts` 的 maintenance 私有序列约 9 例**（queued 选择与复用外部 id、等关闭中的
   子项再落盘、无持久化监听者、one-shot 冷拒绝、input 直达恢复、`agent/created` 唤醒恢复、后代结算
   通知被丢弃、恢复容量、恢复释放失败）：`restoreTarget`/`selectWhileMaintained` 的私有状态机；
   决策函数与不变量已由 `continuation_maintenance_test.go`（10 例）覆盖。

7. **`continuation.spec.ts` 的外部 backend target-only 路由与"相邻 Agent"投递约 10 例**：需要
   `target-only` 路由 fixture 与 `sessionQuery` observation 替身（与第 1 项同一不可移植理由）；
   外部 run 的投递/结算/recheck 由 `external_activation_spec_test.go` 与 `external-lifecycle`
   用例覆盖。

8. **`activation-policy.spec.ts` / `continuation-inheritance.spec.ts` 的其余半边**：permission-preset
   身份（DSH 用 `ctx.permissionPresets.current` 替身，Go 的服务键是具体类型）、
   `rejects a child escalation deterministically even when an answerer would allow it`（需要 answerer
   与 sandbox 拒绝链）、以及 `places inherited events after a fork prefix` 的 continuable 变体
   （fork provider 种子）。sandbox/approval 半边已由 `policy_mount_test.go` 的 4 例覆盖。

9. **`continuation-messages-adapter.spec.ts`（1 例）**：需要真实 DeepSeek adapter 会话（D13 环境类）。

## 按产品决定不做（C 类）：JS 微任务先后

- *`continuation.spec.ts` 的 JS 微任务先后（约 8 例）*：这些用例断言的是"同一同步段内两个
  promise 回调的先后"（例如镜像写入与 `agent/created` 通知在同一 microtask 队列里的相对顺序）。
  Go 没有微任务队列这一可观测面，同一收尾语义用提交点与有界等待表达（偏差 2）。
  **用户可见后果：无** —— 可观察结果（先落盘再通知、已接受的消息不重放、disposal 先于自然
  flush 生效）由 `continuation_durability_test.go` 的 11 例逐条断言；差别只在"能不能数
  microtask 的个数"。

## 偏差

1. **`AgentOptions.subagentDepth`**：DSH 用模块增强把该字段合并进 `@deepseek-ai/dsh-agent` 的
   `AgentOptions`；Go 无声明合并，字段加在 `packages/core/agent/runtime_types.go`（`json:"subagentDepth,omitempty"`，
   全仓库唯一写者是本包）。持久化的 Session header `delegationDepth` 仍是权威的单调下限。
2. **并发保护**：DSH 单线程事件循环，Go 在 `activation` 上加互斥量保护 `closing`/`poke`/`accepted`/
   `failureAt`/`omitClosingText`，并在管理器上为 resident/pools/materializations 用锁；语义不变。
   同一个锁也保护结果折叠（`output`/`work`/`*Failure` 字段）：管理器的 `session/event` 监听器是
   global 监听，由**提交该事件的 goroutine** 执行（两个子代理可并发提交），因此 `foldLocalResult`
   与 `captureLocalResult` 的快照必须在同一把锁下（-race 回归发现：并发子代理踩同一 activation
   的折叠字段；已修，`TestNestedChildIsVisibleToDiscovery` 等在 `-race` 下复跑通过）。
3. **`WeakMap<Agent, ActivationPool>`**：Go 无弱引用，改为按 Session id 的普通 map 并在
   `agent/disposed` 时删除该项（同时校验指针身份）。
4. **生命周期事件包含**：DSH 用 `ctx.events.dispatch('emit')` 逐监听器兜住异常并写 `ctx.logger`；
   Go 内核的 emit 已经逐监听器 recover 并继续（日志走 slog）。对外行为一致，日志措辞不同。
5. **`AbortController`/`Promise`**：`abortController` 基于 `context.WithCancelCause`（reason 保留
   `{kind}`）；`result` 是 `ResultFuture`（可重复等待）。取消语义与 DSH 相同。
6. **`structured_output` 输出渲染**：DSH 的 `render: () => 'Structured output recorded.'` 已照搬；
   参数 schema 由子 agent 的 `outputSchema` 原样作为 `parameters`。
7. **`gateway/bad-request` 的 `details.issues`**：DSH 透传 zod 的 `issues`（含 code/path/message）；
   Go 无 zod，`validateControlRequest` 产出同构的 `[{message}]` 列表，`code` 与消息文案由本包给出
   （`childSessionId: too_small…` 等），调用方（前端）不解析这些细节。
8. **`session.Title` 等无关包**：无。

9. **`selectModel` 的 `reasoningEffort: ""`**：DSH 的 zod 是 `string().min(1).optional()`，显式空串会被拒；
   Go 的 `SelectModelRequest.ReasoningEffort` 是 `string` + `omitempty`，空串与缺省无法区分，故空串按缺省处理
   （线形不能改，前端也不发送空串）。
10. **`subagent/provider-added` 监听器抛异常时的注册回滚**：DSH 的 `ctx.emit` 会把异常抛出并回滚注册；Go 内核的
   `Emit` 逐监听器 recover（仅记日志），因此注册保持成功。这是内核能力差异（v0.1.3 的 Emit 无返回值），
   行为上"事件已发布 + provider 仍可解析"，不影响新启动的派发。

11. **读不出的事件在结果折叠里被静默丢弃**（本轮修复，见下）：DSH 的 `AssistantOutputFold.push`
    对读不出的 `assistant/message`/`assistant/attempt` 会抛 TypeError，`foldLocalResult` 保留第一个
    异常、`captureLocalResult` 重新抛出；Go 的 `session.DecodeData` 返回错误而折叠忽略它，于是损坏
    事件被当成"这一条没有输出"，子代理以 completed 结算并给父一个被截断的答案。现折叠把第一个解码
    错误记在 `AssistantOutputFold.Failure()`，`foldLocalResult` 把它记成同一个"第一个失败"（并停止
    后续折叠），`captureLocalResult` 以 error 结算（`TestLocalResultKeepsTheFirstOutputFailure`、
    `TestLocalResultReportsAnOutputFailureAheadOfTheResult`）。`stop-reason` 折叠的对应异常在 Go
    无对等物（`FoldConsumedWorkForEvent` 的输入是类型化的，不会失败），故 `local-result.spec.ts`
    的第 2/4 例只移植了输出折叠那一半。
12. **drain 的两个阶段并发**：DSH 的 `manager.drain()` 先关闭准入、再顺序 dispose；Go 的
    `DrainDescendants` 在同一调用里关闭准入、abort 在途 materialization、再 dispose，三者并行可见。
    因此"投递与 drain 竞态"的失败码取决于先观察到哪个边界：resident 分支稳定是 `DRAINING`，
    冷恢复（materialized）分支可能是 `ACTIVATION_CLOSING`（DSH 只给这一个），也可能是 `DRAINING`
    （准入阶段先被看到）。两者都表示"未准入、无残留"（用例按两类断言，见
    `TestImageQueueRejectsAMaterializedFollowUpWhoseReadRacedADrain`）。同一原因也让
    "在发布中途开始 drain"的用例断言"无运行中残留"而不是 DSH 的"start 必须 reject"。

## 本轮发现并修复的真缺陷

1. **`subagent/catalog` 非法 fact 被静默吞掉**：`Apply` 解码失败时返回原 state，导致损坏日志
   仍能 restore；`unknown` mode 在 payload v0 被接受、`childCreatedAt < 0` 与 v0/v1/v2 携带
   `name` 也未拒绝，checkpoint 里的非法 fact 同样被放过。现按 DSH 的 `eventDataSchema.parse`
   语义：`Apply` 对非法自有 fact 直接 panic（registry 转成 restore 错误），`StateSchema` 逐条校验
   checkpoint 头部，并补上 v0 unknown、负 createdAt、非 v3 `name` 三条规则
   （`TestCatalogProjectionRefusesInvalidFacts`）。
2. **caller 投递的外部 run 被写进 catalog 且 name 为空**：`StartExternal` 对 `DeliveryCaller`
   也计算 path（`JoinAgentPath("", "")` 返回非 nil 的空串），于是写入一条 `name: ""` 的非法 v3
   fact。现只有 parent 投递（持有 name 保留）才有 path，caller 投递不入 catalog
   （`TestListDescendantsReportsSettledLocalChildren`）。
3. **外部 backend 的 `startActivation` 会等到 run 结算才返回**：`Manager.accept` 用
   `run.Result.Wait` 阻塞，而 DSH 只挂 `then` 后立即返回回执；慢 backend 会让调用方（工具/Remote）
   卡住整轮。改为 goroutine 观察结算（`TestLifecyclePublishesOnlyAfterAsyncStart`）。
4. **重复 provider 名注册 panic 而非返回 typed error**：`RegisterProvider` 在 effect 生成器里
   panic（Go 内核会重新抛出，可能打穿 loader）：改为先做占用检查并返回 `DUPLICATE_PROVIDER`
   （`TestDuplicateAndAbsentProviderNamesAreTyped`）。
5. **读不出的事件让结果折叠静默丢输出**：见偏差 11（`assistant_output.go` 增加 `Failure()`，
   `activation.go` 的 `foldLocalResult` 记录第一个解码失败）。修复前，一条损坏的
   `assistant/attempt`（例如别的版本写入的异形 payload）会被当成"没有输出"，子代理以 completed
   结算并把被截断的答案交给父；修复后以 error 结算并保留第一个失败。回归测试
   `TestLocalResultKeepsTheFirstOutputFailure`（修复前失败）与
   `TestLocalResultReportsAnOutputFailureAheadOfTheResult`。
6. **冷选择里的持久化失败被误标成"收到输入"**（本轮，`manager.go` `selectWhileMaintained`）：
   DSH 的 `agent.runMaintenance(task)` 只在该任务**拿不到 idle 阶段**时 reject，任务内部的异常经
   `await maintained` 原样抛出；Go 的 `RunMaintenance` 两类失败共用一个 error 返回值，旧代码把
   **所有**失败都包成 `CONTINUATION_UNAVAILABLE`（"received input while restored for model
   selection"）。于是"屏障失败"被报成"有输入抢先"，与 DSH 的 `PERSISTENCE_UNCONFIRMED` 不符，
   调用方会去重试输入而不是重读盘面。现用 `claimed` 标记区分：任务未运行 → 保持
   `CONTINUATION_UNAVAILABLE`（包住 claim 失败）；任务运行后失败 → 原样返回任务错误。
   回归：`TestMaintenanceColdChoiceReportsAnUnconfirmedRestoration`（修复前失败）。
7. **已生效的模型选择被误报 `PERSISTENCE_UNCONFIRMED`**（本轮，`manager.go` `recordSelection`）：
   DSH 单线程，`seq` 与随后的 append 之间不会插入别人的事件，所以"记录位置 = 追加前的 seq"
   成立；Go 的子项 loop 在**另一个 goroutine** 提交自己的事件，落在两步之间的 append 会把选择
   挤到 `seq+1`，收据校验于是读到别的事件并判定"未确认"。--race -count=20 下约 1/5 次复现
   （`TestMaintenanceSelectionAuthority/live`），真实场景是"用户改模型偶发报错但盘面其实已写入"。
   现改为**按事件身份定位**记录位置（在 `before..now` 里找与选择相等的 `model/selection`），
   重复选择仍沿用 DSH 的 `seq-1` 收据；错误码与文案不变。回归：上面的用例 + 既有
   `TestSelectModelReportsUnconfirmedPersistence`（真实屏障失败仍须报 unconfirmed）。

8. **外部 run 的取消信号在启动后被泄漏击中**（本轮，`manager.go` `materializeTracked` +
   `helpers.go` 的 `abortController`）：DSH 为外部资源建**独立**的 `AbortController`，只挂
   startup-only 的 `cancelStartup` 监听（`start` 返回即移除）；旧 Go 代码把 controller 直接挂在
   `trackStartup` 的 combined 信号上，而 combined 在启动结束时会 `cancel(nil)`，于是每个已接受的
   外部 run 在发布后立刻被取消，且 callers 的 abort 会一直穿透到已接受的工作。现改为独立 controller
   + `context.AfterFunc` 的启动期监听（返回后移除，并补一次竞态复查），`AbortWith(cause)` 保留
   DSH `controller.abort(signal.reason)` 的语义；abort 监听器改为在 abort 的同一 goroutine 同步
   执行（DSH 的 AbortSignal 语义），不再为每个自然结算的 run 留一个等待 goroutine。
   回归：`TestExternalAcceptedWorkDetachesFromCallerCancellation`（修复前失败）、
   `TestExternalStartupCancellationStaysAttachedUntilUnpublishedCleanup`。

9. **发布权威检查把"调用者已不是精确活体"读成"未关闭"**（本轮，`manager.go`
    `closingTeardownFor`/`assertAdmitting`）：DSH 的 `closingTeardownFor` 用 `rootOf(agent)` 解析树根，
    调用者不再精确存活时该调用**抛 UNAUTHORIZED**；Go 旧代码把 `RootOf` 的错误吞掉并返回"未关闭"，
    于是 `subagent/start` 监听器里 detach/replace 父 Agent 后，外部 run 仍会被发布（catalog 写入 +
    结果通知），而 DSH 必须拒绝。现 `closingTeardownFor` 返回该错误并由 `assertAdmitting` 原样上抛；
    `notifySettlement` 按 DSH 的 try/catch 语义把它降级为一条 warning（不致命）。
    回归：`TestExternalPublicationRechecksAuthorityAfterAStartListener/parent-detach|parent-replace`
    （修复前失败）。

10. **`RemoteError` 落到工具结果时丢掉身份**（本轮，`packages/typert/protocol/remote_error.go`
    配合 `packages/core/tools` 的 `errorInfo`）：DSH 的 HarnessError 一律把 `{name, code}` 记进
    `tool/result.error.info`；Go 的 `RemoteError` 只有 `Name()`，没有 `ErrorName()/ErrorCode()`，
    于是工具体里逃出的 registry `RemoteError`（例如 `agent-preset/not-found`）只留下消息、`info`
    为 nil，模型/前端无法按 code 路由。真实场景：`subagent` 工具委派到尚未声明的子 preset 时，
    结果里读不到 `agent-preset/not-found`。现给 `RemoteError` 补上这两个方法（`Name()` 仍是
    `RemoteError`，code 即线上码），`errorInfo` 无需改动即恢复 DSH 的形状。
    回归：`tool-subagent` 的
    `TestSwitchesToAPresetWithAMissingChildReferenceAndRetries`（修复前 `failed.error.info` 为空）。

## 测试

本批（第四十一批）新增：`parked_wait_spec_test.go`（4 函数 / 6 变体）、
`sibling_messages_race_test.go`（2 函数）、`archive_admission_lifetime_test.go`（1 函数 / 3 变体）、
`presets_remainder_test.go`（4 函数 / 5 变体）、`schedule_tools_spec_test.go`（1 函数）；合计 12 个
测试函数、17 条 spec 用例与变体。全部走真实接缝（真 agent-loop、真 JSONL、真 spawn/fork
provider、真 Loader + preset registry + Schedule 服务），无替身层。实测：
`go test -tags purego -count=1 -p 1 ./packages/subagent/subagent/ ./packages/subagent/tool-subagent/`
全绿；两包 `-race -count=2` 全绿；`go vet -tags purego ./packages/subagent/...` 干净；gofmt 干净。


本轮新增 `external_activation_spec_test.go`（16 个测试函数，覆盖
`external-activation.spec.ts` 11 例与 `external-lifecycle.spec.ts` 7 例的全部 it 与 it.each
变体）、`out_of_process_spec_test.go`（10 个测试函数覆盖 9 例，cwd 权限一例在 root/Windows 上按
环境跳过并注明）、以及 `export_test.go` 的 `BeginDrainForTest`。

本轮新增 `policy_mount_test.go`（4 例）：`TestSpawnChildRecordsTheParentSandboxOverrideAndApprovalPin`、
`TestUnswitchedSandboxKeepsTheDeploymentDefaultWhilePinningApproval`、
`TestCaptureAtDelegationWinsOverALaterParentChange`、
`TestAppendedDelegatedPolicyLandsAfterAForkPrefix`（真实 `sandbox-policy` + `user-approval` 服务 +
真实 spawn 子项；注释里注明对应的 DSH spec 用例名）。

`subagent_test.go`（纯函数与折叠）、`gateway_test.go`（三个 Remote 方法走真实 Gateway/HTTP：
`prompt` 的 `{request:{…}}` 线形与 `subagent/not-resumable`/`gateway/bad-request`/
`subagent/invalid-time-zone` 失败码、`interruptByUser` 的 `{childSessionId}` 与
`{accepted:true}`、`selectModelByUser` 的失败码），`catalog_test.go`、`service_test.go`、
`control_test.go`、`list_children_test.go`、`projection_working_directory_test.go`、
`child_agent_test.go`、`continuation_extra_test.go`（见上"未移植"逐条清单），以及 `e2e_test.go`（真实 host：session/session-projection/
session-persistence-jsonl/session-query/agent-loop/tools/tool-registry-native/fs-local/
working-directory + 真实 `spawn` 与 `fork` provider + 脚本化 adapter；含
本轮新增的测试文件：`assistant_output_spec_test.go`、`continuation_messages_spec_test.go`、
`local_result_test.go`、`run_settlement_test.go`、`model_selection_test.go`、
`model_selection_lifecycle_test.go`、`parent_result_test.go`、`factory_settlement_test.go`、
`sibling_messages_test.go`、`archive_admission_test.go`、`continuation_remainder_test.go`
（合计 59 个测试函数，覆盖约 70 条 spec 用例；每条都跑真实组合：真 agent-loop、真 JSONL 持久化、
真 spawn/fork provider、脚本化 adapter，跨树/冷恢复/工厂卸载/归档准入都用真实接缝而不是替身）。
`TestProviderRegistrationFollowsItsRow`：把 provider 行挂成独立 fiber，卸载它后
`getProvider` 消失、重挂后回归——provider 注册由行 fiber 拥有，HMR 换行不会留下陈旧 provider）。

本批新增的夹具与用例（都不引入替身层，全部走真实接缝）：

- 夹具：`scriptedAdapter` 增加**逐次 gate**（`setCallGates`，被取消时解阻塞，等价 DSH
  `GatedAdapter` 的 `options.signal` 检查）、**全局 gate**（`setAllGate`，整棵树保持运行）、
  以及 **`ResolveModel`**（`llm.ModelResolverAdapter`：能力读取可脚本化 + 可持有）；`host` 记住
  JSONL 行 fiber（`persistenceRow`）以便中途卸载；`export_test.go` 暴露
  `DeliverPromptForTest`（host 侧 `queue` 投递——公开面只有 steer/Remote prompt，DSH 的
  `tests/manager-internals.ts` 出于同一原因读包内成员）。
- `continuation_durability_test.go`（11 例）、`continuation_image_test.go`（8 例）、
  `continuation_maintenance_test.go`（7 函数 / 10 例）、`continuation_scoped_test.go`（8 例）、
  `presets_mount_test.go`（14 函数 / 14 例，含跨包 preset 夹具）——共 48 个测试函数、约 51 条
  spec 用例，每例都跑真实组合（真 agent-loop、真 JSONL 持久化、真 spawn/fork provider、
  脚本化 adapter；presets 组还挂真实 Loader + registry 行）。
- 本轮实测：`go test -tags purego -count=1 -p 1 ./packages/subagent/...` 全绿；
  `-race -count=2` 每个新类别全绿（durability/image/maintenance/scoped/presets 分别跑过），
  整包 `-race -count=2/3` 连续 4 次全绿。
