import type { DriftCheckOutput, McpStage } from '@zeokeel/api-client'

export const trashExpired = (purgeAfter: string, now = new Date()) => new Date(purgeAfter).getTime() <= now.getTime()

/** 漂移操作是否可用：accept 只接受非阻止性差异（托管索引定义不同）；有差异即可修复（第 6 章）。 */
export function driftActions(d: DriftCheckOutput): { accept: boolean; repair: boolean } {
  const any = d.differences.length > 0
  return { accept: any && !d.blocking && d.differences.every((x) => !x.blocking), repair: any }
}

/** 密钥名为 api_name 规则（第 00 章、第 4.6.2 节）。 */
export const isSecretName = (s: string) => s.length <= 48 && /^[a-z][a-z0-9]*(_[a-z0-9]+)*$/.test(s)

export interface AppMcpSettings {
  stage: McpStage
  exposure?: string
  [k: string]: unknown
}

function findApplication(v: unknown, depth = 0): Record<string, unknown> | undefined {
  if (!v || typeof v !== 'object' || depth > 6) return undefined
  if (Array.isArray(v)) {
    for (const x of v) {
      const r = findApplication(x, depth + 1)
      if (r) return r
    }
    return undefined
  }
  const o = v as Record<string, unknown>
  if (o.kind === 'Application') return o
  for (const x of Object.values(o)) {
    const r = findApplication(x, depth + 1)
    if (r) return r
  }
  return undefined
}

/** dsl.get 的 content 中 Application.spec.mcp（第 5.4 节）；stage 缺省为 readonly（第 10.9.3 节）。 */
export function appMcpSettings(content: unknown): AppMcpSettings | undefined {
  const app = findApplication(content)
  if (!app) return undefined
  const spec = (app.spec ?? {}) as Record<string, unknown>
  const mcp = (spec.mcp ?? {}) as Record<string, unknown>
  return { ...mcp, stage: (typeof mcp.stage === 'string' ? mcp.stage : 'readonly') as McpStage }
}

const ORDER: McpStage[] = ['off', 'readonly', 'write_confirm', 'write']

export function effectiveStage(app: McpStage, client: McpStage | undefined): McpStage {
  if (!client) return app
  return ORDER[Math.min(ORDER.indexOf(app), ORDER.indexOf(client))] ?? 'off'
}

/** mcp.client_policy（{clientId: {apps?, maxStage}}）中适用于 app 的项。 */
export function clientPoliciesFor(policy: unknown, app: string): Array<{ clientId: string; maxStage: McpStage }> {
  if (!policy || typeof policy !== 'object') return []
  const out: Array<{ clientId: string; maxStage: McpStage }> = []
  for (const [clientId, v] of Object.entries(policy as Record<string, { apps?: string[]; maxStage?: McpStage }>)) {
    if (!v?.maxStage) continue
    if (v.apps && v.apps.length > 0 && !v.apps.includes(app)) continue
    out.push({ clientId, maxStage: v.maxStage })
  }
  return out
}
