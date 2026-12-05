status: done

# PARITY — packages/subagent/tool-subagent

**状态：partial（只剩 A 类）。** 余项 1 条 = 纯测试缺口（`preset-selection.spec.ts` 的两条 mount 级
用例未翻译，宿主行为已实现并有 `preset_sharing_test.go` 的四组等价覆盖）；B 类 0、C 类 0、D 类 0。

DSH: `packages/subagent/tool-subagent` (`@deepseek-ai/dsh-tool-subagent` v0.2.3-alpha.3),
910 宿主 TS 行 + 子路径入口 `./model-selection-settings`。两个 Loader 行分别注册：

- `@deepseek-ai/dsh-tool-subagent` → `&Plugin{}`（name `tool-subagent`，inject `tools`、
  `subagents`、`systemPrompt`）：按 provider 生命周期注册/注销模型可见的委派工具（默认名
  `subagent`），贡献 `tool:subagent` guidance 段（order `TOOL_SUBAGENT`、retirement 文案）与
  `tool:<name>:depth` 深度状态上下文。
- `@deepseek-ai/dsh-tool-subagent/model-selection-settings` → `&ModelSelectionSettingsPlugin{}`：
  提供 `ctx.subagentModelSelection`（`enabled`/`allowedModels`/`defaultModel`，全部 volatile）。

| DSH 文件 | Go 文件 |
| --- | --- |
| `src/index.ts` | `index.go`（`Config`/`ConfigSchema`、`providerWording`、`mount`/`defineTool`/`execute`、深度上下文） |
| `src/model-selection.ts` | `model_selection.go`（`AllowedModelRoute`、`AssertAllowedModelRoutes`、`RequestedAgentOptions`、`AssertAllowedModelSelection`、`PreflightChildLlmRoute`） |
| `src/preset-selection.ts` | `preset_selection.go`（`SubagentPresetSelection`） |
| `src/list-models.ts` | `list_models.go`（`list_subagent_models`） |
| `src/model-selection-settings.ts` | `model_selection_settings.go`（服务 + 子路径行） |
| `src/model-selection-state.ts` | 无需代码：`subagent/model-selection-policy` 已在 `KnownSessionEventTypes` |

## 已移植的宿主行为

provider 能力校验（`depthLimit`/`agentOptions`/`agentPreset` 缺失即拒绝注册或使本插件加载失败）、
`provider-added`/`provider-removed` 驱动的挂载与卸载（含 HMR 替换）、模型可见文案随
`inheritsParentContext` 变化、参数 schema（`description`/`name`/`prompt` + 可选
`agent_preset`/`provider`/`model`/`reasoning_effort`）、输出 schema
（`{kind:'activation', name}` 与 `started subagent <name>` 渲染 + presentationMeta）、
`isConcurrencySafe = true`、preset 允许列表、模型选择策略（Host 允许列表、父路由兜底、
`list_subagent_models` 发现）、`resolveMaxDepth`（数值上限或 `provider-managed`）、
深度耗尽的上下文提示。

## 本批补齐（2026-12-04，第四十一批：A 类清零）

`preset-selection.spec.ts` 余下的两条 mount 级用例已逐条翻译为 `preset_filter_test.go`（2 个测试
函数 / 4 条用例与变体），仍走真实跨包组合（Loader + `cordis:subagentTool` builtin + 真实 preset registry +
真实 spawn 行 + 脚本化 provider）：

- `it.each(['agent restriction', 'inherited historical filter', 'selected historical filter'])(
  'hides preset delegation from schemas, guidance, and execution with %s')`（3 变体）：
  `TestHidesPresetDelegationFromSchemasGuidanceAndExecution`。委派工具由 **preset 自己** 的
  `cordis:subagentTool` 行提供（DSH `loader.root.update([])` 清掉直挂行，Go 侧是
  `composeWithPresets(t, nil)`），因此"隐藏"要在三个模型可见面同时断言：
  `tools.GetAll(scope)` 无 `subagent`、`systemPrompt.Assemble` 的 `tool:subagent` section 为空、
  `tools.Execute` 以 `UNKNOWN_TOOL` 拒绝且 provider 未被启动；未受限的 peer 三面都保留，移除
  限制（`tools.Restrict` 的 disposer）后三面恢复。三种来源分别是 `tools.Restrict`、
  `ApplyChildComposition` 的 `toolFilter`（继承父代）与 `agentPreset + toolFilter`（选定历史）。
- `switches to a preset with a missing child reference and retries delegation after declaration`：
  `TestSwitchesToAPresetWithAMissingChildReferenceAndRetries`。`AcquireScope` 期间工具定义已存在
  且与选中后同一指针；首次调用以 `Unknown agent preset: later` + `{name:'RemoteError',
  code:'agent-preset/not-found'}` 失败（未启动 child）；声明 `later` 后同一工具定义重试成功
  （`started subagent`），`WaitForTreeWork` 结算后定义不变。

本批还修了一处真缺陷（见下）：`RemoteError` 落到 `tool/result.error.info` 时丢掉 `{name, code}`。

## 仍未移植（D 类：非宿主行为）

无。`preset-selection.spec.ts` 的其余用例与 `tool-subagent.spec.ts`、`depth-context.spec.ts`、
`list-models.spec.ts`、`model-selection.spec.ts`、`model-selection-settings.spec.ts`、
`scripted-provider.spec.ts` 均已逐条翻译（见 `## 测试` 的用例台账）。

## 偏差

1. **`apply` 的两条弃用配置检查**（`persona`/`toolFilter` 键存在即报错）在 Go 无对应：
   `Config` 结构体没有这两个字段，未知键在 schema 校验阶段就被拒绝，错误信息为 schemastery 的
   `invalid config` 而不是 DSH 的那句提示。
