status: done

# PARITY — packages/api/session-controller

DSH: `packages/api/session-controller` (`@deepseek-ai/dsh-api-session-controller`
v0.2.3-alpha.3). Host half only; `src/client/**` ships as the embedded DSH
build.

**状态：done。** 全部宿主行为的 spec 用例已逐条回补；剩下三条属**结构上不可移植**（见
`## 未移植（结构上不可移植）`），另有一条 `subagent-access.host.spec.ts` 断言的是 `subagents`
命名空间、归 `subagent-controls` 包。（历史说明：
2026-12-04 第六批之后，`session-presets`、`commands-upload-file`、`agent`、
`state-controller`、`session-models`（17/21 例）、`remote-access`、`session-projections`
（24/25 块）、`media-references` 与 `session-rename` 均已全量或余"结构上不可移植"的用例，
剩下的只有 `subagent-access`（属别的包）与上面三类不可移植题）。宿主行为已实现、断言
未逐条翻译；B 类 0、C 类 0、D 类（真实能力缺口）0。三节的划分见 `## 未移植` /
`## 未移植（非宿主行为）` / `## 偏差`。

The host surface is complete: all 25 `session/*` Remote methods the published
client declares (including the three desktop-handoff methods), plus
`skills/list`, `fileReferences/list`, the
authenticated `/api/file` display route, and the archived-Session admission
gate. A browser can create a Session, send a prompt, cancel, edit its queue,
rename, fork, read history pages, follow the live log with assistant-stream
frames, poll passive state, wait for quiescence, list the Session's
user-invocable skills, hand a workspace path to the Host desktop, and read
files through the authenticated API origin.

## File map

| DSH file | Go file |
| --- | --- |
| `package.json` | `package.go` (Loader row `@deepseek-ai/dsh-api-session-controller`) |
| `src/index.ts` | `index.go` (`SessionController`, `Config`, lifecycle publications, Remote registration, `promote`) |
| `src/types.ts` | `types.go`, `commands_types.go` (wire vocabulary) |
| `src/agent.ts` | `agent.go` (`ApiSessionAgentController`, session errors) |
| `src/commands.ts` | `commands.go` (`SessionCommandController`, `BuildForkSeed`, continuation projection) |
| `src/list.ts` | `list.go` (`ApiSessionList`, `Search`) |
| `src/control.ts` | `control.go` (`SessionControlController`) |
| `src/catalog.ts` | `catalog.go` (`BuildModelCatalog`, `hasProviderAPIKey`) |
| `src/session-resource.ts` | `session_resource.go` |
| `src/history.ts` | `history.go` (address validation, pagination, journal entries) |
| `src/history/controller.ts` | `history_controller.go` (`HistoryController`) |
| `src/history/listener.ts` | `history_listener.go` (`listenerBuffer`, `EventListener`, `ProjectionListener`) |
| `src/history/assistant-stream.ts` | `assistant_stream.go` (`SessionAssistantStreamsListener`, `AssistantStreamListener`) |
| `src/assistant-stream.ts` | `assistant_stream.go` (`SessionAssistantStreamAccumulator`) |
| `src/web/controller.ts` | `web_controller.go` (`WebController.Follow`) |
| `src/state/controller.ts` | `state_controller.go` (`StateController`) |
| `src/state/listener.ts` | `state_controller.go` (`StateListener`) |
| `src/continuation.ts` | `commands.go` (`ContinuationProjectionDefinition`) |
| `src/skill-catalog.ts` | `skill_catalog.go` (`SessionSkillCatalog`, `SkillList`) |
| `src/media-references.ts` | `media_references.go` (`registerMediaReferences`, `serveMediaFile`), `mime.go` |
| `src/file-references.ts` | `index.go` (`SessionFileReferences`, `registerFileReferences`: the `sessionFileReferences` service and its `fileReferences` namespace) |
| `src/archived-session-gate.ts` | `archived_gate.go` (`registerArchivedSessionGate`, `underArchivedSession`) |
| `src/index.ts` (desktop half: `canOpenWorkspacePath`, `workspaceDesktop`, `openWorkspacePath`, `workspacePathApplications`, `verifyDesktopPath`) | `desktop.go` |
| — | `json.go` (Go-only ordered JSON writer) |

## Go API

Loader row `@deepseek-ai/dsh-api-session-controller`; service
`sessionController` (`Key`, `*SessionController`), Remote namespaces `session`
and `fileReferences`.

| Remote | Mode | Handler |
| --- | --- | --- |
| `session/list` | unary | `SessionController.List` |
| `session/search` | unary | `SessionController.Search` |
| `session/create` | unary | `SessionController.Create` |
| `session/selectModel` | unary | `SessionController.SelectModel` |
| `session/initializeDefaultModel` | unary | `SessionController.InitializeDefaultModel` |
| `session/modelCatalog` | unary | `SessionController.ModelCatalog` |
| `session/rename` | unary | `SessionController.Rename` |
| `session/fork` | unary | `SessionController.Fork` |
| `session/prompt` | unary | `SessionController.Prompt` |
| `session/attachment` | unary | `SessionController.Attachment` |
| `session/updateQueue` | unary | `SessionController.UpdateQueue` |
| `session/cancel` | unary | `SessionController.Cancel` |
| `session/page`, `session/events` | unary | `SessionController.Page` |
| `session/projections` | unary | `SessionController.Projections` |
| `session/state` | unary | `SessionController.State` |
| `session/wait` | unary | `SessionController.Wait` |
| `session/control` | stream | `SessionController.Control` |
| `session/follow` | stream | `SessionController.Follow` |
| `session/observeEvent` | stream | `SessionController.ObserveEvent` |
| `session/observeProjections` | stream | `SessionController.ObserveProjections` |
| `session/observeState` | stream | `SessionController.ObserveState` |
| `session/canOpenWorkspacePath` | unary | `SessionController.CanOpenWorkspacePath` |
| `session/openWorkspacePath` | unary | `SessionController.OpenWorkspacePath` |
| `session/workspacePathApplications` | unary | `SessionController.WorkspacePathApplications` |
| `skills/list` | unary | `SessionSkillCatalog.SkillList` |
| `fileReferences/list` | unary | `SessionFileReferences.List` |

