import type { JsonSchema } from './json.ts'

/** /api/capabilities 中的一个能力（与 internal/httpapi 的 capabilityView 对应）。 */
export interface CapabilityInfo {
  id: string
  app: string
  kind: 'query' | 'mutation' | 'job'
  verb?: string
  title: string
  description: string
  inputSchema: JsonSchema
  outputSchema?: JsonSchema
  examples: Array<{ title: string; input: unknown; output?: unknown }>
  annotations: { readOnly: boolean; destructive: boolean; idempotent: boolean; openWorld: boolean }
  risk: 'low' | 'medium' | 'high' | 'critical'
  confirm: string
  reauth: boolean
  idempotent: boolean
  tier: string
}
