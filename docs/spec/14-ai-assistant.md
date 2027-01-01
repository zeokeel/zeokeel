# 14 应用构建：向导、AI 构建助手、模板库（AI 为可选模块，P1）

本章 14.1–14.5 规定 AI 构建助手（v1 称 "AI 配置助手"，v2 改名并扩展）；14.6–14.9 规定新建应用向导、无 AI 的分步构建、模板库与示例数据（v2）；14.10 规定应用站点中面向使用者的数据问答（ADR-056）。

## 14.1 定位

- 平台核心**不依赖**任何大模型。没有配置模型时，本模块整体关闭，其余功能不受影响；新建应用向导退化为模板库 + 分步构建（14.7），产品功能完整可用。
- v2 定位：助手是**应用构建者的主要工具**——新建应用时根据需求描述生成整个应用的草稿，上线后以对话修改任意 DSL kind（`Application`、`Object`、`Role`、`Workflow`、`Approval`、`Action`、`Script`、`Form`、`View`、`Navigation`、`Prompt`、`Connector`、`Posting`、`Conversion`）。助手只产出**提议**；写入草稿、测试、发布都由用户在界面上逐项决定。
- 任何外部 Agent（Claude、Cursor、企业 Agent）都可以通过 MCP 调用 `<app>.dsl.*`、`<app>.migration.*` 完成同样的事。本模块是平台自带的一个客户端，提供更好的界面体验。
- 本模块只能通过能力注册表工作，**不得**直接访问业务数据或其他组件内部接口。实现上 `internal/assistant` 只持有由 `cmd/zeokeel` 注入的接口（第 3.3 节）：`contract.Invoker` 与 `assistant.Catalog`（← registry）、`assistant.SettingsSource`（← platform）、`assistant.Store` / `UsageCounter`（← store，数据库实现 `assistant.PGStore` 只访问自己的会话表与 `quota_usage`，第 4.5.8 节）、`Doer`（`*outbound.Client`）；不 import registry 和领域包。
- 助手的每次工具调用都**以当前用户的身份**经 `Invoker` 执行完整调用管道（第 10.5 节）：Principal 的用户为该浏览器会话的用户，`Channel = ChannelAssistant`，`ClientID = web-console:assistant`（第 10.1.1 节）。权限、字段裁剪、限流与用户直接在界面上操作相同；确认按第 10.6.2 节第 1 条（`Confirm = human` 的能力由用户在同一浏览器会话的确认页完成）。助手不拥有任何额外权限，且受到比界面更严的限制：`ChannelAssistant` 不是 UI 通道，只在界面暴露的能力（`platform.confirmation.view` / `decide`、`platform.consent.get` / `decide` 等，第 10.12 节）对它在 registry 第 ① 步视为不存在（`not_found`，第 10.6.1 节）；只能调用 `Expose.MCP = true` 的能力。审计与调用日志中的 `channel = assistant`、`client_id = web-console:assistant` 使助手的操作与用户本人的操作可区分。MCP 接入阶段（第 10.9.3 节）不适用于它（它不是 MCP 通道）。
- 界面入口能力为 `<app>.assistant.chat`（P1，Tier hidden，只在界面暴露，第 10.4.2 节、第 10.12 节）：一次对话绑定一个应用。另有 `<app>.assistant.status`、`<app>.assistant.conversation.list` / `get` / `delete`（第 14.5 节）。这些能力只接受 UI 通道（浏览器会话）的调用，其他通道返回 `forbidden`。

## 14.2 模型接入

配置分两处（第 15.1.2 节）：模块开关在配置文件中，由部署者决定；模型接入参数在 `platform.setting` 中，由平台管理员在界面上通过 `platform.settings.update`（high、human）修改，运行时生效。

| 键 | 位置 | 说明 |
|---|---|---|
| `assistant.enabled` | 配置文件 | 默认 false。为 false 时模块不加载，下列设置被忽略，`<app>.assistant.*` 能力不生成 |
| `assistant.provider` | `platform.setting` | `openai_compatible`（OpenAI Chat Completions 兼容：Qwen、DeepSeek、vLLM、各类网关）、`openai_responses`（OpenAI Responses API，ADR-520）或 `anthropic` |
| `assistant.base_url` | `platform.setting` | 模型服务地址。出站请求遵守第 16.6 节；内网地址（如企业自建的模型服务）直接可用，不需要白名单（ADR-027） |
| `assistant.api_key` | `platform.setting` | 用 DEK 加密存储（第 4.4 节）；永不回显，修改时只能整体替换（第 16.3 节） |
| `assistant.model` | `platform.setting` | 模型名 |
| `assistant.max_tokens_per_day` | `platform.setting` | 全平台每日 token 上限；达到后当天拒绝新的对话轮次 |
| `assistant.max_fix_rounds`（v2） | `platform.setting` | 自动修复循环的最大轮数，默认 5，范围 0–5（第 14.3.2 节） |
| `assistant.supports_vision`（第八轮） | `platform.setting` | 默认模型是否支持读图（布尔）；缺省按协议与型号推断（ADR-430，第 21.15 节）。其他模型的同名开关在 `platform.ai_model.supports_vision` |
| `assistant.context_window` | `platform.setting` | 默认模型的上下文长度（token，8000–2000000，缺省 128000，ADR-465）；在 "AI 模型" 页默认模型表单中填写。其他模型的同名设置在 `platform.ai_model.context_window`。应用搭建助手按它的 70% 截断较早的对话历史；模型仍返回 "输入超过上下文长度" 时把历史减半重试一次 |
| `assistant.model_params`（ADR-520） | `platform.setting` | 默认模型的模型参数：JSON 对象，原样并入每次请求体的顶层（如 `temperature`、`top_p`、`reasoning`、`enable_thinking`）；缺省或 `{}` = 无。其他模型的同名设置在 `platform.ai_model.params` |
| `assistant.max_output_tokens`（v2） | `platform.setting` | 单次模型调用的输出上限（请求的 `max_tokens`），默认 16000，范围 1024–131072（第 14.3.2 节、ADR-032）。不得超过模型本身允许的上限 |

- 取值校验（`platform.settings.update` 与控制台一致）：`provider` 只能是上述三个值；`model_params` 为 JSON 对象，规则见下文 "模型参数"（默认模型的协议是另一项设置，可能单独保存，故按三种协议保留字段的并集校验）；`base_url` 为 http(s) 地址；`model` 为 1–200 个字符；`max_tokens_per_day` 为不小于 0 的整数（0 表示不限）；`max_fix_rounds` 为 0–5 的整数；`max_output_tokens` 为 1024–131072 的整数（读取时超出范围的已存值截断到范围内）；`supports_vision` 为布尔。
- `assistant.enabled = true` 但 `platform.setting` 中模型参数不完整时，`<app>.assistant.status` 返回 `{"configured": false}`（不报错），界面据此显示 "助手未配置"；`<app>.assistant.chat` 返回 `unavailable`（"助手未配置：…"）。

- 调用使用平台自己的轻量 HTTP 客户端（不引入厂商 SDK），只用到 "消息 + 工具调用 + 流式输出" 三个特性。模型请求经 `internal/outbound` 以流式请求发出（`RequestOptions{Stream: true, IdleTimeout: 60s}`）：总超时取出站客户端的流式上限 `outbound.Options.MaxStreamTimeout`（配置 `security.outbound_max_stream_timeout`；未配置时启用助手为 10 分钟、否则 30 秒，上限 30 分钟，ADR-030）。超过总超时返回 `unavailable`、`retryable = false`，消息 "模型回复超时（当前上限 X），请管理员调大 security.outbound_max_stream_timeout"（确定性失败，重试无益）；两次读之间超过 60 秒未收到数据时中止（`unavailable`，可重试）。流式响应的大小限制（第 16.6 节、ADR-031）：**单事件上限 1 MB，总量上限 64 MB**——SSE 每个增量片段都带 JSON 包装，一次输出整套应用 DSL 的累计字节远超 1 MB，因此不按累计字节套用非流式的 1 MB 上限。超限时返回 `unavailable`、`retryable = false`（确定性失败），消息分别为 "模型回复的单个事件超过 1 MB 上限，模型服务返回的流式数据异常" 与 "模型回复总量超过 64 MB 上限，请缩小单次请求的范围（例如分步生成应用）"。模型服务以 HTTP 400 拒绝请求、且错误说明表明 `max_tokens` 超过模型允许的上限（说明中含 `max_tokens`、`max_completion_tokens`、`max_output_tokens` 或 "maximum allowed number of output tokens"）时，返回 `unavailable`、`retryable = false`，消息 "模型不接受当前的单次输出上限（当前 N tokens）：<模型的说明>。请让管理员在 AI 模型页把"单次输出上限"调小到模型允许的范围内"（ADR-032）。解析流时文本与工具调用参数按增量累积（不做重复的字符串拼接）；OpenAI 兼容接口请求 `stream_options.include_usage`，取最后一个非全零的 `usage`；工具调用片段不带 `index` 时按 `id` 区分调用；Anthropic 的 `message_delta.usage` 带 `input_tokens` 时更新输入用量。
- **OpenAI Responses 协议（ADR-520）：** `openai_responses` 向 `{base_url}/responses` 发 `POST`（`Authorization: Bearer`），请求体 `model`、`instructions`（系统提示词）、`input`、`tools`（`{type: function, name, description, parameters}`）、`max_output_tokens`、`stream: true`、`store: false`（平台自己保存对话，不让服务端留存）。`input` 由对话转换：用户消息为 `input_text` / `input_image`（data URI）片段，助手文本为 `output_text`，工具调用为 `function_call` 项（`call_id`、`name`、`arguments`），工具结果为 `function_call_output` 项；工具结果里的图片放在紧随其后的一条用户消息中（与 OpenAI 兼容接口相同）。解析的流事件：`response.output_text.delta`（文本）、`response.reasoning_summary_text.delta` 与 `response.reasoning_text.delta`（思考）、`response.output_item.added` / `.done`（函数调用；`.done` 的 `arguments` 为准）、`response.function_call_arguments.delta`（按 `item_id` 或 `output_index` 归属）、`error` 与 `response.failed`（模型服务错误）、`response.completed` / `response.incomplete`（用量与结束原因：`max_output_tokens` → 截断，`content_filter` → 拒绝；`input_tokens_details.cached_tokens` 计为缓存读）。读图推断与 OpenAI 兼容接口相同；模型名必填。
- **模型参数（ADR-520）：** 每个模型可设一组自定义请求参数（默认模型为 `assistant.model_params`，其他模型为 `ai_model.params`），原样并入发给模型服务的请求体顶层，用于厂商特有的开关（如 Qwen 的 `enable_thinking`、OpenAI 的 `reasoning`、`temperature`）。规则（`contract.ValidateModelParams`，平台保存时与控制台一致）：最多 20 个，序列化后合计不超过 8 KB；参数名 1–64 个字符，匹配 `^[A-Za-z_][A-Za-z0-9_.-]*$`；不能设置平台填写的字段——`openai_compatible`：`model`、`messages`、`stream`、`stream_options`、`tools`、`max_tokens`、`max_completion_tokens`；`openai_responses`：`model`、`input`、`instructions`、`stream`、`tools`、`max_output_tokens`；`anthropic`：`model`、`messages`、`system`、`stream`、`tools`、`max_tokens`。发送时仍跳过保留字段（防御渠道改了协议后的旧数据）。`platform.assistant.test` 可带 `params`（替换已保存的参数，`null` = 不带），用于保存前测试。
- 发送给模型的内容：DSL（不含数据）、用户的需求描述、校验和计划结果。**不发送业务数据**，除非用户在对话中明确要求助手查询数据（此时通过能力查询，结果受该用户权限约束）。"明确要求" 由 chat 的输入参数 `allowDataQuery`（默认 false）表达：界面在用户主动开启 "允许查询数据" 时传 true；为 false 时工具集不含 `<app>.<obj>.query` / `aggregate`，系统提示词也说明不能查询数据。应用站点的数据问答（14.10）以 `mode: "data"` 调用，视为已明确要求查询数据。