Exported for other packages: `ResolveConfig`, `NewSessionController`,
`SessionController.ResolveAgent`, `NewApiSessionAgentController`,
`ApiSessionAgentResult`, `BuildModelCatalog`, `BuildForkSeed`, `ApiSessionList`,
`SessionControlController`, `HistoryController`, `StateController`,
`ContinuationProjectionDefinition`, `ResolveSessionResource`,
`SessionSkillCatalog` + `SessionSkillCatalogKey`, `SessionFileReferences` +
`SessionFileReferencesKey`, `SessionController.WorkspaceDesktop`, `MediaFilePath`,
`SkillsNamespace`, the wire result types and the `api-session/*` event name
constants.

The two sub-services DSH mounts as plugins get the same shape here: a provided
service named `sessionSkillCatalog` / `sessionFileReferences` owning the Remote
methods, so the Typert Gateway's service-availability check
(`gateway/service-unavailable`) answers exactly as DSH's does.

## Event trigger points (`api-session/*`)

All five are published from `publishLifecycle` (DSH `Service.init`'s `ctx.on`
block):

| Event | Trigger |
| --- | --- |
| `api-session/added` | `session/created`; `agent/created`/`agent/disposed` whose Session is the one this Agent owns in the store |
| `api-session/removed` | `session/disposed` |
| `api-session/status` | `agent/status` → `(agentId, status == running)` |
| `api-session/error` | `agent/error` → `(agentId, errorChain)`; also a failed background promotion |
| `api-session/activity` | `session/event` where `event.type == "user/message"` and the source kind is `user` |

## Tests

