// 自动化流程运行记录（<app>.flow.list / get / cancel，第 10.4 节，ADR-124）的前端逻辑。
import type { StatusTone } from '@zeokeel/ui'

/** flow.list 的状态筛选（后端 internal/workflow/caps.go）。 */
export const FLOW_STATUSES = ['running', 'waiting', 'completed', 'faulted', 'cancelled'] as const
export type FlowStatus = (typeof FLOW_STATUSES)[number]

/** flow.list / flow.get 的实例。 */
export interface FlowInstance {
  id: string
  workflow?: string
  status: FlowStatus | (string & {})
  /** 当前（或最后）所在的步骤名。 */
  position?: string
  waitingFor?: unknown
  error?: unknown
  input?: unknown
  startedAt?: string
  updatedAt?: string
}

/** flow.get 的步骤记录。 */
export interface FlowStep {
  seq: number
  position: string
  status: string
  startedAt: string
  error?: unknown
}

export interface FlowGetOutput {
  instance: FlowInstance
  steps: FlowStep[]
}

export const FLOW_STATUS_TONE: Record<string, StatusTone> = {
  running: 'processing',
  waiting: 'warning',
  completed: 'success',
  faulted: 'error',
  cancelled: 'neutral',
}

/** 运行中、等待中的实例可以取消（flow.cancel）。 */
export const canCancelFlow = (status: string) => status === 'running' || status === 'waiting'

/** 筛选条件 → flow.list 的输入（最多 100 条，新的在前）。 */
export function flowListArgs(f: { status?: string; workflow?: string }): Record<string, unknown> {
  return { limit: 100, ...(f.status ? { status: f.status } : {}), ...(f.workflow ? { workflow: f.workflow } : {}) }
}

/** 已发布定义（<app>.dsl.get 的 content）中的流程：名称 → 显示名（无标题时为名称），按出现顺序。 */
export function workflowTitles(content: unknown): Map<string, string> {
  const out = new Map<string, string>()
  const walk = (v: unknown, depth: number) => {
    if (!v || typeof v !== 'object' || depth > 6) return
    if (Array.isArray(v)) {
      for (const x of v) walk(x, depth + 1)
      return
    }
    const o = v as Record<string, unknown>
    if (o.kind === 'Workflow') {
      const meta = (o.metadata ?? {}) as Record<string, unknown>
      const spec = (o.spec ?? {}) as Record<string, unknown>
      if (typeof meta.name === 'string') {
        const title = typeof meta.title === 'string' ? meta.title : typeof spec.title === 'string' ? spec.title : ''
        out.set(meta.name, title || meta.name)
      }
      return
    }
    for (const x of Object.values(o)) walk(x, depth + 1)
  }
  walk(content, 0)
  return out
}

/** 实例或步骤的错误 → 一行文字：优先 message。 */
export function flowErrorText(err: unknown): string | undefined {
  if (err === null || err === undefined || err === '') return undefined
  if (typeof err === 'string') return err
  if (typeof err === 'object' && typeof (err as { message?: unknown }).message === 'string')
    return (err as { message: string }).message
  return JSON.stringify(err)
}