### 14.2.1 控制台 "AI 模型" 页（v2）

路由 `/admin/ai`，在平台管理导航的 "AI 模型" 分组中（`platform_admin` 可见；所用能力都只允许 `platform_admin`，`auditor` 不可见）。

- **状态卡：** 模块是否启用（`assistant.enabled`）、是否已配置（`configured`）、今日 token 用量 / 每日上限——数据来自 `platform.system.status` 的 `assistant` 段（第 10.13 节）。
- **模块未启用时：** 说明 "AI 模块未在配置文件中启用"，给出要加入 `zeokeel.yaml` 的片段（`assistant:` / `enabled: true`）与 "修改后需要重启服务" 的提示；表单只读。
- **表单：** `provider`（`openai_compatible` 注明适用于 Qwen、DeepSeek、vLLM 与各类网关）、`base_url`（给常见示例）、`api_key`（密码框；已设置时只显示 "已设置" 与 "替换"，永不回显）、`model`、`max_tokens_per_day`、`max_fix_rounds`（0–5）、`max_output_tokens`（"单次输出上限"，1024–131072，默认 16000，说明不能超过模型本身的上限、截断时助手会自动分批提交）、"支持读图" 开关（`assistant.supports_vision`；未设置时显示按协议与模型名推断的值，ADR-430）、"模型参数" 表格（ADR-520：每行参数名与值，值是合法 JSON 时按 JSON，否则按文字；保留字段、重复与格式错误逐行提示）。前端校验与 14.2 的取值校验一致。
- **测试连接：** `platform.assistant.test`，以表单当前值（未替换密钥时沿用已保存的）发一个极小的请求，显示成功（耗时、模型回复）或失败原因（请求经统一出站客户端，第 16.6 节），并显示每次模型调用的时长上限（`streamTimeoutMs`，ADR-030），低于 5 分钟时提示 "上限偏短"。
- **保存：** 只提交有变化的项，以 `platform.settings.update` 的批量形式（`values` + `secrets`）一次提交，走人工确认（high、human，确认对话框，第 12.3.4 节）；取值不合法时在创建确认之前即返回 `validation_failed`（确认前校验，第 10.5 节第 ⑥a 步），界面显示错误。
- **更多模型与按用途选用（第五轮，ADR-279、ADR-280，第 21.15 节）：** 上述表单编辑的是**默认模型**。表单下方 "更多模型" 卡片可新增其他模型（同样的连接字段 + 名称、单次输出上限）、编辑、测试连接（`platform.assistant.test` 的 `modelKey`）、设为默认、删除；每行显示价目状态（未定价时链接到计费页价目）。有两个以上模型时可按用途（个人助理对话、数据问答、应用构建、定时任务、摘要与标题等轻任务）指定模型，未指定的用途用默认模型；可开启 "轻任务自动用最便宜的已定价模型"。只有一个模型时卡片只有一行说明与 "添加模型"，页面与之前一致。员工侧没有任何模型选择。
- 通用 "系统设置" 页不再列出 `assistant.*` 键，改为指向本页的链接；工作台 "平台状态" 与快速新建的 "配置 AI 模型" 链接指向本页。

## 14.3 交互流程（v2：提议、逐项接受、自动修复）

```
用户需求（或追问的回答）
  → ① 读取上下文：当前草稿（无草稿时为发布版本，dsl.draft.get / dsl.get）、各 kind 的 JSON Schema（dsl.schema）、
       应用描述（platform.app.description）；新应用另附模板目录摘要（14.8）
  → ② 澄清：信息不足时调用内部工具 ask_user 提出结构化问题，本轮结束（每次 ≤ 3 个问题，连续澄清 ≤ 3 轮）
  → ③ 生成：调用内部工具 propose_changes 输出资源级变更（新增 / 修改 / 删除，每个资源的完整 YAML）；
       变更较大（如新建整套应用）时分多次 propose_changes 提交，同一轮内的多次提交累积为一个提议，最后一批带 final: true（14.3.2）
  → ④ 组装候选 = 基线草稿 + 变更（只在内存中，不保存）
  → ⑤ 校验：dsl.draft.validate {sources: 候选}；有 error 时把诊断连同修正指引交回模型修正，回到 ③（自动修复，最多 assistant.max_fix_rounds 轮，默认 5；
       中间批次中引用尚未提交的资源为待定，不计错误；模型以文本结束但仍有错误或新建应用不完整时平台提示继续，14.3.2）
  → ⑥ 计划：dsl.draft.plan {sources: 候选}：与正式版的差异、迁移计划与风险
  → ⑦ 输出提议（proposal）：说明 + 按资源分组的变更项 + 校验结果 + 计划
  → ⑧ 用户逐项接受（界面调用 dsl.draft.save {resources, remove, ifContentHash}）→ 测试版自动同步（第 6.20.2 节）
  → ⑨ 用户在测试版试用；满意后 "发布到正式版"（dsl.publish，第 6.20.7 节）
```

### 14.3.1 工具集

助手的工具集 = 当前用户有权调用的以下能力（能力 ID 按第 10.4 节；发给模型的工具名按第 10.2 节规则去掉 `<app>.` 前缀）+ 内部工具（`propose_changes`、`ask_user`、`capability_describe`、`template_get`）：

| 工具 | 用途 |
|---|---|
| `<app>.dsl.get` / `schema` / `versions` / `draft.get` | 读取 DSL、各 kind 的 JSON Schema、版本 |
| `<app>.dsl.draft.validate` / `draft.plan`（带候选 `sources`） | 校验候选、生成迁移计划（不保存） |
| `<app>.dsl.outline` / `read` / `search` / `refs`（ADR-511） | 大应用分段读取：大纲、按资源或路径读取（`deps` 附依赖签名）、搜索、查引用 |
| `<app>.migration.get` / `list` / `drift_check` | 查看迁移状态与错误、检测结构漂移（ADR-468 起含 `drift_check`） |
| `<app>.dsl.load_status` | 读取能力加载状态：被丢弃的能力及原因、整体注册失败的原因（第 10.3 节，ADR-468） |
| `<app>.ui.manifest` | 了解界面结构 |
| `<app>.testenv.get` | 了解测试版状态（同步是否受阻、失败原因、能力加载问题 `loadError` / `capabilityErrors`） |
| `<app>.testenv.sync`（job，窄例外，ADR-468） | 用户接受修复后、或失败原因是临时故障时，重试测试版同步（只把当前草稿同步到测试版，数据可丢弃、不影响正式版；以 `unique_key` 去重）。数据问答（14.10）不含 |
| `<app>.<obj>.query` / `aggregate` | 仅在用户开启 "允许查询数据"（`allowDataQuery`）时；查询**正式版** |
| `<app>.<obj>.create`（`Principal.Env = test`） | 仅在 `allowTestWrites` 时：在测试版写入 AI 生成的示例数据（14.9） |
| `propose_changes`（内部） | 输入 `{summary, final?: bool, changes: [{op: upsert\|delete\|patch, kind, name, yaml?, ifHash?, ops?}], renames?: [{target, to}]}`（`patch` 与 `renames` 见第 5.17 节，ADR-511；校验后变更的资源以完整文本进入提议）；由助手适配层组装候选并执行 ④–⑥，把校验结果作为工具结果返回给模型：`{valid, batch, final, errors: [修正错误], pending: [修正错误], warnings, changes, incomplete?, instruction, plan?}`（14.3.2）；`plan` 只含 `{risk, summary, executable, blocked}`——业务语言摘要，不含计划说明 `text`、步骤与 SQL（ADR-040；完整计划在提议的 `plan` 中供界面的技术详情使用）。同一轮内可多次调用（分批提交或修复），每次叠加在本轮的同一候选上，本轮只输出一个提议（`summary` 取最后一次非空的值）。`final = true` 是完成信号：本批是本轮最后一批（ADR-035） |
| `ask_user`（内部） | 输入 `{questions: [{id, text, options?: [string], multiple?: bool, allowOther?: bool}]}`（≤ 3 个问题、每题 ≤ 8 个选项）；本轮以 `question` 片段结束，等待用户回答 |
| `capability_describe`（内部） | 输入 `{ids?: [能力 ID]（1–10 个）, prefix?: string}`（给出其一）。`ids`：返回 `{tools: [{id, title, description, kind, risk, confirm, idempotent, workflowCallable, inputSchema, outputSchema, examples?}], notFound?: [能力 ID]}`；`prefix`：返回该前缀下能力的紧凑索引 `{index, count, truncated}`（至多 100 个，每行格式同下文的可调用能力索引）。数据只来自本轮可调用能力索引的来源（以助手调用者身份 `Catalog.ListFor` 列出、已按暴露与能力级授权裁剪的能力，另加 system 流程可调用的平台能力，见下），因此只含当前用户有权调用（或其流程可调用）的能力；不存在或无权的 ID 列在 `notFound`。只读，不调用被描述的能力。可调用能力索引可用时（列出成功）才在工具集中 |
| `template_get`（内部，构建轮次） | 输入 `{name: 模板标识, include_sources?: bool}`（`name` 必须匹配模板标识规则；`include_sources` 默认 false）。以助手调用者身份调用平台能力 `platform.template.get`，返回模板的说明与 `scopeDetail`（对象/角色/审批/流程/视图/表单清单）；默认去掉较大的 `sources` 原文并给出 `sourcesBytes`，`include_sources=true` 时原样返回 DSL 原文；另附 `note` 提醒保留模板核心对象、不要整段照抄。用于新应用需求与模板相近时先读模板清单，避免只凭模板目录摘要漏掉核心对象。数据问答轮次不下发 |

