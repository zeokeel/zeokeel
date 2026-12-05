# CAPABILITY-AUDIT：DSH ↔ ZeoKeel 能力面对照

> **生成物，勿手改。** 生成命令：`go run ./tools/capaudit`（或 `make capaudit`）。DSH 源码检出**自动发现**：
> 依次看 `$DSH_SRC`/`$DSH`、仓库同级 clone（`../dsh`）、`node_modules/@deepseek-ai/dsh` 所在的 workspace 根、
> `~/.cache/*/src/dsh`（HANDOFF §A 的固定 clone 位置）；也可以用 `-dsh <dir>` 显式指定。
> Remote 面还需要 `frontend/node_modules`（`make frontend`）。
> 同一棵树上重跑逐字节相同（所有列表按包名/方法名/证据位置稳定排序）。
> 与 [WIRE-AUDIT.md](WIRE-AUDIT.md) 的分工：那边只审**线协议**（Remote 端点的参数与结果形状），
> 这边审**能力面**——一个包对外声明了哪些入口、服务键、事件名、Remote 方法、工具名、配置字段、命令与技能。
> 规则见 [PORTING.md](PORTING.md) §5 与 [CONVENTIONS.md](CONVENTIONS.md)。

## 口径

对每个 DSH 包，从两侧源码静态抽取同一组能力项，按**能力项**逐项配对（配对键 = 能力项名字符串，逐字一致）：

| 能力项 | DSH 侧抽取处 | Go 侧抽取处 |
| --- | --- | --- |
| `entry` Loader 行 | 全部 `cordis.patch.yml` 里 `name: '@pkg…'` 的行（bundle/profile/连接器补丁同一个形状） | 任何 `…Register(<行名>, <插件工厂>)`，行名解析到 `PackageName` 或子路径常量 |
| `subpath` 公开子路径 | `package.json` 的 `exports`（`./client`、`./types`、`./typert`、`./remote`、`./locale/*`、`./src/*` 等构建敷料除外） | 同上（Go 只登记 Loader 行） |
| `export` 运行时导出 | `src/index.ts` 的 `export`（`export * from './x.js'` 展开 ≤4 层；含子路径入口文件） | 包级 `func`/`var`/`const` 的导出名（`_test.go` 除外） |
| `export-type` 导出类型 | `export interface` / `export type` | 包级 `type` 的导出名 |
| `service` 服务键 | `declare module '@deepseek-ai/cordis' { interface Context { … } }` 成员 + `ctx.provide('x')` / `ctx.set('x')` | `ctx.Provide/Set(<键>)`、`const ServiceName = "x"`、`var Key = NewServiceKey[X](…)` |
| `event` 事件名 | `ctx.emit/bail('x')`、`.on('x')`、`.waterfall('x')` | `ctx.Emit/On/Waterfall/Bail(<常量>)`、`On*` 帮助函数、`const EventX = "ns/event"` |
| `remote` Remote 端点 | npm 产物 `lib/typert.{remote-client,host}.js` 描述符里的 `'ns/method'` 键（与 wireaudit 同源） | `gateway.Unary/Stream(<ns>, <method>, …)` |
| `tool` 工具名 | `defineTool({ name: 'x' })`、`ctx.tools.register(defineTool(…))`、内联 `register({ name: 'x' })` | `tools.DefineTool[…](…{ Name: "x" })`、`ToolDefinition`/`ToolSchema{Name: …}` |
| `config` 配置字段 | `export const Config = <schema>.object({ … })` 的**顶层**键 | `schemastery.Object(schemastery.Field("x", …))` 的顶层 `Field`，或 `Config` 结构体的 json tag |
| `command` 命令 | `ctx.commands.register({ name: 'x' })` | `commands.CommandDefinition{Name: "x"}` |
| `skill` 技能 | skill provider 文件里技能候选对象字面量的 `name: 'x'` | 注册 provider 的文件里 `skill.SkillCandidate{Name: "x"}` |

**门槛面**：`entry`/`service`/`event`/`remote`/`tool`/`config`/`command`/`skill`——任一包在这些面上出现「仅 DSH 有」即退出码 1。
`export` **只报告不进门槛**：Go 按自己的惯例命名导出（`ConfigSchema` vs `Config`、接口 vs 结构体），
符号名不同本身不构成能力缺口；需要看时按本表的导出行逐项读。

**无法判定**：名字不是字面量、配置字段来自变量/别处、技能名运行时从磁盘载入、`export *` 解析不到、
描述符缺失等，逐条记入「无法判定」一节并写原因——**不静默跳过，也不算作「两边都没有」**。

退出码：门槛面存在「仅 DSH」→ 1；`-warn-only` 时恒 0（仅报错仍为 2）；扫描/解析失败 → 2。
`-include-unported` 可把「DSH 有包、Go 完全无实现」也计入退出码（默认单列，不混进已移植包的缺口统计）。

## 口径限制（读报告前必看）

1. **`export` 面按字面名字配对，不做命名映射。** Go 按自己的惯例实现 Cordis 插件成员
   （DSH `name`/`inject`/`apply`/`Config` ↔ Go `Name()`/`Inject()`/`Activate()`/`ConfigSchema`），
   导出常量的命名也独立（`EvChanged` vs 名字面量），所以这一面的「仅 DSH」大都是命名差异，
   **不是能力缺口，不进门槛**；两侧都有的 `export-type`（类型名）与行为面才是可比的。
2. **`event`/`service` 面按全仓 Go 集合判定。** Go 在 owning package 里声明事件常量与服务键，
   消费方调用 `On*`/`Emit*` 帮助函数（DSH 则在每个调用点写字面量）。因此这两面比较的是
   「这个能力名在 Go 全仓是否存在」，并在包里标注它实际所在文件；代价是可能漏报
   「名字在但用法不同」的情况，需要人工抽检。
3. **DSH `internal/*` 事件单列。** 那是包与 Cordis 内核之间的框架信号（`internal/plugin` 等），
   Go 内核用类型化 API 完成同一契约，不会出现同名字符串，故单列且不进门槛。
4. **`subpath` 面不进门槛。** 它列的是 `package.json` 的公开子路径；只有出现在某个
   `cordis.patch.yml` 里的行才是 Loader 行（`entry` 面），库式子路径（`/fork`、`/types`…）
   不需要 Go 注册。
5. **浏览器代码不扫。** `src/client/**`、`*.tsx`、`*.spec.ts`、`tests/` 按 CONVENTIONS §3
   不属于宿主能力面；DSH 侧只扫生产 TypeScript（含子路径入口），Go 侧只扫非 `_test.go`。
6. **无法判定优先于猜测。** 循环构造的 `tools.register`/`ToolDefinition`、由变量拼装的
   Config schema、运行时从磁盘载入的技能、`export *` 解析不到的模块，都记入「无法判定」。
   若某个面上 Go 侧存在无法解析的注册，该面所有「仅 DSH」条目降级为「无法判定」而不是缺口，
   避免把静态盲区报成缺失。
7. **Remote 面只比命名空间与方法名**，参数与结果形状由 `make wire-audit` 负责（WIRE-AUDIT.md）。
8. **DSH 自述「不是服务」的 `Context` 成员移出 `service` 面。** DSH 的
   `scripts/gen-cordis-catalog.ts` 里有 `SERVICE_WALK_EXEMPTIONS` 表，把启动方注入的引导值
   （`launcherSessionQueryPath`、`appReady`、`appExit`、`cmdlineArgs`、`launchEnvironment`、
   `configuredAgentIdentities`、`dshHomePath`、`dshPath`）与调用期访问器（`invocation`）标成
   `not a service: …`；那张表由「扫遍所有 `declare module '@deepseek-ai/cordis'` 合并」的检查
   强制维护，所以是 DSH 自己的权威判定。这些名字两侧都不按服务配对，逐条记入「无法判定」并带上
   DSH 的理由——它们不是插件提供的服务，`inject` 也够不到，缺了不构成「仅 DSH 有」的能力。

## 结论

| 项 | 数量 |
| --- | ---: |
| DSH 包（package.json） | 444 |
| 其中按设计不做（PARITY.md 状态「不做」） | 24 |
| 已配对（有 Go 实现） | 364 |
| 未实现（DSH 有、Go 无实现） | 80 |
| **门槛面存在「仅 DSH 有」的已配对包** | **0** |
| 其中按已定决策不做（D5，已书面对账） | 13 |
| 仅导出符号有差异的已配对包（不计入门槛） | 344 |
| 能力项合计：DSH / Go | 6917 / 14993 |
| 仅 DSH / 仅 Go（能力项） | 3829 / 12276 |
| 无法判定条目 | 164 |
| 无法判定占（已抽取+无法判定）条目 | 0.74% |
| 扫描的 DSH TypeScript 文件 / Go 文件 | 2241 / 2308 |
| Remote 描述符里的端点（与 wireaudit 同源） | 297 |

按面统计（全部包，含未实现包的 DSH 项）：

| 能力项 | DSH 项 | Go 项 | 两边都有 | 仅 DSH | 仅 Go |
| --- | ---: | ---: | ---: | ---: | ---: |
| `entry` | 296 | 278 | 235 | 61 | 43 |
| `subpath` | 510 | 278 | 278 | 232 | 0 |
| `export` | 2759 | 7781 | 96 | 2663 | 7685 |
| `export-type` | 1805 | 5016 | 1026 | 779 | 3990 |
| `service` | 152 | 200 | 137 | 15 | 68 |
| `event` | 420 | 258 | 361 | 23 | 151 |
| `remote` | 297 | 288 | 288 | 0 | 0 |
| `tool` | 79 | 74 | 69 | 8 | 5 |
| `config` | 589 | 813 | 479 | 48 | 334 |
| `command` | 7 | 7 | 7 | 0 | 0 |
| `skill` | 3 | 0 | 0 | 0 | 0 |

同一张表，只统计**已配对**（有 Go 实现）的 295 个包——这是「已移植包缺什么」的口径：

| 能力项 | DSH 项 | Go 项 | 两边都有 | 仅 DSH | 仅 Go |
| --- | ---: | ---: | ---: | ---: | ---: |
| `entry` | 235 | 278 | 235 | 0 | 43 |
| `subpath` | 424 | 278 | 278 | 146 | 0 |
| `export` | 2270 | 7781 | 96 | 2174 | 7685 |
| `export-type` | 1518 | 5016 | 1026 | 492 | 3990 |
| `service` | 135 | 200 | 135 | 0 | 68 |
| `event` | 373 | 258 | 348 | 0 | 151 |
| `remote` | 297 | 288 | 288 | 0 | 0 |
| `tool` | 71 | 74 | 69 | 0 | 5 |
| `config` | 541 | 813 | 479 | 0 | 334 |
| `command` | 7 | 7 | 7 | 0 | 0 |
| `skill` | 3 | 0 | 0 | 0 | 0 |

## 门槛：已配对包中「仅 DSH 有」的能力（0 包）

无：所有已配对包在门槛面上都被 Go 覆盖。

## 按设计不做（已书面对账，不计入门槛）

这些「仅 DSH 有」的能力项由项目已定决策覆盖（`tools/capaudit` 的 `acceptedGaps` 逐条列出，新增的能力项不会自动落入豁免）。

- **`packages/extensions/cordis-host-runner`**（已移植）—— 13 项：`event/cordis/dynamic-package`, `event/cordis/dynamic-retract`, `event/cordis/request-run`, `event/cordis/request-run-resolved`, `remote/dynamicCordisRunner/getClientCode`, `remote/dynamicCordisRunner/invoke`, `remote/dynamicCordisRunner/reportClientGuardFailure`, `remote/dynamicCordisRunner/reportRenderFailure`, `remote/dynamicCordisRunner/resolveRequestRun`, `remote/dynamicCordisRunner/runHostHalf`, `remote/dynamicCordisRunner/settleUserRun`, `remote/dynamicCordisRunner/stopFromPanel`, `remote/dynamicCordisRunner/undefineFromPanel`

## 未实现（DSH 有包、Go 无实现，单列不计入门槛）

这些包整包没有 Go 目录（PARITY.md 的「不做」属于已定决策）。DSH 侧抽取到 **0 项**能力的包
（纯前端/纯资产包）不在此表；它们在 Go 侧没有宿主面，两边都无事可对照。

