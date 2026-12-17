// AI 首页（取消工作台后的 `/`，ADR-440、441）的纯逻辑：落地跳转、待办大数字条、下一步建议。
// 只依赖类型：路由入口（HomePage）引用本文件，不能把首页组件带进首屏。
import type { MePendingOutput, TodoCountOutput } from '@zeokeel/api-client'

/** `/` 的落地地址：一律进入 AI 首页；旧的 `?view=workbench` 丢弃，其余查询参数（如 `?ask=`）保留。 */
export function homeTarget(search: string): string {
  const p = new URLSearchParams(search)
  p.delete('view')
  const q = p.toString()
  return q ? `/assistant?${q}` : '/assistant'
}

export type TodoTileKey = 'approval' | 'cc' | 'external' | 'assistant'

export interface TodoTile {
  key: TodoTileKey
  count: number
  href: string
}

/**
 * 待办大数字条的四项：待我审批 / 抄送我的 / 外部系统（platform.todo.count.bySource）与助理等我回复
 * （platform.me.pending 的助理在等你 + 待你确认）。待办数未到时返回 undefined；pending 为 null 表示没有该能力。
 */
export function todoTiles(
  count: TodoCountOutput | undefined,
  pending:
    | { assistant: Pick<MePendingOutput['assistant'], 'count'>; confirmations: { count: number } }
    | null
    | undefined,
): TodoTile[] | undefined {
  if (!count || pending === undefined) return undefined
  const by = count.bySource ?? {}
  return [
    { key: 'approval', count: by.approval ?? 0, href: '/todo?source=approval' },
    { key: 'cc', count: by.cc ?? 0, href: '/todo?source=cc' },
    { key: 'external', count: by.external ?? 0, href: '/todo?source=external' },
    {
      key: 'assistant',
      count: pending ? pending.assistant.count + pending.confirmations.count : 0,
      href: '/todo',
    },
  ]
}

export type StepId = 'configureAi' | 'enterpriseApps' | 'firstApp' | 'connectors' | 'tryAssistant' | 'browser'

/** 下一步建议的输入；undefined 表示状态未知（加载中或无权读取），这一条不出现。 */
export interface StepInput {
  /** 平台管理员（权限集 admin.overview）。 */
  admin: boolean
  /** 有构建权限（权限集 build）。 */
  canBuild: boolean
  /** 个人助理可用。 */
  assistant: boolean
  aiConfigured: boolean | undefined
  /** 已接入企业微信 / 钉钉 / 飞书。 */
  imConfigured: boolean | undefined
  /** 本人可构建（develop）的应用数。 */
  builtApps: number | undefined
  /** 本人的对话数。 */
  conversations: number | undefined
  /** 公司已开通、本人还没授权或授权已过期的外部服务数。 */
  connectorsPending: number | undefined
  browser: 'hidden' | 'offline' | 'online'
}

const MAX_STEPS = 3

/** 按身份与状态给出下一步建议（最多 3 条，已完成的不出现）：先身份相关，再个人使用相关。 */
export function nextSteps(i: StepInput): StepId[] {
  const out: StepId[] = []
  if (i.admin && i.aiConfigured === false) out.push('configureAi')
  if (i.admin && i.imConfigured === false) out.push('enterpriseApps')
  if (i.canBuild && i.builtApps === 0) out.push('firstApp')
  if ((i.connectorsPending ?? 0) > 0) out.push('connectors')
  if (i.assistant && i.conversations === 0) out.push('tryAssistant')
  if (i.assistant && i.browser === 'offline') out.push('browser')
  return out.slice(0, MAX_STEPS)
}

/**
 * 首页区块按顺序出现（ADR-441，首屏布局偏移）：后到的区块只在下方展开，不把已显示的内容往下推。
 * 待办定了、下一步的各项状态也都定了，才放下一步与最近（两者一起出现，最近在最下方）。
 */
export function homeReveal(s: { todo: boolean; steps: boolean }): { steps: boolean; recent: boolean } {
  const ok = s.todo && s.steps
  return { steps: ok, recent: ok }
}

/** 下一步的各项状态是否都已读到（读取失败也算已定，那一条不出现）：建议一次出齐，不一张张插入。 */
export function stepsSettled(p: {
  ready: boolean
  statusPending: boolean
  queriesPending: readonly boolean[]
}): boolean {
  return p.ready && !p.statusPending && !p.queriesPending.some(Boolean)
}