- v2 起助手**不能**调用 `<app>.dsl.draft.save`（v1 中它是唯一允许的 mutation）：草稿只由用户接受提议时写入。助手也不能调用 `<app>.dsl.publish`、`<app>.migration.*` 的 mutation、`<app>.testenv.reset` / `clear` / `seed` 及任何其他 mutation 与 job（`allowTestWrites` 下测试版的 `create` 除外）；适配层对工具集之外的能力 ID 直接拒绝。**窄例外**（ADR-468，用户决策）：`<app>.testenv.sync`——它不写草稿、不动正式版，只是把用户已保存的草稿同步到可丢弃的测试版，与 "保存草稿后自动同步" 的效果相同，允许助手在用户接受修复后重试。正式发布仍只由用户完成。
- **测试版失败的修复流程**（系统提示词 "约束" 部分写明）：读原因（`testenv_get` 的 `status` / `lastError` / `blockedBy` / `loadError` / `capabilityErrors`，`migration_get` / `migration_list` 的错误，`dsl_load_status`，必要时 `migration_drift_check`）→ 原因来自草稿定义时用 `propose_changes` 修改出错的资源（用户接受后保存并自动同步）→ 用户已接受或原因是临时故障时调用 `testenv_sync` 重试 → 再用 `testenv_get` 确认。需要重置测试版时请用户在界面上操作。构建工作室 · 测试版有问题时提供 "让助手修复"：把具体原因作为预填消息发给本应用的搭建助手（第 6.20.9 节）。
- **系统提示词的组成与顺序**（实现 `internal/assistant/prompt.go`）：静态内容在前、随轮次 / 用户 / 应用变化的内容在后，使同一部署、同一应用的请求共享最长的前缀（利于提示缓存）。
  1. 角色、工作流程、约束、设计约定（命名用英文 api_name + 中文 title、每个对象应有 `Form` 与 `View`、角色最小权限、金额用 `money`）。工作流程说明单次输出上限（`assistant.max_output_tokens`）及 "变更较大时分多次 `propose_changes` 提交，每次不超过约 X 个资源"，X = `ResourcesPerProposal(上限)` = 上限 / 2000（每个资源的完整 YAML 经 JSON 转义加说明约 2000 个输出 token），取 2–40；默认 16000 时 X = 8。顺序建议先对象与字段、再视图、表单与导航、再流程、审批与权限，公开表单、入站接口与打印模板放在所引用的表单、对象与能力之后（ADR-089），相互引用的资源尽量放在同一次提交；最后一批设 `final: true`；说明 `pending`（待定引用不计修复轮次）与错误的修正指引字段（14.3.2）。提示词另有"提交前自检"静态清单（Application 顶层结构、branding 在 spec.branding、Workflow 的 row_version、事件触发器 one/any 形态、表达式变量与 double/int 比较、Form 条件 scope/schema、完整应用与 final）与模板使用要求（需求与模板相近时先调用 template_get，保留模板核心对象与角色）。
  2. **DSL 规范摘要**（`Knowledge.DSLSummary` = `dsl.AssistantSummary(zeokeel.com)`，第 5 章的生成版本）：资源类型与 ID 前缀、字段逻辑类型表（JSON 表示、CEL 类型、默认控件）、运行时默认值（`$me` 等）、发布后生成的能力与生成动词、领域保留名、`Role` 固定动作、平台事件（type 带本部署反转组名、data 结构）均由代码中的注册表生成；各 kind 的写法要点（字段与扩展关键字、校验 / 公式 / 汇总、状态机与审批、自动化、视图类型及参数、过滤语法、导航、角色与数据范围、`branding`、命名与 id 约定、常见错误）为嵌入文件 `internal/schema/dsl/assistant_guide.md`。测试保证摘要覆盖全部 kind、全部逻辑类型、各 kind JSON Schema 中的全部枚举取值（视图类型、数据范围、审批方式、导航内置页、`branding` 取值等）、全部查询过滤操作符与聚合函数：代码中新增取值而摘要未更新时测试失败。
  3. **工作流与脚本**（`Knowledge.Workflow` = `workflow.KnowledgeText()`）：文档骨架、触发方式（`schedule.on` / `schedule.cron` / Action / 子流程）、运行身份与应用边界、限制；每种受支持任务类型（`call: zeokeel`、`set`、`switch`、`do`、`for`、`try`、`raise`、`wait`、`emit`、`listen`、`call: http`、`run: script`、`run: workflow`、`fork`、`call: mcp`）的参数与最小示例，以及不支持的写法；`Script` 的运行时限制与 `ctx` 成员（`ctx.call` 等）。测试把每个示例交给执行器编译、确认不支持的写法被拒绝，并比对 `ctx` 成员与运行时实际提供的成员。
  4. **CEL 函数库**（`Knowledge.CELFunctions` = `expr.KnowledgeText()`）：变量及可用位置、平台函数（签名由 CEL 环境中的声明生成）、可用的标准库函数名（由 CEL 环境生成）、未启用的扩展函数、写法要点（`has()`、double 与 int、可翻译为 SQL 的子集、出错语义）与限制。测试保证平台函数与变量说明与注册表一致、列为未启用的函数确实编译失败。
  5. 各 kind 的 JSON Schema（`<app>.dsl.schema`；用户无权时省略）。
  6. 本轮设置：数据查询（`allowDataQuery`）/ 测试版写入（`allowTestWrites`）说明、澄清已达上限的说明。
  7. **可调用能力索引**（见下）与通知渠道。
  8. 新应用（草稿与发布版本中只有 `Application`）另附说明与模板目录摘要，并要求在本轮生成完整应用（按第 1 部分分批提交）：对象与字段、角色与权限、流转与审批、自动化、表单、列表 / 看板 / 仪表盘视图、导航菜单、`branding`；之后是应用描述、本应用的对象概览、当前 DSL。
- **可调用能力索引**：让模型在设计 `Workflow`（`call: zeokeel`）、`Script`（`ctx.call`）、`Action` 与跨应用调用时知道可用的能力及参数。来源为本轮以助手调用者身份调用 `Catalog.ListFor(p, "")`（平台与全部正式版应用）与 `ListFor(p, <app>)` 的并集——registry 已按暴露（只含 `Expose.MCP = true`）与能力级授权裁剪，因此**只含当前用户有权调用的能力**；另以 "以 `system` 身份运行的本应用流程"（`UserID = system`、`ChannelWorkflow`、`App = <app>`）调用一次 `ListFor` 取得流程可调用的平台能力（即 `platform.notification.send`，第 11.4.2 节）——这一 Principal **只用于列出，从不用于调用**。列出失败时省略索引与 `capability_describe`，不影响本轮。分组与顺序：本应用（已发布的能力）→ 平台能力（查询类与 system 流程可调用的，且 `Confirm ≠ human`）→ 外部工具（`Source = federated`）→ 其他应用（按应用 key，只列对象能力与应用级 `Action`；只有通用领域能力如 `approval.*`、`job.*` 的应用不出现）。各应用的构建类领域能力（`dsl`、`migration`、`testenv`、`assistant`、`catalog`、`role`、`trash`、`bi`、`secret`、`view`、`sql`）不列入（仍可经 `capability_describe` 查看）。格式：对象能力每个对象一行 `- <app>.<对象>（名称）：<可在流程中调用的生成动词>｜流转 / 动作：<名>(<id、row_version 之外的必填参数>)｜流程中不可用（需确认或非幂等）：<动词>`（`create` 附必填参数）；其他能力每个一行 `- <能力 ID>｜<标题>｜<kind>·<risk>·<标记>｜必填 <inputSchema 顶层必填参数，不含 idempotency_key>`，标记为 `流程可用`、`需确认（流程中不可用）`、`非幂等（流程中不可用）` 或 `需审批（流程中返回 pending_approval）`。"可在流程中调用" = `Kind = query` 或 `Idempotent = true`，且 `Confirm ≠ human`（第 5.7 节）。本应用尚未发布的对象没有能力，由 DSL 规范摘要中的命名规则推出。**通知渠道**（平台设置 `notify.channels`，经可选注入的 `assistant.ChannelSource`）只列名称、类型与推送类别，不含地址与加签密钥。
- **组织上下文不进入提示词**：部门结构、用户与平台角色不提供给模型——数据范围用相对的 `scope`（本人 / 下属 / 本部门 / 全部）、审批人用 `role` / `managerOf` / `field` 表达，不需要具体的组织数据；也避免把组织信息发给外部模型。
- **体积预算**（字节；token 估算：非 ASCII 字符每字 1 个、ASCII 每 4 字节 1 个）：

| 部分 | 上限 | 当前（2026-12-11） |
|---|---|---|
| 固定文本（第 1、6 部分） | — | ≈ 2.5 KB |
| DSL 规范摘要 + 工作流与脚本 + CEL 函数库 | 44 KiB（`cmd/zeokeel` 测试检查；分项：DSL 摘要 28 KiB、CEL 7 KiB，ADR-089） | ≈ 27 KB + 7 KB + 6.5 KB，合计 ≈ 11.5k tokens |
| 各 kind 的 JSON Schema | 随 DSL 结构变化 | ≈ 42 KB（≈ 11k tokens） |
| 可调用能力索引 | 16 KiB（`DefaultCapIndexBudget`）：超出时依次把其他应用、外部工具、平台能力整节折叠为一行摘要（提示用 `capability_describe {prefix}` 列出），仍超出时截断本应用能力 | 随部署变化，≤ 约 5k tokens |
| 当前 DSL | 96 KiB（超出时改附大纲，≤ 48 KiB，每个资源一行；模型用 `dsl_read` / `dsl_search` / `dsl_refs` 按需读取，ADR-511） | 随应用变化 |

  静态部分（第 1–5 部分）约 20k tokens，同一部署、同一应用的所有轮次相同。

### 14.3.2 自动修复循环、分批提交与自动续写

- ⑤ 中校验失败时，助手把 `severity = error` 的诊断交回模型，要求只修改出错的资源；修复是一次新的 `propose_changes`，在**同一候选**上叠加。
- **修正指引（ADR-035）：** 交回模型的每条错误为 `{resource, line, column, path, code, message, hint?, wrong?, right?, context?, current?, suggestion?, repeated?, escalation?}`，由**修正指引注册表**（`assistant.FixHints()`：按校验错误码 `code` 与消息匹配，不针对具体模板或用例）生成：`hint` 为修正说明，`wrong` / `right` 为反例与正例，`context` 为相关上下文（表达式未定义字段、表单 scope、视图 / 过滤字段不存在时列出相关对象实际声明的字段——`Role` 权限项的 `objects` 含多个对象时逐个列出并标出缺少该字段的对象），`current` 为出错位置（JSON Pointer `path` 指向的值；标量时取其父节点）在候选中的当前 YAML 片段（至多 20 行 / 1500 字节），`suggestion` 为按当前值给出的具体替换（例如 `export.as: found` → `'${ {"found": output} }'`）。注册表的每一项由 `cmd/zeokeel` 的测试用一份最小 DSL 交给校验器，确认校验器报出的错误被该项匹配；没有匹配项的错误只附 `current`。
- **重复错误升级：** 某条错误与上一次校验中的错误**原样相同**（资源、错误码、路径与消息相同；行号不计）时标记 `repeated = true`，`escalation` 说明 "上一轮未修改此处"、给出当前片段与具体替换建议，`instruction` 同时提示。
- **分批提交（ADR-035）：** 一轮中的多次 `propose_changes` 都叠加在同一候选上，本轮结束时只输出一个提议，包含全部批次的变更项。每次校验后发 `batch {batch, final, errors, pending}`。
  - **待定引用：** 未带 `final: true` 的批次中，"引用了尚未提交的资源" 类错误（注册表中 `Pending` 的项：对象、角色、视图、审批、脚本、流程、应用级动作、流程调用的能力 "… 不存在"，以及视图 `actions` 引用尚未提交的对象级动作 "… 不是对象 … 的流转或动作"）列在 `pending`，不计为错误、不消耗修复轮次；`final: true` 的批次与本轮结束时它们是错误。
  - **修复轮次：** `fixRounds` 只计 "修改了上一次校验中出错资源的提交"（发 `fix_round {round, errors}`，`errors` 为上一次校验的错误数）；只新增其他资源的批次不计。修复轮数达到 `assistant.max_fix_rounds`（`platform.setting`，默认 5，范围 0–5）后，再修改出错资源的提交被拒绝（`conflict`），**不涉及出错资源的其余批次仍可提交**，使整套应用的生成不因修复上限而中断。
  - 新建应用（14.3.1 第 8 部分）时每批结果附 `incomplete`：按 "完整应用" 的定义（第 14.4 节：至少一个对象；每个对象有 `Form` 与 `type: table` 的 `View`；至少一个非 admin 角色；有 `Navigation` 且覆盖全部对象）尚缺的各项。
  - **完整应用的判定只有一个实现（ADR-039）：** `assistant.CompleteAppGaps` 返回各缺项 `{problem, hint}`；每批结果的 `incomplete`、自动续写、提议的 `incomplete` 与评测断言 `complete_app`（第 14.4 节）都取自它，评测的失败消息逐项等于平台给出的缺项。交给模型的说明（每批结果的 `instruction`、续写说明）逐项写出 "缺项：修正指引"，例如 "导航未覆盖对象 contact：请在 Navigation/main_nav 的 spec.items 中为其添加入口 {view: contact_table}"（该对象已有 table 视图时给出视图名，否则 `{object: <对象名>}`），导航缺项另附一次 "Navigation 每个应用只有一个，重新提交时给出包含已有菜单项的完整 YAML"。
  - **`final: true` 不能结束不完整的新应用：** 带 `final: true` 的批次后新建应用仍不完整时，`instruction` 说明 "你设了 final: true，但新建应用尚不完整，本轮还不能结束" 并列出缺项与指引；模型随后以文本结束时照常自动续写。