| DSH spec | Go test |
| --- | --- |
| `tests/summary-list.host.spec.ts` (all 3 cases: the excluded set's six units absent from the row, the served set equal to the registered set minus them, two consecutive pulls, and the same units kept on the follow opening with equal values) | `list_test.go` `TestListSummaryCarriesEverySummaryKeyExceptExcluded` |
| `tests/list-scheduling.host.spec.ts` | `list_test.go` (budget, cheap rows, config, cancellation, ordering, empty, status) |
| `tests/session-list-blank.host.spec.ts` | `list_test.go` `TestListBlankMeansConversationNotStarted` |
| `tests/control-queue.host.spec.ts` | `control_test.go` (baseline, replacement, every live Session, cancellation) |
| `tests/session-models.host.spec.ts` (catalog) | `catalog_test.go`（含 2026-12-04 补的 `refuses account initialization without settings/credentials inspection`：两处缺一即 `session/provider-credentials-unavailable`） |
| `tests/commands-create-fork.host.spec.ts` | `commands_test.go` (`TestCreateReusesABlankNamedSession`, `TestCreateRejectsAnotherDirectory`, `TestForkCopiesTheLatestCompletedPrefix`, `TestForkRejectsAnUnknownBoundary`) |
| `tests/session-rename.host.spec.ts` | `commands_test.go` `TestRenameAcceptsAUserTitle` |
| `tests/commands-queue-attachment.host.spec.ts` | `commands_test.go` (`TestQueueEditAndRemoveMutatePendingInput`, `TestQueueEditRejectsNonTextContent`, `TestPromptIsIdempotentForOneRequestID`, `TestCancelAndSelectModelRejectColdSessions`, `TestAttachmentRejectsAnUnreadableReference`) |
| `tests/empty-prompt.host.spec.ts` | `commands_test.go` `TestEmptyPromptContinuationRequiresAFailedSettlement` |
| `tests/session-models.host.spec.ts` (selection) | `commands_test.go` `TestSelectModelRecordsTheSelection` |
| `tests/history-controller.host.spec.ts` | `commands_test.go` `TestPagePaginatesAgainstTheObservedCut`; `history_controller_spec_test.go`（其余 8 条：`ObserveEvent` 先 ready 后事件、`ObserveProjections` 逐事件变更、`AssistantOutput` 窗口/截断/区间/越界、日志末端读取、被替换遮蔽的 append 副本、subagent `subagent/not-found`、live Session 不 promote） |
| `tests/listeners.host.spec.ts` | `listener_test.go` `TestEventListenerSeesEveryCommittedEvent`, `commands_test.go` `TestObserveEventStreamsReadyThenEvents`; `listeners_spec_test.go`（12 条：缓冲排序/prepend、captured 失败、首通知起步、创建前订阅、cursor 过滤、外部缓冲所有权、`eventItem` 原始事件与断档、逐 Session 投影变更、缺注册表、assistant 基线裁剪/durable cursor/解绑后丢弃） |
| `tests/session-history-journal.host.spec.ts` | `follow_test.go` `TestFollowOpensWithSnapshotThenDurableFrames`；`history_journal_spec_test.go`（21 条：空 baseline 先于任何 attempt、观察期缓冲的外来/基线帧过滤、live FIFO 混合序、重启后 revision 1、revision 断档清空 baseline、非稠密 chunk index 丢弃 attempt、跨 opening 复用 baseline、他人 Session 帧过滤、已覆盖缓冲帧不重放、旧生命周期帧不释放、durable-only 不收 assistant 帧、原始 tool 事件与结果 meta、live 结果不重扫、原样 call/result 记录、8 组分页窗口、append-origin 计数与 compaction summary 同页、大 stream 单记录分页、早声明 source 同页、reasoning/tool-call 嵌套 attempt、turn/end 后结果仍跟随） |
| `tests/state-controller.host.spec.ts` | `commands_test.go` (`TestStateReportsAColdSession`, `TestWaitStopsOnAColdSession`, `TestWaitRejectsAnInvalidWindow`, `TestWaitRejectsAnObservationThatEndsBeforeAStoppingState`)；`state_spec_test.go`（24 条：冷读转 live 的重读、live/cold 无 cwd 拒绝、pending 分类去重、live 队列/rpc/placement、已取消读、observeState 替换与取消、输出窗口、pending 立即停止、whenIdle、1 秒轮询、超时取最后状态、事件先于轮询、取消、idle 驱动失败、观察提前结束、8 组边界、监听器 stale 读、他 Session 忽略、Agent 生命周期失效、取消构造） |
| `tests/session-search.host.spec.ts` | `search_spec_test.go`（27 条：缺服务、可见性/消息形状、非法查询、空可见集、snippet 过滤、子 Session 无槽、20 条边界分页、maxLimit 学习、100 调用预算、stale 重启与连续重启、abort 优先、首屏 stale 不重试、续页 invalid-limit 不降级、降到 1、超页、学习后守卫、snippet 240 码点、重复 cursor、重复 cursor 先于 lookahead、重复 Session 去重、续页取消、>32751 可见集不进 provider、可见性取消、不 stat/open 冷体、三类失败映射） |
| `tests/continuation.host.spec.ts` | `continuation_spec_test.go`（9 条：7 个可续错误码、12 个不可续码、6 个普通收尾、输入/失败步骤前置条件（含替换与注入上下文）、引用稳定、checkpoint+suffix 等价与新 turn 退场、空 retry 消息） |
| `tests/assistant-stream.host.spec.ts` | `assistant_stream_spec_test.go`（1 条：stale 生命周期、断档、他人 attempt 的 chunk、基线段缓存） |
| `tests/file-references.host.spec.ts` | `file_references_spec_test.go`（1 条：Agent/query/signal 原样下传） |
| `tests/session-fork.host.spec.ts` | `session_fork_spec_test.go`（24 条：5 组冷历史 allowMigration/format 组合、迁移前置拒绝、live 全前缀共享、驻留源不读磁盘、stat 期间挂载、stat 失败、手动压缩 checkpoint、turn-end/省略边界排除下条输入、精确 turn 切割、side origin、subagent 附到 Workspace 祖先、未附着 side 附源 Workspace、冷 subagent 不 resume、省略边界取最近完成 turn、无完成 turn 拒绝、standalone 尾巴继承、subagent 拒绝 side、请求先于迁移预检、非法锚点、aborted turn/end 前切割、live open turn 内切割、显式边界不外扩、冷 open-step 修复、模型选择继承） |
| `tests/session-cold.host.spec.ts` | `session_cold_spec_test.go`（20 条：list 保留 formatStatus 且 live 为 current、predecessor title 提示零读、缓存切面行、pickup 不计更新、中断前缀原样、恢复后改队列、无持久化 queue-item-not-found、跨 Agent/Session 去重、冷/热 subagent 围栏、恢复后复检围栏、冷子读不改用、descriptor-only 无 origin 不再归 subagent、live 子被通用控制拒绝、继承 descriptor 的普通 fork 可提示、浏览器 zone 规范化、退化组合、直接读缺失、空白 prompt 拒绝、同步 send 抛出、resume 竞争碰撞） |
| `tests/fork-source.host.spec.ts` | `fork_source_spec_test.go`（5 条：creation setup 失败释放子存储、发布工厂请求的身份、等待父耐久并保留选中切面、父 flush 失败不发布可重试、子分段保留冷读修复） |
| `tests/controller.host.spec.ts` | `controller_spec_test.go`（6 块 / 8 例：不依赖 Tools、list 初始化期间 assistant 观察存活、plain controllers 的被动读/订阅/wait、Host 服务与生命周期投影、后台 promote 三结果、teardown 等待已准入的 promote） |
| `tests/agent.host.spec.ts` | `agent_spec_test.go`（6 条：cwd 冲突文案、无 cwd 的观察头拒绝、缺身份、无 factory 的 resume 诊断、preset 观察需 projections、目录创建失败） |
| `src/index.ts` `prompt` 的 `clientTimeZone` 规范化（`tests/empty-prompt.host.spec.ts` 之外的 index 校验） | `commands_test.go` `TestPromptValidatesTheClientTimeZone`（不可用 zone → `session/invalid-time-zone` + `{value}`；别名记成规范名 `Asia/Shanghai`） |
| `tests/session-projections.host.spec.ts` (missing Session) | `commands_test.go` `TestProjectionsReturnsNullForAMissingSession` |
| `tests/session-open-workspace-path.host.spec.ts` | `desktop_test.go` (capability, Host path verification, reveal/application/default dispatch, failure and cancellation) |
| — | `index_test.go` `TestE2ESessionDesktopMethodsAreRegistered`：三个桌面方法是**已注册**的（探针回布尔值，两条路径方法不再得到网关的 `definition-unavailable`） |
| `tests/session-cold.host.spec.ts` (lookup 解析即 resume，414/456) | `agent_lookup_test.go` (`TestColdFileReferencesListResumesTheSession`、`TestColdFileReferencesListKeepsSessionNotFound`、`TestLookupKeepsTheSubagentOwnershipFence`、`TestLookupResumeServesBothTheAgentAndSessionLookups`、`TestLookupResolverIgnoresAnUnknownIdentityShape`) |
| `tests/session-skills.host.spec.ts` | `skill_catalog_test.go` (user-invocable filter, recorded cwd, live ensure, unknown Session, absent registry, wire shape) |
| `tests/session-skills.host.spec.ts` (preset-scope branches) | `skill_catalog_preset_test.go` (a live Agent reads its preset composition's own `skills` registry; a cold Session reads the host registry under the recorded preset; an unavailable preset falls back), with a real Loader-declared preset mounted by `agent-preset-registry` |
| `tests/media-references.host.spec.ts` | `media_references_test.go` (byte cap, MIME types, version redirect, Range ignored, HEAD, malformed paths, outside-cwd reads) |
| `tests/session-presets.host.spec.ts` | `session_presets_spec_test.go`（**36 例全量**：规范目录拼写、请求默认/具名 preset、无 roster 的 header、未知 preset、空白 Session 在默认/具名下重组、已运行同 preset 不重选、触碰前先校验、激活失败不改动、已开始 turn 新建、切 preset 前开始 turn（locked）、并发按请求序、早请求解析慢时按到达序、新身份共享一次创建、另一目录（含解析 preset 前）、subagent 身份、无 roster 复用/不可收养文案；冷存空白 Session 的符号链接规范拼写、陈旧/仍声明的记录 preset、具名恢复、不再声明的具名拒绝、已开始 turn、writer 被他人持有、他人 resume 已发布、读观察失败、写存储失败、观察后开始 turn、另一目录、subagent；Workspace 成员复用/域外/归档） |
| `tests/archived-session-gate.host.spec.ts` | `archived_gate_test.go` (archived self, subagent lineage, restore, fork not gated, unretained parent, `agent/pre-step` reject) |
| `tests/projection-discovery.host.spec.ts` | `projection_discovery_spec_test.go`（**14 块 / 14 例全量**：V3 迁移延期且不动子体、child/empty 缓存提示、无关缓存身份、缺失 Session 为 null、当前格式冷读目录、观察 not-found 不再查 live、live 切面胜过缓存、stat 期间挂载的迁移前置、元数据失败、stat 期间取消、已取消先于 stat、透传 Remote 失败、空身份，以及 2026-12-04 补的读-prepared 仍 migration-required、写发布后转 sequenced、可读观察缺基线→`session/projections-unavailable`） |
| `tests/transport.host.spec.ts` | `transport_spec_test.go`（**22 例全量**：当前 cursor 起步并跟随后续事件、owner 卸载结束跟随、重连整份替换快照、冷读订阅的他人/已覆盖帧过滤、开窗期间创建入缓冲、冷源 attach 桥接 end-seed 边界、回放与 live 的 seq 断档、空源 cursor -1、观察缺基线、省略 activate 不激活、opening 后即停也启动激活、激活失败释放保留租约、subagent 直址的持久父与 mode、冷检失败透传、非法窗口边界、缺失源不伪造检查失败、不完整冷元数据、冷历史与全部 descriptor 状态、observable 上的 unavailable descriptor、page 不投影只在子授权时投影、替换引用下分页连续、被引用源事件留在所属页） |
| `tests/subagent-catalog.host.spec.ts` | `subagent_catalog_spec_test.go`（**8 块 / 8 例全量**：control 推送完整目录、冷读不激活 Agent、磁盘迁移状态、live 注册表切面、可用性独立于投影、分离不重发、无目录单元的读、父身份校验与 not-found/取消之分，以及 2026-12-04 补的 live 快照失败→`gateway/internal` + cause 且不回退存储元数据） |
| `tests/remote-access.host.spec.ts` | `remote_access_spec_test.go`（**10/10 块全量**：Session 资源 kind 与默认解析器、page/follow 地址解析、身份矩阵、按 Address 授权、global 角色 + 逐行过滤、逐 Session 的 projections 准入、search 命中逐 Session 过滤，以及 2026-12-04 补的 control 流 baseline/投影帧逐 Session 过滤、prompt source 记录非 owner 主语） |
| `tests/session-projections.host.spec.ts` | `projection_block_spec_test.go`（12/25 块：tail 块水位、每代完整替换切面、空日志 cursor -1、注销后键离开、list 每个 summary 值、summary-excluded 不计算、list 元数据与 continuation、抛异常的视图只降级该行，以及 2026-12-04 补的 opening 携 imageLimits 常量单元、loadOlder 页不带块、冷持久队列重建（不发布 Session/Agent）、单元随其所属 fiber 卸载消失）；`projections_remainder_spec_test.go`（其余 12/13 块：v0 seed 只暴露谱系、model selection 逐请求头、已认领 steering 立即移除、imageLimits 常量单元不广播、host-only 单元三道面都不下发、blank Session 的最新 preset、缓存 summary 提示零日志读、冷行只服务 summary 键、fork 冷缓存标题、无缓存冷行没有该列、控制流每事件一帧且同引用跳过、observeProjections 只发被观察 Session；第 13 块见下） |
| `testdata/dsh/boot-empty-home.ndjson` records 13/39/41 | `index_test.go` (byte-exact over `internal/gatewaytest`) |
| — | `e2e_stream_test.go` `TestJourneyCreatePromptFollow`: the 阶段 1.8 journey over the real transport (create → prompt → follow streams assistant frames and `turn/end`, JSONL artifact on disk, `session/events` and `session/state` afterwards) with a scripted fake LLM adapter |

## 未移植（结构上不可移植，非宿主行为缺口）

- 未重写的 host spec 用例（**实现已覆盖，用例留待回补**；2026-12-04 复核：
  `test-support/agent-loop-testkit` 与 `test-support/session-snapshot` 已就位，
  它们不再是重写的阻塞原因，缺的只是逐条翻译）：
  `subagent-access.host.spec.ts`
  （断言的是 `subagents` 命名空间，属 subagent-controls 包），
  以及三条**结构上不可移植**的用例：
  `session-projections` 的 "serves no block when the composition has no
  projection registry"（Go 的 session-query 引擎与 SessionController 构造期都
  要求 `sessionProjections`，不存在这种装配）、
  `state-controller` 的 setup-failure 半例（DSH 用 `vi.spyOn(ctx.on)` 注入失败，
  Go 的订阅是 effect 所有，没有可失败的注册缝）、
  `session-models` 的四条 account-login 例与 key-reference 例（需要 settings 服务的
  profile+boot 夹具，Go 的 settings 服务是具体类型、无可替换面）。
  本包不标 `done` 就是因为这一条：其余用例已逐条回补，这三类断言证据仍不完整。
  2026-12-04 补测（本轮）：`session-search`（27）、`state-controller`（24）、
  `listeners`（12）、`history-controller`（8）、`continuation`（9）、
  `assistant-stream`（1）、`file-references`（1）共 82 条已逐条移植并全绿。
  2026-12-04 补测（第三批）：`session-fork`（24）、`session-history-journal`（21）、
  `session-cold`（20）、`fork-source`（5）、`controller`（6 块 / 8 例）共 76 条
  逐条移植并全绿，文件为 `session_fork_spec_test.go`、
  `history_journal_spec_test.go`、`session_cold_spec_test.go`、
  `fork_source_spec_test.go`、`controller_spec_test.go`；配套替身与夹具在
  `spec_fixtures_test.go`（内存 `SessionPersistence` 双、`specFactory` 创建/恢复
  工厂、`specFollow` 异步迭代器驱动、可编程 Agent 与 Workspace 桩）。
  2026-12-04 补测（第五批）：`session-presets`（36 例全量）新建
  `session_presets_spec_test.go`；`commands-upload-file`（37 例全量）新建
  `upload_file_spec_test.go`。两者都用真实 Host 装配（session / 投影 /
  agent 注册表 / 真 Agent Loop 工厂 / 真 preset registry 与 Loader 声明 /
  真 file-upload 服务与 Connection 路由），只把 DSH 的 `vi.spyOn` 换成
  nil=生产默认的注入点。本轮共 73 例逐条移植并全绿（含 `-race`）。
  2026-12-04 补测（第六批，收尾）：`session-models`（17 例：有序图片批次先校验
  后落盘、steer 批次同序、图片仍在时的纯文本选择、未列出模型拒绝且记录合法选择、
  Web create 入口跟进默认变化直到显式选择、已记录选择优先于默认、adapter 自带
  reasoning 默认不算显式选择、默认持久化被阻塞时连续切换、接受的选择写入默认并
  扛住存储失败、已保存选择不经目录、未进目录 adapter 只对 core 可用、不可用已保存
  路由照常执行、被移除模型不改选择、Markdown 引用块文本、默认路由消失仍出目录、
  图片准入失败映射与图片能力选择、目录拒绝→`model-unavailable`）新建
  `session_models_spec_test.go`；`state-controller`（12 例：deadline 前后的
  结构化读失败、首个冷读永不出状态、先停下的状态吞掉下一次失败、接受前被失效的
  样本、timeout 取最后接受的样本、owner 缺失/换了 Session 时重试、
  idle 之后 recheck revision/agent/session）新建
  `state_controller_remainder_spec_test.go`；`agent.host.spec.ts` 其余 4 例
  （retained observation 直接 resume、live Agent 的 typert Context、resume 抛错
  后的竞态发布、持有 writer 的 Session）新建 `agent_host_spec_test.go`；
  `media-references` 补 opaque 远端目标 + provider 失败注入 1 例；
  `session-rename` 补"非校验失败→`gateway/internal`" 1 例。本轮共 49 例逐条移植
  并全绿（含 `-race`）。
  2026-12-04 补测（第四批，本轮收尾）：`transport`（22 例全量）新建
  `transport_spec_test.go`；`subagent-catalog` 补最后 1 例（live 快照失败）、
  `projection-discovery` 补最后 3 例（读-prepared 仍 migration-required、
  写发布后 sequenced、缺基线→`projections-unavailable`）、
  `remote-access` 补 search 命中过滤 1 例、
  `session-projections` 补 4 块（imageLimits 常量单元、loadOlder 无块、
  冷持久队列重建、单元随 fiber 卸载）、`session-rename` 补"未挂 title 服务→
  `gateway/internal`"、`session-models` 补"缺 settings/credentials 检查即拒绝
  账号初始化"，共 33 例逐条移植并全绿。
  2026-12-04 补测（第二批）：`projection-discovery`（15/19 块，19 例）、
  `subagent-catalog`（8/9 块）、`remote-access`（7/10 块）、
  `session-projections`（8/25 块）共 38 块已逐条移植并全绿，
  文件为 `projection_discovery_spec_test.go`、`subagent_catalog_spec_test.go`、
  `remote_access_spec_test.go`、`projection_block_spec_test.go`。
  2026-12-04 补测：`session-rename.host.spec.ts` 的
  `maps only an empty-normalizing title to title-invalid, with a presentable message`
  （U+200B 通过客户端 trim 但在宿主编码后为空：`session/title-invalid` + 原文案 + `details.sessionId`）
  已移植到 `rename_detail_test.go`；同文件另外三条（title 服务的正常通路、非校验失败→`gateway/internal`、
  未挂 title 服务→`gateway/internal`）分别由 `TestRenameAcceptsAUserTitle`、
  `rename_detail_test.go` 的 `TestRenameWithoutATitleServiceIsInternal` 断言；
  仍缺 1:1 断言的是"非校验失败→`gateway/internal`"（需要一份会失败的 title 服务替身）。

## 未移植（非宿主行为）

- `src/client/**` 与全部 `*.client.spec.ts(x)`：浏览器代码，直接使用 DSH 发布产物。
- `src/remote-events.ts`：TypeScript 模块合并声明，只影响类型生成。
- `tests/remote/*.client.ts`、`tests/event-script.client.ts`、`tests/image-read.perf.ts`：
  浏览器/性能测试脚手架。

## 偏差

0. **inject 与 DSH 完全一致（2026-12-04）**：`Inject()` 是 DSH `static inject` 的全部 13 项（此前收窄掉了
   `workspaceRegistry`/`typertGateway`，workspace 挂掉时控制器仍激活，与 DSH 的 pending 不同）。测试组合按
   DSH spec 的 `ctx.provide('workspaceRegistry', …)` 用 `internal/workspacetest` 提供注册表。剩余差异：控制器
   pending 时 DSH 的静态描述符让 `session/*` 回 `gateway/service-unavailable`，ZeoKeel 端点未注册回 `not found`
   （见 docs/INTEROP.md §7.1，gateway 层待办）。

1. **typert lookup 的冷解析（已对齐）**：DSH 把 `agent`/`session` lookup 与 `agent`
   Context 配置成"解析即 resume"。Go 侧 `core/session` 与 `core/agent` 注册
   provider（`lookup` provider 是单例），`ApiSessionAgentController.Initialize`
   用 `gateway.ConfigureLookup`（= DSH `ctx.typert.lookups.configure`，`typert`
   的叠加能力，逐行移植）只叠加 resolver，provider 与 wire 声明不变，随
   session-controller 的 fiber 卸载撤回。因此 `fileReferences/list` 的 `agent`
   lookup 对冷 Session 也走 resume，并保留 DSH 的错误形状（`session/not-found` /
   `session/agent-busy` 原样透传，不包成 `gateway/lookup-failed`）。
2. **`agent` Context 未叠加 `configureHost`**：DSH `initialize()` 还配置了
   `ctx.typert.contexts.configureHost('agent', ...)`。本构建注册的 Remote 方法
   没有一个带 scope（无 `gateway.WithScope` 调用方），没有解析面；首个 scoped
   Remote 加进来时在 `Initialize` 里补 `gateway.ConfigureContext` 即可。
3. **工作切片（`listWorkSliceMs`）**：DSH 用 `performance.now()` +
   `scheduler.yield()`；Go 保留"每完成一行检查预算、超预算则让出"结构，让出点为
   `runtime.Gosched()`，作用变为取消检查点与运行时不饥饿。测试通过替换 `now`/`yield`
   两个缝复现确定性时序。
4. **投影块成员顺序**：`values`/`projections` 是插入序对象；Go map 无序，因此
   `SessionProjectionValues`、`SessionProjectionBlocks` 是保序类型，按
   `sessionProjections.keys()`（注册序）与 `sessions.list()` 序编码。注册表之外的键
   按名字排序追加（DSH 不存在这种键）。
5. **`session/control` 的 baseline 失败处理**：DSH 让 `snapshot()` 抛出直接终止流；
   Go 侧单块的 `Snapshot` 错误被跳过并继续。
6. **`buildModelCatalog` 的并发**：DSH `Promise.all` 并发解析 provider 与 model；
   Go 顺序解析（结果顺序与失败顺序一致），只影响延迟。
7. **错误文案**：DSH `error instanceof Error ? error.message : String(error)`；Go 的
   error 恒有 `Error()`，`RemoteError` 取 `Message`，其余取 `Error()`。
8. **`list()`/`search()` 的取消错误**：DSH `signal.throwIfAborted()` 抛
   `signal.reason`；Go 取 `context.Cause`，无 cause 时退回 `signal.Err()`。
9. **监听缓冲的单消费者保证**：DSH `ListenerBuffer.items()` 是异步生成器，第二次
   消费会抛 `Session listener already has a consumer`；Go 的每个连接只有一条消费循环，
   因此 `next()` 可重复调用，单消费者由结构保证而不是运行时检查。
10. **`state` 的 live 源重定向**：DSH `readState(sessionId, signal, retried)` 的
    `retried` 语义照搬（一次重定向，第二次接受 live 采样）。
11. **`wait` 的空闲判定**：DSH 用 `Promise.race([agent.whenIdle(), nextState])`；
    Go 用两个 goroutine + `select`（`waitForIdleOrStateChange`），并在
    `deadline` 到期时把原因记为 `timeout`。`StateListener.observeStates` 的异步生成器
    在 Go 里改写为"读一次 + 版本复查 + 有界刷新等待"的循环，语义一致。
12. **`promote`（后台激活）**：DSH 用 `using` 把 observation 交给后台任务并
    `Promise.allSettled` 等待；Go 用 goroutine + `promotion.done` 通道，插件卸载时
    `settlePromotions` 逐个等待（注册顺序与 DSH 的 effect 次序一致）。
13. **assistant-stream 的 `chunk` 编码**：DSH 把 `frame.chunk` 当 `JsonValue` 透传；
    Go 用 `llm.StreamChunk` 的自身 JSON 编码写回，字节形状相同。
14. **`BuildForkSeed`**：`openTurnClosers` 用 `session.OpenTurnClosers(prefix,
    session.CloseForked)`，即 `core/session` 已有的移植。
15. **`nativeOpen`**：DSH 的 `canOpenPath` 顺序是"配置值优先，其次注入的 opener，
    最后平台探测"；Go 的 `defaultDesktopHooks` 同样先看 `Options.NativeOpen`（`desktop.go`），
    三个桌面方法都已移植并有测试（`desktop_test.go`、`index_test.go`
    `TestE2ESessionDesktopMethodsAreRegistered`），所以该项与 DSH 同义。
16. **`skill listing failed: String(error)`**：DSH 用 `String(error)`（普通 Error 渲染为
    `Error: <message>`）；Go 的 `stringOfError` 做同样的渲染（带 `ErrorName()` 的错误用其名）。
17. **provider 失败注入不可达**：DSH 的 `classifies a provider listing failure` 用 `skills.list` 替身
    直接拒绝；Go 的 `skill` 注册表把 provider 失败记为警告并跳过（与该注册表自身的 DSH 语义一致），
    所以本包包装错误这一行只有注册表自身报错（取消、候选非法）时才会走到，没有对应用例。
18. **`fileReferences/list` 的 scope**：DSH 的描述符带 `scope: {context: 'agent',
    wire: 'agentId'}`，Go 没有用 `gateway.WithScope`，而是把同一个 wire 字段声明成 `agent`
    lookup 参数（`fileReferenceArgs`）。线上参数 `{agentId, query}` 逐字节相同；差别只在 Host
    侧是否把解析出的 Agent 再绑定成一个作用域 Context，而该 handler 直接消费
    `agent.Agent`，没有可观察差异（`gateway.WithScope` 在本仓库仍无调用方，见偏差 2）。
19. **preset-scope 的 `scope` 参数不可观测**：DSH 的 spec 用替身断言 `skills.list({cwd, scope})` 的
    `scope`；Go 的 skill provider 只收到 `cwd`，所以 `skill_catalog_preset_test.go` 断言的是
    "选了哪个注册表 + 哪个目录"（即 `scope` 的可观察后果），而不是参数本身。
## 本轮补测修复的真缺陷（2026-12-04）

1. **wait 把 idle 驱动失败当成 quiescence**：`waitForIdleOrStateChange` 丢弃
   `WhenIdle` 的错误（`_ = live.WhenIdle(signal)`），DSH 的 `Promise.race` 会
   让失败上报。现在返回错误，wait 原样透出驱动失败。
2. **wait 的轮询间隔单位错误**：`waitRefreshMs = 1_000` 被当作
   `time.Duration`（1µs），wait 循环以微秒级空转并反复推进 revision。
   改为 `1_000 * time.Millisecond`。
3. **`observeState` 热循环**：生成器在每次 yield 后立刻重读，未等待失效通知，
   会把同一状态以 CPU 速度反复推送。现在 yield 后 `waitChanged`。
4. **continuation wire 视图被自己的 schema 拒绝**：`Wire.View` 返回
   `session.SessionSeq` 值，而 `validateContinuation` 只接受 `*session.SessionSeq`，
   任何非空 ending 的发布都会 panic（`invalid conversationContinuation view`）。
   视图校验同时接受值与指针。
5. **continuation checkpoint JSON 键名不匹配**：`continuationState` 没有 JSON tag，
   序列化成 `Admitted/FailedAttempt/Ending`，而 `decodeContinuationState` 读
   `admitted/failedAttempt/ending`，checkpoint 回读必然失败。补 tag。
6. **follow opening 的重复帧**：`setCursor`/`setOrdinalCut` 只影响之后的到达，
   在 opening 页读取期间缓冲的事件/assistant 帧会在流里再发一次。现在两者都会
   丢弃已被基线覆盖的缓冲项。
7. **`projections` 的已取消读**：入口的 `aborted(signal)` 原样返回
   `context.Canceled`，DSH 的 `signal.throwIfAborted()` 走 catch 映射成
   `gateway/cancelled`。现在入口直接返回该 Remote 错误。
8. **Session 资源解析器读不到已解码的请求**：Gateway 把 `validateArguments`
   之后的**结构体**交给资源解析器，`ResolveSessionResource` 只认
   `map[string]any`，于是 `session/page`、`session/follow`、
   `session/projections` 的资源都退化成 `global`——任何 session 作用域的角色
   都授权不了这些调用（remote-access 用例 4/10 暴露）。现在按 wire JSON
   把请求结构体摊平后再读（`requestObject`）。
9. **抛异常的投影视图会打垮整个列表**：list 的投影列只接错误、不接 panic，
   一个 `Wire.View` 抛错会让 `session/list` 整体失败；DSH 的 zod `parse`
   抛出被 try/catch 兜住，只让该行丢掉本列。`projectionsFor` 增加 recover，
   失败按行降级并记警告。
10. **测试注入点（nil = 生产默认）**：第三批用例需要 DSH 的 `vi.spyOn` 语义，
    Go 侧以零值即生产行为的字段承载，随后端装配保持不变：
    `HistoryController.observeSession`（`observeSession` 替身，覆盖 fetch 与
    lease 两条读路径）、`SessionCommandController.createAgent`（创建工厂替身，
    对应 fork-source 的 `vi.spyOn(ctx.agents, 'create')`）与
    `SessionCommandController.workspaces`（Workspace 列表替身，对应
    `ctx.provide('workspaceRegistry', …)`）、`SessionController.resolveObserved`
    （promotion 替身，对应 `vi.spyOn(agents, 'resolveObservedAgent')`）、
    `sessionControllerSeams.beforeListInit`（构造期 list 初始化屏障）、
    `ApiSessionList.projectionCache`（冷行缓存提示替身）。`specFactory` 与
    内存 `SessionPersistence` 双由测试自带，不进入生产装配。
11. **`atSeq` 只接受整数**：DSH 的 `SessionSeq(request.atSeq)` 拒绝 `0.5`；
    Go 请求字段是 `*int`，非整数在反序列化阶段即失败，等价于
    `gateway/bad-request`（fork-source 用例的 `0.5` 分支以 `-1` 哨兵覆盖）。
12. **`clientTimeZone: ""` 与省略不可区分**：DSH 用 `!== undefined` 判断，
    空串会被校验成 `session/invalid-time-zone`；Go 的 `string` 字段空串按省略
    处理（不记 zone）。线上浏览器从不发空串，仅在伪造 wire 请求时可观察。
13. **prompt 同步抛出文案**：DSH 渲染 `Error: <message>`，Go 的 error 取其自身
    文本，`session/agent-busy` 的 `message`/`details.reason` 因此没有
    `Error: ` 前缀（见偏差 7）。
14. **journal 的两个 spy 断言**：DSH 用 `vi.spyOn(session, 'snapshotEvents')`
    证明 live 结果不重扫历史、用 `vi.spyOn(Math, 'min')` 证明大 stream 分页
    不做变参 minimum；Go 侧分别由"事件逐条推送"的结构与两参 `minInt` 保证，
    对应用例断言可观察的 journal（帧序列、单记录分页）。
15. **promotion 的 throw/domain-error 之分**：DSH 的 `Promise` 拒绝走
    `logger.error`、域错误走 `api-session/error`；Go 的激活只返回值，两者都
    发 `api-session/error`（`controller_spec_test.go` 的第三个 subtest 记录）。

## 本轮补测修复的真缺陷（2026-12-04，第四批）

1. **subagent descriptor 的 `null` 与 `undefined` 不分**：`validateAddress`
   只要 `projections != nil` 且值缺失就报 `subagent/catalog-diagnostic`
   `reason: corrupt`；DSH 用 `=== null` 判 corrupt、`=== undefined` 判
   unsupported。注册的 `subagent` 单元总是写键（无值态序列化成 `null`），
   因此"单元不存在/未投影到"此前永远被误报成 corrupt
   （`transport` 的 `reports an unavailable descriptor when an observed child
   has no projection value` 暴露）。现在按**键是否存在**区分：存在且为 null
   → corrupt，缺键 → unsupported。
2. **live 投影快照抛错会击穿 `session/projections`**：DSH 里一个抛异常的
   投影单元只让这次读以 `gateway/internal`（带 cause）失败；Go 的
   live 分支直接调 `projections.Snapshot`，单元 panic 会把整个调用掀翻。
   新增 `liveProjectionSnapshot`（recover）并保留 cause
   （`subagent-catalog` 的 `reports a live snapshot failure without falling
   back to stored metadata` 暴露）。

## 本轮补测修复的真缺陷（2026-12-04，第三批）

1. **无完成 turn 的 fork 空指针 panic**：`SessionCommandController.Fork` 构造
   `session/fork-unavailable` 文案时先解引用 `*request.AtSeq`，再判空——
   省略 `atSeq` 且没有完成 turn 时直接 SIGSEGV（`session-fork`
   `rejects an omitted boundary when no turn has completed` 暴露）。现在只在
   显式锚点分支引用请求值，省略分支用"no completed turn"文案。
2. **迁移预检吞掉存储失败并重复读**：`allowMigration === false` 的 `stat` 失败
   被当作"无迁移"忽略，随后 observation 再读一次并发出带前缀的错误；
   DSH 的预检 `await` 无 catch，失败即终止。现在预检失败直接返回
   `gateway/internal` + 原始 error 文本，`stat` 只发生一次
   （`fork-source` `reports a stat failure` 暴露）。
3. **subagent 地址的历史读永远 diagnostic**：`subagentDescriptor` 只认
   `map[string]any`，而投影注册表给的是**类型的** `subagent.IdentityProjection`，
   于是任何 `{kind:'subagent'}` 的 `session/page`/`follow` 都报
   `subagent/catalog-diagnostic`（"descriptor is unavailable"）。现在按 wire
   JSON 读 `mode`/`seq`，与 DSH 直接读投影对象成员一致
   （`session-cold` `reads a cold child without an Agent…` 暴露）。

## 本轮补测修复的真缺陷（2026-12-04，第五批）

1. **`bindPrompt` 的拒绝被丢弃**：`Prompt` 的 admission 用
   `binding, _ = uploads.BindPrompt(...)`，DSH 的 `using binding =
   ctx.fileUploads.bindPrompt(...)` 会让拒绝逃出 try 块成
   `session/attachment-invalid`（`FILE_NOT_STAGED`）。Go 侧因此把一条在
   admission 期间被 retire 的 receipt 当成正常附件继续投递
   （`commands-upload-file` 的 `rejects when a previously bound receipt retires
   during image admission` 暴露）。现在错误原样返回。
2. **失败的 `PromptFileBinding` 从不回滚**：DSH 的 `using` 在每条退出路径上都
   Dispose，Go 只在成功时 `Commit`、失败时既没有 Dispose 也没有回滚，于是 receipt
   被永久绑在失败的那次 requestId 上——再 retire 先前那次 request 已经取不掉它
   （`keeps the prior receipt binding when a later prompt attempt fails` 与
   `restores an unbound receipt after prompt delivery fails` 暴露）。现在
   `defer binding.Dispose()`，Commit 之后再 Dispose 是幂等空操作。
3. **测试注入点（nil = 生产默认）**：本轮新增五个零值即生产行为的字段，装配不变：
   `ApiSessionAgentController.resolvePreset`（preset 解析替身，对应 spec 的
   `resolving` 对）、`ApiSessionAgentController.selectPreset`（preset 切换替身，
   对应 `vi.spyOn(ctx.agentPresets, 'select')` 的 `locked`）、
   `SessionCommandController.workspaceTarget`（Workspace 定位替身，对应
   `ctx.provide('workspaceRegistry', …)`，因为 Go 的注册表是具体类型）、
   `SessionCommandController.modelInfo`（对应 `vi.spyOn(ctx.llm,
   'resolveModelInfo')`）、`SessionCommandController.admitPrompt`（对应
   `vi.spyOn(ctx.attachments, 'admitPromptContent')`）。

## 本轮补测的夹具差异

- **upload 的 405 与 404**：DSH 的 Fetch route 收到所有方法、在 handler 里答
  405；Go 的 Connection 在注册时按方法过滤，GET 到同一路径先得到 404，handler
  自身仍是 405（`upload_file_spec_test.go` 两条都断言）。
- **`AbortError`**：DSH 取消上传抛 `AbortError`，Go 是 `context.Canceled`，
  经 `store()` 映射成 `gateway/internal` + `failed to store file upload: Error:
  context canceled`；用例断言 code 与前缀。
- **并发准入的顺序**：DSH 依赖微任务顺序（两次 `admitPromptContent` 同时
  release 后，先进入者先提交）；Go 的 goroutine 无序，因此用例显式"先放第一个、
  等它提交、再放第二个"，断言的可观察结果相同。
- **preset 并发的顺序**：DSH 用 `Promise.all` 直接观察"请求按到达序 claim"；Go 的
  goroutine 无序，因此两个并发用例用 `selectGate` / `resolvePreset` 缝显式把先到
  请求卡在 `select`/`resolve` 里，再放第二个请求进来，断言的选择顺序与终态相同。
- **继承 prefix 的伪造**：`does not reuse inherited acceptance…` 用
  `session.NewSession` 造祖先日志并作为 seed + `InheritedEventCount` 传入，
  与 DSH 的 `ancestor.snapshotEvents()` 同义。

## 本轮补测修复的真缺陷（2026-12-04，第六批）

1. **`selectModel` 不校验 reasoning effort**：DSH 的 `selectModel` 调
   `llm.resolveCallConfig(selected)`（**带** `reasoningEffort`），Go 只传
   `{provider, model}`，于是 `deepseek-reasoner` + `"medium"` 这种适配器不支持
   的档位被直接接受并落盘（`session-models` 的 `rejects unlisted models and
   records validated selections for the next step` 暴露）。现在把选中的
   `reasoningEffort` 一并交给 `ResolveCallConfig`，不支持时映射成
   `session/model-unavailable`，文案与 DSH 逐字一致
   （`provider "…" model "…" does not support reasoning effort "…"`）。
2. **prompt admission 吞掉 provider 的 RemoteError**：附件存储抛出的
   `RemoteError('gateway/internal', …)` 被 `admit` 的兜底包成
   `session/agent-busy` + `prompt rejected: …`，而 DSH 的 catch 先查
   `remoteErrorOf(error)` 再决定是否包装（`session-models` 的 `maps image
   admission failures and accepts image-capable selections` 暴露）。现在
   RemoteError 原样透出。
3. **credential 读失败被当成"没有 key"**：`hasProviderAPIKey` 用
   `if err == nil && info.Configured` 吞掉 `credentials.describe` 的拒绝，
   DSH 是 `(await credentials.describe(...)).configured`，拒绝必须外溢。
   现在 `describe` 失败即返回该错误（该分支的 1:1 用例需要 settings 服务的
   profile 夹具，故只修实现并记在这里）。
4. **测试注入点（nil = 生产默认）**：本轮新增三个零值即生产行为的字段，装配不变：
   `StateController.readSample`（wait 的状态读取替身，对应 spec 里对
   `StateListener.prototype.observeStates` 的替换）、
   `StateController.isCurrent`（接受判定替身，对应
   `vi.spyOn(StateListener.prototype, 'isCurrent')`）、
   `SessionCommandController.saveDefaultSelection`（默认模型写入替身，对应
   test remote 的 `saveDefaultModelSelection`，可脚本化"被阻塞/会失败"）。

## 本轮补测的夹具差异（第六批）

- **版本/默认模型的"活值"**：DSH 的 Agent options 是读 `agentDefaultModel` 的
  getter，Go 是创建时传入的 `*AgentOptions` 指针；`follows default changes until
  an explicit selection` 用例因此改写该指针（可观察语义相同：选择落盘前跟随默认，
  落盘后不再跟随）。
- **`modelAvailable`**：Go 把它内联进 `requireModel`，所以 "reports catalog
  rejection as an unavailable selection" 走 `session/selectModel`，断言的
  code/message/details 与原用例相同。
- **`next` 与 `pending`**：`modelSelection` 的 wire 字段名 Go 用 `pending`
  （DSH 写 `next` = `pending ?? lastUsed`），用例断言状态三字段而非字段名。
- **`SessionAlreadyOwnedError` 的"同名异类"分支**：DSH 的第二个子断言用
  `Object.assign(new Error, {name:'SessionAlreadyOwnedError'})` 证明判定按 name；
  Go 每模块一个错误类型、没有重复类身份，故只保留具体类型分支并在此记录。
- **无投影注册表的装配**：Go 的 session-query 引擎与 SessionController 构造期
  都要求 `sessionProjections`，DSH 那条 "composition has no projection
  registry" 的用例没有对应装配（已记入未移植）。

## Go-only: the static `session` surface (`surface.go`)

The namespace's descriptors (`session`, `fileReferences`, `skills`) are declared
at package load with `gateway.Declare`, matching DSH's `./typert` artifact:
DSH answers `gateway/service-unavailable` for `session/list` while this
controller is pending (its injects missing, e.g. a broken workspace root), and
so does this port now — the Gateway claims the endpoint because the package's
Loader row is mounted, whether or not the row activated. The handler half resolves `*SessionController` (or
`*SessionFileReferences`/`*SessionSkillCatalog`) from the invocation at call
time, and `Activate` still calls `gateway.Register` so activation owns the
endpoints' lifetime. Evidence:
`TestE2ESessionListAnswersServiceUnavailableWhilePending` (byte-for-byte the DSH
envelope) and `TestE2ESessionListIsUnchangedWhenActive`.
