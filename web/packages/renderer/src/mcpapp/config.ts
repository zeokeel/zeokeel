// MCP Apps 页面配置（服务端 cmd/zeokeel/wire_mcpapps.go 的 mcpAppConfig 嵌入页面）与工具结果的展示（第 12.8 节）。
import { isRecord } from '@zeokeel/api-client'
import type { CallToolResult } from './bridge.ts'

export type McpAppKind = 'form' | 'approval'

export interface McpAppConfig {
  app: string
  /** MCP 工具名（提交时 tools/call 的 name）。 */
  tool: string
  /** 能力 ID。 */
  capability: string
  title: string
  /** form：create / update / 流转表单；approval：审批卡片（<app>.approval.decide）。 */
  kind: McpAppKind
  /** 工具输入的 JSON Schema。 */
  inputSchema: Record<string, unknown>
}

/** 页面配置所在元素的 ID（<script type="application/json" id="zeokeel-mcp-app">）。 */
export const CONFIG_ELEMENT_ID = 'zeokeel-mcp-app'

export function parseMcpAppConfig(text: string): McpAppConfig {
  const v: unknown = JSON.parse(text)
  if (!isRecord(v)) throw new Error('MCP Apps 页面配置不是对象')
  const { app, tool, capability, title, kind, inputSchema } = v
  if (typeof app !== 'string' || typeof tool !== 'string' || !app || !tool)
    throw new Error('MCP Apps 页面配置缺少 app 或 tool')
  if (kind !== 'form' && kind !== 'approval') throw new Error(`MCP Apps 页面类型无效：${String(kind)}`)
  if (!isRecord(inputSchema)) throw new Error('MCP Apps 页面配置缺少 inputSchema')
  return {
    app,
    tool,
    capability: typeof capability === 'string' ? capability : '',
    title: typeof title === 'string' ? title : tool,
    kind,
    inputSchema,
  }
}

export type ResultView = { ok: true; text: string; data?: Record<string, unknown> } | { ok: false; text: string }

export function resultView(r: CallToolResult): ResultView {
  const text = (r.content ?? [])
    .filter((c) => c.type === 'text' && typeof c.text === 'string')
    .map((c) => c.text)
    .join('\n')
  if (r.isError) return { ok: false, text }
  return r.structuredContent ? { ok: true, text, data: r.structuredContent } : { ok: true, text }
}

/** 表单初值：工具参数中输入 Schema 声明的属性（Schema 没有 properties 时原样保留）。 */
export function initialData(
  args: Record<string, unknown> | undefined,
  schema: Record<string, unknown>,
): Record<string, unknown> {
  if (!args) return {}
  const props = schema.properties
  if (!isRecord(props)) return { ...args }
  return Object.fromEntries(Object.entries(args).filter(([k]) => Object.hasOwn(props, k)))
}

export function decideArgs(
  taskId: string,
  decision: 'approve' | 'reject',
  comment: string,
): { taskId: string; decision: 'approve' | 'reject'; comment?: string } {
  const c = comment.trim()
  return c ? { taskId, decision, comment: c } : { taskId, decision }
}

const IDEMPOTENCY_KEY = 'idempotency_key'

/** 表单使用的 Schema：去掉 idempotency_key（第 10.7 节，由页面在提交时生成）。 */
export function formSchemaOf(schema: Record<string, unknown>): Record<string, unknown> {
  const props = schema.properties
  if (!isRecord(props) || !Object.hasOwn(props, IDEMPOTENCY_KEY)) return schema
  const { [IDEMPOTENCY_KEY]: _, ...rest } = props
  const out: Record<string, unknown> = { ...schema, properties: rest }
  if (Array.isArray(schema.required)) out.required = schema.required.filter((r) => r !== IDEMPOTENCY_KEY)
  return out
}

/** 提交参数：输入 Schema 声明了 idempotency_key 时每次提交生成新的键（同一次提交的重试由宿主处理）。 */
export function submitArgs(
  data: Record<string, unknown>,
  schema: Record<string, unknown>,
  newKey: () => string = randomKey,
): Record<string, unknown> {
  const props = schema.properties
  const { [IDEMPOTENCY_KEY]: _, ...rest } = data
  return isRecord(props) && Object.hasOwn(props, IDEMPOTENCY_KEY) ? { ...rest, [IDEMPOTENCY_KEY]: newKey() } : rest
}

/** randomKey：沙箱 iframe 可能不是安全上下文（没有 crypto.randomUUID），退回 getRandomValues。 */
function randomKey(): string {
  if (typeof crypto.randomUUID === 'function') return crypto.randomUUID()
  const b = crypto.getRandomValues(new Uint8Array(16))
  return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')
}