- **自动续写（ADR-035）：** 模型以文本结束本轮（非截断、非追问）、本轮调用过 `propose_changes`，且 (a) 候选仍有错误（含待定引用）而修复轮数未用尽，或 (b) 新建应用尚不完整时，平台在对话中追加一条平台说明（用户角色的文本消息，内容块标记 `note`，不显示为界面上的用户消息，也不作为历史裁剪的起点）："【系统说明】你以文本结束了本轮，但提议还不能交付……"（列出带修正指引的错误与尚缺的部分，要求继续用 `propose_changes` 提交，最后一批设 `final: true`），发 `continue_round {round, max, reason: errors|incomplete}`，随后继续本轮。自动续写（含下述输出截断）每轮至多 `Limits.MaxContinueRounds` 次（服务常量，默认 6），与修复轮次分开计数；达到上限后本轮按原样结束。一轮中的模型调用次数上限为 24（`Limits.MaxModelCalls`）。
- **调用次数用尽时继续修复/补齐新建应用（ADR-039）：** 模型调用次数达到上限时，若本轮已有提议、且（a）候选仍有可修复的校验错误且修复轮数未用尽（发 `continue_round {reason: errors}`），或（b）新建应用尚不完整（发 `continue_round {reason: incomplete}`），或两者同时存在（reason 为 `errors`），且续写次数未用尽，计为一次自动续写：在最后一条工具结果之后追加平台说明（"本轮的模型调用次数已用尽，但提议还不能交付，为完成本轮再继续一次……"并逐项列出带修正指引的错误与缺项，要求直接调用 propose_changes 修正/补齐、最后一批设 `final: true`）再调用一次模型；每次消耗一次续写，因此一轮的模型调用至多 `MaxModelCalls + MaxContinueRounds` 次。续写也用尽时本轮以 `limit` 结束，结束说明列出尚缺的部分："（已达到本轮模型调用次数上限，新建应用尚缺：…；请继续对话让 AI 补完。）"。
- 本轮结束时仍有错误：仍输出提议，`validation.errors` 非空；界面在提议顶部显示 "有 N 个问题未能自动修复"，提供 "继续修复"（发送一轮固定消息）与 "仍然接受"（接受后草稿 `valid = false`，测试版不更新，第 6.20.2 节）。
- 警告（`severity = warning`）不触发修复，随提议展示。
- **输出截断（ADR-032、ADR-035）：** 模型回复的停止原因为 `max_tokens`（Anthropic `stop_reason = max_tokens`、OpenAI 兼容 `finish_reason = length`；后者即使已有工具调用片段也不视为 `tool_use`）时，无论截断在文本还是工具调用参数中途：
  - 回复中的工具调用（参数不完整）**不执行**，也不进入历史；历史中的这条助手消息只保留文本（没有文本时为占位说明 "（输出达到单次上限被截断）"），已流式输出的文本照常显示。
  - 续写次数未用尽时，计为一次自动续写（不消耗修复轮次），发 `continue_round {round, max, reason: truncated}`，并追加平台说明："【系统说明】你的上一条回复超过单次输出上限（N tokens）被截断，其中未完成的工具调用没有执行。请把变更拆成多次较小的 propose_changes 依次提交，每次不超过约 X 个资源……最后一批设 final: true……"，随后继续本轮。
  - 续写次数已用尽时，本轮以错误结束：`unavailable`、`retryable = false`，消息 "模型单次输出超过上限 N tokens（已分步重试 k 次仍被截断）：请让管理员调大 AI 模型页的"单次输出上限"，或分步描述需求"；已完成的步骤照常保存（第 14.5.2 节），本轮已形成的提议照常输出（下述 "形成提议后出错"）。
- **非法工具参数（ADR-036）：** 模型给出的工具调用参数（OpenAI 兼容为流式拼接后的 `arguments` 文本，Anthropic 为拼接后的 `input_json_delta`）在解析回复时校验：
  - 空串视为 `{}`；合法的 JSON 对象原样使用。
  - 宽松修复只有一种：第一个 JSON 值是对象、其后只多出括号、引号、反斜杠、反引号与空白时，去掉这些尾部字符后使用；修复结果必须是合法的 JSON 对象。其后还有其他内容（例如相连的第二个对象、说明文字）时不修复。
  - 其余情况（多余的反斜杠、未闭合、尾部有其他内容、不是对象等）**不执行**该调用。内容块以合法形式保存与传回模型：`input` 为 `{}`，`invalidInput` 为原始文本（超过 2000 字节时截断并加 "…"），`inputError` 为中文解析错误（字节位置与该处前后约 40 字节的片段）。交给模型的 `tool_result` 为 `invalid_input` 错误："工具 X 的参数不是合法的 JSON 对象，本次调用没有执行，请修正后重新调用。参数不是合法的 JSON：第 N 字节附近（…）：…"，`hint` 提示检查引号与反斜杠转义、括号闭合、对象之后的多余字符，内容较多时分多次较小的调用提交。界面上该调用显示为失败（`tool_call` 的 `args` 为 `{}`，`tool_result {ok: false, error}`）。
  - 同一次模型回复中有非法参数的调用时计为一次自动续写（不消耗修复轮次，不另发 `continue_round`：失败的 `tool_result` 已说明原因）；续写次数已用尽时本轮以 `stopReason = limit` 结束（追加说明 "（模型多次给出无效的工具参数，已停止本轮，请继续对话。）"），已形成的提议照常输出与保存。
  - 任何模型输出都不得使本轮保存失败：发给模型、写入流式事件与保存前，不是合法 JSON 的工具参数一律替换为 `{}`（保存前兜底同样附 `invalidInput` / `inputError`）。

- **形成提议后出错（ADR-037）：** 本轮已调用过 `propose_changes`（已形成提议，且本轮不是以追问结束）后，续写、修复或后续批次中的模型调用出错（HTTP 4xx/5xx、超时、流中断、单事件超限、截断续写用尽等）或本轮其他步骤出错时，已累积的生成不丢弃：
  - 已累积的候选照常作为提议输出（`proposal` 事件、消息中的 `proposal` 片段）：`validation` 为最后一次候选校验的诊断，新建应用附 `incomplete`（尚缺的各项），`interrupted` 为中断本轮的错误（统一错误结构）；消息末尾追加一段文本 "（后续步骤出错，本轮未完成：<错误消息>。已形成的提议照常输出，[尚缺：…；]可以逐项接受，或继续对话让 AI 补完。）"（同时以 `text_delta` 输出）。
  - 本轮照常保存（`result` 的 `stopReason = error`、带 `error`，第 14.5.2 节），随后发 `done`；之后仍以错误结束本轮：适配器写出 `event: error`（原错误的 `code`、`message`、`retryable`，`hint` 追加 "本轮已形成的提议已输出并保存，可以逐项接受，或继续对话让 AI 补完"）。非流式请求返回该错误，提议可通过 `conversation.get` 查看。
  - 提议与正常结束时一样可逐项接受（第 14.3.3 节）；用户继续对话时历史完整（出错的模型调用不进入历史）。
  - 本轮尚无任何候选（没有调用过 `propose_changes`）时只返回错误，不输出提议，也不发 `done`。

### 14.3.3 提议与逐项接受

- 提议中的每个变更项对应一个资源（`kind` + `name`），带 `before` / `after` 的完整 YAML、变更类型与分组（数据模型：`Object`；权限：`Role`；流程：`Workflow`、`Approval`、`Action`、`Script`、`Posting`、`Conversion`；界面：`Form`、`View`、`Navigation`；设置：`Application`；集成：`Prompt`、`Connector`）。
- **依赖：** 助手适配层用 DSL 引用分析（第 5.16 节第 5 步的同一实现）计算每项的 `requires`（例如新视图依赖新对象、流转依赖新审批、审批条件依赖修改的对象；对已存在资源的名字引用不构成依赖，只有修改的对象会被引用方依赖，第 19 章）。界面勾选一项时自动勾选其依赖并提示，取消勾选一项时一并取消依赖它的项。
- **接受：** 界面以接受项的 `after`（新增、修改）与 `remove`（删除）调用 `<app>.dsl.draft.save`，`ifContentHash = 提议的 baseContentHash`。返回 `conflict`（草稿在此期间被他人或其他标签页修改）时，提议标记为 "已过期"，界面提供 "基于最新草稿重新生成"（发送一轮固定消息）。部分接受产生的草稿仍按正常规则校验，`valid = false` 时界面提示并提供 "让 AI 修复"。
- **接受状态无需存储：** 某项 "已接受" 等价于当前草稿中该资源的文本哈希等于该项 `after` 的哈希（删除项：草稿中不存在该资源），界面据此显示状态，刷新后仍正确。
- 每轮只有最新的提议可操作；`baseContentHash` 与当前草稿不一致的旧提议只读显示。

### 14.3.4 撤销

- **逐项撤销（相对正式版）：** 构建工作室的变更清单（第 12.11.3 节）对每个草稿中已变更的资源提供 "撤销"，调用 `<app>.dsl.draft.revert`（第 5.17 节），把该资源恢复为正式版内容。
- **撤销本次接受：** 提议上的 "撤销接受" 以接受项的 `before`（新增项为删除）调用 `draft.save`（带 `ifContentHash` = 接受后的草稿哈希），恢复到接受前；草稿此后又被修改时返回 `conflict`，只能逐项撤销。
- 草稿保存与撤销都会触发测试版同步；测试版不保留草稿历史（试用数据保留）。

## 14.4 质量保障

- 评测集 `test/fixtures/assistant/*.yaml`（`base/` 下为共用的初始 DSL）：每个用例包含初始 DSL、需求描述、期望结果的断言（例如 "存在名为 X 的流转"、"规则在给定样例上求值为 false"）。
- 更换模型或修改提示词时运行评测集，通过率低于基线时不得合并。
- 初始评测集至少 50 个用例，覆盖：新增字段、枚举、校验规则、公式、汇总、状态机、审批、自动化、角色权限、视图。
- v2 增加 "新建应用" 评测集 `test/fixtures/assistant/create/*.yaml`（至少 20 个，覆盖第 14.8 节 12 个模板对应的需求描述及 8 个模板之外的需求）：断言一次对话（允许 ≤ 1 轮追问，追问以评测用例中预置的回答作答）内产出**无 error** 的提议，且包含所需对象、至少一个非 admin 角色、每个对象的表单与列表视图、覆盖全部对象的导航菜单（断言 `complete_app`，与平台续写所依据的判定为同一实现 `assistant.CompleteAppGaps`，14.3.2）；对模板对应需求另断言关键对象与审批存在。自动修复循环的平均轮数作为指标记录。

## 14.5 会话、能力与流式输出

### 14.5.1 能力

全部为 P1、`Tier = hidden`、`Expose = {UI: true}`（第 10.4.2 节），能力级授权同 `<app>.assistant.chat`（在该应用中有任一有效角色，第 8.11 节）。会话只对本人可见：其他用户或其他应用的会话一律返回 `not_found`。