| 包 | 状态 | DSH 能力项数 | 主要面向 |
| --- | --- | ---: | --- |
| `apps/desktop-publisher` | 不做 | 1 | subpath 1 |
| `apps/plugin-market-generator` | 不做 | 1 | subpath 1 |
| `apps/web` | 不做 | 1 | subpath 1 |
| `packages/client/config` | 已移植 | 3 | subpath 1，export 1，service 1 |
| `packages/client/resources` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/script-realm` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/script-realm-iframe` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/store` | 不做 | 1 | subpath 1 |
| `packages/client/ui-action-cards` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-agent-preset` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-agent-team` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-approval` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-attachment` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-brand-official` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-commands` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-creation-recommendations` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-directory-picker-browse` | 已移植 | 2 | subpath 1，export 1 |
| `packages/client/ui-directory-picker-native` | 已移植 | 2 | subpath 1，export 1 |
| `packages/client/ui-dockkit` | 已移植 | 2 | entry 1，subpath 1 |
| `packages/client/ui-entry-customization` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-file-actions` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-file-drag` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-goal` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-input-trigger` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-jobs` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-layout` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-message-feedback` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-model-selection` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-open-in-app` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-permission-presets` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-plan` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-plugin-market` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-plugin-recommendations` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-primitives` | 已移植 | 2 | entry 1，subpath 1 |
| `packages/client/ui-reference` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-renderer` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-responsive` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-schedule` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-secret-mask` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-session` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-session-panel` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-settings-agent-loop` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-settings-session-log` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-settings-shell` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-settings-subagent` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-settings-web-search` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-shortcuts` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-sidebar` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-sidebar-browser` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-sidebar-files` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-sidebar-right` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-sidebar-terminal` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-skill` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-slots` | 已移植 | 2 | entry 1，subpath 1 |
| `packages/client/ui-subagent` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-tool` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-user-questions` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/client/ui-workflow-run` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/experimental/claude-code-mods` | 不做 | 29 | subpath 2，export 11，export-type 7，service 1，event 8 |
| `packages/experimental/client-ui-claude-code-mods` | 不做 | 2 | subpath 1，export 1 |
| `packages/experimental/client-ui-sidechat` | 不做 | 3 | entry 1，subpath 1，export 1 |
| `packages/experimental/im` | 不做 | 51 | entry 1，subpath 1，export 3，export-type 4，service 1，event 22，tool 8，config 11 |
| `packages/experimental/im-bundle` | 不做 | 1 | subpath 1 |
| `packages/experimental/im-session-commands` | 不做 | 19 | entry 1，subpath 1，export 6，export-type 4，event 1，config 6 |
| `packages/experimental/subagent-oar` | 不做 | 15 | subpath 1，export 6，export-type 1，config 7 |
| `packages/experimental/tool-subagent-oar` | 不做 | 8 | subpath 1，export 4，export-type 1，config 2 |
| `packages/experimental/webworker-packer` | 不做 | 26 | subpath 1，export 25 |
| `packages/experimental/webworker-runtime` | 不做 | 95 | subpath 2，export 92，service 1 |
| `packages/extensions/cordis-client-runner` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/extensions/ui-cordis` | 已移植 | 3 | entry 1，subpath 1，export 1 |
| `packages/preset/agent-preset/skills/dsh-doc/templates/decoration` | 不做 | 3 | entry 1，subpath 2 |
| `packages/preset/agent-preset/skills/dsh-doc/templates/mcp` | 不做 | 1 | subpath 1 |
| `packages/test-support/client-runtime` | 不做 | 52 | subpath 1，export 28，export-type 17，service 6 |
| `packages/typert/generator` | 不做 | 32 | subpath 1，export 19，export-type 12 |
| `vendor/cordis` | 不做 | 78 | subpath 1，export 30，export-type 33，service 5，event 9 |
| `vendor/im/adapter-lark` | 不做 | 116 | entry 1，subpath 1，export 54，export-type 51，config 9 |
| `vendor/im/adapter-qq` | 不做 | 106 | entry 1，subpath 1，export 47，export-type 44，config 13 |
| `vendor/im/core` | 不做 | 165 | entry 1，subpath 2，export 69，export-type 84，service 2，event 7 |
| `vendor/im/element` | 不做 | 66 | subpath 3，export 34，export-type 29 |
| `vendor/im/markdown` | 不做 | 8 | entry 1，subpath 1，export 6 |

另有 0 个未实现包的 DSH 侧抽取到 0 项能力（纯前端/纯资产）。

## Cordis 内部信号（`internal/*`，不进门槛）

DSH 在业务包里以 `internal/plugin`、`internal/config`、`internal/status` 等字符串事件与 Cordis 内核通信；
Go 内核用类型化 API 完成同一契约，因此这些名字**不会**以同名字符串出现。它们不是包的能力面，单列于此。

| 包 | 内部信号 |
| --- | --- |
| `packages/client/modules` | `internal/plugin`, `internal/status` |
| `packages/client/web` | `internal/status` |
| `packages/core/agent` | `internal/status` |
| `packages/experimental/claude-code-mods` | `internal/status` |
| `packages/experimental/computer-use-cua-driver-native` | `internal/plugin` |
| `packages/experimental/inspector` | `internal/plugin`, `internal/status` |
| `packages/experimental/translator` | `internal/status` |
| `packages/llm/llm-pi-ai` | `internal/config` |
| `packages/lsp/lsp-stdio` | `internal/plugin` |
| `packages/mcp/mcp-client` | `internal/plugin` |
| `packages/mcp/mcp-manager` | `internal/config`, `internal/plugin` |
| `packages/sdk/server` | `internal/status` |
| `packages/terminal/terminal-bash` | `internal/dispatch` |
| `packages/typert/loader` | `internal/plugin` |
| `vendor/cordis` | `internal/commit`, `internal/config`, `internal/dispatch`, `internal/get`, `internal/listener`, `internal/plugin`, `internal/set`, `internal/status`, `internal/update` |
| `vendor/im/core` | `internal/session` |
| `vendor/include` | `internal/update` |
| `vendor/loader` | `internal/commit`, `internal/config`, `internal/plugin`, `internal/update` |

## 仅 Go 有（多余面，不进门槛）

只列**行为面**（导出符号/类型的「仅 Go」是命名与实现粒度的差异，见按包对照的计数列）。

| 包 | 能力项 | 仅 Go 有条目 |
| --- | --- | --- |
| `apps/cli` | `service` | `launchEnvironment`, `pluginPackages` |
| `apps/desktop` | `event` | `/usr/bin/id` |
| `packages/account/deepseek-account` | `event` | `deepseek-account/model-sign-in-required` |
| `packages/account/deepseek-account` | `config` | `accountRequestHeaders`, `allowLoopbackHttp`, `attemptTimeoutMs`, `balanceTimeoutMs`, `desktopPlatform`, `embeddedPageDist`, `harnessOrigin`, `inferenceOrigin`, `logoutMaxRetries`, `logoutRetryDelayMs`, `platformOrigin`, `requestHeaders` …(+2) |
| `packages/account/deepseek-auth` | `service` | `deepseekAccount` |
| `packages/api/gateway` | `service` | `remoteAccess` |
| `packages/api/gateway` | `event` | `/api` |
| `packages/api/gateway` | `config` | `streamInboxBytes`, `streamOutboxBytes`, `websocketCompression`, `websocketHeartbeatIntervalMs` |
| `packages/api/job-controller` | `service` | `jobs` |
| `packages/api/job-controller` | `config` | `observeFlushMs`, `observeMaxFrameBytes` |
| `packages/api/remotes` | `service` | `typertGateway` |
| `packages/api/session-controller` | `config` | `listWorkSliceMs`, `nativeOpen` |
| `packages/api/terminal-controller` | `config` | `activityPollIntervalMs`, `cleanupRetryMs`, `disposeGraceMs`, `maxAgentTerminals`, `maxBufferedBytes`, `maxCols`, `maxInputBytes`, `maxRows`, `maxTerminals`, `scrollback`, `shell`, `shellCandidates` …(+1) |
| `packages/api/workspace-controller` | `config` | `documentsDirectory`, `documentsLookupTimeoutMs` |
| `packages/api/workspace-files` | `service` | `fs`, `sessionProjectionCache` |
| `packages/api/workspace-files` | `event` | `/` |
| `packages/api/workspace-files` | `config` | `maxBytes`, `maxEntries`, `maxFileBytes`, `maxLines`, `search` |
| `packages/attachment/attachment-local` | `service` | `attachments` |
| `packages/attachment/attachment-local` | `config` | `dshHome`, `imageCompressionConcurrency`, `maxImageBytes`, `maxImageDimension`, `maxImagePixels`, `maxImagesPerMessage`, `maxMessageImageBytes`, `normalizedImageMaxBytes`, `normalizedImageMaxDimension`, `normalizedImageMaxPixels`, `requestImageByteHeadroom`, `requestImageMinShrinkFactor` |
| `packages/boot/app-boot` | `service` | `dshHomePath`, `dshPath` |
| `packages/boot/cmdline` | `service` | `appExit`, `appReady`, `cmdlineArgs` |
| `packages/boot/plugin-manager` | `config` | `detailFetchTimeoutMs`, `detailImageMaxBytes`, `detailMaxBytes`, `detailNpmFileSources`, `fallbackRegistries`, `gitTransportTimeoutMs`, `githubConnectionTimeoutMs`, `idleTimeoutMs`, `inspectTimeoutMs`, `lockWaitMs`, `outputBytes`, `pnpmCommand` …(+3) |
| `packages/boot/plugin-market` | `config` | `cacheTtlMs`, `detailCacheDir`, `detailCacheMaxBytes`, `detailGitTimeoutMs`, `detailGitlabHosts`, `detailImageMaxBytes`, `detailMaxBytes`, `detailNpmFileSources`, `detailRepositoryMaxBytes`, `fetchTimeoutMs`, `indexes`, `maxBytes` |
| `packages/browser-use/browser-use` | `entry` | `@deepseek-ai/dsh-browser-use` |
| `packages/bundle/acp-app` | `service` | `acpAppStartup` |
| `packages/bundle/sdk-app` | `service` | `sdkAppStartup` |
| `packages/bundle/web-app` | `service` | `webStartup` |
| `packages/client/connection` | `service` | `connection.authentication` |
| `packages/client/connection` | `event` | `client-connection: /api route` |
| `packages/client/hmr` | `service` | `pluginEvents` |
| `packages/client/locale` | `config` | `preference` |
| `packages/client/product-analytics` | `service` | `deepseekAccount`, `productTelemetry` |
| `packages/client/product-analytics` | `config` | `appVersion`, `enabled`, `environmentQueryMaxOutputBytes`, `environmentQueryTimeoutMillis` |
| `packages/client/remote-connection` | `service` | `webApp` |
| `packages/client/remote-connection` | `event` | `webserver/authorize` |
| `packages/client/remote-connection` | `config` | `cookieMaxAgeDays`, `pairing`, `pollIntervalMs`, `ticketLifetimeMs` |
| `packages/client/ui-plugin-manager` | `config` | `registryProbeCacheTtlMs`, `registryProbeEnabled`, `registryProbeTimeoutMs` |
| `packages/client/ui-session-status` | `service` | `sessionPersistence`, `sessions` |
| `packages/client/ui-trajectory` | `service` | `sessionToolResults`, `sessions` |
| `packages/client/ui-trajectory` | `config` | `maxResultsPerSession` |
| `packages/compaction/compaction` | `event` | `compaction/end`, `compaction/prune`, `compaction/start`, `compaction/summary`, `compaction/summary-error` |
| `packages/compaction/compaction-basic` | `service` | `compaction` |
| `packages/compaction/compaction-basic` | `config` | `auto`, `compactionRetries`, `headroomTokens`, `maxOverflowRetries`, `maxTokens`, `modelPolicies`, `retainRatio`, `retainTokens`, `summarizationModel`, `summarizationProvider`, `thresholdRatio` |
| `packages/compaction/compaction-image-offload` | `event` | `image/offload` |
| `packages/compaction/compaction-tool-result-pruner` | `config` | `headChars`, `tailChars`, `thresholdChars` |
| `packages/connector/cli-account` | `config` | `commandTimeoutMs` |
| `packages/connector/upstream-skills` | `config` | `skillsTimeoutMs`, `skillsUrls` |
| `packages/context/file-reference-local` | `service` | `fileReferences` |
| `packages/context/file-reference-local` | `config` | `excludedDirectories`, `maxEntries`, `maxResults` |
| `packages/context/session-reference` | `config` | `candidateLimit`, `maxReferenceBytes`, `maxReferences`, `referenceContextFraction` |
| `packages/context/tmux-context` | `entry` | `@deepseek-ai/dsh-tmux-context` |
| `packages/core/agent` | `event` | `agent/assistant-stream`, `agent/created`, `agent/disposed`, `agent/error`, `agent/inbox/claimed`, `agent/inbox/discarded`, `agent/inbox/inserted`, `agent/inbox/spliced`, `agent/request`, `agent/request-error`, `agent/status`, `agent/turn-stopping` …(+1) |
| `packages/core/agent-default-model` | `config` | `model`, `provider`, `reasoningEffort` |
| `packages/core/agent-loop` | `service` | `configuredAgentIdentities` |
| `packages/core/agent-loop` | `event` | `agent-loop/config-start-failed` |
| `packages/core/agent-loop` | `config` | `agents`, `maxParallelToolCalls` |
| `packages/core/agent-tool-presentation` | `entry` | `@deepseek-ai/dsh-agent-tool-presentation` |
| `packages/core/session` | `event` | `assistant/attempt`, `assistant/message`, `developer/message`, `request/context`, `request/header`, `session/created`, `session/disposed`, `session/end-seed`, `session/event`, `session/flush`, `step/end`, `step/start` …(+6) |
| `packages/core/system-prompt` | `event` | `system-prompt/assemble` |
| `packages/core/system-prompt` | `config` | `includeHarnessIdentity`, `includeRuntimeContext`, `personaPrefix`, `personaSuffix`, `toolOrder` |
| `packages/core/tool-registry-ptc` | `event` | `tool/ptc-dispatch`, `tool/ptc-dispatch-start`, `tools/ptc-dispatch-log` |
| `packages/core/tools` | `event` | `tools/execute`, `tools/post-execute`, `tools/pre-execute`, `tools/result` |
| `packages/core/tools` | `config` | `maxParallelSubCalls`, `mode` |
| `packages/credentials/authorization` | `event` | `authorization/settled` |
| `packages/credentials/credentials` | `event` | `credentials/record-updated`, `credentials/reference-updated` |
| `packages/credentials/credentials-local` | `service` | `credentials` |
| `packages/credentials/credentials-local` | `config` | `debounceMs`, `dshHome`, `path`, `watch` |
| `packages/deliverables/tool-present` | `event` | `deliverables/presented` |
| `packages/deliverables/workspace-changes` | `event` | `workspace/changes` |
| `packages/document/office-kit` | `service` | `fs`, `workspaceFiles` |
| `packages/experimental/api-speech-to-text` | `config` | `maxAudioBytes`, `maxDurationSeconds` |
| `packages/experimental/browser-use-chrome-devtools-mcp` | `entry` | `@deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp` |
| `packages/experimental/browser-use-playwright-mcp` | `entry` | `@deepseek-ai/dsh-experimental-browser-use-playwright-mcp` |
| `packages/experimental/browser-use-stagehand-native` | `entry` | `@deepseek-ai/dsh-experimental-browser-use-stagehand-native` |
| `packages/experimental/client-ui-cot-translation` | `config` | `provider`, `targetLanguage` |
| `packages/experimental/client-ui-forge` | `config` | `gitCommand`, `gitTimeoutMs`, `graceMs`, `interfacePaths`, `lensTimeoutMs`, `maxAnnotationsPerFile`, `maxBranches`, `maxCachedDiffBytes`, `maxCachedLensBytes`, `maxCachedReviewBytes`, `maxCommits`, `maxDiffBytes` …(+12) |
| `packages/experimental/client-ui-office-frame-forwarding` | `service` | `officePreview` |
| `packages/experimental/computer-use-cua-driver-mcp` | `entry` | `@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp` |
| `packages/experimental/computer-use-cua-driver-native` | `entry` | `@deepseek-ai/dsh-experimental-computer-use-cua-driver-native` |
| `packages/experimental/cua` | `tool` | `cua` |
| `packages/experimental/deepseek-chat-import` | `config` | `maxEntryBytes`, `maxSessions`, `maxTitleBytes`, `maxUploadBytes` |
| `packages/experimental/environment` | `entry` | `@deepseek-ai/dsh-environment` |
| `packages/experimental/environment` | `event` | `environments/change` |
| `packages/experimental/environment` | `config` | `cancelGraceMs`, `connectTimeoutMs`, `killGraceMs`, `maxFrameBytes`, `maxMessageBytes`, `maxPending` |
| `packages/experimental/environment-local` | `entry` | `@deepseek-ai/dsh-environment-local` |
| `packages/experimental/environment-ssh` | `entry` | `@deepseek-ai/dsh-environment-ssh` |
| `packages/experimental/environment-ssh-config` | `entry` | `@deepseek-ai/dsh-environment-ssh-config` |
| `packages/experimental/forge` | `event` | `forge/providers-changed`, `forge/review-changed` |
| `packages/experimental/forge` | `config` | `activeIntervalMs`, `fetchTimeoutMs`, `idleIntervalMs`, `maxBackoffMs` |
| `packages/experimental/forge-session` | `config` | `discoveryTimeoutMs` |
| `packages/experimental/hooks-claude-code` | `entry` | `@deepseek-ai/dsh-hooks-claude-code` |
| `packages/experimental/hooks-codex` | `entry` | `@deepseek-ai/dsh-hooks-codex` |
| `packages/experimental/llm-mock` | `entry` | `@deepseek-ai/dsh-llm-mock` |
| `packages/experimental/read-aloud` | `config` | `dispatchBelowSeconds`, `segmentSeconds` |
| `packages/experimental/sandbox-policy-git` | `entry` | `@deepseek-ai/dsh-sandbox-policy-git` |
| `packages/experimental/speech-to-text` | `service` | `settings` |
| `packages/experimental/speech-to-text` | `config` | `autoOrder`, `defaultProvider`, `language` |
| `packages/experimental/text-to-speech` | `config` | `defaultProvider`, `voice` |
| `packages/experimental/translator` | `config` | `bingEndpoint`, `deepseekMaxOutputTokens`, `deepseekTimeoutMs`, `googleEndpoint`, `maxResponseBytes`, `maxTextChars`, `provider`, `timeoutMs` |
| `packages/experimental/webhook` | `entry` | `@deepseek-ai/dsh-webhook` |
| `packages/experimental/webhook-github` | `entry` | `@deepseek-ai/dsh-webhook-github` |
| `packages/experimental/worktree` | `config` | `directory`, `gitCommand`, `graceMs`, `maxOutputBytes`, `namePrefix`, `nodeCommand`, `retainOnArchive`, `timeoutMs` |
| `packages/extensions/cordis-host-runner` | `config` | `clientInspectTimeoutMs`, `vmTimeoutMs` |
| `packages/feedback/command-feedback` | `event` | `feedback/record` |
| `packages/feedback/message-feedback` | `event` | `feedback/committed`, `feedback/message-delete`, `feedback/message-put` |
| `packages/feedback/message-feedback` | `config` | `maxNoteBytes` |
| `packages/fs/fs` | `event` | `fs/delete-intent`, `fs/edit-intent`, `fs/observed`, `fs/write-intent` |
| `packages/fs/fs-local` | `service` | `fs` |
| `packages/fs/fs-local` | `config` | `cwd`, `diffBasisMaxBytes` |
| `packages/fs/fs-sandbox` | `service` | `fs` |
| `packages/fs/tool-str-replace-editor` | `entry` | `@deepseek-ai/dsh-tool-str-replace-editor` |
| `packages/goal/goal` | `event` | `goal/change` |
| `packages/goal/goal` | `config` | `defaultMaxGoalRounds` |
| `packages/host/authentication-desktop` | `entry` | `@deepseek-ai/dsh-host-authentication-desktop` |
| `packages/host/authentication-token` | `service` | `connection`, `connection.authentication`, `credentials` |
| `packages/host/directory-picker-browse` | `entry` | `@deepseek-ai/dsh-host-directory-picker-browse` |
| `packages/host/directory-picker-browse` | `config` | `maxEntries` |
| `packages/host/directory-picker-native` | `entry` | `@deepseek-ai/dsh-host-directory-picker-native` |
| `packages/host/frontend-static` | `entry` | `@deepseek-ai/dsh-host-frontend-static` |
| `packages/host/plugin-inventory` | `service` | `pluginInventory` |
| `packages/host/webserver` | `event` | `webserver/authorize`, `webserver/entry-url`, `webserver/index-inject`, `webserver/request`, `webserver/upgrade` |
| `packages/host/webserver` | `config` | `compression`, `compressionLevel`, `compressionThresholdBytes`, `host`, `port`, `tls` |
| `packages/interaction/action-cards` | `event` | `action-cards/decision` |
| `packages/interaction/action-cards` | `config` | `enabled` |
| `packages/interaction/commands` | `event` | `command/done`, `command/run`, `commands/change` |
| `packages/interaction/permission-presets` | `event` | `permission-presets/catalog-changed`, `permission/preset` |
| `packages/interaction/permission-presets` | `config` | `defaultPreset`, `presets` |
| `packages/interaction/user-approval` | `event` | `approval/asked`, `approval/decided`, `approval/policy`, `approval/request` |
| `packages/interaction/user-approval` | `config` | `policy` |
| `packages/interaction/user-questions` | `event` | `tool/ptc-dispatch` |
| `packages/jobs/jobs` | `event` | `job/registered`, `job/settled` |
| `packages/jobs/jobs-local` | `config` | `maxConcurrentJobsPerOwner`, `pumpPollMs`, `retainBytes`, `settledRetainBytes` |
| `packages/llm/llm` | `service` | `attachments`, `fs` |
| `packages/llm/llm` | `event` | `llm/adapters-updated`, `llm/models-updated`, `llm/stream` |
| `packages/llm/llm-deepseek-account` | `service` | `agents`, `deepseekAccount` |
| `packages/llm/llm-pi-ai` | `tool` | `DeferredToolPlaceholder` |
| `packages/llm/llm-retry` | `event` | `llm/retry`, `llm/retry-started` |
| `packages/lsp/lsp` | `entry` | `@deepseek-ai/dsh-lsp` |
| `packages/lsp/lsp-stdio` | `entry` | `@deepseek-ai/dsh-lsp-stdio` |
| `packages/lsp/tool-lsp` | `entry` | `@deepseek-ai/dsh-tool-lsp` |
| `packages/mcp/mcp-account` | `service` | `mcpManager` |
| `packages/mcp/mcp-client` | `event` | `notifications/initialized`, `prompts/get`, `prompts/list`, `resources/list`, `resources/read`, `resources/templates/list`, `tools/call`, `tools/list` |
| `packages/mcp/mcp-client` | `config` | `args`, `catalogDescriptionMaxLength`, `closeTimeoutMs`, `command`, `cwd`, `env`, `expandTemplates`, `failOnStartupError`, `headers`, `maxInstructionBytes`, `oauth`, `reconnect` …(+6) |
| `packages/mcp/mcp-manager` | `entry` | `@deepseek-ai/dsh-mcp-manager/server` |
| `packages/mcp/mcp-manager` | `event` | `mcp-manager/status` |
| `packages/mcp/mcp-manager` | `config` | `servers` |
| `packages/plan/plan-mode` | `event` | `agent-preset/selected`, `plan/mode` |
| `packages/plan/plan-mode` | `tool` | `exit_plan_mode` |
| `packages/preset/agent-preset` | `config` | `description`, `id`, `name`, `order`, `plugins` |
| `packages/preset/agent-preset-registry` | `config` | `default`, `selectedDefault` |
| `packages/ptc-runtime/ptc-runtime-node` | `service` | `ptcRuntime` |
| `packages/ptc-runtime/ptc-runtime-node` | `config` | `executionMode`, `graceMs`, `launch`, `maxMessageBytes`, `maxOldGenerationSizeMb`, `maxOutputBytes`, `maxPendingCalls`, `maxTimeoutMs`, `replScoped`, `scriptPersistence`, `stopGraceMs`, `timeoutMs` |
| `packages/sandbox/sandbox-local` | `service` | `sandbox` |
| `packages/sandbox/sandbox-local` | `config` | `probeTimeoutMs`, `runnerCommand`, `runnerFailureSignatures` |
| `packages/sandbox/sandbox-policy` | `event` | `sandbox/mode` |
| `packages/sandbox/sandbox-policy` | `config` | `additionalWritableRoots`, `mode`, `workspaceRoot` |
| `packages/schedule/schedule` | `config` | `deliveryHistoryDays`, `deliveryHistoryRecords`, `newSessionIntervalSeconds` |
| `packages/session-query/session-log-export` | `service` | `sessionQuery` |
| `packages/session-query/session-query` | `config` | `persistedReadConcurrency`, `preparedSessionCacheSize`, `readWindowMax` |
| `packages/session-query/session-query-sqlite` | `service` | `sessionQuery` |
| `packages/session-query/session-query-sqlite` | `config` | `defaultLimit`, `journalMode`, `maxLimit`, `openAt`, `path`, `persistedReadConcurrency`, `preparedSessionCacheSize`, `readWindowMax`, `snippetChars` |
| `packages/session-query/tool-session-list` | `entry` | `@deepseek-ai/dsh-tool-session-list` |
| `packages/session/session-log-deepseek` | `event` | `session-log-deepseek/delivery-accepted` |
| `packages/session/session-persistence-jsonl` | `service` | `sessionPersistence` |
| `packages/session/session-persistence-sqlite` | `entry` | `@deepseek-ai/dsh-session-persistence-sqlite` |
| `packages/session/session-persistence-sqlite` | `service` | `sessionPersistence` |
| `packages/session/session-title` | `event` | `session/title` |
| `packages/session/session-title` | `config` | `fallbackMaxBytes`, `fallbackMaxWords`, `maxTitleBytes` |
| `packages/session/session-title-llm` | `event` | `session/title-llm-request` |
| `packages/session/working-directory` | `event` | `working-directory/change`, `workspace-root/change` |
| `packages/session/working-directory` | `config` | `defaultDirectory` |
| `packages/shell/bash-local` | `entry` | `@deepseek-ai/dsh-bash-local` |
| `packages/shell/bash-local` | `service` | `shell` |
| `packages/shell/bash-local` | `config` | `cwd`, `graceMs`, `maxOutputBytes`, `maxSpillBytes`, `maxTimeoutMs`, `timeoutMs` |
| `packages/shell/bash-sandbox` | `service` | `shell` |
| `packages/shell/pwsh-local` | `entry` | `@deepseek-ai/dsh-pwsh-local` |
| `packages/shell/pwsh-local` | `service` | `shell` |
| `packages/shell/pwsh-local` | `config` | `cwd`, `graceMs`, `maxOutputBytes`, `maxSpillBytes`, `maxTimeoutMs`, `pwshPath`, `timeoutMs` |
| `packages/shell/pwsh-sandbox` | `service` | `shell` |
| `packages/skill/skill` | `event` | `skills/change` |
| `packages/skill/skill` | `config` | `collectCacheMaxEntries` |
| `packages/skill/tool-workspace-dependencies` | `event` | `dependencies/python/bin` |
| `packages/spill/spill-local` | `service` | `spillStore` |
| `packages/spill/spill-local` | `config` | `cleanupPeriodDays`, `root` |
| `packages/spill/spill-policy` | `service` | `attachments`, `fs` |
| `packages/ssh/fs-ssh` | `entry` | `@deepseek-ai/dsh-fs-ssh` |
| `packages/ssh/fs-ssh` | `service` | `fs` |
| `packages/ssh/sandbox-ssh` | `entry` | `@deepseek-ai/dsh-sandbox-ssh` |
| `packages/ssh/sandbox-ssh` | `service` | `sandbox` |
| `packages/ssh/ssh` | `entry` | `@deepseek-ai/dsh-ssh` |
| `packages/ssh/ssh` | `config` | `helper`, `helperHash`, `host`, `launch`, `leaseMs`, `maxFrameBytes`, `maxPending`, `requestTimeoutMs`, `workspace` |
| `packages/ssh/subprocess-ssh` | `entry` | `@deepseek-ai/dsh-subprocess-ssh` |
| `packages/ssh/subprocess-ssh` | `service` | `subprocess` |
| `packages/storage/storage-json` | `service` | `json` |
| `packages/storage/storage-sqlite` | `entry` | `@deepseek-ai/dsh-storage-sqlite` |
| `packages/storage/storage-sqlite` | `service` | `sqlite` |
| `packages/subagent/subagent` | `event` | `subagent/catalog`, `subagent/descriptor`, `subagent/end`, `subagent/provider-removed`, `subagent/start` |
| `packages/subagent/subagent` | `tool` | `structured_output` |
| `packages/subagent/subagent` | `config` | `maxActiveSubagents`, `maxDepth` |
| `packages/subagent/subagent-acp` | `entry` | `@deepseek-ai/dsh-subagent-acp` |
| `packages/subagent/subagent-acp` | `event` | `session/new`, `session/prompt` |
| `packages/subagent/subagent-codex` | `event` | `thread/start`, `turn/start` |
| `packages/subagent/subagent-dsh-sdk` | `entry` | `@deepseek-ai/dsh-subagent-dsh-sdk` |
| `packages/subprocess/subprocess-local` | `service` | `subprocess` |
| `packages/team/agent-team` | `event` | `team/member`, `team/message/delivered`, `team/message/queued`, `team/mode`, `team/task` |
| `packages/team/agent-team` | `config` | `defaultEnabled`, `maxTasks` |
| `packages/test-support/agent-loop-testkit` | `service` | `ptcRuntime` |
| `packages/test-support/llm-replay` | `entry` | `@deepseek-ai/dsh-llm-replay` |
| `packages/test-support/llm-replay` | `config` | `childFiles`, `file`, `overrideFile`, `paceMs`, `providers` |
| `packages/todo/tool-todo` | `event` | `todo/write` |
| `packages/todo/tool-todo` | `tool` | `todo_write` |
| `packages/typert/registry` | `service` | `typert` |
| `packages/util/launch-environment` | `service` | `launchEnvironment` |
| `packages/web/web` | `event` | `web/providers-changed` |
| `packages/web/web` | `config` | `fetchProvider`, `searchProvider` |
| `packages/web/web-search-deepseek` | `event` | `web/deepseek-search-llm-request` |
| `packages/workflow/tool-workflow` | `event` | `tool-workflow/agent-end`, `tool-workflow/agent-start`, `tool-workflow/run-end`, `tool-workflow/run-start` |
| `packages/workflow/workflow` | `event` | `workflow/agent-end`, `workflow/agent-start`, `workflow/end`, `workflow/log`, `workflow/phase`, `workflow/start` |
| `packages/workflow/workflow-ptc` | `event` | `workflow/agent-end`, `workflow/agent-start`, `workflow/end`, `workflow/log`, `workflow/phase`, `workflow/start` |
| `packages/workflow/workflow-ptc` | `config` | `maxConcurrentAgents`, `maxItemsPerCall`, `maxTotalAgents`, `provider`, `syncTimeoutMs` |
| `packages/workspace/workspace` | `event` | `/`, `workspace/session-archived`, `workspace/session-stop`, `workspace/session-unarchiving` |
| `vendor/group` | `entry` | `@deepseek-ai/cordis-plugin-group` |
| `vendor/hmr` | `entry` | `@deepseek-ai/cordis-plugin-hmr` |
| `vendor/http` | `event` | `http/websocket` |
| `vendor/http` | `config` | `keepAlive`, `proxyAgent`, `timeout` |
| `vendor/include` | `entry` | `@deepseek-ai/cordis-plugin-include` |
| `vendor/loader` | `event` | `loader/entry-unresolved`, `loader/volatile-update` |
| `vendor/logger-console` | `entry` | `@deepseek-ai/cordis-plugin-logger-console` |
| `vendor/logger-console` | `config` | `colors`, `label`, `levels`, `maxLength`, `showDiff`, `showTime` |
| `vendor/timer` | `service` | `timer` |

## 无法判定（静态不可知，逐条列原因）

| 能力项 | 原因 | 条数 | 位置（最多 6 个示例） |
| --- | --- | ---: | --- |
| `config` | Config 不是内联 schema 对象（可能引用别处的字段表） | 2 | packages/llm/llm-deepseek/src/config.ts:122、packages/mcp/mcp-manager/src/server-row.ts:53 |
| `config` | Config 的 schema 对象含展开（…变量），展开进来的字段无法静态列出 | 4 | packages/experimental/cua-macos/src/index.ts:48、packages/experimental/cua-windows/src/index.ts:42、packages/llm/llm-deepseek-account/src/config.ts:28、packages/llm/llm-deepseek-api-key/src/config.ts:22 |
| `config` | 配置 schema 由变量/字段表拼装，顶层字段无法静态列出 | 29 | packages/boot/hmr/index.go:52、packages/client/locale/index.go:21、packages/client/ui-chat/index.go:19、packages/client/ui-conversation/index.go:20、packages/client/ui-settings-account/index.go:21、packages/experimental/browser-use-chrome-devtools-mcp/index.go:42 |
| `event` | `.bail` 的事件名不是字面量 | 2 | packages/client/remote-connection/src/index.ts:124、packages/host/webserver/src/index.ts:787 |
| `event` | `.emit` 的事件名不是字面量 | 4 | packages/bundle/web-app/src/index.ts:238、packages/experimental/timeline/src/delegation.ts:53、packages/host/webserver/src/index.ts:856、vendor/loader/src/config/entry.ts:205 |
| `event` | `.waterfall` 的事件名不是字面量 | 12 | packages/core/system-prompt/src/index.ts:799、packages/core/tool-registry-ptc/src/ptc.ts:247、packages/core/tools/src/pipeline.ts:270、packages/core/tools/src/pipeline.ts:379、packages/core/tools/src/pipeline.ts:577、packages/host/webserver/src/index.ts:654 |
| `event` | ctx.Emit 的事件名无法静态解析 | 5 | packages/core/agent/dispatch.go:63、packages/core/scope/dispatch.go:18、packages/credentials/credentials/index.go:209、packages/workflow/workflow/index.go:117、packages/workspace/workspace/index.go:195 |
| `event` | ctx.On 的事件名无法静态解析 | 8 | packages/api/remotes/index.go:95、packages/client/modules/index.go:1971、packages/experimental/client-ui-connectors/index.go:973、packages/experimental/speech-to-text-deepseek/index.go:86、packages/experimental/text-to-speech-deepseek/index.go:102、packages/web/tool-web/readiness.go:146 |
| `export` | `export * from './client/index.ts'` 无法解析（非相对路径或文件不存在） | 1 | packages/client/store/src/index.ts |
| `export` | `export * from '@deepseek-ai/cordis'` 无法解析（非相对路径或文件不存在） | 1 | vendor/im/core/src/index.ts |
| `export` | `export * from '@deepseek-ai/cosmokit'` 无法解析（非相对路径或文件不存在） | 1 | vendor/im/core/src/index.ts |
| `export` | `export * from '@deepseek-ai/satori-element'` 无法解析（非相对路径或文件不存在） | 1 | vendor/im/core/src/index.ts |
| `remote` | gateway.Stream 的命名空间/方法名无法静态解析 | 5 | packages/experimental/client-ui-forge:295、packages/experimental/deepseek-chat-import:326、packages/experimental/deepseek-chat-import:471、packages/test-support/remote-mock:117、packages/test-support/remote-mock:143 |
| `remote` | gateway.Unary 的命名空间/方法名无法静态解析 | 1 | packages/test-support/remote-mock:140 |
| `service` | DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：boot-provided root accessor function (typeof dshHomePath \| undefined) for Loader !!js config expressions — packages/boot/app-boot/README.md owns the boot contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面 | 1 | packages/boot/app-boot/src/index.ts:47 |
| `service` | DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：boot-provided root accessor function (typeof dshPath \| undefined) for Loader !!js config expressions — packages/boot/app-boot/README.md owns the boot contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面 | 1 | packages/boot/app-boot/src/index.ts:49 |
| `service` | DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided boot-context value (ConfiguredAgentIdentities \| undefined) — packages/core/agent-loop/README.md owns this launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面 | 1 | packages/core/agent-loop/src/index.ts:185 |
| `service` | DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided boot-context value (string \| undefined) — packages/session-query/session-query-sqlite/README.md owns this launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面 | 1 | packages/session-query/session-query-sqlite/src/index.ts:74 |
| `service` | DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided bounded process-exit callback — packages/boot/cmdline/README.md owns the launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面 | 1 | packages/boot/cmdline/src/index.ts:60 |
| `service` | DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided immutable app argument accessor — packages/boot/cmdline/README.md owns the launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面 | 1 | packages/boot/cmdline/src/index.ts:58 |
| `service` | DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided root accessor value (LaunchEnvironmentSnapshot \| undefined) — packages/util/launch-environment/README.md owns this launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面 | 1 | packages/util/launch-environment/src/index.ts:135 |
| `service` | DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided successful-startup signal — packages/boot/cmdline/README.md owns the launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面 | 1 | packages/boot/cmdline/src/index.ts:62 |
| `service` | DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：per-call accessor (RemoteInvocation \| undefined) the Gateway derives for each Remote call — packages/api/gateway/README.md owns the contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面 | 1 | packages/typert/protocol/src/types.ts:955 |
| `service` | `ctx.provide` 的键不是字面量 | 8 | apps/cli/src/profile-boot.ts:340、packages/bundle/acp-app/src/index.ts:45、packages/bundle/headless/src/startup.ts:148、packages/bundle/sdk-app/src/index.ts:59、packages/bundle/web-app/src/startup.ts:114、packages/experimental/webworker-runtime/src/worker-host.ts:243 |
| `skill` | 注册了 skill provider，但技能名由运行时决定 | 15 | packages/connector/feishu/index.go、packages/connector/upstream-skills/index.go、packages/experimental/skill-badge/index.go、packages/extensions/creation-recommendations/skill.go、packages/extensions/plugin-recommendations/skill.go、packages/lsp/lsp-stdio/index.go |
| `skill` | 注册了 skill provider，但技能名由运行时构造/从磁盘载入 | 19 | packages/connector/feishu/src/index.ts、packages/connector/upstream-skills/src/index.ts、packages/experimental/subagent-oar/src/index.ts、packages/lsp/lsp/src/index.ts、packages/lsp/lsp/src/types.ts、packages/lsp/lsp-stdio/src/index.ts |
| `tool` | ctx.tools.register 的实参不是对象/字符串字面量 | 19 | packages/experimental/browser-use-stagehand-native/src/index.ts:179、packages/experimental/computer-use-cua-driver-native/src/index.ts:128、packages/experimental/cua/src/tool-registration.ts:110、packages/experimental/timeline/src/tools.ts:265、packages/extensions/cordis-host-runner/src/guard.ts:701、packages/fs/tool-fs-search/src/glob.ts:367 |
| `tool` | ctx.tools.register 的对象字面量没有字面量 name | 3 | packages/experimental/liveshare/src/host/fork-enforcement.ts:206、packages/experimental/liveshare/src/host/fork-enforcement.ts:730、packages/subagent/subagent/src/structured.ts:84 |
| `tool` | defineTool 的 name 不是字面量 | 8 | packages/core/tool-registry-ptc/src/ptc.ts:276、packages/experimental/tool-subagent-oar/src/index.ts:35、packages/mcp/mcp-client/src/tool-loading.ts:56、packages/plan/plan-mode/src/index.ts:312、packages/subagent/tool-subagent/src/index.ts:218、packages/test-support/tool-testkit/src/index.ts:41 |
| `tool` | 工具定义的名字不是字面量（由循环/变量构造） | 7 | packages/core/tools/schema.go:439、packages/experimental/cua/index.go:433、packages/mcp/mcp-client/tool_loading.go:87、packages/mcp/mcp-client/tools.go:382、packages/mcp/mcp-resources/tools.go:123、packages/mcp/mcp-resources/tools.go:97 |

## 按包对照

每包一张表：每个能力项的 DSH/Go 项数与两侧独有的条目名（每格最多 30 条，`…(+N)` 表示省略）。`—` 表示该侧为空。
要看某包完整明细（含两侧证据行号）：`go run ./tools/capaudit -dump <包路径子串>`。

### apps

#### `apps/cli` — `@deepseek-ai/dsh`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh/profile-boot` | — |
| `export` | 0 | 17 | 0 项（命名差异，用 `-dump` 查） | 17 项 |
| `export-type` | 0 | 7 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `service` | 1 | 3 | — | `launchEnvironment`, `pluginPackages` |

无法判定（DSH）：`apps/cli/src/profile-boot.ts:340（`ctx.provide` 的键不是字面量）`

#### `apps/desktop` — `@deepseek-ai/dsh-desktop`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-desktop` | — |
| `export` | 0 | 178 | 0 项（命名差异，用 `-dump` 查） | 178 项 |
| `export-type` | 0 | 58 | 0 项（命名差异，用 `-dump` 查） | 58 项 |
| `event` | 0 | 1 | — | `/usr/bin/id` |

#### `apps/desktop-host` — `@deepseek-ai/dsh-desktop-host`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-desktop-host` | — |
| `export` | 0 | 45 | 0 项（命名差异，用 `-dump` 查） | 45 项 |
| `export-type` | 0 | 23 | 0 项（命名差异，用 `-dump` 查） | 23 项 |
| `service` | 1 | 0 | — | — |
| `event` | 3 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`connection/request → packages/client/connection/index.go`, `desktopFrameReceiver → packages/shared-texture/shared-texture/index.go`, `workspace/session-activity → packages/workspace/workspace/index.go`

### packages/account

#### `packages/account/deepseek-account` — `@deepseek-ai/dsh-deepseek-account`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-deepseek-account/client-metadata` | — |
| `export` | 2 | 42 | 2 项（命名差异，用 `-dump` 查） | 42 项 |
| `export-type` | 1 | 26 | 1 项（命名差异，用 `-dump` 查） | 26 项 |
| `service` | 1 | 1 | — | — |
| `event` | 4 | 4 | — | `deepseek-account/model-sign-in-required` |
| `remote` | 12 | 12 | — | — |
| `config` | 0 | 14 | — | `accountRequestHeaders`, `allowLoopbackHttp`, `attemptTimeoutMs`, `balanceTimeoutMs`, `desktopPlatform`, `embeddedPageDist`, `harnessOrigin`, `inferenceOrigin`, `logoutMaxRetries`, `logoutRetryDelayMs`, `platformOrigin`, `requestHeaders`, `requestTimeoutMs`, `rewriteBrowserOrigin` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`webserver/request → packages/host/webserver/index.go`

#### `packages/account/deepseek-auth` — `@deepseek-ai/dsh-deepseek-auth`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 13 | 3 项（命名差异，用 `-dump` 查） | 13 项 |
| `export-type` | 1 | 12 | 1 项（命名差异，用 `-dump` 查） | 12 项 |
| `service` | 1 | 2 | — | `deepseekAccount` |

### packages/acp

#### `packages/acp/acp` — `@deepseek-ai/dsh-acp`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 40 | 4 项（命名差异，用 `-dump` 查） | 40 项 |
| `export-type` | 1 | 25 | 1 项（命名差异，用 `-dump` 查） | 25 项 |
| `event` | 6 | 1 | — | — |
| `config` | 3 | 3 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/error → packages/core/agent/runtime_types.go`, `agent/inbox/claimed → packages/core/agent/runtime_types.go`, `agent/status → packages/core/agent/runtime_types.go`, `approval/request → packages/interaction/user-approval/types.go`, `session/event → packages/api/session-controller/history_listener.go`

### packages/api

#### `packages/api/gateway` — `@deepseek-ai/dsh-api-gateway`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-api-gateway/stream-protocol` | — |
| `export` | 3 | 67 | 3 项（命名差异，用 `-dump` 查） | 67 项 |
| `export-type` | 14 | 54 | 0 项（命名差异，用 `-dump` 查） | 40 项 |
| `service` | 1 | 2 | — | `remoteAccess` |
| `event` | 1 | 1 | — | `/api` |
| `config` | 0 | 4 | — | `streamInboxBytes`, `streamOutboxBytes`, `websocketCompression`, `websocketHeartbeatIntervalMs` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`internal/service → packages/experimental/client-ui-forge/index.go`

#### `packages/api/job-controller` — `@deepseek-ai/dsh-api-job-controller`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 11 | 2 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 1 | 21 | 1 项（命名差异，用 `-dump` 查） | 21 项 |
| `service` | 1 | 2 | — | `jobs` |
| `remote` | 3 | 3 | — | — |
| `config` | 0 | 2 | — | `observeFlushMs`, `observeMaxFrameBytes` |

#### `packages/api/remote-access` — `@deepseek-ai/dsh-api-remote-access`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 5 | 3 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 18 | 1 项（命名差异，用 `-dump` 查） | 18 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 0 | — | — |
| `remote` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`webserver/index-inject → packages/host/webserver/index.go`

#### `packages/api/remotes` — `@deepseek-ai/dsh-api-remotes`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 8 | 3 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 5 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `service` | 0 | 1 | — | `typertGateway` |

无法判定（Go）：`packages/api/remotes/index.go:95（ctx.On 的事件名无法静态解析）`

#### `packages/api/session-controller` — `@deepseek-ai/dsh-api-session-controller`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 3 | 1 | `@deepseek-ai/dsh-api-session-controller/client/directories`, `@deepseek-ai/dsh-api-session-controller/remote-events` | — |
| `export` | 5 | 58 | 5 项（命名差异，用 `-dump` 查） | 58 项 |
| `export-type` | 2 | 102 | 2 项（命名差异，用 `-dump` 查） | 102 项 |
| `service` | 3 | 3 | — | — |
| `event` | 14 | 9 | — | — |
| `remote` | 27 | 27 | — | — |
| `config` | 0 | 2 | — | `listWorkSliceMs`, `nativeOpen` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/error → packages/core/agent/runtime_types.go`, `agent/pre-step → packages/core/agent/runtime_types.go`, `agent/status → packages/core/agent/runtime_types.go`, `session/disposed → packages/client/ui-trajectory/index.go`

#### `packages/api/settings-controller` — `@deepseek-ai/dsh-api-settings-controller`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 11 | 3 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 1 | 7 | 1 项（命名差异，用 `-dump` 查） | 7 项 |
| `service` | 2 | 2 | — | — |
| `remote` | 8 | 8 | — | — |

#### `packages/api/terminal-controller` — `@deepseek-ai/dsh-api-terminal-controller`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 13 | 3 项（命名差异，用 `-dump` 查） | 13 项 |
| `export-type` | 4 | 28 | 1 项（命名差异，用 `-dump` 查） | 25 项 |
| `service` | 1 | 1 | — | — |
| `remote` | 9 | 9 | — | — |
| `config` | 0 | 13 | — | `activityPollIntervalMs`, `cleanupRetryMs`, `disposeGraceMs`, `maxAgentTerminals`, `maxBufferedBytes`, `maxCols`, `maxInputBytes`, `maxRows`, `maxTerminals`, `scrollback`, `shell`, `shellCandidates`, `unattendedTimeoutMs` |

#### `packages/api/workspace-controller` — `@deepseek-ai/dsh-api-workspace-controller`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-api-workspace-controller/default-workspace` | — |
| `export` | 3 | 30 | 3 项（命名差异，用 `-dump` 查） | 30 项 |
| `export-type` | 1 | 26 | 1 项（命名差异，用 `-dump` 查） | 26 项 |
| `service` | 2 | 2 | — | — |
| `event` | 1 | 1 | — | — |
| `remote` | 14 | 14 | — | — |
| `config` | 0 | 2 | — | `documentsDirectory`, `documentsLookupTimeoutMs` |

#### `packages/api/workspace-files` — `@deepseek-ai/dsh-api-workspace-files`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 20 | 2 项（命名差异，用 `-dump` 查） | 20 项 |
| `export-type` | 2 | 26 | 0 项（命名差异，用 `-dump` 查） | 24 项 |
| `service` | 1 | 3 | — | `fs`, `sessionProjectionCache` |
| `event` | 1 | 2 | — | `/` |
| `remote` | 6 | 6 | — | — |
| `config` | 0 | 5 | — | `maxBytes`, `maxEntries`, `maxFileBytes`, `maxLines`, `search` |

### packages/attachment

#### `packages/attachment/attachment` — `@deepseek-ai/dsh-attachment`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-attachment` | — |
| `export` | 11 | 21 | 11 项（命名差异，用 `-dump` 查） | 21 项 |
| `export-type` | 19 | 22 | 3 项（命名差异，用 `-dump` 查） | 6 项 |
| `service` | 1 | 1 | — | — |

#### `packages/attachment/attachment-local` — `@deepseek-ai/dsh-attachment-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 21 | 41 | 21 项（命名差异，用 `-dump` 查） | 41 项 |
| `export-type` | 5 | 12 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `service` | 0 | 1 | — | `attachments` |
| `config` | 0 | 12 | — | `dshHome`, `imageCompressionConcurrency`, `maxImageBytes`, `maxImageDimension`, `maxImagePixels`, `maxImagesPerMessage`, `maxMessageImageBytes`, `normalizedImageMaxBytes`, `normalizedImageMaxDimension`, `normalizedImageMaxPixels`, `requestImageByteHeadroom`, `requestImageMinShrinkFactor` |

### packages/boot

#### `packages/boot/app-boot` — `@deepseek-ai/dsh-app-boot`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 2 | 0 | `@deepseek-ai/dsh-app-boot`, `@deepseek-ai/dsh-app-boot/worker/profile-resolution-bootstrap` | — |
| `export` | 80 | 82 | 80 项（命名差异，用 `-dump` 查） | 82 项 |
| `export-type` | 8 | 42 | 3 项（命名差异，用 `-dump` 查） | 37 项 |
| `service` | 2 | 4 | — | `dshHomePath`, `dshPath` |
| `event` | 1 | 1 | — | — |

无法判定（DSH）：`packages/boot/app-boot/src/index.ts:47（DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：boot-provided root accessor function (typeof dshHomePath \| undefined) for Loader !!js config expressions — packages/boot/app-boot/README.md owns the boot contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面）`、`packages/boot/app-boot/src/index.ts:49（DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：boot-provided root accessor function (typeof dshPath \| undefined) for Loader !!js config expressions — packages/boot/app-boot/README.md owns the boot contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面）`

#### `packages/boot/cmdline` — `@deepseek-ai/dsh-cmdline`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-cmdline` | — |
| `export` | 4 | 13 | 4 项（命名差异，用 `-dump` 查） | 13 项 |
| `export-type` | 5 | 8 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 3 | — | `appExit`, `appReady`, `cmdlineArgs` |

无法判定（DSH）：`packages/boot/cmdline/src/index.ts:58（DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided immutable app argument accessor — packages/boot/cmdline/README.md owns the launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面）`、`packages/boot/cmdline/src/index.ts:60（DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided bounded process-exit callback — packages/boot/cmdline/README.md owns the launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面）`、`packages/boot/cmdline/src/index.ts:62（DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided successful-startup signal — packages/boot/cmdline/README.md owns the launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面）`

#### `packages/boot/config-editor` — `@deepseek-ai/dsh-config-editor`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 3 | 2 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 7 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `service` | 1 | 1 | — | — |

#### `packages/boot/hmr` — `@deepseek-ai/dsh-hmr`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 16 | 1 项（命名差异，用 `-dump` 查） | 16 项 |
| `export-type` | 5 | 6 | 2 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 2 | — | — |

无法判定（Go）：`packages/boot/hmr/index.go:52（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/boot/plugin-manager` — `@deepseek-ai/dsh-plugin-manager`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 2 | 2 | — | — |
| `subpath` | 6 | 2 | `@deepseek-ai/dsh-plugin-manager/catalog`, `@deepseek-ai/dsh-plugin-manager/diagnostic`, `@deepseek-ai/dsh-plugin-manager/operations`, `@deepseek-ai/dsh-plugin-manager/registry` | — |
| `export` | 10 | 94 | 10 项（命名差异，用 `-dump` 查） | 94 项 |
| `export-type` | 1 | 36 | 1 项（命名差异，用 `-dump` 查） | 36 项 |
| `service` | 1 | 1 | — | — |
| `event` | 5 | 4 | — | — |
| `remote` | 15 | 15 | — | — |
| `tool` | 1 | 1 | — | — |
| `config` | 0 | 15 | — | `detailFetchTimeoutMs`, `detailImageMaxBytes`, `detailMaxBytes`, `detailNpmFileSources`, `fallbackRegistries`, `gitTransportTimeoutMs`, `githubConnectionTimeoutMs`, `idleTimeoutMs`, `inspectTimeoutMs`, `lockWaitMs`, `outputBytes`, `pnpmCommand`, `registry`, `versionListLimit`, `versionLookupConcurrency` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`

#### `packages/boot/plugin-market` — `@deepseek-ai/dsh-plugin-market`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 2 | 2 | — | — |
| `subpath` | 2 | 2 | — | — |
| `export` | 3 | 44 | 3 项（命名差异，用 `-dump` 查） | 44 项 |
| `export-type` | 1 | 34 | 1 项（命名差异，用 `-dump` 查） | 34 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 2 | — | — |
| `remote` | 4 | 4 | — | — |
| `tool` | 1 | 1 | — | — |
| `config` | 0 | 12 | — | `cacheTtlMs`, `detailCacheDir`, `detailCacheMaxBytes`, `detailGitTimeoutMs`, `detailGitlabHosts`, `detailImageMaxBytes`, `detailMaxBytes`, `detailNpmFileSources`, `detailRepositoryMaxBytes`, `fetchTimeoutMs`, `indexes`, `maxBytes` |

### packages/browser-use

#### `packages/browser-use/browser-use` — `@deepseek-ai/dsh-browser-use`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-browser-use` |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 4 | 2 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |

### packages/bundle

#### `packages/bundle/acp-app` — `@deepseek-ai/dsh-acp-app`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 6 | 4 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 1 | — | `acpAppStartup` |

无法判定（DSH）：`packages/bundle/acp-app/src/index.ts:45（`ctx.provide` 的键不是字面量）`

#### `packages/bundle/base` — `@deepseek-ai/dsh-base`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-base` | — |
| `export` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/bundle/headless` — `@deepseek-ai/dsh-headless`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 2 | 2 | — | — |
| `subpath` | 2 | 2 | — | — |
| `export` | 4 | 19 | 4 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 1 | 12 | 0 项（命名差异，用 `-dump` 查） | 11 项 |
| `service` | 1 | 1 | — | — |
| `event` | 3 | 0 | — | — |
| `config` | 5 | 5 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/assistant-stream → packages/api/session-controller/assistant_stream.go`, `agent/error → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`

无法判定（DSH）：`packages/bundle/headless/src/startup.ts:148（`ctx.provide` 的键不是字面量）`

#### `packages/bundle/sdk-app` — `@deepseek-ai/dsh-sdk-app`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 7 | 5 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 4 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 1 | — | `sdkAppStartup` |
| `config` | 1 | 1 | — | — |

无法判定（DSH）：`packages/bundle/sdk-app/src/index.ts:59（`ctx.provide` 的键不是字面量）`

#### `packages/bundle/sdk-minimal` — `@deepseek-ai/dsh-sdk-minimal`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-sdk-minimal` | — |
| `export` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/bundle/web-app` — `@deepseek-ai/dsh-web-app`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 2 | 2 | — | — |
| `subpath` | 2 | 2 | — | — |
| `export` | 5 | 11 | 5 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 2 | 4 | 1 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 2 | — | `webStartup` |
| `config` | 4 | 4 | — | — |

无法判定（DSH）：`packages/bundle/web-app/src/index.ts:238（`.emit` 的事件名不是字面量）`、`packages/bundle/web-app/src/startup.ts:114（`ctx.provide` 的键不是字面量）`

### packages/client

#### `packages/client/connection` — `@deepseek-ai/dsh-client-connection`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 18 | 41 | 17 项（命名差异，用 `-dump` 查） | 40 项 |
| `export-type` | 25 | 33 | 5 项（命名差异，用 `-dump` 查） | 13 项 |
| `service` | 1 | 2 | — | `connection.authentication` |
| `event` | 2 | 2 | — | `client-connection: /api route` |
| `config` | 3 | 3 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`webserver/authorize → packages/client/remote-connection/index.go`

#### `packages/client/file-upload` — `@deepseek-ai/dsh-client-file-upload`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 8 | 2 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 2 | 10 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 0 | — | — |
| `remote` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`

#### `packages/client/hmr` — `@deepseek-ai/dsh-client-hmr`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 8 | 3 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 5 | 1 项（命名差异，用 `-dump` 查） | 5 项 |
| `service` | 0 | 1 | — | `pluginEvents` |
| `remote` | 1 | 1 | — | — |
| `config` | 1 | 1 | — | — |

#### `packages/client/locale` — `@deepseek-ai/dsh-client-locale`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 8 | 8 | 8 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 0 | 1 | — | `preference` |

无法判定（Go）：`packages/client/locale/index.go:21（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/client/modules` — `@deepseek-ai/dsh-client-modules`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 39 | 5 项（命名差异，用 `-dump` 查） | 39 项 |
| `export-type` | 10 | 24 | 0 项（命名差异，用 `-dump` 查） | 14 项 |
| `service` | 1 | 1 | — | — |
| `event` | 4 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`loader/volatile-update → packages/boot/plugin-market/index.go`, `webserver/index-inject → packages/host/webserver/index.go`

无法判定（Go）：`packages/client/modules/index.go:1971（ctx.On 的事件名无法静态解析）`

#### `packages/client/product-analytics` — `@deepseek-ai/dsh-client-product-analytics`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 15 | 1 项（命名差异，用 `-dump` 查） | 15 项 |
| `export-type` | 1 | 10 | 1 项（命名差异，用 `-dump` 查） | 10 项 |
| `service` | 1 | 3 | — | `deepseekAccount`, `productTelemetry` |
| `event` | 2 | 1 | — | — |
| `remote` | 3 | 3 | — | — |
| `config` | 0 | 4 | — | `appVersion`, `enabled`, `environmentQueryMaxOutputBytes`, `environmentQueryTimeoutMillis` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/event → packages/api/session-controller/history_listener.go`

#### `packages/client/remote-connection` — `@deepseek-ai/dsh-client-remote-connection`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 38 | 1 项（命名差异，用 `-dump` 查） | 38 项 |
| `export-type` | 1 | 25 | 1 项（命名差异，用 `-dump` 查） | 25 项 |
| `service` | 1 | 2 | — | `webApp` |
| `event` | 1 | 1 | — | `webserver/authorize` |
| `remote` | 6 | 6 | — | — |
| `config` | 0 | 4 | — | `cookieMaxAgeDays`, `pairing`, `pollIntervalMs`, `ticketLifetimeMs` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`webserver/request → packages/host/webserver/index.go`

无法判定（DSH）：`packages/client/remote-connection/src/index.ts:124（`.bail` 的事件名不是字面量）`

#### `packages/client/shortcuts` — `@deepseek-ai/dsh-client-shortcuts`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-client-shortcuts/protocol` | — |
| `export` | 2 | 51 | 2 项（命名差异，用 `-dump` 查） | 51 项 |
| `export-type` | 1 | 33 | 0 项（命名差异，用 `-dump` 查） | 32 项 |
| `config` | 1 | 1 | — | — |

#### `packages/client/ui-account-notifications` — `@deepseek-ai/dsh-client-ui-account-notifications`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 3 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 1 | 1 | — | — |

#### `packages/client/ui-chat` — `@deepseek-ai/dsh-client-ui-chat`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 10 | 20 | 9 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 4 | 0 | — | — |

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `collapseTiming`, `foldedReplies`, `linkOpening`, `performanceUsage`

无法判定（Go）：`packages/client/ui-chat/index.go:19（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/client/ui-connector-account` — `@deepseek-ai/dsh-client-ui-connector-account`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 9 | 1 项（命名差异，用 `-dump` 查） | 9 项 |
| `export-type` | 0 | 22 | 0 项（命名差异，用 `-dump` 查） | 22 项 |
| `service` | 1 | 1 | — | — |
| `remote` | 3 | 3 | — | — |

#### `packages/client/ui-context-menu` — `@deepseek-ai/dsh-client-ui-context-menu`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 3 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 1 | 1 | — | — |

#### `packages/client/ui-conversation` — `@deepseek-ai/dsh-client-ui-conversation`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 8 | 8 | 7 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 1 | 1 | — | — |

无法判定（Go）：`packages/client/ui-conversation/index.go:20（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/client/ui-deliverables` — `@deepseek-ai/dsh-client-ui-deliverables`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 32 | 2 项（命名差异，用 `-dump` 查） | 32 项 |
| `export-type` | 0 | 10 | 0 项（命名差异，用 `-dump` 查） | 10 项 |

#### `packages/client/ui-plugin-manager` — `@deepseek-ai/dsh-client-ui-plugin-manager`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 6 | 1 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 1 | 3 | 1 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |
| `remote` | 1 | 1 | — | — |
| `config` | 0 | 3 | — | `registryProbeCacheTtlMs`, `registryProbeEnabled`, `registryProbeTimeoutMs` |

#### `packages/client/ui-session-status` — `@deepseek-ai/dsh-client-ui-session-status`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 10 | 2 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 0 | 7 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `service` | 1 | 3 | — | `sessionPersistence`, `sessions` |
| `event` | 1 | 1 | — | — |
| `remote` | 2 | 2 | — | — |

#### `packages/client/ui-settings` — `@deepseek-ai/dsh-client-ui-settings`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 5 | 1 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 1 | 1 | — | — |

#### `packages/client/ui-settings-account` — `@deepseek-ai/dsh-client-ui-settings-account`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 8 | 1 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `event` | 1 | 0 | — | — |
| `config` | 9 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`webserver/index-inject → packages/host/webserver/index.go`

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `completion`, `contactFormUrl`, `contactSource`, `developerTools`, `process`, `purpose`, `step`, `usage`, `version`

无法判定（Go）：`packages/client/ui-settings-account/index.go:21（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/client/ui-settings-general` — `@deepseek-ai/dsh-client-ui-settings-general`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 3 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 1 | 1 | — | — |

#### `packages/client/ui-settings-models` — `@deepseek-ai/dsh-client-ui-settings-models`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 6 | 1 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 1 | 1 | — | — |

#### `packages/client/ui-sidebar-documentpreview` — `@deepseek-ai/dsh-client-ui-sidebar-documentpreview`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 5 | 1 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 1 | 3 | 1 项（命名差异，用 `-dump` 查） | 3 项 |
| `config` | 2 | 2 | — | — |

#### `packages/client/ui-theme` — `@deepseek-ai/dsh-client-ui-theme`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-client-ui-theme/brand-font.css` | — |
| `export` | 12 | 23 | 11 项（命名差异，用 `-dump` 查） | 22 项 |
| `export-type` | 1 | 6 | 1 项（命名差异，用 `-dump` 查） | 6 项 |
| `event` | 1 | 0 | — | — |
| `config` | 7 | 7 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`webserver/index-inject → packages/host/webserver/index.go`

#### `packages/client/ui-trajectory` — `@deepseek-ai/dsh-client-ui-trajectory`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 10 | 1 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 3 | 5 | 1 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 2 | — | `sessionToolResults`, `sessions` |
| `event` | 3 | 3 | — | — |
| `remote` | 1 | 1 | — | — |
| `config` | 0 | 1 | — | `maxResultsPerSession` |

#### `packages/client/ui-workspace` — `@deepseek-ai/dsh-client-ui-workspace`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 3 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 1 | 1 | — | — |

#### `packages/client/web` — `@deepseek-ai/dsh-client-web`（不做）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 2 | 0 | `@deepseek-ai/dsh-client-web`, `@deepseek-ai/dsh-client-web/injections` | — |
| `export` | 7 | 1 | 7 项（命名差异，用 `-dump` 查） | 1 项 |
| `event` | 1 | 0 | — | — |

### packages/compaction

#### `packages/compaction/command-compact` — `@deepseek-ai/dsh-command-compact`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 3 | 3 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `command` | 1 | 1 | — | — |

#### `packages/compaction/compaction` — `@deepseek-ai/dsh-compaction`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 2 | 0 | `@deepseek-ai/dsh-compaction`, `@deepseek-ai/dsh-compaction/checkpoint` | — |
| `export` | 8 | 27 | 8 项（命名差异，用 `-dump` 查） | 27 项 |
| `export-type` | 6 | 18 | 0 项（命名差异，用 `-dump` 查） | 12 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 5 | — | `compaction/end`, `compaction/prune`, `compaction/start`, `compaction/summary`, `compaction/summary-error` |

#### `packages/compaction/compaction-basic` — `@deepseek-ai/dsh-compaction-basic`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 23 | 2 项（命名差异，用 `-dump` 查） | 23 项 |
| `export-type` | 7 | 25 | 0 项（命名差异，用 `-dump` 查） | 18 项 |
| `service` | 0 | 1 | — | `compaction` |
| `event` | 5 | 0 | — | — |
| `config` | 0 | 11 | — | `auto`, `compactionRetries`, `headroomTokens`, `maxOverflowRetries`, `maxTokens`, `modelPolicies`, `retainRatio`, `retainTokens`, `summarizationModel`, `summarizationProvider`, `thresholdRatio` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`, `agent/request-error → packages/core/agent/runtime_types.go`, `agent/status → packages/core/agent/runtime_types.go`, `compaction/summary-error → packages/compaction/compaction/index.go`, `session/event → packages/api/session-controller/history_listener.go`

#### `packages/compaction/compaction-image-offload` — `@deepseek-ai/dsh-compaction-image-offload`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-compaction-image-offload/projection` | — |
| `export` | 3 | 6 | 3 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `event` | 2 | 1 | — | `image/offload` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/request-error → packages/core/agent/runtime_types.go`, `compaction/summary-error → packages/compaction/compaction/index.go`

#### `packages/compaction/compaction-tool-result-pruner` — `@deepseek-ai/dsh-compaction-tool-result-pruner`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 12 | 6 项（命名差异，用 `-dump` 查） | 12 项 |
| `export-type` | 4 | 7 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |
| `config` | 0 | 3 | — | `headChars`, `tailChars`, `thresholdChars` |

### packages/computer-use

#### `packages/computer-use/computer-use` — `@deepseek-ai/dsh-computer-use`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 4 | 2 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |

### packages/connector

#### `packages/connector/cli-account` — `@deepseek-ai/dsh-cli-account`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 13 | 1 项（命名差异，用 `-dump` 查） | 13 项 |
| `export-type` | 4 | 19 | 1 项（命名差异，用 `-dump` 查） | 16 项 |
| `service` | 1 | 1 | — | — |
| `config` | 0 | 1 | — | `commandTimeoutMs` |

#### `packages/connector/dingtalk` — `@deepseek-ai/dsh-dingtalk`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 23 | 4 项（命名差异，用 `-dump` 查） | 23 项 |
| `export-type` | 1 | 8 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `config` | 4 | 4 | — | — |

#### `packages/connector/feishu` — `@deepseek-ai/dsh-feishu`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 28 | 4 项（命名差异，用 `-dump` 查） | 28 项 |
| `export-type` | 1 | 6 | 0 项（命名差异，用 `-dump` 查） | 5 项 |
| `config` | 1 | 1 | — | — |

无法判定（DSH）：`packages/connector/feishu/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/connector/feishu/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/connector/linear` — `@deepseek-ai/dsh-linear`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 9 | 3 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 2 | 2 | — | — |

#### `packages/connector/notion` — `@deepseek-ai/dsh-notion`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 9 | 3 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 2 | 2 | — | — |

#### `packages/connector/tencent-docs` — `@deepseek-ai/dsh-tencent-docs`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 9 | 3 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 2 | 2 | — | — |

#### `packages/connector/tencent-meeting` — `@deepseek-ai/dsh-tencent-meeting`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 24 | 4 项（命名差异，用 `-dump` 查） | 24 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 2 | 2 | — | — |

#### `packages/connector/upstream-skills` — `@deepseek-ai/dsh-upstream-skills`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 11 | 1 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 1 | 8 | 1 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `config` | 0 | 2 | — | `skillsTimeoutMs`, `skillsUrls` |

无法判定（DSH）：`packages/connector/upstream-skills/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/connector/upstream-skills/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/connector/wecom` — `@deepseek-ai/dsh-wecom`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 20 | 4 项（命名差异，用 `-dump` 查） | 20 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 2 | 2 | — | — |

### packages/context

#### `packages/context/agent-instructions` — `@deepseek-ai/dsh-agent-instructions`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 47 | 6 项（命名差异，用 `-dump` 查） | 46 项 |
| `export-type` | 4 | 27 | 0 项（命名差异，用 `-dump` 查） | 23 项 |
| `event` | 3 | 0 | — | — |
| `config` | 5 | 5 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`, `tools/result → packages/client/ui-trajectory/index.go`

#### `packages/context/file-reference` — `@deepseek-ai/dsh-file-reference`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-file-reference` | — |
| `export` | 5 | 8 | 5 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 2 | 3 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `service` | 1 | 1 | — | — |

#### `packages/context/file-reference-local` — `@deepseek-ai/dsh-file-reference-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 10 | 2 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 2 | 6 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `service` | 0 | 1 | — | `fileReferences` |
| `event` | 3 | 0 | — | — |
| `config` | 0 | 3 | — | `excludedDirectories`, `maxEntries`, `maxResults` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/disposed → packages/api/session-controller/assistant_stream.go`, `session/event → packages/api/session-controller/history_listener.go`

#### `packages/context/harness-dev-context` — `@deepseek-ai/dsh-harness-dev-context`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 7 | 3 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |

#### `packages/context/session-reference` — `@deepseek-ai/dsh-session-reference`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 11 | 31 | 7 项（命名差异，用 `-dump` 查） | 27 项 |
| `export-type` | 2 | 24 | 0 项（命名差异，用 `-dump` 查） | 22 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 0 | — | — |
| `remote` | 1 | 1 | — | — |
| `config` | 0 | 4 | — | `candidateLimit`, `maxReferenceBytes`, `maxReferences`, `referenceContextFraction` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`

#### `packages/context/time-context` — `@deepseek-ai/dsh-time-context`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 15 | 3 项（命名差异，用 `-dump` 查） | 14 项 |
| `export-type` | 1 | 6 | 1 项（命名差异，用 `-dump` 查） | 6 项 |
| `event` | 1 | 0 | — | — |
| `config` | 2 | 2 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`

#### `packages/context/tmux-context` — `@deepseek-ai/dsh-tmux-context`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-tmux-context` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 8 | 3 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 5 | 1 项（命名差异，用 `-dump` 查） | 5 项 |
| `event` | 1 | 0 | — | — |
| `config` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`

### packages/core

#### `packages/core/agent` — `@deepseek-ai/dsh-agent`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 11 | 72 | 11 项（命名差异，用 `-dump` 查） | 72 项 |
| `export-type` | 28 | 47 | 2 项（命名差异，用 `-dump` 查） | 21 项 |
| `service` | 1 | 1 | — | — |
| `event` | 4 | 14 | — | `agent/assistant-stream`, `agent/created`, `agent/disposed`, `agent/error`, `agent/inbox/claimed`, `agent/inbox/discarded`, `agent/inbox/inserted`, `agent/inbox/spliced`, `agent/request`, `agent/request-error`, `agent/status`, `agent/turn-stopping`, `model/selection` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`workspace/session-activity → packages/workspace/workspace/index.go`, `workspace/session-stop → packages/workspace/workspace/index.go`

无法判定（Go）：`packages/core/agent/dispatch.go:63（ctx.Emit 的事件名无法静态解析）`

#### `packages/core/agent-default-model` — `@deepseek-ai/dsh-agent-default-model`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 4 | 2 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 1 | 3 | 1 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |
| `config` | 0 | 3 | — | `model`, `provider`, `reasoningEffort` |

#### `packages/core/agent-loop` — `@deepseek-ai/dsh-agent-loop`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 12 | 4 项（命名差异，用 `-dump` 查） | 12 项 |
| `export-type` | 3 | 16 | 0 项（命名差异，用 `-dump` 查） | 13 项 |
| `service` | 1 | 2 | — | `configuredAgentIdentities` |
| `event` | 12 | 10 | — | `agent-loop/config-start-failed` |
| `config` | 0 | 2 | — | `agents`, `maxParallelToolCalls` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/disposed → packages/api/session-controller/assistant_stream.go`, `session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`

无法判定（DSH）：`packages/core/agent-loop/src/index.ts:185（DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided boot-context value (ConfiguredAgentIdentities \| undefined) — packages/core/agent-loop/README.md owns this launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面）`

#### `packages/core/agent-tool-presentation` — `@deepseek-ai/dsh-agent-tool-presentation`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-agent-tool-presentation` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 6 | 4 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 1 | 1 | — | — |

#### `packages/core/scope` — `@deepseek-ai/dsh-scope`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-scope` | — |
| `export` | 11 | 18 | 11 项（命名差异，用 `-dump` 查） | 18 项 |
| `export-type` | 6 | 12 | 0 项（命名差异，用 `-dump` 查） | 6 项 |

无法判定（Go）：`packages/core/scope/dispatch.go:18（ctx.Emit 的事件名无法静态解析）`

#### `packages/core/session` — `@deepseek-ai/dsh-session`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 3 | 1 | `@deepseek-ai/dsh-session/fork`, `@deepseek-ai/dsh-session/surface` | — |
| `export` | 33 | 98 | 33 项（命名差异，用 `-dump` 查） | 98 项 |
| `export-type` | 44 | 57 | 14 项（命名差异，用 `-dump` 查） | 27 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 18 | — | `assistant/attempt`, `assistant/message`, `developer/message`, `request/context`, `request/header`, `session/created`, `session/disposed`, `session/end-seed`, `session/event`, `session/flush`, `step/end`, `step/start`, `system/message`, `tool/call`, `tool/result`, `turn/end`, `turn/start`, `user/message` |

#### `packages/core/system-prompt` — `@deepseek-ai/dsh-system-prompt`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 9 | 19 | 9 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 12 | 20 | 2 项（命名差异，用 `-dump` 查） | 10 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 2 | — | `system-prompt/assemble` |
| `config` | 0 | 5 | — | `includeHarnessIdentity`, `includeRuntimeContext`, `personaPrefix`, `personaSuffix`, `toolOrder` |

无法判定（DSH）：`packages/core/system-prompt/src/index.ts:799（`.waterfall` 的事件名不是字面量）`

#### `packages/core/tool-registry-native` — `@deepseek-ai/dsh-tool-registry-native`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 3 | 4 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |

#### `packages/core/tool-registry-ptc` — `@deepseek-ai/dsh-tool-registry-ptc`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 10 | 25 | 10 项（命名差异，用 `-dump` 查） | 25 项 |
| `export-type` | 5 | 17 | 0 项（命名差异，用 `-dump` 查） | 12 项 |
| `event` | 1 | 4 | — | `tool/ptc-dispatch`, `tool/ptc-dispatch-start`, `tools/ptc-dispatch-log` |
| `config` | 2 | 2 | — | — |

无法判定（DSH）：`packages/core/tool-registry-ptc/src/ptc.ts:247（`.waterfall` 的事件名不是字面量）`、`packages/core/tool-registry-ptc/src/ptc.ts:276（defineTool 的 name 不是字面量）`

#### `packages/core/tools` — `@deepseek-ai/dsh-tools`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-tools/pipeline` | — |
| `export` | 25 | 89 | 25 项（命名差异，用 `-dump` 查） | 89 项 |
| `export-type` | 70 | 77 | 21 项（命名差异，用 `-dump` 查） | 28 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 5 | — | `tools/execute`, `tools/post-execute`, `tools/pre-execute`, `tools/result` |
| `config` | 0 | 2 | — | `maxParallelSubCalls`, `mode` |

无法判定（DSH）：`packages/core/tools/src/pipeline.ts:270（`.waterfall` 的事件名不是字面量）`、`packages/core/tools/src/pipeline.ts:379（`.waterfall` 的事件名不是字面量）`、`packages/core/tools/src/pipeline.ts:577（`.waterfall` 的事件名不是字面量）`

无法判定（Go）：`packages/core/tools/schema.go:439（工具定义的名字不是字面量（由循环/变量构造））`

### packages/credentials

#### `packages/credentials/authorization` — `@deepseek-ai/dsh-authorization`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 14 | 4 项（命名差异，用 `-dump` 查） | 14 项 |
| `export-type` | 12 | 17 | 0 项（命名差异，用 `-dump` 查） | 5 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 2 | — | `authorization/settled` |

#### `packages/credentials/credentials` — `@deepseek-ai/dsh-credentials`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-credentials` | — |
| `export` | 12 | 20 | 12 项（命名差异，用 `-dump` 查） | 20 项 |
| `export-type` | 11 | 15 | 2 项（命名差异，用 `-dump` 查） | 6 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 2 | — | `credentials/record-updated`, `credentials/reference-updated` |

无法判定（Go）：`packages/credentials/credentials/index.go:209（ctx.Emit 的事件名无法静态解析）`

#### `packages/credentials/credentials-local` — `@deepseek-ai/dsh-credentials-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 10 | 11 | 10 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 2 | 5 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 1 | — | `credentials` |
| `config` | 0 | 4 | — | `debounceMs`, `dshHome`, `path`, `watch` |

### packages/deliverables

#### `packages/deliverables/deliverable-file-references` — `@deepseek-ai/dsh-deliverable-file-references`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 4 | 3 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/deliverables/tool-present` — `@deepseek-ai/dsh-tool-present`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 5 | 4 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 4 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `event` | 1 | 1 | — | `deliverables/presented` |
| `tool` | 1 | 1 | — | — |
| `config` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`tools/result → packages/client/ui-trajectory/index.go`

#### `packages/deliverables/workspace-changes` — `@deepseek-ai/dsh-workspace-changes`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 34 | 4 项（命名差异，用 `-dump` 查） | 34 项 |
| `export-type` | 6 | 20 | 0 项（命名差异，用 `-dump` 查） | 14 项 |
| `service` | 1 | 1 | — | — |
| `event` | 7 | 1 | — | `workspace/changes` |
| `config` | 5 | 5 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/turn-stopping → packages/core/agent/runtime_types.go`, `fs/delete-intent → packages/fs/fs/index.go`, `fs/edit-intent → packages/fs/fs/index.go`, `fs/write-intent → packages/fs/fs/index.go`, `session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`, `tools/pre-execute → packages/core/tools/events.go`

### packages/document

#### `packages/document/office-kit` — `@deepseek-ai/dsh-office-kit`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 42 | 7 项（命名差异，用 `-dump` 查） | 42 项 |
| `export-type` | 32 | 58 | 5 项（命名差异，用 `-dump` 查） | 31 项 |
| `service` | 1 | 3 | — | `fs`, `workspaceFiles` |
| `event` | 1 | 0 | — | — |
| `remote` | 2 | 2 | — | — |
| `config` | 24 | 24 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/disposed → packages/client/ui-trajectory/index.go`

#### `packages/document/tool-document` — `@deepseek-ai/dsh-tool-document`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 43 | 5 项（命名差异，用 `-dump` 查） | 43 项 |
| `export-type` | 2 | 13 | 0 项（命名差异，用 `-dump` 查） | 11 项 |
| `event` | 3 | 0 | — | — |
| `tool` | 3 | 3 | — | — |
| `config` | 5 | 5 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`, `tools/result → packages/client/ui-trajectory/index.go`

### packages/experimental

#### `packages/experimental/api-speech-to-text` — `@deepseek-ai/dsh-experimental-api-speech-to-text`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 8 | 1 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 5 | 1 项（命名差异，用 `-dump` 查） | 5 项 |
| `service` | 1 | 1 | — | — |
| `remote` | 6 | 6 | — | — |
| `config` | 0 | 2 | — | `maxAudioBytes`, `maxDurationSeconds` |

#### `packages/experimental/auto-review` — `@deepseek-ai/dsh-experimental-auto-review`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 8 | 4 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `event` | 1 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`tools/pre-execute → packages/core/tools/events.go`

#### `packages/experimental/badge-skill-bundle` — `@deepseek-ai/dsh-experimental-badge-skill-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-badge-skill-bundle` | — |
| `export` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/browser-use-chrome-devtools-mcp` — `@deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 8 | 4 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

无法判定（Go）：`packages/experimental/browser-use-chrome-devtools-mcp/index.go:42（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/browser-use-playwright-mcp` — `@deepseek-ai/dsh-experimental-browser-use-playwright-mcp`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-experimental-browser-use-playwright-mcp` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 9 | 4 项（命名差异，用 `-dump` 查） | 9 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

无法判定（Go）：`packages/experimental/browser-use-playwright-mcp/index.go:43（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/browser-use-runtime` — `@deepseek-ai/dsh-experimental-browser-use-runtime`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 2 | 0 | `@deepseek-ai/dsh-experimental-browser-use-runtime`, `@deepseek-ai/dsh-experimental-browser-use-runtime/mcp` | — |
| `export` | 4 | 22 | 4 项（命名差异，用 `-dump` 查） | 22 项 |
| `export-type` | 2 | 6 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `event` | 4 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `system-prompt/assemble → packages/core/system-prompt/index.go`, `tools/change → packages/core/tools/events.go`, `tools/execute → packages/core/tools/events.go`

无法判定（Go）：`packages/experimental/browser-use-runtime/mcp.go:94（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/browser-use-stagehand-native` — `@deepseek-ai/dsh-experimental-browser-use-stagehand-native`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-experimental-browser-use-stagehand-native` |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-experimental-browser-use-stagehand-native/worker` | — |
| `export` | 8 | 63 | 8 项（命名差异，用 `-dump` 查） | 63 项 |
| `export-type` | 1 | 16 | 0 项（命名差异，用 `-dump` 查） | 15 项 |
| `event` | 1 | 0 | — | — |
| `config` | 7 | 7 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`tools/execute → packages/core/tools/events.go`

无法判定（DSH）：`packages/experimental/browser-use-stagehand-native/src/index.ts:179（ctx.tools.register 的实参不是对象/字符串字面量）`

#### `packages/experimental/client-ui-connectors` — `@deepseek-ai/dsh-client-ui-connectors`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 28 | 2 项（命名差异，用 `-dump` 查） | 28 项 |
| `export-type` | 0 | 18 | 0 项（命名差异，用 `-dump` 查） | 18 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 0 | — | — |
| `remote` | 4 | 4 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`app-boot/config-reload → packages/boot/app-boot/index.go`, `plugin-manager/changed → packages/boot/plugin-manager/index.go`

无法判定（Go）：`packages/experimental/client-ui-connectors/index.go:973（ctx.On 的事件名无法静态解析）`

#### `packages/experimental/client-ui-cot-translation` — `@deepseek-ai/dsh-experimental-client-ui-cot-translation`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 8 | 1 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 8 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `service` | 1 | 1 | — | — |
| `remote` | 2 | 2 | — | — |
| `config` | 0 | 2 | — | `provider`, `targetLanguage` |

#### `packages/experimental/client-ui-forge` — `@deepseek-ai/dsh-experimental-client-ui-forge`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 122 | 2 项（命名差异，用 `-dump` 查） | 122 项 |
| `export-type` | 0 | 117 | 0 项（命名差异，用 `-dump` 查） | 117 项 |
| `service` | 1 | 1 | — | — |
| `event` | 7 | 3 | — | — |
| `remote` | 63 | 63 | — | — |
| `config` | 0 | 24 | — | `gitCommand`, `gitTimeoutMs`, `graceMs`, `interfacePaths`, `lensTimeoutMs`, `maxAnnotationsPerFile`, `maxBranches`, `maxCachedDiffBytes`, `maxCachedLensBytes`, `maxCachedReviewBytes`, `maxCommits`, `maxDiffBytes`, `maxLensReadBytes`, `maxOutputBytes`, `maxUntrackedFiles`, `readinessTimeoutMs`, `reviewCountIntervalMs`, `reviewListIntervalMs`, `reviewMaxBackoffMs`, `reviewPageSize`, `reviewRefreshMs`, `statusMaxAgeMs`, `testPaths`, `worktreePrefix` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/inbox/inserted → packages/core/agent/runtime_types.go`, `agent/pre-step → packages/core/agent/runtime_types.go`, `session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`

无法判定（Go）：`packages/experimental/client-ui-forge:295（gateway.Stream 的命名空间/方法名无法静态解析）`

#### `packages/experimental/client-ui-office-frame-forwarding` — `@deepseek-ai/dsh-client-ui-office-frame-forwarding`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 7 | 1 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 44 | 0 项（命名差异，用 `-dump` 查） | 43 项 |
| `service` | 0 | 1 | — | `officePreview` |
| `remote` | 16 | 16 | — | — |
| `config` | 14 | 14 | — | — |

#### `packages/experimental/client-ui-read-aloud` — `@deepseek-ai/dsh-client-ui-read-aloud`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/client-ui-stats` — `@deepseek-ai/dsh-experimental-client-ui-stats`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/client-ui-voice-input` — `@deepseek-ai/dsh-experimental-client-ui-voice-input`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/computer-use-cua-driver-mcp` — `@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 10 | 4 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 4 | 4 | — | — |

#### `packages/experimental/computer-use-cua-driver-native` — `@deepseek-ai/dsh-experimental-computer-use-cua-driver-native`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-experimental-computer-use-cua-driver-native` |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 20 | 6 项（命名差异，用 `-dump` 查） | 20 项 |
| `export-type` | 0 | 13 | 0 项（命名差异，用 `-dump` 查） | 13 项 |
| `event` | 2 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`tools/execute → packages/core/tools/events.go`

无法判定（DSH）：`packages/experimental/computer-use-cua-driver-native/src/index.ts:128（ctx.tools.register 的实参不是对象/字符串字面量）`

无法判定（Go）：`packages/experimental/computer-use-cua-driver-native/index.go:74（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/cot-translation-bundle` — `@deepseek-ai/dsh-experimental-cot-translation-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-cot-translation-bundle` | — |
| `export` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/cua` — `@deepseek-ai/dsh-cua`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 9 | 1 | `@deepseek-ai/dsh-cua/api`, `@deepseek-ai/dsh-cua/bridge`, `@deepseek-ai/dsh-cua/config`, `@deepseek-ai/dsh-cua/guidance`, `@deepseek-ai/dsh-cua/native-build`, `@deepseek-ai/dsh-cua/native-client`, `@deepseek-ai/dsh-cua/native-schema`, `@deepseek-ai/dsh-cua/protocol` | — |
| `export` | 5 | 62 | 5 项（命名差异，用 `-dump` 查） | 62 项 |
| `export-type` | 5 | 42 | 0 项（命名差异，用 `-dump` 查） | 37 项 |
| `service` | 2 | 2 | — | — |
| `event` | 7 | 1 | — | — |
| `remote` | 9 | 9 | — | — |
| `tool` | 0 | 1 | — | `cua` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/inbox/inserted → packages/core/agent/runtime_types.go`, `agent/pre-step → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`, `tools/execute → packages/core/tools/events.go`, `tools/result → packages/client/ui-trajectory/index.go`

无法判定（DSH）：`packages/experimental/cua/src/tool-registration.ts:110（ctx.tools.register 的实参不是对象/字符串字面量）`

无法判定（Go）：`packages/experimental/cua/index.go:433（工具定义的名字不是字面量（由循环/变量构造））`

#### `packages/experimental/cua-bundle` — `@deepseek-ai/dsh-cua-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-cua-bundle` | — |
| `export` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/cua-macos` — `@deepseek-ai/dsh-cua-macos`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 27 | 5 项（命名差异，用 `-dump` 查） | 26 项 |
| `export-type` | 1 | 9 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `event` | 2 | 0 | — | — |
| `config` | 5 | 3 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `maxDepth`, `maxElements`

无法判定（DSH）：`packages/experimental/cua-macos/src/index.ts:48（Config 的 schema 对象含展开（…变量），展开进来的字段无法静态列出）`

无法判定（Go）：`packages/experimental/cua-macos/config.go:98（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/cua-mcp` — `@deepseek-ai/dsh-cua-mcp`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 42 | 4 项（命名差异，用 `-dump` 查） | 42 项 |
| `export-type` | 1 | 25 | 0 项（命名差异，用 `-dump` 查） | 24 项 |
| `event` | 1 | 0 | — | — |
| `config` | 2 | 2 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`user-questions/request → packages/interaction/user-questions/types.go`

#### `packages/experimental/cua-windows` — `@deepseek-ai/dsh-cua-windows`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 28 | 5 项（命名差异，用 `-dump` 查） | 28 项 |
| `export-type` | 1 | 13 | 0 项（命名差异，用 `-dump` 查） | 12 项 |
| `config` | 13 | 3 | — | — |

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `axTimeoutMs`, `connectTimeoutMs`, `graceMs`, `maxClipboardBytes`, `maxRequestBytes`, `maxResponseBytes`, `pasteReadTimeoutMs`, `screenshotTimeoutMs`, `textEventIntervalMs`, `timeoutMs`

无法判定（DSH）：`packages/experimental/cua-windows/src/index.ts:42（Config 的 schema 对象含展开（…变量），展开进来的字段无法静态列出）`

无法判定（Go）：`packages/experimental/cua-windows/config.go:43（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/deepseek-chat-import` — `@deepseek-ai/dsh-deepseek-chat-import`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 26 | 4 项（命名差异，用 `-dump` 查） | 26 项 |
| `export-type` | 15 | 35 | 0 项（命名差异，用 `-dump` 查） | 20 项 |
| `service` | 1 | 1 | — | — |
| `remote` | 1 | 1 | — | — |
| `config` | 0 | 4 | — | `maxEntryBytes`, `maxSessions`, `maxTitleBytes`, `maxUploadBytes` |

无法判定（Go）：`packages/experimental/deepseek-chat-import:326（gateway.Stream 的命名空间/方法名无法静态解析）`、`packages/experimental/deepseek-chat-import:471（gateway.Stream 的命名空间/方法名无法静态解析）`

#### `packages/experimental/environment` — `@deepseek-ai/dsh-environment`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-environment` |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-environment/daemon.js` | — |
| `export` | 4 | 34 | 4 项（命名差异，用 `-dump` 查） | 34 项 |
| `export-type` | 20 | 43 | 19 项（命名差异，用 `-dump` 查） | 42 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 1 | — | `environments/change` |
| `config` | 0 | 6 | — | `cancelGraceMs`, `connectTimeoutMs`, `killGraceMs`, `maxFrameBytes`, `maxMessageBytes`, `maxPending` |

无法判定（Go）：`packages/experimental/environment/index.go:75（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/environment-local` — `@deepseek-ai/dsh-environment-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-environment-local` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 5 | 4 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 7 | 7 | — | — |

#### `packages/experimental/environment-ssh` — `@deepseek-ai/dsh-environment-ssh`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-environment-ssh` |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 30 | 5 项（命名差异，用 `-dump` 查） | 29 项 |
| `export-type` | 1 | 14 | 0 项（命名差异，用 `-dump` 查） | 13 项 |
| `config` | 12 | 12 | — | — |

#### `packages/experimental/environment-ssh-config` — `@deepseek-ai/dsh-environment-ssh-config`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-environment-ssh-config` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 7 | 4 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 5 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `config` | 5 | 5 | — | — |

无法判定（Go）：`packages/experimental/environment-ssh-config/index.go:81（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/forge` — `@deepseek-ai/dsh-experimental-forge`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 94 | 3 项（命名差异，用 `-dump` 查） | 94 项 |
| `export-type` | 0 | 106 | 0 项（命名差异，用 `-dump` 查） | 106 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 2 | — | `forge/providers-changed`, `forge/review-changed` |
| `config` | 0 | 4 | — | `activeIntervalMs`, `fetchTimeoutMs`, `idleIntervalMs`, `maxBackoffMs` |

#### `packages/experimental/forge-bundle` — `@deepseek-ai/dsh-experimental-forge-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-forge-bundle` | — |
| `export` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/forge-github` — `@deepseek-ai/dsh-experimental-forge-github`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 21 | 4 项（命名差异，用 `-dump` 查） | 21 项 |
| `export-type` | 1 | 24 | 0 项（命名差异，用 `-dump` 查） | 23 项 |
| `event` | 1 | 1 | — | — |
| `config` | 10 | 10 | — | — |

#### `packages/experimental/forge-gitlab` — `@deepseek-ai/dsh-forge-gitlab`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 87 | 4 项（命名差异，用 `-dump` 查） | 87 项 |
| `export-type` | 1 | 39 | 0 项（命名差异，用 `-dump` 查） | 38 项 |
| `event` | 1 | 1 | — | — |
| `config` | 9 | 9 | — | — |

#### `packages/experimental/forge-session` — `@deepseek-ai/dsh-experimental-forge-session`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 22 | 2 项（命名差异，用 `-dump` 查） | 22 项 |
| `export-type` | 0 | 22 | 0 项（命名差异，用 `-dump` 查） | 22 项 |
| `service` | 1 | 1 | — | — |
| `event` | 4 | 1 | — | — |
| `config` | 0 | 1 | — | `discoveryTimeoutMs` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`, `tools/result → packages/client/ui-trajectory/index.go`

#### `packages/experimental/frame-forwarding` — `@deepseek-ai/dsh-frame-forwarding`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 22 | 1 项（命名差异，用 `-dump` 查） | 22 项 |
| `export-type` | 4 | 33 | 0 项（命名差异，用 `-dump` 查） | 29 项 |
| `service` | 1 | 1 | — | — |
| `remote` | 2 | 2 | — | — |
| `config` | 5 | 5 | — | — |

#### `packages/experimental/hook-protocol` — `@deepseek-ai/dsh-hook-protocol`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-hook-protocol` | — |
| `export` | 15 | 32 | 15 项（命名差异，用 `-dump` 查） | 32 项 |
| `export-type` | 12 | 14 | 0 项（命名差异，用 `-dump` 查） | 2 项 |

#### `packages/experimental/hooks-claude-code` — `@deepseek-ai/dsh-hooks-claude-code`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-hooks-claude-code` |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 9 | 5 项（命名差异，用 `-dump` 查） | 9 项 |
| `export-type` | 1 | 6 | 0 项（命名差异，用 `-dump` 查） | 5 项 |
| `event` | 7 | 2 | — | — |
| `config` | 5 | 5 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/pre-step → packages/core/agent/runtime_types.go`, `agent/turn-stopping → packages/core/agent/runtime_types.go`, `tools/post-execute → packages/core/tools/events.go`, `tools/pre-execute → packages/core/tools/events.go`

#### `packages/experimental/hooks-codex` — `@deepseek-ai/dsh-hooks-codex`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-hooks-codex` |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 8 | 5 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 5 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `event` | 5 | 0 | — | — |
| `config` | 4 | 4 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/pre-step → packages/core/agent/runtime_types.go`, `agent/turn-stopping → packages/core/agent/runtime_types.go`, `tools/post-execute → packages/core/tools/events.go`, `tools/pre-execute → packages/core/tools/events.go`

#### `packages/experimental/inspector` — `@deepseek-ai/dsh-experimental-inspector`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 225 | 6 项（命名差异，用 `-dump` 查） | 225 项 |
| `export-type` | 25 | 203 | 10 项（命名差异，用 `-dump` 查） | 188 项 |
| `service` | 1 | 1 | — | — |
| `event` | 3 | 0 | — | — |
| `config` | 24 | 24 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`webserver/index-inject → packages/host/webserver/index.go`

#### `packages/experimental/inspector-profile` — `@deepseek-ai/dsh-experimental-inspector-profile`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-inspector-profile` | — |
| `export` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/liveshare` — `@deepseek-ai/dsh-experimental-liveshare`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 213 | 5 项（命名差异，用 `-dump` 查） | 213 项 |
| `export-type` | 0 | 155 | 0 项（命名差异，用 `-dump` 查） | 155 项 |
| `service` | 1 | 1 | — | — |
| `event` | 7 | 1 | — | — |
| `remote` | 14 | 14 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/pre-step → packages/core/agent/runtime_types.go`, `fs/edit-intent → packages/fs/fs/index.go`, `fs/write-intent → packages/fs/fs/index.go`, `tools/pre-execute → packages/core/tools/events.go`, `tools/result → packages/client/ui-trajectory/index.go`

无法判定（DSH）：`packages/experimental/liveshare/src/host/fork-enforcement.ts:206（ctx.tools.register 的对象字面量没有字面量 name）`、`packages/experimental/liveshare/src/host/fork-enforcement.ts:730（ctx.tools.register 的对象字面量没有字面量 name）`

#### `packages/experimental/liveshare-protocol` — `@deepseek-ai/dsh-experimental-liveshare-protocol`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-liveshare-protocol` | — |
| `export` | 24 | 41 | 24 项（命名差异，用 `-dump` 查） | 41 项 |
| `export-type` | 26 | 23 | 4 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/llm-mock` — `@deepseek-ai/dsh-llm-mock`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-llm-mock` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 7 | 4 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 1 | 1 | — | — |

#### `packages/experimental/office-frame-forwarding-bundle` — `@deepseek-ai/dsh-office-frame-forwarding-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-office-frame-forwarding-bundle` | — |
| `export` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/plugin-market-bundle` — `@deepseek-ai/dsh-experimental-plugin-market-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-plugin-market-bundle` | — |
| `export` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/ralph-bundle` — `@deepseek-ai/dsh-experimental-ralph-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-ralph-bundle` | — |
| `export` | 0 | 4 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/read-aloud` — `@deepseek-ai/dsh-read-aloud`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 19 | 1 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 1 | 15 | 0 项（命名差异，用 `-dump` 查） | 14 项 |
| `service` | 1 | 1 | — | — |
| `remote` | 5 | 5 | — | — |
| `config` | 0 | 2 | — | `dispatchBelowSeconds`, `segmentSeconds` |

#### `packages/experimental/read-aloud-bundle` — `@deepseek-ai/dsh-read-aloud-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-read-aloud-bundle` | — |
| `export` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/sandbox-policy-git` — `@deepseek-ai/dsh-sandbox-policy-git`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-sandbox-policy-git` |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 6 | 3 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `event` | 4 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/disposed → packages/api/session-controller/assistant_stream.go`, `working-directory/access → packages/session/working-directory/index.go`

#### `packages/experimental/session-inspector` — `@deepseek-ai/dsh-experimental-session-inspector`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/session-search` — `@deepseek-ai/dsh-experimental-session-search`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-session-search` | — |
| `export` | 0 | 4 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/session-title-all-prompts-llm` — `@deepseek-ai/dsh-session-title-all-prompts-llm`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 8 | 4 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 7 | 0 | — | — |

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `maxInputBytes`, `maxOutputTokens`, `model`, `provider`, `targetCjkCharacters`, `targetWords`, `timeoutMs`

无法判定（Go）：`packages/experimental/session-title-all-prompts-llm/index.go:26（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/session-titles-bundle` — `@deepseek-ai/dsh-experimental-session-titles-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-session-titles-bundle` | — |
| `export` | 0 | 4 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/skill-badge` — `@deepseek-ai/dsh-skill-badge`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 3 | 3 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `skill` | 1 | 0 | — | — |

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`skill`: `dsh-badge`

无法判定（Go）：`packages/experimental/skill-badge/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/experimental/speech-to-text` — `@deepseek-ai/dsh-experimental-speech-to-text`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-experimental-speech-to-text/wave` | — |
| `export` | 2 | 24 | 2 项（命名差异，用 `-dump` 查） | 24 项 |
| `export-type` | 1 | 25 | 1 项（命名差异，用 `-dump` 查） | 25 项 |
| `service` | 1 | 2 | — | `settings` |
| `event` | 1 | 1 | — | — |
| `config` | 0 | 3 | — | `autoOrder`, `defaultProvider`, `language` |

#### `packages/experimental/speech-to-text-deepseek` — `@deepseek-ai/dsh-speech-to-text-deepseek`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 13 | 3 项（命名差异，用 `-dump` 查） | 12 项 |
| `export-type` | 0 | 8 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `event` | 3 | 0 | — | — |
| `config` | 5 | 5 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`credentials/record-updated → packages/account/deepseek-account/index.go`, `credentials/reference-updated → packages/credentials/credentials/types.go`, `internal/service → packages/experimental/client-ui-forge/index.go`

无法判定（Go）：`packages/experimental/speech-to-text-deepseek/index.go:86（ctx.On 的事件名无法静态解析）`

#### `packages/experimental/speech-to-text-sensevoice` — `@deepseek-ai/dsh-experimental-speech-to-text-sensevoice`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-experimental-speech-to-text-sensevoice/worker` | — |
| `export` | 4 | 17 | 3 项（命名差异，用 `-dump` 查） | 16 项 |
| `export-type` | 0 | 13 | 0 项（命名差异，用 `-dump` 查） | 13 项 |
| `config` | 23 | 23 | — | — |

#### `packages/experimental/terminal-bundle` — `@deepseek-ai/dsh-experimental-terminal-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-terminal-bundle` | — |
| `export` | 0 | 5 | 0 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/terminal-panel` — `@deepseek-ai/dsh-terminal-panel`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 23 | 4 项（命名差异，用 `-dump` 查） | 22 项 |
| `export-type` | 0 | 11 | 0 项（命名差异，用 `-dump` 查） | 11 项 |
| `tool` | 2 | 2 | — | — |
| `config` | 13 | 13 | — | — |

#### `packages/experimental/text-to-speech` — `@deepseek-ai/dsh-text-to-speech`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 26 | 2 项（命名差异，用 `-dump` 查） | 26 项 |
| `export-type` | 1 | 19 | 0 项（命名差异，用 `-dump` 查） | 18 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 1 | — | — |
| `config` | 0 | 2 | — | `defaultProvider`, `voice` |

#### `packages/experimental/text-to-speech-deepseek` — `@deepseek-ai/dsh-text-to-speech-deepseek`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 14 | 4 项（命名差异，用 `-dump` 查） | 14 项 |
| `export-type` | 0 | 7 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `event` | 3 | 0 | — | — |
| `config` | 2 | 2 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`credentials/record-updated → packages/account/deepseek-account/index.go`, `credentials/reference-updated → packages/credentials/credentials/types.go`, `internal/service → packages/experimental/client-ui-forge/index.go`

无法判定（Go）：`packages/experimental/text-to-speech-deepseek/index.go:102（ctx.On 的事件名无法静态解析）`

#### `packages/experimental/timeline` — `@deepseek-ai/dsh-timeline`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 59 | 4 项（命名差异，用 `-dump` 查） | 59 项 |
| `export-type` | 0 | 70 | 0 项（命名差异，用 `-dump` 查） | 70 项 |
| `service` | 1 | 1 | — | — |
| `event` | 11 | 5 | — | — |
| `tool` | 5 | 5 | — | — |
| `config` | 19 | 0 | — | — |
| `command` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/disposed → packages/api/session-controller/assistant_stream.go`, `agent/status → packages/core/agent/runtime_types.go`, `llm/stream → packages/llm/llm/types.go`, `tools/change → packages/core/tools/events.go`, `tools/result → packages/client/ui-trajectory/index.go`

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `allowTodo`, `autoOpenSidebar`, `intervalMs`, `language`, `levelPrompts`, `maxConcurrent`, `maxResponseBytes`, `maxTasks`, `maxTrees`, `progressDecimals`, `reminderIterations`, `reportMaxTokens` …(+7)

无法判定（DSH）：`packages/experimental/timeline/src/delegation.ts:53（`.emit` 的事件名不是字面量）`、`packages/experimental/timeline/src/tools.ts:265（ctx.tools.register 的实参不是对象/字符串字面量）`

无法判定（Go）：`packages/experimental/timeline/config.go:36（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/tool-ralph` — `@deepseek-ai/dsh-tool-ralph`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 18 | 7 项（命名差异，用 `-dump` 查） | 18 项 |
| `export-type` | 1 | 8 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `tool` | 1 | 1 | — | — |
| `config` | 4 | 4 | — | — |

#### `packages/experimental/tool-session-query` — `@deepseek-ai/dsh-tool-session-query`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 8 | 4 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 1 | 7 | 0 项（命名差异，用 `-dump` 查） | 6 项 |
| `tool` | 5 | 5 | — | — |
| `config` | 2 | 2 | — | — |

#### `packages/experimental/tool-terminal` — `@deepseek-ai/dsh-tool-terminal`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 14 | 4 项（命名差异，用 `-dump` 查） | 12 项 |
| `export-type` | 1 | 7 | 0 项（命名差异，用 `-dump` 查） | 6 项 |
| `tool` | 6 | 6 | — | — |
| `config` | 2 | 2 | — | — |

#### `packages/experimental/tool-worktree` — `@deepseek-ai/dsh-experimental-tool-worktree`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 6 | 3 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 0 | 5 | 0 项（命名差异，用 `-dump` 查） | 5 项 |
| `tool` | 2 | 2 | — | — |

#### `packages/experimental/translator` — `@deepseek-ai/dsh-experimental-translator`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 30 | 2 项（命名差异，用 `-dump` 查） | 30 项 |
| `export-type` | 1 | 13 | 0 项（命名差异，用 `-dump` 查） | 12 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 0 | — | — |
| `config` | 0 | 8 | — | `bingEndpoint`, `deepseekMaxOutputTokens`, `deepseekTimeoutMs`, `googleEndpoint`, `maxResponseBytes`, `maxTextChars`, `provider`, `timeoutMs` |

#### `packages/experimental/voice-input-bundle` — `@deepseek-ai/dsh-experimental-voice-input-bundle`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-experimental-voice-input-bundle` | — |
| `export` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/experimental/webhook` — `@deepseek-ai/dsh-webhook`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-webhook` |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 13 | 5 项（命名差异，用 `-dump` 查） | 13 项 |
| `export-type` | 3 | 20 | 3 项（命名差异，用 `-dump` 查） | 20 项 |
| `service` | 1 | 1 | — | — |

无法判定（Go）：`packages/experimental/webhook/index.go:49（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/experimental/webhook-github` — `@deepseek-ai/dsh-webhook-github`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-webhook-github` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 20 | 4 项（命名差异，用 `-dump` 查） | 20 项 |
| `export-type` | 1 | 8 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `config` | 4 | 4 | — | — |

#### `packages/experimental/worktree` — `@deepseek-ai/dsh-experimental-worktree`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 8 | 40 | 8 项（命名差异，用 `-dump` 查） | 40 项 |
| `export-type` | 11 | 25 | 1 项（命名差异，用 `-dump` 查） | 15 项 |
| `service` | 1 | 1 | — | — |
| `event` | 4 | 1 | — | — |
| `config` | 0 | 8 | — | `directory`, `gitCommand`, `graceMs`, `maxOutputBytes`, `namePrefix`, `nodeCommand`, `retainOnArchive`, `timeoutMs` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`working-directory/access → packages/session/working-directory/index.go`, `workspace/session-archived → packages/workspace/workspace/index.go`, `workspace/session-unarchiving → packages/workspace/workspace/index.go`

### packages/extensions

#### `packages/extensions/cordis-host-runner` — `@deepseek-ai/dsh-cordis-host-runner`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 9 | 28 | 9 项（命名差异，用 `-dump` 查） | 28 项 |
| `export-type` | 14 | 20 | 14 项（命名差异，用 `-dump` 查） | 20 项 |
| `service` | 2 | 2 | — | — |
| `event` | 6 | 2 | — | — |
| `remote` | 12 | 3 | — | — |
| `config` | 0 | 2 | — | `clientInspectTimeoutMs`, `vmTimeoutMs` |

无法判定（DSH）：`packages/extensions/cordis-host-runner/src/guard.ts:701（ctx.tools.register 的实参不是对象/字符串字面量）`

#### `packages/extensions/creation-recommendations` — `@deepseek-ai/dsh-creation-recommendations`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 30 | 4 项（命名差异，用 `-dump` 查） | 30 项 |
| `export-type` | 0 | 10 | 0 项（命名差异，用 `-dump` 查） | 10 项 |
| `event` | 2 | 0 | — | — |
| `skill` | 1 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/disposed → packages/api/session-controller/assistant_stream.go`

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`skill`: `personalized-pages`

无法判定（Go）：`packages/extensions/creation-recommendations/skill.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/extensions/plugin-recommendations` — `@deepseek-ai/dsh-plugin-recommendations`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 28 | 4 项（命名差异，用 `-dump` 查） | 28 项 |
| `export-type` | 0 | 8 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 1 | — | — |
| `remote` | 1 | 1 | — | — |
| `skill` | 1 | 0 | — | — |

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`skill`: `official-plugins`

无法判定（Go）：`packages/extensions/plugin-recommendations/skill.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/extensions/tool-cordis` — `@deepseek-ai/dsh-tool-cordis`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 3 | 3 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `tool` | 1 | 1 | — | — |

### packages/feedback

#### `packages/feedback/command-feedback` — `@deepseek-ai/dsh-command-feedback`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 7 | 5 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 0 | 8 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 1 | — | `feedback/record` |
| `remote` | 1 | 1 | — | — |
| `command` | 1 | 1 | — | — |

#### `packages/feedback/message-feedback` — `@deepseek-ai/dsh-message-feedback`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 15 | 2 项（命名差异，用 `-dump` 查） | 15 项 |
| `export-type` | 1 | 18 | 0 项（命名差异，用 `-dump` 查） | 17 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 3 | — | `feedback/committed`, `feedback/message-delete`, `feedback/message-put` |
| `remote` | 3 | 3 | — | — |
| `config` | 0 | 1 | — | `maxNoteBytes` |

### packages/fs

#### `packages/fs/fs` — `@deepseek-ai/dsh-fs`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-fs` | — |
| `export` | 7 | 18 | 6 项（命名差异，用 `-dump` 查） | 17 项 |
| `export-type` | 14 | 27 | 0 项（命名差异，用 `-dump` 查） | 13 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 4 | — | `fs/delete-intent`, `fs/edit-intent`, `fs/observed`, `fs/write-intent` |

#### `packages/fs/fs-local` — `@deepseek-ai/dsh-fs-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 26 | 2 项（命名差异，用 `-dump` 查） | 26 项 |
| `export-type` | 1 | 12 | 0 项（命名差异，用 `-dump` 查） | 11 项 |
| `service` | 0 | 1 | — | `fs` |
| `config` | 0 | 2 | — | `cwd`, `diffBasisMaxBytes` |

#### `packages/fs/fs-observation-policy` — `@deepseek-ai/dsh-fs-observation-policy`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 3 | 2 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `event` | 4 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`fs/delete-intent → packages/fs/fs/index.go`, `fs/edit-intent → packages/fs/fs/index.go`, `fs/observed → packages/api/workspace-files/seams.go`, `fs/write-intent → packages/fs/fs/index.go`

#### `packages/fs/fs-patch` — `@deepseek-ai/dsh-fs-patch`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-fs-patch` | — |
| `export` | 3 | 8 | 3 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 4 | 5 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/fs/fs-sandbox` — `@deepseek-ai/dsh-fs-sandbox`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 5 | 2 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `service` | 0 | 1 | — | `fs` |

无法判定（Go）：`packages/fs/fs-sandbox/index.go:45（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/fs/tool-fs` — `@deepseek-ai/dsh-tool-fs`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 42 | 4 项（命名差异，用 `-dump` 查） | 42 项 |
| `export-type` | 1 | 38 | 0 项（命名差异，用 `-dump` 查） | 37 项 |
| `event` | 4 | 0 | — | — |
| `tool` | 5 | 5 | — | — |
| `config` | 9 | 9 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`fs/delete-intent → packages/fs/fs/index.go`, `fs/edit-intent → packages/fs/fs/index.go`, `fs/observed → packages/api/workspace-files/seams.go`, `fs/write-intent → packages/fs/fs/index.go`

#### `packages/fs/tool-fs-search` — `@deepseek-ai/dsh-tool-fs-search`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 34 | 42 | 25 项（命名差异，用 `-dump` 查） | 33 项 |
| `export-type` | 9 | 20 | 0 项（命名差异，用 `-dump` 查） | 11 项 |
| `event` | 1 | 0 | — | — |
| `tool` | 2 | 2 | — | — |
| `config` | 9 | 9 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`tools/post-execute → packages/core/tools/events.go`

无法判定（DSH）：`packages/fs/tool-fs-search/src/glob.ts:367（ctx.tools.register 的实参不是对象/字符串字面量）`、`packages/fs/tool-fs-search/src/grep.ts:340（ctx.tools.register 的实参不是对象/字符串字面量）`

#### `packages/fs/tool-str-replace-editor` — `@deepseek-ai/dsh-tool-str-replace-editor`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-tool-str-replace-editor` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 4 | 4 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `event` | 3 | 0 | — | — |
| `tool` | 1 | 1 | — | — |
| `config` | 2 | 2 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`fs/edit-intent → packages/fs/fs/index.go`, `fs/observed → packages/api/workspace-files/seams.go`, `fs/write-intent → packages/fs/fs/index.go`

### packages/goal

#### `packages/goal/command-goal` — `@deepseek-ai/dsh-command-goal`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 2 | 3 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `command` | 1 | 1 | — | — |

#### `packages/goal/goal` — `@deepseek-ai/dsh-goal`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 11 | 45 | 10 项（命名差异，用 `-dump` 查） | 44 项 |
| `export-type` | 2 | 26 | 2 项（命名差异，用 `-dump` 查） | 26 项 |
| `service` | 1 | 1 | — | — |
| `event` | 4 | 3 | — | `goal/change` |
| `remote` | 7 | 7 | — | — |
| `config` | 0 | 1 | — | `defaultMaxGoalRounds` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`

#### `packages/goal/goal-round-driver` — `@deepseek-ai/dsh-goal-round-driver`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 4 | 4 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `event` | 10 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/disposed → packages/api/session-controller/assistant_stream.go`, `agent/error → packages/core/agent/runtime_types.go`, `agent/inbox/claimed → packages/core/agent/runtime_types.go`, `agent/inbox/discarded → packages/core/agent/runtime_types.go`, `agent/inbox/inserted → packages/core/agent/runtime_types.go`, `agent/pre-step → packages/core/agent/runtime_types.go`, `agent/status → packages/core/agent/runtime_types.go` …(+2)

#### `packages/goal/tool-goal` — `@deepseek-ai/dsh-tool-goal`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 8 | 4 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 5 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `tool` | 3 | 3 | — | — |
| `config` | 1 | 1 | — | — |

### packages/guard

#### `packages/guard/repeat-tool-reminder` — `@deepseek-ai/dsh-repeat-tool-reminder`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 5 | 3 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `event` | 2 | 0 | — | — |
| `config` | 5 | 5 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`, `tools/post-execute → packages/core/tools/events.go`

#### `packages/guard/timeout-policy` — `@deepseek-ai/dsh-tool-call-timeout-policy`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 4 | 3 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `event` | 1 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`tools/execute → packages/core/tools/events.go`

### packages/host

#### `packages/host/authentication-desktop` — `@deepseek-ai/dsh-host-authentication-desktop`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-host-authentication-desktop` |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 4 | 3 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/host/authentication-token` — `@deepseek-ai/dsh-host-authentication-token`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 12 | 4 项（命名差异，用 `-dump` 查） | 12 项 |
| `export-type` | 1 | 13 | 0 项（命名差异，用 `-dump` 查） | 12 项 |
| `service` | 0 | 3 | — | `connection`, `connection.authentication`, `credentials` |
| `event` | 3 | 0 | — | — |
| `config` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`webserver/entry-url → packages/host/webserver/index.go`, `webserver/request → packages/host/webserver/index.go`, `webserver/upgrade → packages/host/webserver/index.go`

#### `packages/host/directory-picker` — `@deepseek-ai/dsh-host-directory-picker`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-host-directory-picker` | — |
| `export` | 3 | 11 | 3 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 7 | 8 | 4 项（命名差异，用 `-dump` 查） | 5 项 |
| `service` | 1 | 1 | — | — |

#### `packages/host/directory-picker-auto` — `@deepseek-ai/dsh-host-directory-picker-auto`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 9 | 11 | 9 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 3 | 4 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/host/directory-picker-browse` — `@deepseek-ai/dsh-host-directory-picker-browse`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-host-directory-picker-browse` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 6 | 4 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 2 | 4 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 0 | 1 | — | `maxEntries` |

#### `packages/host/directory-picker-native` — `@deepseek-ai/dsh-host-directory-picker-native`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-host-directory-picker-native` |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-host-directory-picker-native/worker` | — |
| `export` | 2 | 10 | 2 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 2 | 11 | 0 项（命名差异，用 `-dump` 查） | 9 项 |

#### `packages/host/frontend-static` — `@deepseek-ai/dsh-host-frontend-static`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-host-frontend-static` |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 5 | 5 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 1 | 1 | — | — |

#### `packages/host/open-in-app` — `@deepseek-ai/dsh-host-open-in-app`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-host-open-in-app/shared` | — |
| `export` | 4 | 46 | 4 项（命名差异，用 `-dump` 查） | 46 项 |
| `export-type` | 1 | 21 | 0 项（命名差异，用 `-dump` 查） | 20 项 |
| `config` | 3 | 3 | — | — |

#### `packages/host/plugin-inventory` — `@deepseek-ai/dsh-host-plugin-inventory`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 10 | 4 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 0 | 10 | 0 项（命名差异，用 `-dump` 查） | 10 项 |
| `service` | 0 | 1 | — | `pluginInventory` |
| `remote` | 1 | 1 | — | — |

#### `packages/host/product-telemetry-otel` — `@deepseek-ai/dsh-host-product-telemetry-otel`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 9 | 1 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 3 | 3 | 3 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |
| `config` | 11 | 11 | — | — |

#### `packages/host/webserver` — `@deepseek-ai/dsh-host-webserver`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 49 | 7 项（命名差异，用 `-dump` 查） | 49 项 |
| `export-type` | 15 | 31 | 3 项（命名差异，用 `-dump` 查） | 19 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 5 | — | `webserver/authorize`, `webserver/entry-url`, `webserver/index-inject`, `webserver/request`, `webserver/upgrade` |
| `config` | 0 | 6 | — | `compression`, `compressionLevel`, `compressionThresholdBytes`, `host`, `port`, `tls` |

无法判定（DSH）：`packages/host/webserver/src/index.ts:654（`.waterfall` 的事件名不是字面量）`、`packages/host/webserver/src/index.ts:731（`.waterfall` 的事件名不是字面量）`、`packages/host/webserver/src/index.ts:787（`.bail` 的事件名不是字面量）`、`packages/host/webserver/src/index.ts:856（`.emit` 的事件名不是字面量）`

### packages/identity

#### `packages/identity/anonymous-user-id` — `@deepseek-ai/dsh-anonymous-user-id`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-anonymous-user-id` | — |
| `export` | 3 | 3 | 3 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 2 | 2 | 2 项（命名差异，用 `-dump` 查） | 2 项 |

### packages/interaction

#### `packages/interaction/action-cards` — `@deepseek-ai/dsh-action-cards`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 19 | 3 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 5 | 14 | 2 项（命名差异，用 `-dump` 查） | 11 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 1 | — | `action-cards/decision` |
| `remote` | 1 | 1 | — | — |
| `config` | 0 | 1 | — | `enabled` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`, `loader/volatile-update → packages/boot/plugin-market/index.go`

#### `packages/interaction/commands` — `@deepseek-ai/dsh-commands`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-commands/builtin` | — |
| `export` | 6 | 23 | 6 项（命名差异，用 `-dump` 查） | 23 项 |
| `export-type` | 4 | 17 | 0 项（命名差异，用 `-dump` 查） | 13 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 3 | — | `command/done`, `command/run`, `commands/change` |
| `remote` | 2 | 2 | — | — |

#### `packages/interaction/permission-presets` — `@deepseek-ai/dsh-permission-presets`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 9 | 2 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 4 | 12 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 2 | — | `permission-presets/catalog-changed`, `permission/preset` |
| `remote` | 2 | 2 | — | — |
| `config` | 0 | 2 | — | `defaultPreset`, `presets` |
| `command` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`

#### `packages/interaction/tool-ask-user` — `@deepseek-ai/dsh-tool-ask-user`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 8 | 4 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `tool` | 1 | 1 | — | — |
| `config` | 2 | 2 | — | — |

#### `packages/interaction/user-approval` — `@deepseek-ai/dsh-user-approval`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 20 | 6 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 4 | 12 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 4 | — | `approval/asked`, `approval/decided`, `approval/policy`, `approval/request` |
| `config` | 0 | 1 | — | `policy` |

无法判定（DSH）：`packages/interaction/user-approval/src/index.ts:308（`.waterfall` 的事件名不是字面量）`

#### `packages/interaction/user-questions` — `@deepseek-ai/dsh-user-questions`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 36 | 4 项（命名差异，用 `-dump` 查） | 35 项 |
| `export-type` | 11 | 21 | 0 项（命名差异，用 `-dump` 查） | 10 项 |
| `service` | 1 | 1 | — | — |
| `event` | 4 | 2 | — | `tool/ptc-dispatch` |
| `remote` | 2 | 2 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/inbox/claimed → packages/core/agent/runtime_types.go`, `agent/inbox/discarded → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`

无法判定（DSH）：`packages/interaction/user-questions/src/index.ts:371（`.waterfall` 的事件名不是字面量）`

无法判定（Go）：`packages/interaction/user-questions/index.go:607（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

### packages/jobs

#### `packages/jobs/jobs` — `@deepseek-ai/dsh-jobs`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 2 | 0 | `@deepseek-ai/dsh-jobs`, `@deepseek-ai/dsh-jobs/view` | — |
| `export` | 6 | 36 | 5 项（命名差异，用 `-dump` 查） | 35 项 |
| `export-type` | 23 | 27 | 1 项（命名差异，用 `-dump` 查） | 5 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 2 | — | `job/registered`, `job/settled` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`workspace/session-activity → packages/workspace/workspace/index.go`, `workspace/session-stop → packages/workspace/workspace/index.go`

#### `packages/jobs/jobs-local` — `@deepseek-ai/dsh-jobs-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 6 | 2 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 10 | 0 项（命名差异，用 `-dump` 查） | 9 项 |
| `config` | 0 | 4 | — | `maxConcurrentJobsPerOwner`, `pumpPollMs`, `retainBytes`, `settledRetainBytes` |

#### `packages/jobs/tool-jobs` — `@deepseek-ai/dsh-tool-jobs`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 12 | 4 项（命名差异，用 `-dump` 查） | 12 项 |
| `export-type` | 2 | 4 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `event` | 4 | 0 | — | — |
| `tool` | 3 | 3 | — | — |
| `config` | 5 | 5 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/inbox/claimed → packages/core/agent/runtime_types.go`, `agent/inbox/inserted → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`, `tools/pre-execute → packages/core/tools/events.go`

### packages/llm

#### `packages/llm/deepseek-llm-api-extensions` — `@deepseek-ai/dsh-deepseek-llm-api-extensions`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 6 | 2 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 0 | 13 | 0 项（命名差异，用 `-dump` 查） | 13 项 |
| `service` | 1 | 1 | — | — |

#### `packages/llm/llm` — `@deepseek-ai/dsh-llm`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 3 | 1 | `@deepseek-ai/dsh-llm/assistant-stream`, `@deepseek-ai/dsh-llm/message` | — |
| `export` | 67 | 142 | 66 项（命名差异，用 `-dump` 查） | 141 项 |
| `export-type` | 31 | 85 | 15 项（命名差异，用 `-dump` 查） | 69 项 |
| `service` | 1 | 3 | — | `attachments`, `fs` |
| `event` | 0 | 3 | — | `llm/adapters-updated`, `llm/models-updated`, `llm/stream` |
| `remote` | 3 | 3 | — | — |

无法判定（DSH）：`packages/llm/llm/src/index.ts:1173（`.waterfall` 的事件名不是字面量）`

#### `packages/llm/llm-deepseek` — `@deepseek-ai/dsh-llm-deepseek`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-llm-deepseek` | — |
| `export` | 54 | 74 | 53 项（命名差异，用 `-dump` 查） | 73 项 |
| `export-type` | 30 | 60 | 3 项（命名差异，用 `-dump` 查） | 33 项 |
| `event` | 2 | 2 | — | — |

无法判定（DSH）：`packages/llm/llm-deepseek/src/config.ts:122（Config 不是内联 schema 对象（可能引用别处的字段表））`

无法判定（Go）：`packages/llm/llm-deepseek/config.go:84（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/llm/llm-deepseek-account` — `@deepseek-ai/dsh-llm-deepseek-account`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 9 | 3 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 0 | 5 | 0 项（命名差异，用 `-dump` 查） | 5 项 |
| `service` | 0 | 2 | — | `agents`, `deepseekAccount` |
| `event` | 3 | 2 | — | — |
| `config` | 1 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/error → packages/core/agent/runtime_types.go`

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `modelOverrides`

无法判定（DSH）：`packages/llm/llm-deepseek-account/src/config.ts:28（Config 的 schema 对象含展开（…变量），展开进来的字段无法静态列出）`

无法判定（Go）：`packages/llm/llm-deepseek-account/config.go:39（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/llm/llm-deepseek-api-key` — `@deepseek-ai/dsh-llm-deepseek-api-key`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 7 | 3 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 2 | 3 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `event` | 1 | 1 | — | — |
| `config` | 1 | 0 | — | — |

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `apiKeyEnv`

无法判定（DSH）：`packages/llm/llm-deepseek-api-key/src/config.ts:22（Config 的 schema 对象含展开（…变量），展开进来的字段无法静态列出）`

无法判定（Go）：`packages/llm/llm-deepseek-api-key/config.go:26（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/llm/llm-pi-ai` — `@deepseek-ai/dsh-llm-pi-ai`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-llm-pi-ai/provider` | — |
| `export` | 6 | 12 | 5 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 14 | 9 | 11 项（命名差异，用 `-dump` 查） | 6 项 |
| `service` | 1 | 1 | — | — |
| `event` | 4 | 3 | — | — |
| `tool` | 0 | 1 | — | `DeferredToolPlaceholder` |
| `config` | 1 | 0 | — | — |

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `providers`

无法判定（Go）：`packages/llm/llm-pi-ai/config.go:139（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/llm/llm-retry` — `@deepseek-ai/dsh-llm-retry`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 8 | 6 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 4 | 7 | 1 项（命名差异，用 `-dump` 查） | 4 项 |
| `event` | 1 | 2 | — | `llm/retry`, `llm/retry-started` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/request-error → packages/core/agent/runtime_types.go`

无法判定（Go）：`packages/llm/llm-retry/index.go:40（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/llm/plugin-package-inventory-deepseek` — `@deepseek-ai/dsh-plugin-package-inventory-deepseek`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 6 | 4 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 1 | 4 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `config` | 1 | 1 | — | — |

#### `packages/llm/token-meter` — `@deepseek-ai/dsh-token-meter`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-token-meter/estimate` | — |
| `export` | 2 | 33 | 2 项（命名差异，用 `-dump` 查） | 33 项 |
| `export-type` | 0 | 31 | 0 项（命名差异，用 `-dump` 查） | 31 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/event → packages/api/session-controller/history_listener.go`

无法判定（Go）：`packages/llm/token-meter/index.go:344（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

### packages/lsp

#### `packages/lsp/lsp` — `@deepseek-ai/dsh-lsp`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-lsp` |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 13 | 5 项（命名差异，用 `-dump` 查） | 13 项 |
| `export-type` | 10 | 13 | 1 项（命名差异，用 `-dump` 查） | 4 项 |
| `service` | 1 | 1 | — | — |

无法判定（DSH）：`packages/lsp/lsp/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`、`packages/lsp/lsp/src/types.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

#### `packages/lsp/lsp-stdio` — `@deepseek-ai/dsh-lsp-stdio`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-lsp-stdio` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 19 | 4 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 2 | 17 | 0 项（命名差异，用 `-dump` 查） | 15 项 |
| `event` | 1 | 0 | — | — |
| `config` | 1 | 1 | — | — |

无法判定（DSH）：`packages/lsp/lsp-stdio/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/lsp/lsp-stdio/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/lsp/tool-lsp` — `@deepseek-ai/dsh-tool-lsp`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-tool-lsp` |
| `subpath` | 1 | 1 | — | — |
| `export` | 14 | 15 | 9 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 1 | 4 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `tool` | 1 | 1 | — | — |
| `config` | 3 | 3 | — | — |

### packages/mcp

#### `packages/mcp/mcp-account` — `@deepseek-ai/dsh-mcp-account`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 20 | 1 项（命名差异，用 `-dump` 查） | 20 项 |
| `export-type` | 0 | 13 | 0 项（命名差异，用 `-dump` 查） | 13 项 |
| `service` | 1 | 2 | — | `mcpManager` |
| `event` | 1 | 1 | — | — |

#### `packages/mcp/mcp-client` — `@deepseek-ai/dsh-mcp-client`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 9 | 138 | 9 项（命名差异，用 `-dump` 查） | 138 项 |
| `export-type` | 16 | 66 | 6 项（命名差异，用 `-dump` 查） | 56 项 |
| `service` | 1 | 1 | — | — |
| `event` | 5 | 10 | — | `notifications/initialized`, `prompts/get`, `prompts/list`, `resources/list`, `resources/read`, `resources/templates/list`, `tools/call`, `tools/list` |
| `config` | 1 | 18 | — | `args`, `catalogDescriptionMaxLength`, `closeTimeoutMs`, `command`, `cwd`, `env`, `expandTemplates`, `failOnStartupError`, `headers`, `maxInstructionBytes`, `oauth`, `reconnect`, `serverName`, `startupTimeoutMs`, `toolCallTimeoutMs`, `toolLoading`, `transport`, `url` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/disposed → packages/api/session-controller/assistant_stream.go`, `webserver/request → packages/host/webserver/index.go`

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `stopping`

无法判定（DSH）：`packages/mcp/mcp-client/src/status.ts:71（ctx.tools.register 的实参不是对象/字符串字面量）`、`packages/mcp/mcp-client/src/tool-loading.ts:56（defineTool 的 name 不是字面量）`

无法判定（Go）：`packages/mcp/mcp-client/config.go:119（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`、`packages/mcp/mcp-client/tool_loading.go:87（工具定义的名字不是字面量（由循环/变量构造））`、`packages/mcp/mcp-client/tools.go:382（工具定义的名字不是字面量（由循环/变量构造））`

#### `packages/mcp/mcp-manager` — `@deepseek-ai/dsh-mcp-manager`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 2 | — | `@deepseek-ai/dsh-mcp-manager/server` |
| `subpath` | 2 | 2 | — | — |
| `export` | 1 | 17 | 1 项（命名差异，用 `-dump` 查） | 17 项 |
| `export-type` | 5 | 12 | 2 项（命名差异，用 `-dump` 查） | 9 项 |
| `service` | 1 | 1 | — | — |
| `event` | 3 | 2 | — | `mcp-manager/status` |
| `remote` | 3 | 3 | — | — |
| `config` | 0 | 1 | — | `servers` |

无法判定（DSH）：`packages/mcp/mcp-manager/src/server-row.ts:53（Config 不是内联 schema 对象（可能引用别处的字段表））`

#### `packages/mcp/mcp-resources` — `@deepseek-ai/dsh-mcp-resources`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 9 | 2 项（命名差异，用 `-dump` 查） | 9 项 |
| `export-type` | 2 | 6 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `service` | 1 | 1 | — | — |
| `tool` | 3 | 1 | — | — |

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`tool`: `list_mcp_resource_templates`, `list_mcp_resources`

无法判定（Go）：`packages/mcp/mcp-resources/tools.go:123（工具定义的名字不是字面量（由循环/变量构造））`、`packages/mcp/mcp-resources/tools.go:97（工具定义的名字不是字面量（由循环/变量构造））`

### packages/plan

#### `packages/plan/plan-mode` — `@deepseek-ai/dsh-plan-mode`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 8 | 22 | 8 项（命名差异，用 `-dump` 查） | 22 项 |
| `export-type` | 1 | 9 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 3 | 2 | — | `agent-preset/selected`, `plan/mode` |
| `tool` | 0 | 1 | — | `exit_plan_mode` |
| `command` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/pre-step → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`

无法判定（DSH）：`packages/plan/plan-mode/src/index.ts:312（defineTool 的 name 不是字面量）`

### packages/preset

#### `packages/preset/agent-preset` — `@deepseek-ai/dsh-agent-preset`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 7 | 1 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 0 | 5 | — | `description`, `id`, `name`, `order`, `plugins` |

#### `packages/preset/agent-preset-registry` — `@deepseek-ai/dsh-agent-preset-registry`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-agent-preset-registry/display` | — |
| `export` | 9 | 40 | 9 项（命名差异，用 `-dump` 查） | 40 项 |
| `export-type` | 3 | 22 | 0 项（命名差异，用 `-dump` 查） | 19 项 |
| `service` | 1 | 1 | — | — |
| `event` | 3 | 2 | — | — |
| `remote` | 3 | 3 | — | — |
| `config` | 0 | 2 | — | `default`, `selectedDefault` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/event → packages/api/session-controller/history_listener.go`

#### `packages/preset/persona` — `@deepseek-ai/dsh-persona`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 7 | 6 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 4 | 4 | — | — |

### packages/ptc-runtime

#### `packages/ptc-runtime/ptc-runtime` — `@deepseek-ai/dsh-ptc-runtime`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-ptc-runtime` | — |
| `export` | 9 | 19 | 5 项（命名差异，用 `-dump` 查） | 15 项 |
| `export-type` | 12 | 20 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |

#### `packages/ptc-runtime/ptc-runtime-node` — `@deepseek-ai/dsh-ptc-runtime-node`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 3 | 1 | `@deepseek-ai/dsh-ptc-runtime-node/configuration`, `@deepseek-ai/dsh-ptc-runtime-node/process` | — |
| `export` | 2 | 41 | 2 项（命名差异，用 `-dump` 查） | 41 项 |
| `export-type` | 2 | 19 | 0 项（命名差异，用 `-dump` 查） | 17 项 |
| `service` | 0 | 1 | — | `ptcRuntime` |
| `event` | 1 | 1 | — | — |
| `config` | 0 | 12 | — | `executionMode`, `graceMs`, `launch`, `maxMessageBytes`, `maxOldGenerationSizeMb`, `maxOutputBytes`, `maxPendingCalls`, `maxTimeoutMs`, `replScoped`, `scriptPersistence`, `stopGraceMs`, `timeoutMs` |

### packages/sandbox

#### `packages/sandbox/sandbox` — `@deepseek-ai/dsh-sandbox`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-sandbox` | — |
| `export` | 22 | 32 | 17 项（命名差异，用 `-dump` 查） | 27 项 |
| `export-type` | 13 | 22 | 0 项（命名差异，用 `-dump` 查） | 9 项 |
| `service` | 1 | 1 | — | — |

#### `packages/sandbox/sandbox-local` — `@deepseek-ai/dsh-sandbox-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 20 | 2 项（命名差异，用 `-dump` 查） | 20 项 |
| `export-type` | 2 | 7 | 0 项（命名差异，用 `-dump` 查） | 5 项 |
| `service` | 0 | 1 | — | `sandbox` |
| `config` | 0 | 3 | — | `probeTimeoutMs`, `runnerCommand`, `runnerFailureSignatures` |

#### `packages/sandbox/sandbox-policy` — `@deepseek-ai/dsh-sandbox-policy`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 11 | 3 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 2 | 5 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 1 | — | `sandbox/mode` |
| `config` | 0 | 3 | — | `additionalWritableRoots`, `mode`, `workspaceRoot` |

#### `packages/sandbox/sandbox-windows-acl` — `@deepseek-ai/dsh-sandbox-windows-acl`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 2 | 0 | `@deepseek-ai/dsh-sandbox-windows-acl`, `@deepseek-ai/dsh-sandbox-windows-acl/runner` | — |
| `export` | 8 | 77 | 7 项（命名差异，用 `-dump` 查） | 76 项 |
| `export-type` | 4 | 8 | 0 项（命名差异，用 `-dump` 查） | 4 项 |

无法判定（DSH）：`packages/sandbox/sandbox-windows-acl/src/acl-skill.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/sandbox/sandbox-windows-acl/acl_skill.go（注册了 skill provider，但技能名由运行时决定）`

### packages/schedule

#### `packages/schedule/schedule` — `@deepseek-ai/dsh-schedule`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 34 | 109 | 34 项（命名差异，用 `-dump` 查） | 109 项 |
| `export-type` | 3 | 61 | 0 项（命名差异，用 `-dump` 查） | 58 项 |
| `service` | 1 | 1 | — | — |
| `event` | 4 | 2 | — | — |
| `remote` | 9 | 9 | — | — |
| `config` | 0 | 3 | — | `deliveryHistoryDays`, `deliveryHistoryRecords`, `newSessionIntervalSeconds` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`workspace/session-activity → packages/workspace/workspace/index.go`, `workspace/session-stop → packages/workspace/workspace/index.go`

#### `packages/schedule/tool-schedule` — `@deepseek-ai/dsh-tool-schedule`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 13 | 3 项（命名差异，用 `-dump` 查） | 13 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `tool` | 4 | 4 | — | — |

### packages/sdk

#### `packages/sdk/client` — `@deepseek-ai/dsh-sdk-client`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-sdk-client` | — |
| `export` | 8 | 11 | 8 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 13 | 15 | 9 项（命名差异，用 `-dump` 查） | 11 项 |

#### `packages/sdk/protocol` — `@deepseek-ai/dsh-sdk-protocol`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-sdk-protocol` | — |
| `export` | 2 | 48 | 2 项（命名差异，用 `-dump` 查） | 48 项 |
| `export-type` | 30 | 34 | 6 项（命名差异，用 `-dump` 查） | 10 项 |

#### `packages/sdk/server` — `@deepseek-ai/dsh-sdk-jsonrpc-server`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 19 | 5 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 4 | 10 | 2 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 11 | 1 | — | — |
| `config` | 2 | 2 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/disposed → packages/api/session-controller/assistant_stream.go`, `agent/error → packages/core/agent/runtime_types.go`, `agent/status → packages/core/agent/runtime_types.go`, `approval/request → packages/interaction/user-approval/types.go`, `goal/activation-changed → packages/goal/goal/types.go`, `schedule/resolve-agent → packages/schedule/schedule/types.go`, `session/created → packages/api/session-controller/history_listener.go`, `session/event → packages/api/session-controller/history_listener.go` …(+1)

### packages/session

#### `packages/session/message-quotes` — `@deepseek-ai/dsh-message-quotes`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/session/session-checkpoint-policy` — `@deepseek-ai/dsh-session-checkpoint-policy`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 3 | 3 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `event` | 3 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`, `llm/stream → packages/llm/llm/types.go`, `tools/execute → packages/core/tools/events.go`

#### `packages/session/session-format` — `@deepseek-ai/dsh-session-format`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-format` | — |
| `export` | 15 | 63 | 15 项（命名差异，用 `-dump` 查） | 63 项 |
| `export-type` | 23 | 28 | 23 项（命名差异，用 `-dump` 查） | 28 项 |

#### `packages/session/session-format-catalog` — `@deepseek-ai/dsh-session-format-catalog`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 2 | 0 | `@deepseek-ai/dsh-session-format-catalog`, `@deepseek-ai/dsh-session-format-catalog/message-projections` | — |
| `export` | 4 | 10 | 4 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |

#### `packages/session/session-format-v0-to-v1` — `@deepseek-ai/dsh-session-format-v0-to-v1`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-format-v0-to-v1` | — |
| `export` | 15 | 24 | 15 项（命名差异，用 `-dump` 查） | 24 项 |
| `export-type` | 2 | 4 | 0 项（命名差异，用 `-dump` 查） | 2 项 |

#### `packages/session/session-format-v1-to-v2` — `@deepseek-ai/dsh-session-format-v1-to-v2`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-format-v1-to-v2` | — |
| `export` | 8 | 12 | 8 项（命名差异，用 `-dump` 查） | 12 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/session/session-format-v2-to-v3` — `@deepseek-ai/dsh-session-format-v2-to-v3`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-format-v2-to-v3` | — |
| `export` | 7 | 8 | 7 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/session/session-format-v3-to-v4` — `@deepseek-ai/dsh-session-format-v3-to-v4`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-format-v3-to-v4` | — |
| `export` | 10 | 33 | 10 项（命名差异，用 `-dump` 查） | 33 项 |
| `export-type` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |

#### `packages/session/session-log-deepseek` — `@deepseek-ai/dsh-session-log-deepseek`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 8 | 11 | 7 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 1 | 9 | 1 项（命名差异，用 `-dump` 查） | 9 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 1 | — | `session-log-deepseek/delivery-accepted` |
| `config` | 2 | 2 | — | — |

#### `packages/session/session-persistence` — `@deepseek-ai/dsh-session-persistence`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-persistence` | — |
| `export` | 18 | 16 | 18 项（命名差异，用 `-dump` 查） | 16 项 |
| `export-type` | 15 | 20 | 7 项（命名差异，用 `-dump` 查） | 12 项 |
| `service` | 1 | 1 | — | — |

#### `packages/session/session-persistence-jsonl` — `@deepseek-ai/dsh-session-persistence-jsonl`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 38 | 5 项（命名差异，用 `-dump` 查） | 37 项 |
| `export-type` | 2 | 23 | 0 项（命名差异，用 `-dump` 查） | 21 项 |
| `service` | 0 | 1 | — | `sessionPersistence` |
| `event` | 3 | 0 | — | — |
| `config` | 3 | 3 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`, `session/flush → packages/core/session/plugin.go`

#### `packages/session/session-persistence-sqlite` — `@deepseek-ai/dsh-session-persistence-sqlite`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-session-persistence-sqlite` |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 22 | 3 项（命名差异，用 `-dump` 查） | 22 项 |
| `export-type` | 1 | 24 | 0 项（命名差异，用 `-dump` 查） | 23 项 |
| `service` | 0 | 1 | — | `sessionPersistence` |
| `event` | 3 | 0 | — | — |
| `config` | 5 | 5 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`, `session/flush → packages/core/session/plugin.go`

#### `packages/session/session-projection` — `@deepseek-ai/dsh-session-projection`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 8 | 2 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 14 | 15 | 6 项（命名差异，用 `-dump` 查） | 7 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/created → packages/api/session-controller/history_listener.go`, `session/event → packages/api/session-controller/history_listener.go`

#### `packages/session/session-projection-cache` — `@deepseek-ai/dsh-session-projection-cache`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 5 | 7 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 3 | 5 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `service` | 1 | 1 | — | — |
| `event` | 3 | 0 | — | — |
| `config` | 2 | 2 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/created → packages/api/session-controller/history_listener.go`, `session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`

#### `packages/session/session-stats` — `@deepseek-ai/dsh-session-stats`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 3 | 3 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 4 | 0 项（命名差异，用 `-dump` 查） | 4 项 |

#### `packages/session/session-telemetry` — `@deepseek-ai/dsh-session-telemetry`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-telemetry` | — |
| `export` | 4 | 17 | 4 项（命名差异，用 `-dump` 查） | 17 项 |
| `export-type` | 4 | 12 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 6 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/error → packages/core/agent/runtime_types.go`, `session/created → packages/api/session-controller/history_listener.go`, `session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`, `session/flush → packages/core/session/plugin.go`

#### `packages/session/session-telemetry-otel` — `@deepseek-ai/dsh-session-telemetry-otel`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 18 | 6 项（命名差异，用 `-dump` 查） | 17 项 |
| `export-type` | 1 | 8 | 1 项（命名差异，用 `-dump` 查） | 8 项 |
| `event` | 3 | 1 | — | — |
| `config` | 9 | 9 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`

#### `packages/session/session-title` — `@deepseek-ai/dsh-session-title`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 10 | 17 | 10 项（命名差异，用 `-dump` 查） | 17 项 |
| `export-type` | 12 | 17 | 0 项（命名差异，用 `-dump` 查） | 5 项 |
| `service` | 1 | 1 | — | — |
| `event` | 3 | 1 | — | `session/title` |
| `config` | 0 | 3 | — | `fallbackMaxBytes`, `fallbackMaxWords`, `maxTitleBytes` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`llm/stream → packages/llm/llm/types.go`, `session/disposed → packages/client/ui-trajectory/index.go`, `session/event → packages/api/session-controller/history_listener.go`

#### `packages/session/session-title-first-prompt-llm` — `@deepseek-ai/dsh-session-title-first-prompt-llm`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 8 | 4 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 7 | 0 | — | — |

无法判定（Go 侧该面有无法静态解析的注册，这些「仅 DSH」不算缺口）：`config`: `maxInputBytes`, `maxOutputTokens`, `model`, `provider`, `targetCjkCharacters`, `targetWords`, `timeoutMs`

无法判定（Go）：`packages/session/session-title-first-prompt-llm/index.go:26（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/session/session-title-llm` — `@deepseek-ai/dsh-session-title-llm`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-title-llm` | — |
| `export` | 5 | 10 | 3 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 6 | 5 | 2 项（命名差异，用 `-dump` 查） | 1 项 |
| `event` | 0 | 1 | — | `session/title-llm-request` |

#### `packages/session/session-turn-outline` — `@deepseek-ai/dsh-session-turn-outline`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 5 | 3 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |

#### `packages/session/tool-session-control` — `@deepseek-ai/dsh-tool-session-control`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 8 | 4 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 7 | 0 项（命名差异，用 `-dump` 查） | 6 项 |
| `tool` | 1 | 1 | — | — |

#### `packages/session/working-directory` — `@deepseek-ai/dsh-working-directory`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 19 | 4 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 1 | 7 | 0 项（命名差异，用 `-dump` 查） | 6 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 3 | — | `working-directory/change`, `workspace-root/change` |
| `config` | 0 | 1 | — | `defaultDirectory` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`system-prompt/assemble → packages/core/system-prompt/index.go`

### packages/session-query

#### `packages/session-query/session-log-export` — `@deepseek-ai/dsh-session-log-export`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 15 | 20 | 15 项（命名差异，用 `-dump` 查） | 20 项 |
| `export-type` | 5 | 7 | 1 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 1 | — | `sessionQuery` |
| `config` | 1 | 1 | — | — |
| `command` | 1 | 1 | — | — |

#### `packages/session-query/session-query` — `@deepseek-ai/dsh-session-query`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-query` | — |
| `export` | 17 | 59 | 17 项（命名差异，用 `-dump` 查） | 59 项 |
| `export-type` | 5 | 41 | 0 项（命名差异，用 `-dump` 查） | 36 项 |
| `service` | 1 | 1 | — | — |
| `config` | 0 | 3 | — | `persistedReadConcurrency`, `preparedSessionCacheSize`, `readWindowMax` |

#### `packages/session-query/session-query-sqlite` — `@deepseek-ai/dsh-session-query-sqlite`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 11 | 28 | 11 项（命名差异，用 `-dump` 查） | 28 项 |
| `export-type` | 2 | 10 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 0 | 1 | — | `sessionQuery` |
| `config` | 0 | 9 | — | `defaultLimit`, `journalMode`, `maxLimit`, `openAt`, `path`, `persistedReadConcurrency`, `preparedSessionCacheSize`, `readWindowMax`, `snippetChars` |

无法判定（DSH）：`packages/session-query/session-query-sqlite/src/index.ts:74（DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided boot-context value (string \| undefined) — packages/session-query/session-query-sqlite/README.md owns this launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面）`

#### `packages/session-query/tool-session-list` — `@deepseek-ai/dsh-tool-session-list`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-tool-session-list` |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 11 | 3 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 0 | 5 | 0 项（命名差异，用 `-dump` 查） | 5 项 |
| `tool` | 2 | 2 | — | — |

### packages/settings

#### `packages/settings/settings` — `@deepseek-ai/dsh-settings`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 15 | 4 项（命名差异，用 `-dump` 查） | 15 项 |
| `export-type` | 6 | 14 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 2 | — | — |

### packages/shared-texture

#### `packages/shared-texture/shared-texture` — `@deepseek-ai/dsh-shared-texture`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 7 | 2 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 4 | 7 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 2 | 2 | — | — |

### packages/shell

#### `packages/shell/bash-local` — `@deepseek-ai/dsh-bash-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-bash-local` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 11 | 3 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 1 | 7 | 0 项（命名差异，用 `-dump` 查） | 6 项 |
| `service` | 0 | 1 | — | `shell` |
| `config` | 0 | 6 | — | `cwd`, `graceMs`, `maxOutputBytes`, `maxSpillBytes`, `maxTimeoutMs`, `timeoutMs` |

#### `packages/shell/bash-sandbox` — `@deepseek-ai/dsh-bash-sandbox`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 8 | 2 项（命名差异，用 `-dump` 查） | 8 项 |
| `export-type` | 1 | 4 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 1 | — | `shell` |

无法判定（Go）：`packages/shell/bash-sandbox/index.go:37（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/shell/pwsh-local` — `@deepseek-ai/dsh-pwsh-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-pwsh-local` |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 8 | 5 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `service` | 0 | 1 | — | `shell` |
| `config` | 0 | 7 | — | `cwd`, `graceMs`, `maxOutputBytes`, `maxSpillBytes`, `maxTimeoutMs`, `pwshPath`, `timeoutMs` |

#### `packages/shell/pwsh-sandbox` — `@deepseek-ai/dsh-pwsh-sandbox`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 7 | 2 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `service` | 0 | 1 | — | `shell` |

无法判定（Go）：`packages/shell/pwsh-sandbox/index.go:31（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

#### `packages/shell/shell` — `@deepseek-ai/dsh-shell`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-shell` | — |
| `export` | 4 | 10 | 3 项（命名差异，用 `-dump` 查） | 9 项 |
| `export-type` | 13 | 14 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `service` | 1 | 1 | — | — |

#### `packages/shell/shell-env` — `@deepseek-ai/dsh-shell-env`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 11 | 7 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 4 | 8 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `service` | 1 | 1 | — | — |
| `config` | 1 | 1 | — | — |

#### `packages/shell/tool-bash` — `@deepseek-ai/dsh-tool-bash`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 18 | 4 项（命名差异，用 `-dump` 查） | 18 项 |
| `export-type` | 1 | 11 | 0 项（命名差异，用 `-dump` 查） | 10 项 |
| `tool` | 1 | 1 | — | — |
| `config` | 2 | 2 | — | — |

无法判定（DSH）：`packages/shell/tool-bash/src/index.ts:589（ctx.tools.register 的实参不是对象/字符串字面量）`、`packages/shell/tool-bash/src/index.ts:592（ctx.tools.register 的实参不是对象/字符串字面量）`、`packages/shell/tool-bash/src/index.ts:596（ctx.tools.register 的实参不是对象/字符串字面量）`、`packages/shell/tool-bash/src/index.ts:599（ctx.tools.register 的实参不是对象/字符串字面量）`

#### `packages/shell/tool-bash-persistent` — `@deepseek-ai/dsh-tool-bash-persistent`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 5 | 4 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `tool` | 1 | 1 | — | — |
| `config` | 4 | 4 | — | — |

#### `packages/shell/tool-pwsh` — `@deepseek-ai/dsh-tool-pwsh`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 19 | 4 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 1 | 10 | 0 项（命名差异，用 `-dump` 查） | 9 项 |
| `tool` | 1 | 1 | — | — |
| `config` | 2 | 2 | — | — |

无法判定（DSH）：`packages/shell/tool-pwsh/src/index.ts:647（ctx.tools.register 的实参不是对象/字符串字面量）`、`packages/shell/tool-pwsh/src/index.ts:650（ctx.tools.register 的实参不是对象/字符串字面量）`、`packages/shell/tool-pwsh/src/index.ts:654（ctx.tools.register 的实参不是对象/字符串字面量）`、`packages/shell/tool-pwsh/src/index.ts:657（ctx.tools.register 的实参不是对象/字符串字面量）`

#### `packages/shell/tool-pwsh-persistent` — `@deepseek-ai/dsh-tool-pwsh-persistent`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 5 | 4 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `tool` | 1 | 1 | — | — |
| `config` | 4 | 4 | — | — |

### packages/skill

#### `packages/skill/skill` — `@deepseek-ai/dsh-skill`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 10 | 19 | 9 项（命名差异，用 `-dump` 查） | 18 项 |
| `export-type` | 15 | 19 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 1 | — | `skills/change` |
| `config` | 0 | 1 | — | `collectCacheMaxEntries` |

无法判定（DSH）：`packages/skill/skill/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

#### `packages/skill/skill-filesystem` — `@deepseek-ai/dsh-skill-filesystem`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 6 | 5 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 1 | 5 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `event` | 1 | 0 | — | — |
| `config` | 12 | 12 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`fs/observed → packages/api/workspace-files/seams.go`

无法判定（DSH）：`packages/skill/skill-filesystem/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/skill/skill-filesystem/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/skill/skill-office` — `@deepseek-ai/dsh-skill-office`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 6 | 5 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 3 | 3 | 1 项（命名差异，用 `-dump` 查） | 1 项 |
| `config` | 2 | 2 | — | — |

无法判定（DSH）：`packages/skill/skill-office/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/skill/skill-office/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/skill/tool-skill` — `@deepseek-ai/dsh-tool-skill`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 7 | 4 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 2 | 4 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `event` | 1 | 0 | — | — |
| `tool` | 1 | 1 | — | — |
| `config` | 2 | 2 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`

无法判定（DSH）：`packages/skill/tool-skill/src/index.ts:174（ctx.tools.register 的实参不是对象/字符串字面量）`

#### `packages/skill/tool-workspace-dependencies` — `@deepseek-ai/dsh-tool-workspace-dependencies`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 15 | 18 | 15 项（命名差异，用 `-dump` 查） | 18 项 |
| `export-type` | 3 | 9 | 0 项（命名差异，用 `-dump` 查） | 6 项 |
| `event` | 0 | 1 | — | `dependencies/python/bin` |
| `tool` | 1 | 1 | — | — |
| `config` | 2 | 2 | — | — |

### packages/spill

#### `packages/spill/spill` — `@deepseek-ai/dsh-spill`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-spill` | — |
| `export` | 3 | 5 | 3 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 4 | 6 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `service` | 1 | 1 | — | — |

#### `packages/spill/spill-local` — `@deepseek-ai/dsh-spill-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 10 | 12 | 10 项（命名差异，用 `-dump` 查） | 12 项 |
| `export-type` | 6 | 8 | 1 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 1 | — | `spillStore` |
| `config` | 0 | 2 | — | `cleanupPeriodDays`, `root` |

#### `packages/spill/spill-policy` — `@deepseek-ai/dsh-spill-policy`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 2 | 1 | `@deepseek-ai/dsh-spill-policy/notice` | — |
| `export` | 4 | 7 | 4 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 2 | 4 | 1 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 2 | — | `attachments`, `fs` |
| `event` | 2 | 0 | — | — |
| `config` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`tools/post-execute → packages/core/tools/events.go`, `tools/ptc-dispatch-log → packages/core/tool-registry-ptc/runtime_types.go`

### packages/ssh

#### `packages/ssh/fs-ssh` — `@deepseek-ai/dsh-fs-ssh`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-fs-ssh` |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 3 | 2 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 4 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `service` | 0 | 1 | — | `fs` |

#### `packages/ssh/sandbox-ssh` — `@deepseek-ai/dsh-sandbox-ssh`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-sandbox-ssh` |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 3 | 2 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 1 | — | `sandbox` |

#### `packages/ssh/ssh` — `@deepseek-ai/dsh-ssh`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-ssh` |
| `subpath` | 4 | 1 | `@deepseek-ai/dsh-ssh/helper`, `@deepseek-ai/dsh-ssh/protocol`, `@deepseek-ai/dsh-ssh/schemas` | — |
| `export` | 2 | 47 | 2 项（命名差异，用 `-dump` 查） | 47 项 |
| `export-type` | 2 | 32 | 0 项（命名差异，用 `-dump` 查） | 30 项 |
| `service` | 1 | 1 | — | — |
| `config` | 0 | 9 | — | `helper`, `helperHash`, `host`, `launch`, `leaseMs`, `maxFrameBytes`, `maxPending`, `requestTimeoutMs`, `workspace` |

#### `packages/ssh/ssh-helper-runtime` — `@deepseek-ai/dsh-ssh-helper-runtime`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-ssh-helper-runtime` | — |
| `export` | 1 | 4 | 1 项（命名差异，用 `-dump` 查） | 4 项 |

#### `packages/ssh/subprocess-ssh` — `@deepseek-ai/dsh-subprocess-ssh`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-subprocess-ssh` |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 4 | 2 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 4 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `service` | 0 | 1 | — | `subprocess` |

### packages/storage

#### `packages/storage/storage` — `@deepseek-ai/dsh-storage`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 28 | 6 项（命名差异，用 `-dump` 查） | 28 项 |
| `export-type` | 6 | 13 | 1 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |

#### `packages/storage/storage-domain` — `@deepseek-ai/dsh-storage-domain`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 9 | 24 | 9 项（命名差异，用 `-dump` 查） | 24 项 |
| `export-type` | 15 | 17 | 7 项（命名差异，用 `-dump` 查） | 9 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 1 | — | — |
| `config` | 2 | 2 | — | — |

#### `packages/storage/storage-json` — `@deepseek-ai/dsh-storage-json`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 5 | 5 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `service` | 0 | 1 | — | `json` |
| `config` | 1 | 1 | — | — |

无法判定（DSH）：`packages/storage/storage-json/src/index.ts:118（`ctx.provide` 的键不是字面量）`

#### `packages/storage/storage-sqlite` — `@deepseek-ai/dsh-storage-sqlite`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-storage-sqlite` |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 10 | 7 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 1 | 4 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 0 | 1 | — | `sqlite` |
| `config` | 2 | 2 | — | — |

无法判定（DSH）：`packages/storage/storage-sqlite/src/index.ts:181（`ctx.provide` 的键不是字面量）`

### packages/subagent

#### `packages/subagent/subagent` — `@deepseek-ai/dsh-subagent`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 27 | 140 | 23 项（命名差异，用 `-dump` 查） | 136 项 |
| `export-type` | 33 | 58 | 25 项（命名差异，用 `-dump` 查） | 50 项 |
| `service` | 1 | 1 | — | — |
| `event` | 11 | 7 | — | `subagent/catalog`, `subagent/descriptor`, `subagent/end`, `subagent/provider-removed`, `subagent/start` |
| `remote` | 3 | 3 | — | — |
| `tool` | 0 | 1 | — | `structured_output` |
| `config` | 0 | 2 | — | `maxActiveSubagents`, `maxDepth` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/disposed → packages/api/session-controller/assistant_stream.go`, `agent/error → packages/core/agent/runtime_types.go`, `agent/inbox/claimed → packages/core/agent/runtime_types.go`, `agent/inbox/discarded → packages/core/agent/runtime_types.go`, `agent/inbox/inserted → packages/core/agent/runtime_types.go`, `agent/pre-step → packages/core/agent/runtime_types.go`, `tools/result → packages/client/ui-trajectory/index.go`, `workspace/session-activity → packages/workspace/workspace/index.go` …(+1)

无法判定（DSH）：`packages/subagent/subagent/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`、`packages/subagent/subagent/src/structured.ts:84（ctx.tools.register 的对象字面量没有字面量 name）`

无法判定（Go）：`packages/subagent/subagent/structured.go:91（工具定义的名字不是字面量（由循环/变量构造））`

#### `packages/subagent/subagent-acp` — `@deepseek-ai/dsh-subagent-acp`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-subagent-acp` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 15 | 4 项（命名差异，用 `-dump` 查） | 15 项 |
| `export-type` | 1 | 7 | 0 项（命名差异，用 `-dump` 查） | 6 项 |
| `event` | 0 | 2 | — | `session/new`, `session/prompt` |
| `config` | 7 | 7 | — | — |

无法判定（DSH）：`packages/subagent/subagent-acp/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/subagent/subagent-acp/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/subagent/subagent-claude-code` — `@deepseek-ai/dsh-subagent-claude-code`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 22 | 4 项（命名差异，用 `-dump` 查） | 22 项 |
| `export-type` | 1 | 9 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `config` | 5 | 5 | — | — |

无法判定（DSH）：`packages/subagent/subagent-claude-code/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/subagent/subagent-claude-code/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/subagent/subagent-codex` — `@deepseek-ai/dsh-subagent-codex`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 30 | 4 项（命名差异，用 `-dump` 查） | 30 项 |
| `export-type` | 1 | 9 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `event` | 0 | 2 | — | `thread/start`, `turn/start` |
| `config` | 5 | 5 | — | — |

无法判定（DSH）：`packages/subagent/subagent-codex/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/subagent/subagent-codex/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/subagent/subagent-dsh-sdk` — `@deepseek-ai/dsh-subagent-dsh-sdk`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-subagent-dsh-sdk` |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 11 | 4 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 1 | 9 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `config` | 12 | 12 | — | — |

无法判定（DSH）：`packages/subagent/subagent-dsh-sdk/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/subagent/subagent-dsh-sdk/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/subagent/subagent-fork-in-process` — `@deepseek-ai/dsh-subagent-fork-in-process`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 4 | 4 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 1 | 1 | — | — |

无法判定（DSH）：`packages/subagent/subagent-fork-in-process/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/subagent/subagent-fork-in-process/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/subagent/subagent-spawn-in-process` — `@deepseek-ai/dsh-subagent-spawn-in-process`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 4 | 4 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `config` | 1 | 1 | — | — |

无法判定（DSH）：`packages/subagent/subagent-spawn-in-process/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

无法判定（Go）：`packages/subagent/subagent-spawn-in-process/index.go（注册了 skill provider，但技能名由运行时决定）`

#### `packages/subagent/tool-subagent` — `@deepseek-ai/dsh-tool-subagent`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 2 | 2 | — | — |
| `subpath` | 2 | 2 | — | — |
| `export` | 4 | 21 | 4 项（命名差异，用 `-dump` 查） | 21 项 |
| `export-type` | 1 | 11 | 0 项（命名差异，用 `-dump` 查） | 10 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 0 | — | — |
| `tool` | 1 | 1 | — | — |
| `config` | 8 | 8 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`subagent/provider-added → packages/subagent/subagent/lifecycle.go`

无法判定（DSH）：`packages/subagent/tool-subagent/src/index.ts:218（defineTool 的 name 不是字面量）`

#### `packages/subagent/tool-subagent-control` — `@deepseek-ai/dsh-tool-subagent-control`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 7 | 4 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 8 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `event` | 2 | 0 | — | — |
| `tool` | 4 | 4 | — | — |
| `config` | 1 | 1 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/disposed → packages/api/session-controller/assistant_stream.go`, `agent/inbox/inserted → packages/core/agent/runtime_types.go`

无法判定（DSH）：`packages/subagent/tool-subagent-control/src/index.ts:85（ctx.tools.register 的实参不是对象/字符串字面量）`、`packages/subagent/tool-subagent-control/src/list-agents.ts:109（ctx.tools.register 的实参不是对象/字符串字面量）`

### packages/subprocess

#### `packages/subprocess/subprocess` — `@deepseek-ai/dsh-subprocess`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 2 | 0 | `@deepseek-ai/dsh-subprocess`, `@deepseek-ai/dsh-subprocess/control` | — |
| `export` | 11 | 39 | 11 项（命名差异，用 `-dump` 查） | 39 项 |
| `export-type` | 19 | 23 | 18 项（命名差异，用 `-dump` 查） | 22 项 |
| `service` | 1 | 1 | — | — |

#### `packages/subprocess/subprocess-local` — `@deepseek-ai/dsh-subprocess-local`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 3 | 1 | `@deepseek-ai/dsh-subprocess-local/output`, `@deepseek-ai/dsh-subprocess-local/runner` | — |
| `export` | 2 | 45 | 2 项（命名差异，用 `-dump` 查） | 45 项 |
| `export-type` | 0 | 39 | 0 项（命名差异，用 `-dump` 查） | 39 项 |
| `service` | 0 | 1 | — | `subprocess` |

#### `packages/subprocess/win32-process` — `@deepseek-ai/dsh-win32-process`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-win32-process` | — |
| `export` | 22 | 41 | 20 项（命名差异，用 `-dump` 查） | 39 项 |
| `export-type` | 7 | 8 | 4 项（命名差异，用 `-dump` 查） | 5 项 |

### packages/team

#### `packages/team/agent-team` — `@deepseek-ai/dsh-agent-team`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 64 | 6 项（命名差异，用 `-dump` 查） | 64 项 |
| `export-type` | 0 | 29 | 0 项（命名差异，用 `-dump` 查） | 29 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 6 | — | `team/member`, `team/message/delivered`, `team/message/queued`, `team/mode`, `team/task` |
| `remote` | 1 | 1 | — | — |
| `config` | 0 | 2 | — | `defaultEnabled`, `maxTasks` |

#### `packages/team/tool-agent-team` — `@deepseek-ai/dsh-tool-agent-team`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 5 | 7 | 5 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `event` | 4 | 1 | — | — |
| `tool` | 4 | 4 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `agent/disposed → packages/api/session-controller/assistant_stream.go`, `session/event → packages/api/session-controller/history_listener.go`

无法判定（Go）：`packages/team/tool-agent-team/index.go:40（配置 schema 由变量/字段表拼装，顶层字段无法静态列出）`

### packages/telemetry

#### `packages/telemetry/otel` — `@deepseek-ai/dsh-otel`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 16 | 1 项（命名差异，用 `-dump` 查） | 16 项 |
| `export-type` | 11 | 21 | 1 项（命名差异，用 `-dump` 查） | 11 项 |
| `service` | 1 | 1 | — | — |

### packages/terminal

#### `packages/terminal/terminal` — `@deepseek-ai/dsh-terminal`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 6 | 26 | 6 项（命名差异，用 `-dump` 查） | 26 项 |
| `export-type` | 17 | 24 | 1 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |

#### `packages/terminal/terminal-bash` — `@deepseek-ai/dsh-terminal-bash`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 8 | 18 | 7 项（命名差异，用 `-dump` 查） | 17 项 |
| `export-type` | 1 | 8 | 1 项（命名差异，用 `-dump` 查） | 8 项 |
| `event` | 1 | 0 | — | — |
| `config` | 16 | 16 | — | — |

### packages/test-support

#### `packages/test-support/agent-loop-testkit` — `@deepseek-ai/dsh-agent-loop-testkit`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-agent-loop-testkit` | — |
| `export` | 6 | 25 | 6 项（命名差异，用 `-dump` 查） | 25 项 |
| `export-type` | 2 | 7 | 2 项（命名差异，用 `-dump` 查） | 7 项 |
| `service` | 1 | 1 | — | `ptcRuntime` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`workingDirectory → packages/session/working-directory/index.go`

#### `packages/test-support/llm-mock-server` — `@deepseek-ai/dsh-llm-mock-server`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-llm-mock-server` | — |
| `export` | 4 | 18 | 4 项（命名差异，用 `-dump` 查） | 18 项 |
| `export-type` | 8 | 9 | 8 项（命名差异，用 `-dump` 查） | 9 项 |

#### `packages/test-support/llm-replay` — `@deepseek-ai/dsh-llm-replay`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/dsh-llm-replay` |
| `subpath` | 1 | 1 | — | — |
| `export` | 11 | 16 | 11 项（命名差异，用 `-dump` 查） | 16 项 |
| `export-type` | 9 | 10 | 0 项（命名差异，用 `-dump` 查） | 1 项 |
| `event` | 1 | 0 | — | — |
| `config` | 0 | 5 | — | `childFiles`, `file`, `overrideFile`, `paceMs`, `providers` |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`llm/stream → packages/llm/llm/types.go`

#### `packages/test-support/loader-smoke` — `@deepseek-ai/dsh-loader-smoke`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-loader-smoke` | — |
| `export` | 8 | 7 | 8 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 5 | 4 | 3 项（命名差异，用 `-dump` 查） | 2 项 |
| `event` | 2 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/created → packages/core/agent/runtime_types.go`, `session/event → packages/api/session-controller/history_listener.go`

#### `packages/test-support/remote-mock` — `@deepseek-ai/dsh-remote-mock`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-remote-mock` | — |
| `export` | 7 | 20 | 7 项（命名差异，用 `-dump` 查） | 20 项 |
| `export-type` | 12 | 12 | 7 项（命名差异，用 `-dump` 查） | 7 项 |

无法判定（Go）：`packages/test-support/remote-mock:117（gateway.Stream 的命名空间/方法名无法静态解析）`、`packages/test-support/remote-mock:140（gateway.Unary 的命名空间/方法名无法静态解析）`、`packages/test-support/remote-mock:143（gateway.Stream 的命名空间/方法名无法静态解析）`

#### `packages/test-support/session-snapshot` — `@deepseek-ai/dsh-session-snapshot`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-session-snapshot` | — |
| `export` | 85 | 76 | 85 项（命名差异，用 `-dump` 查） | 76 项 |
| `export-type` | 0 | 25 | 0 项（命名差异，用 `-dump` 查） | 25 项 |

#### `packages/test-support/tool-testkit` — `@deepseek-ai/dsh-tool-testkit`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-tool-testkit` | — |
| `export` | 5 | 6 | 5 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 2 | 4 | 0 项（命名差异，用 `-dump` 查） | 2 项 |

无法判定（DSH）：`packages/test-support/tool-testkit/src/index.ts:41（defineTool 的 name 不是字面量）`

### packages/todo

#### `packages/todo/tool-todo` — `@deepseek-ai/dsh-tool-todo`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 17 | 4 项（命名差异，用 `-dump` 查） | 17 项 |
| `export-type` | 2 | 10 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `event` | 1 | 1 | — | `todo/write` |
| `tool` | 0 | 1 | — | `todo_write` |
| `config` | 2 | 2 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`agent/pre-step → packages/core/agent/runtime_types.go`

无法判定（DSH）：`packages/todo/tool-todo/src/index.ts:173（defineTool 的 name 不是字面量）`

### packages/typert

#### `packages/typert/loader` — `@deepseek-ai/dsh-typert-loader`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 6 | 6 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 1 | 4 | 1 项（命名差异，用 `-dump` 查） | 4 项 |
| `event` | 1 | 0 | — | — |
| `config` | 1 | 1 | — | — |

#### `packages/typert/protocol` — `@deepseek-ai/dsh-typert-protocol`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-typert-protocol` | — |
| `export` | 16 | 26 | 16 项（命名差异，用 `-dump` 查） | 26 项 |
| `export-type` | 82 | 38 | 73 项（命名差异，用 `-dump` 查） | 29 项 |
| `service` | 1 | 0 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`typert → packages/typert/registry/service.go`

无法判定（DSH）：`packages/typert/protocol/src/types.ts:955（DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：per-call accessor (RemoteInvocation \| undefined) the Gateway derives for each Remote call — packages/api/gateway/README.md owns the contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面）`

#### `packages/typert/registry` — `@deepseek-ai/dsh-typert-registry`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 14 | 4 项（命名差异，用 `-dump` 查） | 14 项 |
| `export-type` | 0 | 26 | 0 项（命名差异，用 `-dump` 查） | 26 项 |
| `service` | 0 | 1 | — | `typert` |

无法判定（DSH）：`packages/typert/registry/src/service.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

### packages/util

#### `packages/util/atomic-write` — `@deepseek-ai/dsh-atomic-write`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-atomic-write` | — |
| `export` | 3 | 6 | 3 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 2 | 3 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/util/brand` — `@deepseek-ai/dsh-brand`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-brand` | — |
| `export` | 2 | 3 | 2 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 2 | 2 | 0 项（命名差异，用 `-dump` 查） | 0 项 |

#### `packages/util/chunked-list` — `@deepseek-ai/dsh-chunked-list`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-chunked-list` | — |
| `export` | 2 | 6 | 2 项（命名差异，用 `-dump` 查） | 6 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/util/code-language` — `@deepseek-ai/dsh-util-code-language`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-util-code-language` | — |
| `export` | 4 | 4 | 4 项（命名差异，用 `-dump` 查） | 4 项 |

#### `packages/util/crypto` — `@deepseek-ai/dsh-util-crypto`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-util-crypto` | — |
| `export` | 2 | 3 | 2 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 1 | 1 | 0 项（命名差异，用 `-dump` 查） | 0 项 |

#### `packages/util/deque` — `@deepseek-ai/dsh-deque`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-deque` | — |
| `export` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/util/error` — `@deepseek-ai/dsh-error`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-error` | — |
| `export` | 1 | 4 | 1 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |

#### `packages/util/file-drag` — `@deepseek-ai/dsh-util-file-drag`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-util-file-drag` | — |
| `export` | 2 | 5 | 2 项（命名差异，用 `-dump` 查） | 5 项 |
| `export-type` | 5 | 6 | 1 项（命名差异，用 `-dump` 查） | 2 项 |

#### `packages/util/home-paths` — `@deepseek-ai/dsh-home-paths`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-home-paths` | — |
| `export` | 17 | 27 | 17 项（命名差异，用 `-dump` 查） | 27 项 |
| `export-type` | 2 | 3 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/util/http-proxy` — `@deepseek-ai/dsh-http-proxy`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-http-proxy` | — |
| `export` | 7 | 19 | 7 项（命名差异，用 `-dump` 查） | 19 项 |
| `export-type` | 0 | 6 | 0 项（命名差异，用 `-dump` 查） | 6 项 |

#### `packages/util/launch-environment` — `@deepseek-ai/dsh-launch-environment`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-launch-environment` | — |
| `export` | 4 | 10 | 4 项（命名差异，用 `-dump` 查） | 10 项 |
| `export-type` | 4 | 4 | 0 项（命名差异，用 `-dump` 查） | 0 项 |
| `service` | 0 | 1 | — | `launchEnvironment` |

无法判定（DSH）：`packages/util/launch-environment/src/index.ts:135（DSH 自述不是服务（scripts/gen-cordis-catalog.ts 的 SERVICE_WALK_EXEMPTIONS）：launcher-provided root accessor value (LaunchEnvironmentSnapshot \| undefined) — packages/util/launch-environment/README.md owns this launcher contract —— 启动方注入的引导值或调用期访问器，不是插件提供的服务，按规则移出 service 面）`

#### `packages/util/lazy-require` — `@deepseek-ai/dsh-lazy-require`（不做）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-lazy-require` | — |
| `export` | 1 | 1 | 1 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/util/native-command` — `@deepseek-ai/dsh-native-command`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-native-command` | — |
| `export` | 13 | 25 | 13 项（命名差异，用 `-dump` 查） | 25 项 |
| `export-type` | 6 | 10 | 0 项（命名差异，用 `-dump` 查） | 4 项 |

#### `packages/util/official-bundles` — `@deepseek-ai/dsh-official-bundles`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-official-bundles` | — |
| `export` | 16 | 17 | 16 项（命名差异，用 `-dump` 查） | 17 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |

#### `packages/util/output-retention` — `@deepseek-ai/dsh-output-retention`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-output-retention` | — |
| `export` | 5 | 16 | 5 项（命名差异，用 `-dump` 查） | 16 项 |
| `export-type` | 7 | 14 | 0 项（命名差异，用 `-dump` 查） | 7 项 |

#### `packages/util/package-manifest` — `@deepseek-ai/dsh-package-manifest`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-package-manifest` | — |
| `export` | 0 | 3 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 16 | 10 | 8 项（命名差异，用 `-dump` 查） | 2 项 |

#### `packages/util/plugin-detail` — `@deepseek-ai/dsh-plugin-detail`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-plugin-detail` | — |
| `export` | 23 | 30 | 23 项（命名差异，用 `-dump` 查） | 30 项 |
| `export-type` | 2 | 12 | 0 项（命名差异，用 `-dump` 查） | 10 项 |

#### `packages/util/plugin-market-index` — `@deepseek-ai/dsh-plugin-market-index`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 2 | 0 | `@deepseek-ai/dsh-plugin-market-index`, `@deepseek-ai/dsh-plugin-market-index/source` | — |
| `export` | 6 | 15 | 6 项（命名差异，用 `-dump` 查） | 15 项 |
| `export-type` | 0 | 16 | 0 项（命名差异，用 `-dump` 查） | 16 项 |

#### `packages/util/ripgrep` — `@deepseek-ai/dsh-util-ripgrep`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-util-ripgrep` | — |
| `export` | 3 | 7 | 3 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/util/text-search` — `@deepseek-ai/dsh-util-text-search`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-util-text-search` | — |
| `export` | 2 | 3 | 2 项（命名差异，用 `-dump` 查） | 3 项 |
| `export-type` | 1 | 2 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/util/time` — `@deepseek-ai/dsh-util-time`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-util-time` | — |
| `export` | 14 | 32 | 14 项（命名差异，用 `-dump` 查） | 32 项 |
| `export-type` | 8 | 18 | 0 项（命名差异，用 `-dump` 查） | 10 项 |

#### `packages/util/timeout` — `@deepseek-ai/dsh-timeout`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-timeout` | — |
| `export` | 6 | 9 | 6 项（命名差异，用 `-dump` 查） | 9 项 |
| `export-type` | 2 | 3 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `packages/util/values` — `@deepseek-ai/dsh-util-values`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-util-values` | — |
| `export` | 9 | 12 | 9 项（命名差异，用 `-dump` 查） | 12 项 |
| `export-type` | 1 | 4 | 0 项（命名差异，用 `-dump` 查） | 3 项 |

#### `packages/util/workspace-path` — `@deepseek-ai/dsh-util-workspace-path`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-util-workspace-path` | — |
| `export` | 11 | 16 | 11 项（命名差异，用 `-dump` 查） | 16 项 |
| `export-type` | 1 | 3 | 0 项（命名差异，用 `-dump` 查） | 2 项 |

### packages/web

#### `packages/web/tool-web` — `@deepseek-ai/dsh-tool-web`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 21 | 21 | 21 项（命名差异，用 `-dump` 查） | 21 项 |
| `export-type` | 3 | 6 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `event` | 5 | 1 | — | — |
| `tool` | 2 | 2 | — | — |
| `config` | 8 | 8 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`credentials/record-updated → packages/account/deepseek-account/index.go`, `credentials/reference-updated → packages/credentials/credentials/types.go`, `session/event → packages/api/session-controller/history_listener.go`, `web/providers-changed → packages/web/web/types.go`

无法判定（Go）：`packages/web/tool-web/readiness.go:146（ctx.On 的事件名无法静态解析）`

#### `packages/web/web` — `@deepseek-ai/dsh-web`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 3 | 7 | 3 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 11 | 18 | 0 项（命名差异，用 `-dump` 查） | 7 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 1 | — | `web/providers-changed` |
| `remote` | 1 | 1 | — | — |
| `config` | 0 | 2 | — | `fetchProvider`, `searchProvider` |

无法判定（DSH）：`packages/web/web/src/index.ts（注册了 skill provider，但技能名由运行时构造/从磁盘载入）`

#### `packages/web/web-deepseek-api` — `@deepseek-ai/dsh-web-deepseek-api`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 13 | 19 | 12 项（命名差异，用 `-dump` 查） | 18 项 |
| `export-type` | 3 | 9 | 3 项（命名差异，用 `-dump` 查） | 9 项 |
| `config` | 9 | 9 | — | — |

#### `packages/web/web-fetch-http` — `@deepseek-ai/dsh-web-fetch-http`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 16 | 6 项（命名差异，用 `-dump` 查） | 15 项 |
| `export-type` | 2 | 7 | 1 项（命名差异，用 `-dump` 查） | 6 项 |
| `config` | 5 | 5 | — | — |

#### `packages/web/web-search-deepseek` — `@deepseek-ai/dsh-web-search-deepseek`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 12 | 15 | 11 项（命名差异，用 `-dump` 查） | 14 项 |
| `export-type` | 3 | 18 | 1 项（命名差异，用 `-dump` 查） | 16 项 |
| `event` | 0 | 1 | — | `web/deepseek-search-llm-request` |
| `config` | 7 | 7 | — | — |

### packages/workflow

#### `packages/workflow/tool-workflow` — `@deepseek-ai/dsh-tool-workflow`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 15 | 4 项（命名差异，用 `-dump` 查） | 15 项 |
| `export-type` | 1 | 12 | 0 项（命名差异，用 `-dump` 查） | 11 项 |
| `event` | 4 | 4 | — | `tool-workflow/agent-end`, `tool-workflow/agent-start`, `tool-workflow/run-end`, `tool-workflow/run-start` |
| `config` | 3 | 3 | — | — |

Go 侧同名能力由其他包提供（因此本包「仅 DSH」为空）：`workflow/agent-end → packages/workflow/workflow/index.go`, `workflow/agent-start → packages/workflow/workflow/index.go`, `workflow/log → packages/workflow/workflow/index.go`, `workflow/phase → packages/workflow/workflow/index.go`

无法判定（DSH）：`packages/workflow/tool-workflow/src/index.ts:334（defineTool 的 name 不是字面量）`

#### `packages/workflow/workflow` — `@deepseek-ai/dsh-workflow`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/dsh-workflow` | — |
| `export` | 5 | 37 | 5 项（命名差异，用 `-dump` 查） | 37 项 |
| `export-type` | 13 | 16 | 0 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |
| `event` | 0 | 6 | — | `workflow/agent-end`, `workflow/agent-start`, `workflow/end`, `workflow/log`, `workflow/phase`, `workflow/start` |

无法判定（Go）：`packages/workflow/workflow/index.go:117（ctx.Emit 的事件名无法静态解析）`、`packages/workflow/workflow/index.go:140（ctx.On 的事件名无法静态解析）`

#### `packages/workflow/workflow-ptc` — `@deepseek-ai/dsh-workflow-ptc`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 4 | 7 | 4 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 7 | 15 | 0 项（命名差异，用 `-dump` 查） | 8 项 |
| `event` | 0 | 6 | — | `workflow/agent-end`, `workflow/agent-start`, `workflow/end`, `workflow/log`, `workflow/phase`, `workflow/start` |
| `config` | 0 | 5 | — | `maxConcurrentAgents`, `maxItemsPerCall`, `maxTotalAgents`, `provider`, `syncTimeoutMs` |

### packages/workspace

#### `packages/workspace/workspace` — `@deepseek-ai/dsh-workspace`（已移植）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 12 | 29 | 12 项（命名差异，用 `-dump` 查） | 29 项 |
| `export-type` | 10 | 18 | 3 项（命名差异，用 `-dump` 查） | 11 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 5 | — | `/`, `workspace/session-archived`, `workspace/session-stop`, `workspace/session-unarchiving` |

无法判定（Go）：`packages/workspace/workspace/index.go:162（ctx.On 的事件名无法静态解析）`、`packages/workspace/workspace/index.go:195（ctx.Emit 的事件名无法静态解析）`

### vendor

#### `vendor/cosmokit` — `@deepseek-ai/cosmokit`（已移植）

- Go 实现位于 third_party/cosmokit（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/cosmokit` | — |
| `export` | 59 | 56 | 59 项（命名差异，用 `-dump` 查） | 56 项 |
| `export-type` | 16 | 3 | 14 项（命名差异，用 `-dump` 查） | 1 项 |

#### `vendor/element` — `@deepseek-ai/cordis-element`（不做）

- Go 实现位于 third_party/element（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 3 | 0 | `@deepseek-ai/cordis-element`, `@deepseek-ai/cordis-element/jsx-dev-runtime`, `@deepseek-ai/cordis-element/jsx-runtime` | — |
| `export` | 22 | 1 | 22 项（命名差异，用 `-dump` 查） | 1 项 |
| `export-type` | 7 | 0 | 7 项（命名差异，用 `-dump` 查） | 0 项 |

#### `vendor/fetch-file` — `@deepseek-ai/cordis-fetch-file`（已移植）

- Go 实现位于 third_party/fetch-file（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/cordis-fetch-file` | — |
| `export` | 0 | 2 | 0 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `vendor/group` — `@deepseek-ai/cordis-plugin-group`（已移植）

- Go 实现位于 third_party/group（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/cordis-plugin-group` |
| `subpath` | 1 | 1 | — | — |
| `export` | 1 | 2 | 1 项（命名差异，用 `-dump` 查） | 2 项 |
| `export-type` | 0 | 1 | 0 项（命名差异，用 `-dump` 查） | 1 项 |

#### `vendor/hmr` — `@deepseek-ai/cordis-plugin-hmr`（已移植）

- Go 实现位于 third_party/hmr（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/cordis-plugin-hmr` |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 10 | 1 项（命名差异，用 `-dump` 查） | 9 项 |
| `export-type` | 1 | 3 | 1 项（命名差异，用 `-dump` 查） | 3 项 |
| `service` | 1 | 1 | — | — |
| `event` | 2 | 2 | — | — |
| `config` | 4 | 4 | — | — |

#### `vendor/http` — `@deepseek-ai/cordis-plugin-http`（已移植）

- Go 实现位于 third_party/http（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 11 | 2 项（命名差异，用 `-dump` 查） | 11 项 |
| `export-type` | 13 | 13 | 8 项（命名差异，用 `-dump` 查） | 8 项 |
| `service` | 1 | 1 | — | — |
| `event` | 1 | 2 | — | `http/websocket` |
| `config` | 0 | 3 | — | `keepAlive`, `proxyAgent`, `timeout` |

无法判定（DSH）：`vendor/http/src/index.ts:435（`.waterfall` 的事件名不是字面量）`、`vendor/http/src/index.ts:497（`.waterfall` 的事件名不是字面量）`

#### `vendor/include` — `@deepseek-ai/cordis-plugin-include`（已移植）

- Go 实现位于 third_party/include（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/cordis-plugin-include` |
| `subpath` | 1 | 1 | — | — |
| `export` | 7 | 35 | 7 项（命名差异，用 `-dump` 查） | 35 项 |
| `export-type` | 5 | 16 | 1 项（命名差异，用 `-dump` 查） | 12 项 |
| `event` | 2 | 1 | — | — |

#### `vendor/loader` — `@deepseek-ai/cordis-plugin-loader`（已移植）

- Go 实现位于 third_party/loader（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/cordis-plugin-loader` | — |
| `export` | 21 | 39 | 21 项（命名差异，用 `-dump` 查） | 39 项 |
| `export-type` | 19 | 28 | 13 项（命名差异，用 `-dump` 查） | 22 项 |
| `service` | 1 | 1 | — | — |
| `event` | 7 | 5 | — | `loader/entry-unresolved`, `loader/volatile-update` |

无法判定（DSH）：`vendor/loader/src/config/entry.ts:205（`.emit` 的事件名不是字面量）`

#### `vendor/logger-console` — `@deepseek-ai/cordis-plugin-logger-console`（已移植）

- Go 实现位于 third_party/logger-console（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 0 | 1 | — | `@deepseek-ai/cordis-plugin-logger-console` |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 7 | 2 项（命名差异，用 `-dump` 查） | 7 项 |
| `export-type` | 3 | 4 | 2 项（命名差异，用 `-dump` 查） | 3 项 |
| `config` | 0 | 6 | — | `colors`, `label`, `levels`, `maxLength`, `showDiff`, `showTime` |

#### `vendor/schemastery` — `@deepseek-ai/schemastery`（已移植）

- Go 实现位于 third_party/schemastery（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `subpath` | 1 | 0 | `@deepseek-ai/schemastery` | — |
| `export` | 4 | 35 | 4 项（命名差异，用 `-dump` 查） | 35 项 |
| `export-type` | 8 | 11 | 7 项（命名差异，用 `-dump` 查） | 10 项 |

#### `vendor/timer` — `@deepseek-ai/cordis-plugin-timer`（已移植）

- Go 实现位于 third_party/timer（目录名与 DSH 不同）

| 能力项 | DSH | Go | 仅 DSH（能力缺口） | 仅 Go（多余面） |
| --- | ---: | ---: | --- | --- |
| `entry` | 1 | 1 | — | — |
| `subpath` | 1 | 1 | — | — |
| `export` | 2 | 4 | 2 项（命名差异，用 `-dump` 查） | 4 项 |
| `export-type` | 0 | 4 | 0 项（命名差异，用 `-dump` 查） | 4 项 |
| `service` | 0 | 1 | — | `timer` |

## 如何接入门槛

```sh
make capaudit        # 门槛面出现「仅 DSH」→ 退出 1
make capaudit-warn   # 只报告（-warn-only），不改退出码
```

建议挂在 `make test` 之前的快速检查里（全仓扫描约几秒，不构建、不运行）：
能力面缺口与 wireaudit 的线格式差异是两把尺子——线格式差异拦在 wireaudit，
「这个包少了哪些服务/事件/工具/配置字段」拦在这里。

改工具本身：`go test ./tools/capaudit`。测试在临时目录里造一对最小 DSH/Go 包，覆盖每个能力的正例、
必须**不**计数的反例（HTTP 头 `.set`、流 `.on('close')`、嵌套 Config 字段）与「无法判定」路径，
防止抽取规则悄悄漂移成多报。
