// 控制台 "AI 模型" 页（第 14.2.1 节）使用的能力类型：platform.system.status 的 assistant 段、
// platform.assistant.test、platform.settings.update 的批量形式（后端 internal/platform/assistantadmin.go、settingsbatch.go）。

/** platform.system.status 的 assistant 段。 */
export interface AssistantSystemStatus {
  /** 配置文件 assistant.enabled（为 false 时模块不加载，模型设置被忽略）。 */
  enabled: boolean
  /** 已启用且模型参数完整（与 platform.assistant.status 相同）。 */
  configured: boolean
  /** 今日全平台 token 用量（按 server.timezone 的自然日）。 */
  tokensToday?: number
  /** 每日 token 上限；0 表示不限。 */
  maxTokensPerDay?: number
}

/** 模型接入协议（ADR-520）：OpenAI Chat Completions 兼容、OpenAI Responses、Anthropic Messages。 */
export type AssistantProvider = 'openai_compatible' | 'openai_responses' | 'anthropic'

/** platform.assistant.test 的输入：省略的字段取已保存的设置；apiKey 省略时沿用已保存的密钥。 */
export interface AssistantTestInput {
  /** 测试已保存的某个模型（platform.ai_model.list 的 key）；省略为默认模型（ADR-279）。 */
  modelKey?: string
  provider?: AssistantProvider
  baseUrl?: string
  apiKey?: string
  model?: string
  /** 模型参数（ADR-520）：给出时替换已保存的参数（null = 不带参数）；省略时用已保存的。 */
  params?: Record<string, unknown> | null
}

/** platform.assistant.test 的输出：模型服务的错误以 ok = false 返回。 */
export interface AssistantTestOutput {
  ok: boolean
  model?: string
  latencyMs?: number
  reply?: string
  /** 当前生效的流式总超时上限（毫秒，security.outbound_max_stream_timeout，ADR-030）。 */
  streamTimeoutMs?: number
  error?: { code: string; message: string }
}

/** platform.settings.update 的批量形式：values 为普通设置，secrets 为密钥类设置的明文（一次确认、一个事务）。 */
export interface SettingsBatchUpdateInput {
  values?: Record<string, unknown>
  secrets?: Record<string, string>
}

export interface SettingsBatchUpdateOutput {
  /** 已写入的设置；密钥为 "***"。 */
  values: Record<string, unknown>
}