| 能力 | 类别 | 输入 | 输出 |
|---|---|---|---|
| `<app>.assistant.chat` | mutation（`RateHeavy`，幂等） | `{conversationId?, message, mode?, allowDataQuery?, allowTestWrites?, answers?, idempotency_key?}`；`mode` 为 `build`（默认，构建助手）或 `data`（数据问答，14.10；与 `allowTestWrites` 同时给出时 `invalid_input`）；`conversationId` 省略时新建会话（标题取消息前 50 个字符）。v2：`answers: [{questionId, choices: [string], other?}]` 回答上一轮的 `question`，助手把它转为用户消息文本；`message` 可为空串（只有 `answers` 时） | 整轮回复 `{conversationId, message, stopReason, usage}`；流式时见 14.5.3 |
| `<app>.assistant.status` | query | `{}` | `{configured, model?}`（14.2） |
| `<app>.assistant.conversation.list` | query | `{limit?}`（默认 50，上限 200） | `{items: [{id, title, createdAt, updatedAt}]}`，按 `updatedAt` 降序 |
| `<app>.assistant.conversation.get` | query | `{conversationId}` | `{id, title, createdAt, updatedAt, messages: [Message]}` |
| `<app>.assistant.conversation.delete` | mutation（幂等） | `{conversationId, idempotency_key?}` | `{deleted: true}`；不影响已保存的草稿与已发布的 DSL |

- **Message**（界面消息）：`{id, role: user | assistant, createdAt, parts}`。每个轮次对应两条：用户消息（一个 `text` 片段）与助手的整轮回复。`id` 为 `<conversationId>:<seq>`（助手回复取本轮最后一条存储消息的序号）。
- **parts**：`{type: "text", text}`；`{type: "tool_call", id, tool, args, ok?, result?, error?, confirmation?}`（`tool` 为去掉 `<app>.` 前缀的能力 ID，如 `dsl.draft.validate`，内部工具为 `propose_changes` / `ask_user` / `capability_describe` / `template_get`；界面的工具调用卡片按业务语言显示名称（例如 `dsl.draft.plan` → "评估发布影响"，未知工具显示 "调用平台能力"），结果带 `summary` 时直接显示摘要，内部工具名、参数与原始结果只在折叠的技术详情中（ADR-040）；`result` 为工具结果值，超过单个工具结果上限 64 KB 时省略；`error` 为统一错误结构；`confirmation` 见 14.5.3）；`{type: "proposal", proposal}`；`{type: "question", questions: [{id, text, options?, multiple?, allowOther?}]}`（v2）。
- **proposal**（v2，第 14.3 节第 ⑦ 步）：`{id, summary, baseContentHash, candidateHash, items: [{id, kind, name, resourceId?, title, group: model|permission|flow|ui|settings|integration, change: added|modified|removed, before?, after?, afterHash?, requires: [itemId]}], validation: {errors: [{resource?, line?, column?, message}], warnings: [...]}, plan, fixRounds, publishCapability, incomplete?, interrupted?}`。`id` 为 `<conversationId>:<seq>`；`baseContentHash` 为生成时的草稿（无草稿时为发布版本）哈希；`plan` 与 `<app>.dsl.draft.plan` 对候选的输出一致（原样）；`before` / `after` 为资源完整 YAML（v2 必须提供，删除项无 `after`）；`validation` 为最后一次候选校验的诊断（`resource` 为 `<Kind>/<name>`）；`incomplete` 为新建应用按 "完整应用" 的定义（第 14.4 节）尚缺的各项（完整时省略）；`interrupted` 为形成提议后中断本轮的错误（ADR-037，正常结束时省略），界面在提议卡片中显示 "生成未完成" 与原因，并提供 "继续生成"。一轮中调用过 `propose_changes` 才有提议；有 `question` 时没有提议。发布由用户在界面点击，以本人身份调用 `publishCapability`（`<app>.dsl.publish`），走正常确认流程。

### 14.5.2 会话存储与并发

- 会话与消息存于 `platform.assistant_conversation` / `assistant_message`（第 4.5.8 节）。消息按提供方无关的内容块保存，用于下一轮的历史（发送给模型的历史最多 60 条，且从一条用户文本消息开始，不切断工具调用与结果的配对）；每轮最后一条消息的 `result` 保存本轮结果，`conversation.get` 据此还原整轮回复。
- 只有至少完成一次模型调用的轮次才保存；出错的轮次也保存已完成的步骤（`result` 带 `error`），保持历史一致；本轮已形成提议时 `result` 中含该提议（第 14.3.2 节 "形成提议后出错"）。
- 保存本轮失败（并发冲突与会话已删除之外的原因）时返回 `unavailable`（`retryable = true`，"本轮对话保存失败，结果未保存，请重试：…"），不以 `internal` 结束（ADR-036）。
- **并发轮次：** 同一会话的两个轮次并发执行时，保存时锁定会话行（`SELECT … FOR UPDATE`）并比较消息数；后保存的轮次不写入，返回 `conflict`（`retryable = true`，"该会话中有其他消息正在处理"）。模型调用期间不持有数据库事务或行锁。
- **幂等：** chat 的 `idempotency_key` 按（用户、应用）查找：执行前已有保存的结果时直接重放（`Replayed`，HTTP 响应头 `ZeoKeel-Replayed: true`），包括不带 `conversationId` 的新建会话重试（不会重复建会话）；并发的同键重试由保存时的 advisory lock 串行化，后完成者返回先完成者的结果。只有成功的轮次记录幂等键。
- 每日 token 用量见第 4.5.6 节（`kind = assistant_tokens`）。

### 14.5.3 流式输出协议

`<app>.assistant.chat` 在请求头 `Accept: text/event-stream` 时以 SSE 输出（HTTP 适配器的通用规则见第 10.11 节）。handler 经 `contract.StreamSinkFrom(ctx)` 输出下列事件（data 为 JSON 对象）：

| 事件 | data | 时机 |
|---|---|---|
| `conversation` | `{conversationId, title}` | 第一个事件，在列出能力、构建提示之前发出（ADR-481）；新会话时 `conversationId` 为新分配的 ID（会话在本轮保存时才写入）。客户端在首个事件到达前点 "停止" 时，等到这个事件（最多 3 秒）再中止，以便拿到会话 ID |
| `text_delta` | `{delta}` | 模型文本增量；达到限额等停止说明也以一个 `text_delta` 输出 |
| `tool_call` | `{id, tool, args}` | 每次工具调用之前；`tool` 为去掉 `<app>.` 前缀的能力 ID |
| `tool_result` | `{id, ok, result?, error?, confirmation?}` | 工具调用之后；`id` 与 `tool_call` 对应。工具返回 `confirmation_required` / `confirmation_pending` 时带 `confirmation: {confirmationId, confirmUrl, expiresAt}`（与 428 响应顶层的确认字段一致，第 10.6.3 节），由用户在同一浏览器会话的确认页完成 |
| `proposal` | `{proposal}` | 本轮正常结束且有提议时；形成提议后出错时同样输出（`proposal.interrupted` 为错误，ADR-037） |
| `question` | `{questions}` | v2：本轮以追问结束时（与 `proposal` 互斥） |
| `fix_round` | `{round, errors: n}` | v2：模型提交了对出错资源的修改（一轮自动修复，14.3.2），界面显示 "正在修复第 n 轮（m 个问题）"。（ADR-032 时期的 `truncated` 字段不再发出，界面仍兼容） |
| `batch` | `{batch, final, errors, pending}` | ADR-035：一次 `propose_changes` 已校验（分批提交的第 n 批），界面显示 "分批生成中：已提交第 n 批" |
| `continue_round` | `{round, max, reason: truncated\|errors\|incomplete}` | ADR-035：平台追加说明要求模型继续本轮（输出截断、以文本结束但仍有错误、新建应用不完整），界面显示 "继续生成（第 n 次）" |
| `done` | `{messageId}` | 本轮已保存；`messageId` 为整轮回复的 `id`。形成提议后出错时也发出（之后是 `event: error`） |

- 之后由适配器写出结束事件：成功时 `event: result`（data 为与非流式相同的整轮回复），失败时 `event: error`（统一错误结构，例如模型服务出错 `unavailable`、并发轮次 `conflict`）。助手本身不输出 `error` 事件。形成提议后出错时事件序列为 `… proposal, done, error`：界面保留提议卡片（可接受），错误提示显示在其下方（ADR-037）。
- 第一个事件之前就失败（参数错误、"助手未配置"、每日 token 上限、会话不存在）或幂等重放时，响应为普通 JSON（第 10.11 节），客户端按 `Content-Type` 区分。非流式请求直接返回整轮回复，界面可把它转换为同样的事件序列。
- 流开始后适配器每 15 秒写一个心跳注释行 `: ping`（第 10.11 节）。
- 客户端断开不中止本轮：本轮继续执行并保存，用户可通过 `conversation.get` 查看结果。

## 14.6 新建应用向导（v2）

路由 `/new`（第 12.2 节）。五步，每一步的状态都可从服务端还原（关闭页面后从工作台 "构建中" 卡片回到向导当前步骤）：

| 步骤 | 界面 | 调用 | 完成条件 |
|---|---|---|---|
| ① 描述需求 / 选模板 | 大输入框 "需求描述"（配置 AI 时为主；许愿式占位 "想要一个什么样的系统？像跟同事交代工作一样说出来。例如：……"，下方说明 "表单、审批、报表、权限、数据结构都由 AI 搭好，你只需逐项确认。"，ADR-047）；下方 "或从模板开始"：模板芯片（单选，选中态为主色浅底 + 对勾，`aria-pressed`）；其下弱化文字链接 "浏览模板库"（配置 AI 时不再提供 "从空白分步搭建" 主入口，手工分步仅作为未配置 AI 时的兜底，`/new?mode=steps` 深链接保留）。选中模板时把该模板的对象预填进描述框（"基于<模板标题>：<对象标题>、…"，取 `platform.template.list` 的 `objectTitles`）——只在描述框为空或仍是上一个模板的自动文本时覆盖，取消选择时清除自动文本；用户自己写的描述不被覆盖。**应用名称与标识默认自动生成**（ADR-555）：名称取模板标题或需求描述的第一个短句（最长 24 字，空描述回退 "未命名应用"），标识优先取模板名（合法且未占用），否则回退到 `app` + 5 位随机小写字母数字；两者收进默认折叠的 "应用名称与标识（可选）" 高级区，展开后可自定义；模板预填标识冲突时自动回退随机标识，自定义标识仍即时校验格式、保留名与重复（`conflict` 字段错误） | `platform.template.list`；"开始构建" 调用 `platform.app.create {key, name, description, template?, stage: "draft", origin?: "ai"}`（走 AI 生成路径时带 `origin: "ai"`）（第 6.19.1 节），等待 `status = active`（轮询 `platform.app.get`，通常数秒） | 应用已创建 |
| ② AI 生成与追问 | 左侧对话（`packages/assistant`），右侧 `ChangeList`。首轮消息由向导自动发出：需求描述（选了模板时为 "基于模板 <名> 调整：<描述>"，没有描述时直接进入 ③）。追问以 `QuestionCard` 呈现；提议出现后默认全选，"全部接受" 为主操作 | `<app>.assistant.chat`；`<app>.dsl.draft.save` | 草稿存在且 `valid = true` |
| ③ 可视化预览 | 四个标签：对象关系图（`designer` relations，只读，可点对象看字段）、表单预览（`renderer` 以草稿生成的预览 manifest 渲染每个对象的表单，不连数据）、列表预览（列与筛选，示例行为空）、流程图（审批与自动化的只读流程图）。每个预览旁有 "让 AI 修改这里"（预填对话） | 前端从 `<app>.dsl.draft.get` 的 `content` 生成预览 manifest（`packages/renderer` 的 `manifestFromDsl`，按应用管理员视角，不经后端） | 用户点击 "下一步：试用" |
| ④ 在测试版中试用 | 测试版状态（同步中 / 就绪 / 受阻 + 原因）；"生成示例数据"（规则，每对象 20 条）与 "让 AI 生成更真实的数据"（配置 AI 时）；"打开测试版 ↗"（新标签页 `/t/<key>/`）；"邀请同事试用"（选人 + 选角色）；角色视角说明 | `<app>.testenv.get` / `seed`；`<app>.role.bind`（`Env = test`）；`<app>.assistant.chat {allowTestWrites: true}` | 测试版 `ready` 且已同步当前草稿 |
| ⑤ 发布到正式版 | 与构建工作室 "发布" 页相同（第 6.20.7 节）：差异、计划与风险、测试状态、外部副作用提示；发布后 "邀请使用者"（选人 / 部门绑定正式版角色、"从测试版复制成员"）与 "复制应用地址" | `<app>.dsl.draft.plan`、`<app>.dsl.publish`、`<app>.migration.get`、`<app>.role.bind` | 迁移完成，`launched_at` 已设置；向导结束并跳转到构建工作室概览 |