2. **`allowedAgentPresets` 的 zod `.default(undefined)`** 用 schemastery `.Min(1).Default(nil)`
   表达：缺省通过、空数组被拒（DSH 相同）；其余默认值逐字段对齐。
3. **`agentOptions` 空对象**：DSH 用 schema 技巧阻止 Schemastery 物化 `{}`；Go 在 `Activate` 里
   把"全空"的 `agentOptions` 归一为 nil（`hasAgentOptions`），避免 provider 能力校验误报。
4. **工具定义**：DSH `defineTool` 的 `guidance.text(available)` 在 Go 是
   `tools.ToolGuidance.TextFunc`；`output.render`/`presentationMeta` 一一对应。
5. **`exec.agent`**：Go 的 `ToolExecution.Agent`（nil = 无调用方），错误文案照搬
   `subagent tool requires a calling agent (exec.agent was undefined)`。

## 本轮发现并修复的真缺陷

**`maxDepth: 'provider-managed'` 无法作为配置加载**：schema 是 `Natural | Const("provider-managed")`
的 union，但 `schemastery.Decode` 直接解到 `Config.MaxDepth *int`，字符串会让整行加载失败
（`cannot unmarshal string into Go struct field Config.maxDepth of type int`），
`MaxDepthProviderManaged` 字段实际永远为 false。现于 `Activate` 先把该 union 分支从原始配置里
摘下再解码（`peelProviderManagedMaxDepth`），并用 `TestDepthContextOmittedForRemainingLevelsAndProviderManaged`
（以真实 `ctx.Plugin` 挂 `maxDepth: "provider-managed"`）回归。

## 测试

### 用例台账（原清单，逐条保留）

- 已逐条翻译：`tool-subagent.spec.ts` 的 provider 能力/文案/参数/输出、默认命名/重名/非法名、无调用方拒绝、
  真实端到端（`tool_test.go`）、`modelSelection` 门控/`modelDiscovery` 独立注册/策略断言
  （`tool_spec_test.go`）、`depth-context.spec.ts`（`spec_extra_test.go`：耗尽预算文案逐字、
  persisted header 为下限、runtime 更深时优先、可选 runtime context 压制后消失、剩余额度与
  provider-managed 时静默、每行自有 depth section 且随行 disposal 摘除）、
  `list-models.spec.ts`（provider 列表随 live 注册变化、单 provider 模型文案、Session 白名单交集、
  未授权 provider 不读 catalog、空 catalog 与 lookup 失败、精确未列路由仍解析）、
  `model-selection-settings.spec.ts`（live `enabled`/`allowedModels`/`defaultModel` 每次采样、
  启用但空 allowlist 报配置错误）。
- 本轮（第四十批）补测后新增：
  - `tool-subagent.spec.ts` 的输出面 `output.render`（`started subagent <name>` 逐字）与
    `presentationMeta`（`{kind:'activation', name}` 逐字段）以及 continuable 描述的
    "不承诺 collection 面 / 承诺 `immediately returns its name`、`send_message`、`steer it while
    running`"（`TestDelegationToolOutputMetaAndRender`）。
  - `preset-selection.spec.ts` 的模型可见面：`choices`（allowlist 原序）、默认提示文案
    （`Omit to use <id>.` / `Omit to inherit the parent agent's current preset.`）、未配置时不出现在
    参数里（`TestPresetSelectionModelVisibleSurface`）。
  - `scripted-provider.spec.ts` 全 7 例 → `scripted_provider_test.go`（6 个测试函数）：按真实服务
    注册并返回脚本化回复、可配置名、配置/默认结构化结果与无 schema 时省略、配置 stopReason 与
    取消、已中止/发布中中止两种启动拒绝、随行卸载。
- 本轮（第二批）新增 `preset_mount_test.go`：把 `agent-preset-registry` + 真实 Loader 的
  `contribute` fixture 行 + 脚手架 provider + 工具行挂进同一 Context，逐条翻译
  `preset-selection.spec.ts` 的 mount 级用例（选 preset 并校验路由授权 + `agent_preset` 枚举、
  默认而不暴露选择器且强制选择报 `PRESET_SELECTION_DISABLED`、无默认/无参数时保留继承、
  省略参数取默认并拒绝未列 id）。
- 第四十一批补齐：`preset-selection.spec.ts` 的"自身/互相选择的 preset""跨 Agent 共享同一工具
  定义""切换完成即暴露 schema"四条已由 `preset_sharing_test.go` 覆盖（上一批），"三种历史
  toolFilter 下的隐藏"与"切换到未声明 preset 后重试"两条本批由 `preset_filter_test.go` 覆盖
  ——该 spec 至此无剩余用例。



`tool_test.go`：真实 tools pipeline（`tools.DefineTool` + `tools.CaptureToolStep` +
`tools.Service.Execute`）+ 真实 agent-loop + 脚本化 adapter；端到端
`TestParentDelegatesThroughTheTool` 覆盖"父 Agent 通过 `subagent` 工具起子 Agent、子跑完一轮、
父会话收到结算通知（含子结果）"。
本轮新增：`scripted_provider_test.go`（scripted-provider.spec.ts 全 7 例，含一个与 DSH 同形的
脚本化 provider 夹具：可配置 reply/stopReason/diagnostic/结构化值/能力广告/onStart，结果与信号或
disposer 竞速）、`preset_selection_service_test.go`（模型可见的 `choices`/默认提示文案与
`output.render`/`presentationMeta` 逐字段断言）。
