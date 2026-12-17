// 移动端个人设置（审批委托、通知设置、修改密码，缺口 9，ADR-120 / ADR-121）的前端逻辑。
import type {
  AgentMemoryItem,
  DelegateSetInput,
  NotificationChannel,
  NotificationKind,
  NotificationPreference,
  NotificationPreferencesSetInput,
} from '@zeokeel/api-client'

export interface MeSettingsEntry {
  key: 'delegate' | 'notify' | 'autoRules' | 'memory' | 'skills' | 'knowledge' | 'mcp' | 'connectors' | 'password'
  /** i18n 键 */
  label: string
  path: string
}

/** "我的" 页的个人设置入口：委托按 platform.delegate.set 能力；修改密码只对有本地密码的账号（/auth/session 的 localPassword）。 */
export function meSettingsEntries(o: {
  canDelegate: boolean
  localPassword: boolean | undefined
  /** 有 platform.assistant.auto_rule.list：显示 "助理自动执行规则"（ADR-290）。 */
  canAutoRules?: boolean
  /** 有 platform.agent.memory.list：显示 "助理记得什么"（ADR-345）。 */
  canMemory?: boolean
  /** 有 platform.skill.mine.list：显示 "我的技能"（ADR-336）。 */
  canSkills?: boolean
  /** 有 platform.kb.list：显示 "知识库"（U14，ADR-370）。 */
  canKb?: boolean
  /** 有 platform.federation.mine.list：显示 "我的 MCP 连接"（U14，ADR-370）。 */
  canMcp?: boolean
  /** 有 platform.connector.mine：显示 "连接器"（ADR-386）；连接器页里含自定义连接入口，不再单列 MCP。 */
  canConnectors?: boolean
}): MeSettingsEntry[] {
  const out: MeSettingsEntry[] = []
  if (o.canDelegate) out.push({ key: 'delegate', label: 'mobileMe.delegate', path: '/me/delegate' })
  out.push({ key: 'notify', label: 'mobileMe.notify', path: '/me/notification-settings' })
  if (o.canAutoRules) out.push({ key: 'autoRules', label: 'mobileMe.autoRules', path: '/me/assistant-rules' })
  if (o.canMemory) out.push({ key: 'memory', label: 'mobileMe.memory', path: '/me/memory' })
  if (o.canSkills) out.push({ key: 'skills', label: 'mobileMe.skills', path: '/me/skills' })
  if (o.canKb) out.push({ key: 'knowledge', label: 'mobileMe.kb', path: '/assistant/knowledge' })
  if (o.canConnectors) out.push({ key: 'connectors', label: 'mobileMe.connectors', path: '/me/connectors' })
  else if (o.canMcp) out.push({ key: 'mcp', label: 'mobileMe.mcp', path: '/me/mcp' })
  if (o.localPassword !== false) out.push({ key: 'password', label: 'mobileMe.password', path: '/me/password' })
  return out
}

/** 平台默认的最短密码长度（第 9.2.1 节）；平台设置提高时以后端校验为准。 */
export const MIN_PASSWORD = 10

/** 修改密码表单的前端检查；没有问题为 undefined。 */
export function passwordProblem(f: {
  current: string
  next: string
  confirm: string
}): 'required' | 'short' | 'mismatch' | 'same' | undefined {
  if (!f.current || !f.next) return 'required'
  if ([...f.next].length < MIN_PASSWORD) return 'short'
  if (f.next !== f.confirm) return 'mismatch'
  if (f.next === f.current) return 'same'
  return undefined
}

const CHANNELS: readonly NotificationChannel[] = ['email', 'im']

/** 打开或关闭某类通知的一个渠道：preferences.set 只提交这一类（与桌面端一致）。 */
export function toggleChannel(
  items: readonly NotificationPreference[],
  kind: NotificationKind,
  channel: NotificationChannel,
  on: boolean,
): NotificationPreferencesSetInput {
  const cur = new Set(items.find((p) => p.kind === kind)?.channels ?? [])
  if (on) cur.add(channel)
  else cur.delete(channel)
  return { items: [{ kind, channels: CHANNELS.filter((c) => cur.has(c)) }] }
}

export interface DelegateDraft {
  delegateId?: string
  start?: Date
  end?: Date
  reason?: string
}

/** 新建委托的问题：未选受托人、委托给自己、期间不完整或结束不晚于开始。 */
export function delegateDraftProblem(
  d: DelegateDraft,
  meId: string | undefined,
): 'delegate' | 'self' | 'range' | undefined {
  if (!d.delegateId) return 'delegate'
  if (meId && d.delegateId === meId) return 'self'
  if (!d.start || !d.end || d.end.getTime() <= d.start.getTime()) return 'range'
  return undefined
}

/** 新建委托 → platform.delegate.set（移动端只设置全部应用）。 */
export function delegateDraftInput(d: DelegateDraft): DelegateSetInput {
  const reason = d.reason?.trim()
  return {
    delegateId: d.delegateId ?? '',
    startsAt: d.start?.toISOString() ?? '',
    endsAt: d.end?.toISOString() ?? '',
    ...(reason ? { reason } : {}),
  }
}

/** 记忆页按更新时间分组（今天 / 最近 7 天 / 更早，本地日期；空组省略；与桌面端同一口径，ADR-345）。 */
export function memoryGroups(
  items: readonly AgentMemoryItem[],
  now: Date = new Date(),
): { key: 'today' | 'week' | 'earlier'; items: AgentMemoryItem[] }[] {
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const weekAgo = today - 6 * 24 * 3600 * 1000
  const b = { today: [] as AgentMemoryItem[], week: [] as AgentMemoryItem[], earlier: [] as AgentMemoryItem[] }
  for (const m of items) {
    const t = new Date(m.updatedAt).getTime()
    b[t >= today ? 'today' : t >= weekAgo ? 'week' : 'earlier'].push(m)
  }
  return (['today', 'week', 'earlier'] as const).filter((k) => b[k].length > 0).map((k) => ({ key: k, items: b[k] }))
}