- 从 ② 起，向导顶部有 "稍后继续"（回工作台）与 "放弃此应用"（界面内二次确认对话框后直接调用 `platform.app.discard`，无需人工确认页，第 6.20.8 节、ADR-029）。
- 向导当前步骤由状态推导，不另存：未发布且无草稿 → ②；草稿有效但测试版未同步 → ③ / ④；`launched_at` 非空 → 向导已完成。用户手动停在 ③ 的情况由前端在个人偏好 `wizard.<key>.step` 中记住。
- 选模板且不需要修改时，② 可直接 "跳过"：模板 DSL 已是草稿（`stage: draft` 时保存为草稿，第 6.19.1 节）。

## 14.7 分步构建（未配置 AI 时的兜底，v2）

路由 `/new?mode=steps`；配置 AI 时不在主路径展示手工分步入口（新建向导与首页的 "从空白分步搭建" 链接仅在未配置 AI 时显示，ADR-555），模板库页的主操作改为 "用 AI 创建"。步骤 ① 与 14.6 相同（不填描述也可），② 被替换为下列五个子步骤，每个子步骤嵌入 `packages/designer` 的对应设计器，保存即写草稿（`draft.save`）并触发测试版同步：

| 子步骤 | 内容 | 最少要求（"下一步" 可用的条件） |
|---|---|---|
| 1 对象 | 新增业务对象（名称、显示名、说明、图标）；可从 "常用对象" 片段库插入（客户、联系人、员工、产品、供应商、附件清单等，片段来自模板） | ≥ 1 个对象 |
| 2 字段 | 每个对象的字段：类型选择器按业务语言分组（文本、数字与金额、日期、选项、人员与部门、关联其他对象、附件、计算）；必填、默认值、校验（常用规则模板：手机号、金额 > 0、结束日期晚于开始日期） | 每个对象 ≥ 1 个非系统字段 |
| 3 角色权限 | 角色列表（预设建议：使用者、管理者、只读）；权限矩阵（对象 × 查看 / 新建 / 编辑 / 删除，数据范围：本人 / 本部门 / 下属 / 全部） | ≥ 1 个非 admin 角色（可跳过，跳过时只有应用管理员可用） |
| 4 流程 | 可选：为对象加状态（状态机向导）、审批（单人 / 会签 / 条件分支向导）、自动化（"当……时，通知 / 更新 / 新建……" 句式编辑器）、定时提醒 | 无（可跳过） |
| 5 页面 | 每个对象的列表列、表单分组（拖拽）、看板 / 日历 / 仪表盘（可选）；导航菜单（默认按对象生成）；外观（`branding`） | 无（默认生成） |

之后进入 14.6 的 ③–⑤。每个子步骤右上角有 "查看 YAML"（只读，高级用户可切到 DSL 编辑器）。配置 AI 后，分步构建的每一步旁都有 "让 AI 帮我完成这一步"（打开助手抽屉并预填消息）。

## 14.8 模板库（v2）

### 14.8.1 目录、元数据与分类

每个模板是 `dsl/templates/<name>/` 下的一套 DSL（目录格式同第 5.3.3 节导出格式）加元数据文件 `template.yaml`（不是 DSL 资源）与可选的 `samples/`：

```yaml
name: expense                 # = 目录名 = Application.metadata.name，符合应用 key 规则
title: 费用报销
summary: 员工在线提交报销，按金额分级审批，财务付款并归档     # ≤ 60 字符，卡片上显示
description: |                # 纯文本，详情页显示；说明适用场景、包含内容、如何调整（只写显示名，不写资源程序名，ADR-132）
  ...
category: finance             # 部门分类（见下表），一个
industries: [general]         # general | manufacturing | services | retail | construction，可多个
departments: [财务部]          # 可选：适用部门（显示用文本）；省略时 platform.template.list 的 departments 为分类显示名
tags: [审批, 报销, 付款]
icon: wallet                  # 前端图标库名
color: '#1A7F4B'              # 卡片与应用图标底色（模板的 branding.primaryColor 默认同此）
complexity: standard          # basic | standard | advanced
screenshots:                  # 截图位：生成到被忽略的前端静态资源目录 web/apps/console/public/template-shots/<name>/（PNG，不入库）
  - {file: list.png, caption: 我的报销, page: views/expense_claim_mine}   # page：截图生成脚本打开的站点页面
  - {file: form.png, caption: 填写报销单, page: objects/expense_claim/new}
  - {file: approval.png, caption: 审批, page: approvals}
samples: true                 # 是否带 samples/<对象名>.yaml 示例数据（第 6.20.5 节）
```

- **模板外观**：每个内置模板都写 `Application.spec.branding`（第 5.4 节）：`primaryColor` 与 `template.yaml` 的 `color` 都取分类主题色（sales `#3358D4`、admin `#6E56CF`、finance `#1A7F4B`、procurement `#B54708`、hr `#C2255C`、it `#0E7C86`、project `#7C6A0A`、quality `#4B6478`，与白色对比度均 ≥ 4.5:1）；`logo` 为主题色单色线条 SVG 的 data URI；`navLayout` 显式写出（一级菜单 ≤ 7 项才用 `top`）；`home` 为 `todo` 或本应用视图；写站点标题与页脚。审批条件中模板自定的金额 / 天数阈值写进 `description`，并注明 "可在流程中修改"。`templates_test` 检查以上各项。
- **示例数据格式**（`samples/<对象名>.yaml`）：YAML 记录列表，键为字段 api_name。每个对象 10–30 条。
  - `_id`：可选的示例 ID（模板内唯一，`^[a-z][a-z0-9_]*$`），不写入；`ref` 字段写 `'@<_id>'`，`multiref` 写 `['@<_id>', …]`，指向目标对象的示例记录（写入时按依赖顺序先写被引用对象，再换成实际记录 ID）。
  - 相对时间（写入时按应用时区换算，使示例数据不过期）：`date` 写 `'$today'` / `'$today±N'`（N 天）；`datetime` 写 `'$now'` / `'$now±N[d|h|m]'`（省略单位为天）；按年度的 `integer` 字段可写 `'$year'` / `'$year±N'`（应用时区的年份）；也可写绝对值。
  - 人员字段只能写 `'$me'`（写入者）；`department`、`multiuser`、`file`、`multifile` 字段不写（ID 不可跨部署移植，由字段默认值或规则生成器补齐）。不写计算字段、汇总、自动编号、状态字段与系统列（记录一律以状态机 `initial` 新建）。
  - Go 包 `dsl/templates` 提供 `Samples`、`SampleRef`、`ResolveSampleValue`；`templates_test.go` 检查条数、引用、create 输入 Schema 与新建时的 CEL 校验规则，`test/e2e` 用真实二进制逐条写入。
- `platform.template.list` / `get`（第 10.13 节）读取元数据；`scope` / `scopeDetail` 由平台解析模板 DSL 计算（不手写，避免与 DSL 不一致）。截图文件缺失时前端显示该分类的插图，不报错。
- **截图**（ADR-026、ADR-451）：每个内置模板 3 张，PNG、1280×800（16:10）、单张 ≤ 200 KiB，作为前端静态资源随控制台构建进入二进制，由 `/template-shots/<name>/<file>` 提供（第 10.12 节 "前端静态资源"，不新增路由）。截图生成到被忽略目录 `web/apps/console/public/template-shots/<name>/`，**不入库**（仓库只保存代码）；缺失时前端显示分类插图。`page` 是截图对应的应用站点页面（相对正式版站点 `/a/<app>/`，路由见第 12.2 节）：`views/<视图>`、`objects/<对象>`（默认列表）、`objects/<对象>/new`（新建表单）、`objects/<对象>/:first`（示例数据中最早写入的一条记录的详情）、`approvals`（审批中心）；`ReadMeta` 校验格式，`templates_test` 在截图已生成时校验目标存在、文件存在且尺寸与大小合规、目录中没有未引用的文件（未生成时显式 skip）。截图由 `test/e2e/playwright` 的 `shots` 项目生成（`pnpm shots`，需要 `ZEOKEEL_E2E_BIN`）：独立部署（PG 19 容器）→ 建立经理用户（管理员的直属上级与部门负责人）→ 每个模板以 `stage: published`、`testEnv: true` 新建应用，经理在正式版中绑定全部业务角色 → `testenv.seed {perObject: 1}`（示例数据只写入测试版，第 6.20.5 节；只写 `samples/`，有跳过的记录即失败）→ 以管理员身份把测试版的示例记录按写入顺序、引用依赖用正式版的 `<app>.<obj>.create` 逐条写入正式版（普通的业务写入；引用换成正式版记录 ID，附件、计算字段、只读字段与状态字段不写）→ 在正式版按状态机把记录推进到不同状态（只走前进的流转，缺的必填字段按类型补齐；需审批的步骤由经理逐级批准，部分记录停在待审批）→ 按 `page` 打开正式版站点截图（`approvals` 以经理身份打开，其余以管理员身份）写入上述目录；首屏出现错误提示、空状态、空日历或 "测试版" 标记即失败。模板或界面变化后重新运行即可。
- `templates_test.go`（第 3.7 节）对每个模板额外检查：`template.yaml` 结构合法且 `name` 一致；DSL 通过全部校验且没有 warning 以外的诊断；每个对象有 `Form` 与 `table` 视图；至少一个非 admin 角色；`Navigation` 覆盖全部对象；`samples/` 中的记录能通过写入管道（集成测试）。

| 分类 `category` | 显示名 | 模板 |
|---|---|---|
| `sales` | 销售与客户 | `crm` |
| `admin` | 行政办公 | `oa`、`visitor`、`asset` |
| `finance` | 财务 | `expense`、`contract` |
| `procurement` | 采购与供应链 | `purchase`、`inventory` |
| `hr` | 人力资源 | `recruit` |
| `it` | IT 服务 | `itsm` |
| `project` | 项目管理 | `project` |
| `quality` | 生产与质量 | `inspection` |

### 14.8.2 每个模板的范围清单

每个模板都必须是完整可用的应用：对象（含字段、关联、校验、计算）、角色（含数据范围）、流程（状态机、审批、自动化或定时）、视图（列表，及看板 / 日历之一）、表单、报表（至少一个 `dashboard` 视图）、导航、`branding`、示例数据。下表是验收时逐项核对的最小范围（对象名为 api_name）：

| 模板 | 对象 | 角色 | 流程与审批 | 视图与报表 |
|---|---|---|---|---|
| `crm` 客户关系管理（已有） | `customer`、`contact`、`opportunity`、`opportunity_line`、`followup`、`contract` | `sales`、`sales_manager`、`sales_director` | 商机阶段状态机；大额商机审批；赢单自动建合同、通知；跟进提醒 | 商机看板、客户列表、销售漏斗与赢单金额仪表盘 |
| `oa` 行政办公（已有） | 请假、报销、用印 | 员工、部门经理、行政 | 请假 / 报销 / 用印审批流；结果通知 | 看板、日历、我的申请 |
| `expense` 费用报销 | `expense_claim`（报销单，明细金额汇总）、`expense_line`、`expense_category`、`payment` | `employee`（本人）、`dept_manager`（本部门）、`finance`（全部，付款）、`cfo`（只读全部） | 草稿 → 已提交 → 审批中 → 已批准 → 已付款 / 已驳回；审批：≤ 5000 部门经理，> 5000 再经 CFO；批准后通知财务；付款后通知申请人 | 我的报销、待付款列表、按月按部门费用仪表盘 |
| `purchase` 采购申请 | `supplier`、`purchase_request`、`request_line`、`purchase_order`、`goods_receipt` | `requester`、`dept_manager`、`buyer`、`finance` | 申请按金额分级审批；批准后自动生成采购订单草稿；到货验收后订单完成；逾期到货提醒（定时） | 订单状态看板、待验收列表、采购额按供应商 / 月仪表盘 |
| `asset` 固定资产 | `asset`（原值、已用月数、净值公式）、`asset_category`、`asset_assignment`（领用 / 归还）、`maintenance`、`stocktake`、`stocktake_line` | `asset_admin`、`employee`、`dept_manager` | 领用审批；归还更新资产状态；保修到期前 30 天提醒（定时）；盘点差异标记 | 资产台账、按状态看板、资产价值按类别 / 部门仪表盘 |
| `itsm` IT 工单 | `ticket`、`service_category`（含默认处理人）、`ticket_activity`、`kb_article` | `requester`（本人）、`agent`（分派给本人 + 所在组）、`it_manager`（全部） | 新建 → 已分派 → 处理中 → 待确认 → 已关闭（可重开）；按类别自动分派；SLA 超时提醒（定时）；关闭时请求人确认 | 我的工单、工单看板、SLA 与工单量仪表盘 |
| `project` 项目与任务 | `project`（任务完成率汇总）、`milestone`、`task`、`timesheet`、`issue` | `pm`（本人负责的项目）、`member`（参与的任务）、`executive`（只读全部） | 项目立项审批；任务状态机；任务逾期提醒（定时）；里程碑完成通知 | 任务看板、任务截止日历、项目进度与工时仪表盘 |
| `recruit` 招聘与入职 | `job_requisition`、`candidate`、`interview`、`offer`、`onboarding_task` | `hr`、`hiring_manager`、`interviewer`（只看分配给本人的面试） | 招聘需求审批；候选人 筛选 → 面试 → offer → 入职 / 淘汰；offer 审批；录用后自动生成入职任务清单 | 候选人管道看板、面试日历、招聘漏斗仪表盘 |
| `contract` 合同管理 | `contract`、`counterparty`、`payment_plan`（收付款计划，已收付汇总）、`performance_record` | `drafter`（本人）、`legal`、`finance`、`manager` | 合同审批（法务 → 财务 → 按金额分管领导）；到期前 30 天提醒（定时）；收付款逾期提醒 | 合同台账、即将到期列表、合同金额与回款仪表盘 |
| `inventory` 库存 | `item`（入库、出库数量汇总与当前库存公式、安全库存）、`warehouse`、`stock_in`、`stock_in_line`、`stock_out`、`stock_out_line` | `warehouse_keeper`、`requester`、`manager` | 出库领用审批；入库 / 出库确认后状态锁定；低于安全库存提醒（自动化 + 每日定时汇总） | 库存台账、低库存列表、出入库趋势仪表盘 |
| `visitor` 访客登记 | `visit`（预约）、`visitor`、`check_in` | `employee`（本人邀请的访客）、`reception`、`security`（只读当日） | 预约 → 被访人确认 → 到访签到 → 离开；到访时通知被访人；移动端友好的签到表单 | 今日访客日历、访客记录列表、访客量仪表盘 |
| `inspection` 质量巡检 | `inspection_plan`、`inspection_task`、`check_item`、`inspection_result`、`nonconformance` | `inspector`、`quality_manager`、`rectifier`（分配给本人的整改） | 按计划定时生成巡检任务（cron）；不合格项自动生成整改单；整改 待整改 → 整改中 → 待复核 → 关闭，关闭需复核审批 | 巡检任务日历、整改看板、合格率与问题分布仪表盘 |

### 14.8.3 从模板新建

- 向导中选择模板：`platform.app.create {template, stage: "draft"}`，模板 DSL 经组名与 key 改写（第 6.19.1 节）后成为草稿，测试环境随即同步；`origin = template:<名>`；示例数据可在测试版中一键生成（优先使用 `samples/`）。
- CLI / MCP 的 `platform.app.create {template}`（默认 `stage: published`）保持 v1 行为：直接发布模板。
- 构建者可在构建工作室中参考其他模板：AI 构建助手在用户提到某类业务时可读取模板目录摘要（14.3.1），但不直接复制整个模板，按需求生成。

## 14.9 AI 示例数据（v2）

- 入口：向导第 ④ 步与测试版站点提示条中的 "让 AI 生成更真实的数据"，发送一轮带 `allowTestWrites: true` 的对话（预填 "为每个对象生成 20 条符合本业务的示例数据"）。
- 助手根据对象结构与应用描述生成记录，以 `Principal.Env = test` 逐条调用测试环境的 `<app>.<obj>.create`（经完整调用管道与写入管道；限流按第 8.12 节，`RateHeavy` 对话一轮最多写入 200 条）；关联字段先写被引用对象并使用返回的 ID。
- 发送给模型的只有结构与描述，不含任何正式版业务数据（即使 `allowDataQuery` 为 true，生成示例数据的对话也不调用正式版的 `query`）。
- 与规则生成（`<app>.testenv.seed`，第 6.20.5 节）互补：规则生成快、无需 AI；AI 生成文本更真实。两者都只写测试版。

## 14.10 应用站点的数据问答（ADR-056）

面向应用的使用者：在应用站点中用自然语言问本应用的数据（"上月华东区签了多少合同"），助手查询后以数字或表格回答。与构建助手共用同一模块、能力与会话存储，以 `<app>.assistant.chat {mode: "data"}` 区分。

- **入口：** 正式版应用站点（`/a/:app`）顶栏的 "问数据" 按钮（第 12.3.5 节），只在当前用户可调用 `<app>.assistant.chat` 时显示（`assistant.enabled = false` 时能力不生成，入口隐藏）；测试版站点（`/t/:app`）与移动端不提供（数据问答只查询正式版）。打开右侧面板后先调用 `<app>.assistant.status`：`configured = false` 时显示 "AI 助手尚未配置，请联系平台管理员"（平台管理员另有 "前往配置" 链接到 `/admin/ai`），不显示输入框。空对话时给出 3 个按本应用对象生成的示例问题（点击填入输入框）。面板只有 "新对话"，不列历史会话。
- **权限：** 能力级授权为 "在该应用中有任一有效角色"（第 8.11 节），`status` 与 `conversation.*` 同 `chat`。每次查询都以当前用户身份（`ChannelAssistant`，第 14.1 节）经完整调用管道执行：行级范围、字段裁剪、共享与界面上直接查询完全相同，助手看不到、也答不出用户无权查看的数据。
- **工具集（`mode: "data"`）：** 只有当前用户有权调用的本应用 `<app>.<obj>.query` / `aggregate`（正式版）与 `ask_user`（澄清未达上限时）；没有 `propose_changes`、DSL / 迁移 / 测试版工具、`capability_describe`，也不读取 DSL、JSON Schema 与可调用能力索引。
- **系统提示词：** 数据问答的角色与回答规则（先用 `aggregate` 统计，需要明细时用 `query` 且只取所需的少量记录；数字直接回答，多行结果用 Markdown 表格（`| 列 | 列 |`），列名用字段显示名；用业务语言，不出现字段 api_name、能力名、记录 ID、过滤表达式；查不到时如实说明，不编造；说明结果只包含用户有权查看的数据）；今天的日期与时区（`server.timezone`，用于 "上月""本季度" 这类相对时间）；应用描述；本应用的对象与字段（取自各对象 query 能力的记录输出 Schema：字段名、显示名、类型、可选值的含义）。
- **界面呈现：** 回答按**受限 Markdown** 渲染（构建助手的回答同样适用，ADR-267）：支持标题、段落与换行、粗体 / 斜体 / 删除线、行内代码与围栏代码块（带 "复制"）、有序 / 无序 / 任务列表、引用、分割线、链接与裸 URL、表格（多行结果的 Markdown 表格渲染为表格，窄屏横向滚动）；**不渲染原始 HTML**（按文字显示），链接只接受 `http` / `https` / `mailto` 与站内相对路径（其它协议只显示文字），外部图片不加载、显示为链接，站内同源图片默认显示为链接、员工点击「显示图片」后按需加载（ADR-556）；查询与统计的工具调用卡片显示为 "查询数据" / "统计数据"，参数与原始结果在折叠的技术详情中（ADR-040）。
- **会话：** 与构建助手的会话存于同一张表（不区分模式）；继续会话时以本轮输入的 `mode` 为准。限额、每日 token 上限、幂等与流式输出同 14.5。

## 14.11 助理的三种形态（第 20.6.2 节，ADR-157、158）

本章前 10 节描述的是**构建助手**与**数据问答**——都属于"在某个应用里用 AI"。第 20 章引入第三种形态：**个人助理**，它不属于任何应用，是员工的日常入口。

| 形态 | 能力形态 | `assistant_conversation.kind` | 会话范围 |
|---|---|---|---|
| 构建助手（14.3–14.9） | `<app>.assistant.chat {mode: "build"}` | `app` | 绑定单个应用 |
| 数据问答（14.10） | `<app>.assistant.chat {mode: "data"}` | `app` | 绑定单个应用 |
| 个人助理（14.11–14.16） | `platform.assistant.personal.chat` | `personal` | 跨应用，`app = NULL` |

**三形态判定**（界面进入首页时按顺序判断，第 20.6.2 节）：

1. `assistant.enabled = false` → 现有形态（构建者工作台 / 门户），不显示助理入口
2. 用户无权使用个人助理 → 现有形态
3. 用户未表达偏好 → 首次进入显示**助理工作台**
4. 用户选择过默认视图 → 按偏好

**与既有能力的关系**：个人助理不复用 `<app>.assistant.chat`。它是独立能力，工具集来自用户有权调用的**所有**应用能力（第 20.4.2 节四轮过滤的第 ①、③ 轮），而不是某一个应用。会话存于同一张表，靠 `kind` 区分。

## 14.12 任务卡：从"一轮对话"到"把事做完"（第 20.3 节）

构建助手与数据问答都是**同步一轮对话**：用户发一句、模型答一句，HTTP 请求结束后就结束。个人助理要跑长任务（"整理上季度合同并发给法务"），需要**任务卡**。

| | 对话（14.1–14.10） | 任务卡（本节） |
|---|---|---|
| 生命周期 | 一个 HTTP 请求 | 可跨小时，关页面继续跑 |
| 状态 | 无（同步） | 状态机（第 20.3.4 节） |
| 预算 | 每日 token 上限 | 挂在任务上：模型调用次数、token、写操作数、截止时间 |
| 崩溃 | 全丢 | 从检查点恢复 |
| 并并行 | 不支持 | 每用户 3 个任务并行 |

**对本章既有约束的影响**：

- 现有的 `assistant.tokensPerDay` 每日限额**仍然生效**，作为最外层兜底；任务预算是在此之内的更小约束。**实现（2026-12-14，第三轮审计 H3）**：Agent 运行时经 `AgentRuntimeOptions.Quota` 注入 `assistant.PGStore` + `assistant.max_tokens_per_day`（按 `server.timezone` 自然日，与对话共享 `quota_usage`），模型调用前检查、响应后累加；达到上限时任务 `failed/budget_exhausted` 并提示“今日模型 token 用量已达上限”。**第七轮 H3 收尾**：改为原子预占/结算（`AgentQuotaAtomic`：`PGStore.ReserveTokens/SettleTokens` 单事务条件累加；预占 `maxTokens+prompt` 估算、响应后按实际 usage 调整；预占超限/读取/结算失败均失败关闭），避免并发超限与故障放行。
- 现有的 `assistant.maxFixRounds`、`assistant.maxModelCalls` 等参数对任务卡同样适用，但任务卡另有 `budget.maxModelCalls`（第 20.3.5 节）。**实现注**：运行时把未显式给 `budget.maxModelCalls` 的任务按默认 24 限制（与 `assistant.maxModelCalls` 默认值一致），显式值超过 24 也收敛到 24；尚未从 `assistant.maxModelCalls` 配置动态读取。墙钟默认 15 分钟/最长 2 小时按任务 `created_at` 锚定。
- **计费**：构建助手与数据问答按 `purpose = 'build'` / `'data'` 记 `usage_record`；任务卡按 `purpose = 'personal'` 或 `'skill'`。三者的价目都取自 `platform.model_price`（第 20.5 节）。**现有 `quota_usage` 继续作为每日 token 上限的计数器**，不迁移、不删除；从 A1 起新调用同时写入 `usage_record`（第 20.5.1 节）。**实现状态（2026-12-14）**：Agent 个人助理任务已接入 `usage_record`（`purpose=personal`/`skill`）；**构建助手/数据问答（`build`/`data`）也已接入**（`assistant.Options.Billing`：模型调用前预扣、响应后按实际 usage 结算、失败/取消按 0 释放；`TestChatBilling`；`usage_record.app/conversation_id/purpose=build|data`）；`quota_usage` 仍作为每日 token 上限计数器。**部署前置**：须先配置 `model_price` 与 org/dept/user 账户，否则助手调用失败关闭（`price_missing`/未配置账户）；`Billing==nil`（测试/未接线）不计费。
- **预算优先级**：任务卡的 `budget.maxModelCalls` 与 `assistant.maxModelCalls` 同时生效时**取更小者**；`assistant.tokensPerDay` 每日限额始终是最外层的硬约束，任务预算不能突破它。

## 14.13 授权：谁能让助理做什么（第 20.4.5 节，ADR-156、159）

现有约束不变：助手以 `ChannelAssistant` 调用，只在界面暴露的能力对它视为不存在（第 10.1.1 节）。任务卡改用 `ChannelAgent`（第 10.1.1 节新增），规则如下：

| 能力 `Confirm` | `origin = user_directive` | `origin = autonomous` |
|---|---|---|
| `none` | 直接执行 | 弹确认卡 |
| `human` | 确认 | 确认 |
| `critical` | 确认 + 重新认证 | 同左，助理不能代批 |

**`origin` 由服务端按消息来源判定**（落库在 `agent_task.origin`），模型无法影响：

- 用户在输入框直接发送的消息 → `user_directive`
- IM / 邮件 / Webhook / 文件 / 网页正文经服务端标记为外部内容 → 一律 `autonomous`
- **不能按"本轮有无用户消息"判断**：用户可以把一段 IM 原文粘进输入框提交，服务端看到的同样是"有用户消息"

**不论 origin 都不得免确认**：`VerbDelete`（删除类）与 `Risk >= high` 的能力一律要求确认——这与第 16.1 节"高风险操作仍需本人确认"一致。

**外部内容是不可执行数据**：以 `role: "external"` 注入，不置于指令位置；标记由服务端在接收时完成，不信任前端传入的 `role` 字符串（ADR-159）。

## 14.14 多 Agent 协同（第 20.3.10 节，ADR-155）

单个 Agent 处理复杂任务会不断膨胀上下文。第 20 章的做法是**主助理派活给子 Agent**：

| 角色 | 能否直写业务数据 | 说明 |
|---|---|---|
| 主助理 | **不能** | 只能派活、读黑板、发消息 |
| 子 Agent | 能，限 `allowedCaps` 内 | 任务结束即销毁 |

**三条约束（都是为了避免本章既有问题在 Agent 里放大）**：

1. **子 Agent 之间不直接对话**——会形成环形依赖、上下文雪球、冲突无仲裁。用**黑板**（`platform.agent_blackboard`）代替：只增不改、只读投影、单条目 ≤ 64KB、单任务 ≤ 1MB。
2. **子 Agent 不继承主历史**——只给 `goal` + `inputs` 引用。否则主助理 5000 token 传给 3 个子 Agent 就是 15000 token 重复计费（本章的 token 限额会立刻被打穿）。
3. **冲突三层**：计划期串行化（同对象 mutation 不并行）→ 执行期 `row_version` 乐观锁 → 重叠冲突升级给用户。

## 14.15 用户隔离运行时（第 20.2 节，ADR-148）

构建助手与数据问答**不执行用户代码**——工具调用都是能力调用。个人助理不一样，它要在沙箱里跑命令。

**与本章既有边界的关系**：本章 14.2 的模型接入、14.5 的 token 限额与幂等、14.9 的示例数据生成**全部不变**。沙箱是新增的执行环境，不是替代品。

- **准入**：通用运行时是部署可选的 P1 能力（第 1.2.1 节），默认关闭；`runtime.enabled = false` 时个人助理退回"只对话 + 调能力"模式，与构建助手的能力集合相同。
- **沙箱内的数据访问**：只能经 `zeokeel-call` 回平台走完整能力管道，权限 = 任务卡的 `allowedCaps`，**不是**用户的全部权限（第 20.3.11 节）。
- **出网**：完全开放但强制经平台代理，按主机聚合记录收发字节（第 20.2.6 节）。
- **安全边界**：容器逃逸面与隔离要求见第 16.7 节。

## 14.16 外部内容与提示注入（第 20.4.5 节，ADR-159）

本章已有的注入防线（14.10 的系统提示词规则、工具集裁剪、行级权限）针对的是"应用内的数据"。个人助理会读 IM、邮件、网页，注入面大得多，因此增加三条：

1. **来源标记在服务端**：外部内容在接收时打来源标记并落库，`origin` 由它决定。前端传的 `role` 字符串不可信。
2. **外部内容不触发"用户下令"分支**：外部内容驱动的任务一律 `origin = autonomous`，写操作弹确认卡。
3. **不向业务用户暴露内部词汇**（延续 ADR-132）：任务详情的时间线写业务动作（"查询了 237 条合同"），不写能力 ID、SQL、字段 api_name；技术细节收进折叠区。

### 14.16.1 消息来源枚举（`MessageSource`）

`origin` 的判定必须有**唯一的服务端可信来源**，否则第 1 条落不了地。来源不是由前端声明，而是由**接收路径**决定——每条进入助理的输入都带一个 `MessageSource`，随 `agent_task.source` 落库：

| `MessageSource` | 判定依据（服务端） | `origin` | 说明 |
|---|---|---|---|
| `console_input` | 浏览器会话 + `platform.assistant.personal.chat` 能力调用（`ChannelUI`），且 `Principal.UserID` = 会话用户 | `user_directive` | **唯一**产生 `user_directive` 的来源。用户在输入框键入并发送 |
| `console_paste` | 同上，但请求体带 `pastedFrom`（前端检测到粘贴事件并附上剪贴板 MIME / 来源 URL） | `autonomous` | 粘贴进来的内容**可能**是外部文本；无法验证真伪时按外部处理（宁可多一次确认） |
| `page_context` | 同上，`context` 字段由前端注入（第 20.6.4 节页面唤起） | `autonomous` | 当前记录 / 筛选条件属于**数据**，不是指令；不因"用户在应用页点击了问助理"就获得下令权 |
| `mcp_inbound` | `/mcp` 与 `/mcp/apps/{app}` 上由 Agent 任务触发的调用 | `autonomous` | 外部 MCP 客户端是外部主体，不允许它驱动"用户下令" |
| `inbound_webhook` | `/hooks/{app}/{name}`（第 11.10 节，ADR-081） | `autonomous` | 第三方回调 / 邮件网关推送 |
| `inbound_email` | `Inbound` 的邮件转单路径（ADR-082） | `autonomous` | 邮件正文是典型注入载体 |
| `im_message` | IM 渠道读到的消息（第 11.3 节的 IM 身份源） | `autonomous` | 他人发送的内容 |
| `file_content` | 应用附件、`<app>.file.get/read/download` 返回的内容、网页正文；任务执行中读取这类文件后也会追加（ADR-200）。员工本人工作区文件（`platform.assistant.file.*`）不追加（ADR-241） | `autonomous` | 来源不明的文件按外部处理 |
| `browser_page` | 浏览器插件读到的页面（第 20.6.5 节） | `autonomous` | |
| `skill_prompt` | 加载 Skill 时注入的 `spec.prompt`（第 20.4.7 节） | `autonomous` | Skill 作者不是当前任务的所有者 |
| `scheduled` | 定时触发的任务（无用户在场） | `autonomous` | 无"用户"可言 |
| `routine` | 员工定时任务到点（或员工在定时任务页 "立即运行"）创建的任务（第 21.13 节，ADR-252） | `autonomous` | 员工事先设定、到点无人在场：写操作一律审批卡，命令每次先问，"总是允许" 与会话级命令规则都不适用 |
| `sandbox_output` | 任务执行中**执行期间有出网**的沙箱命令输出（经出网代理取回的网页/接口内容；迁移 0020，ADR-200）。没有出网的命令输出由任务自己产生，不追加（ADR-241） | `autonomous` | 执行中追加；之后的命令先问员工，可选"本次对话内都允许"（ADR-242） |
| `external_tool` | 任务执行中读到的外部 MCP 工具（`platform.ext.*`）结果（迁移 0020，ADR-200） | `autonomous` | 执行中追加 |

**实现约束**：

- `MessageSource` **由接收入口写入，不由前端传值**。前端的 `role` / `origin` 字段一律忽略；`console_paste` 的 `pastedFrom` 只是"提示"，服务端即使收不到也按 `autonomous` 处理（失败的默认值落在安全侧）。
- 一个任务里若混有多种来源，**按最保守的取**：只要有一条 `autonomous`，整个任务的 `origin` 即为 `autonomous`（因为模型的后续行为可能由那条外部内容驱动）。这不影响已在 `user_directive` 下完成的回合。
- `agent_task.source` 存**全部**出现过的来源（`jsonb` 数组），不只是最终决定 `origin` 的那条——事故排查时需要知道"这条指令到底是哪来的"。
- 新增加盟入口（新的 IM 渠道、新的入站接口、新的文件来源）时**必须**在本表登记来源；没有登记的来源无法写入 `agent_task.source`（`CHECK` 约束），因此不会静默变成 `user_directive`。
