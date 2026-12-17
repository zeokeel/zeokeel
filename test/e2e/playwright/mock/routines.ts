// 定时任务（第 21.13 节，ADR-252～255）的模拟能力。结构按后端 internal/platform/agent_routine.go：
// list / get / preview / create / update / pause / resume / run_now / delete（员工本人）、admin_list / admin_pause（管理员）。
// 时间描述与下次运行时间按简化规则计算（只用于界面展示），不模拟到点触发；事件触发（第 21.13.2 节）只保存与描述，
// 测试用 fireEvent 模拟一次事件触发的运行记录。
import { ApiFailure, type Args, type CallCtx, invalid, type MockBackend, newId, notFound } from './backend.ts'

interface Schedule {
  kind: 'daily' | 'workdays' | 'weekly' | 'monthly' | 'interval'
  time?: string
  weekdays?: number[]
  monthDay?: number
  everyMinutes?: number
}

/** 触发方式（第 21.13.2 节，ADR-284）。 */
export interface Trigger {
  kind: 'schedule' | 'record' | 'date' | 'todo'
  app?: string
  object?: string
  events?: string[]
  fields?: string[]
  filter?: unknown
  field?: string
  fieldType?: string
  daysBefore?: number
  source?: string
  labels?: { app?: string; object?: string; field?: string; fields?: string; filter?: string }
}

interface Run {
  id: string
  trigger: 'schedule' | 'manual' | 'event'
  subjectTitle?: string
  status: string
  at: string
  conversationId?: string
  summary?: string
  error?: string
}

export interface MockRoutine {
  id: string
  userId: string
  name: string
  instruction: string
  schedule: Schedule
  trigger?: Trigger
  perRecordDaily?: number
  timezone: string
  enabled: boolean
  adminPaused: boolean
  adminPauseReason?: string
  conversationId?: string
  runs: Run[]
  createdAt: string
  updatedAt: string
}

export interface RoutinesMock {
  routines: MockRoutine[]
  limits: { maxPerUser: number; minIntervalMinutes: number }
}

const WD = ['', '周一', '周二', '周三', '周四', '周五', '周六', '周日']

export function describeSchedule(s: Schedule): string {
  switch (s.kind) {
    case 'daily':
      return `每天 ${s.time}`
    case 'workdays':
      return `每个工作日 ${s.time}`
    case 'weekly':
      return `每${(s.weekdays ?? []).map((d) => WD[d]).join('、')} ${s.time}`
    case 'monthly':
      return `每月 ${s.monthDay} 日 ${s.time}`
    default: {
      const m = s.everyMinutes ?? 60
      return m % 60 === 0 ? (m === 60 ? '每小时' : `每 ${m / 60} 小时`) : `每 ${m} 分钟`
    }
  }
}

const EVENT_WORDS: Record<string, string> = { created: '新建', updated: '修改', transitioned: '状态流转' }

/** 与后端 describeRoutine 相同的描述规则（agent_routine_trigger.go）。 */
export function describeRoutine(s: Schedule, t?: Trigger): string {
  const l = t?.labels ?? {}
  switch (t?.kind) {
    case 'record': {
      const obj = l.object || t.object
      const head =
        t.events?.length === 1 && t.events[0] === 'updated' && t.fields?.length
          ? `当「${obj}」的 ${l.fields || t.fields.join('、')} 变化时`
          : `当「${obj}」${(t.events ?? []).map((e) => EVENT_WORDS[e]).join('或')}时`
      return t.filter ? `${head}，且 ${l.filter || '满足设定的条件'}` : head
    }
    case 'date': {
      const when = t.daysBefore ? `前 ${t.daysBefore} 天` : '当天'
      const out = `「${l.object || t.object}」的 ${l.field || t.field} ${when}（每天 ${s.time} 检查）`
      return t.filter ? `${out}，且 ${l.filter || '满足设定的条件'}` : out
    }
    case 'todo':
      return t.source === 'approval'
        ? '收到新的审批待办时'
        : t.source === 'cc'
          ? '收到新的抄送待阅时'
          : t.source === 'external'
            ? '收到外部系统的新待办时'
            : '收到新待办时'
  }
  return describeSchedule(s)
}

const isEvent = (t?: Trigger) => t?.kind === 'record' || t?.kind === 'todo'

/** 简化：从明天起按时间点排 3 次（间隔类从现在起）。 */
function nextRuns(s: Schedule): string[] {
  const out: string[] = []
  const base = new Date()
  if (s.kind === 'interval') {
    for (let i = 1; i <= 3; i++) out.push(new Date(base.getTime() + i * (s.everyMinutes ?? 60) * 60_000).toISOString())
    return out
  }
  const [h, m] = (s.time ?? '09:00').split(':').map(Number)
  for (let i = 1; out.length < 3 && i < 400; i++) {
    const d = new Date(base)
    d.setDate(d.getDate() + i)
    d.setHours(h ?? 9, m ?? 0, 0, 0)
    const wd = d.getDay() === 0 ? 7 : d.getDay()
    if (s.kind === 'workdays' && wd > 5) continue
    if (s.kind === 'weekly' && !(s.weekdays ?? []).includes(wd)) continue
    if (s.kind === 'monthly' && d.getDate() !== s.monthDay) continue
    out.push(d.toISOString())
  }
  return out
}

const now = () => new Date().toISOString()

export function installRoutines(b: MockBackend): RoutinesMock {
  const m: RoutinesMock = { routines: [], limits: { maxPerUser: 20, minIntervalMinutes: 15 } }
  const view = (r: MockRoutine, withRuns = false) => {
    const owner = [...b.users.values()].find((u) => u.id === r.userId)
    return {
      id: r.id,
      user: owner ? { id: owner.id, displayName: owner.displayName } : undefined,
      name: r.name,
      instruction: r.instruction,
      schedule: r.schedule,
      trigger: r.trigger ?? { kind: 'schedule' },
      perRecordDaily: r.perRecordDaily ?? 1,
      description: describeRoutine(r.schedule, r.trigger),
      timezone: r.timezone,
      enabled: r.enabled,
      adminPaused: r.adminPaused,
      ...(r.adminPauseReason ? { adminPauseReason: r.adminPauseReason } : {}),
      ...(r.conversationId ? { conversationId: r.conversationId } : {}),
      nextRunAt: r.enabled && !r.adminPaused && !isEvent(r.trigger) ? (nextRuns(r.schedule)[0] ?? null) : null,
      ...(r.runs[0] ? { lastRun: r.runs[0] } : {}),
      createdAt: r.createdAt,
      updatedAt: r.updatedAt,
      ...(withRuns ? { runs: r.runs } : {}),
    }
  }
  const own = (a: Args, ctx: CallCtx) => {
    const r = m.routines.find((x) => x.id === a.routineId && x.userId === ctx.user.id)
    if (!r) throw notFound('定时任务不存在')
    return r
  }
  const mine = (ctx: CallCtx) => m.routines.filter((r) => r.userId === ctx.user.id)

  b.on('platform.agent.routine.list', (_a, ctx) => ({
    items: mine(ctx).map((r) => view(r)),
    limits: { ...m.limits, used: mine(ctx).length },
    timezone: 'Asia/Shanghai',
  }))
  b.on('platform.agent.routine.get', (a, ctx) => view(own(a, ctx), true))
  b.on('platform.agent.routine.preview', (a) => {
    const s = a.schedule as Schedule
    return {
      description: describeSchedule(s),
      nextRuns: nextRuns(s),
      timezone: (a.timezone as string) || 'Asia/Shanghai',
    }
  })
  b.on('platform.agent.routine.create', {
    risk: 'high',
    handler: (a, ctx) => {
      if (mine(ctx).length >= m.limits.maxPerUser) throw new ApiFailure(409, 'conflict', '定时任务数量已达上限')
      const r: MockRoutine = {
        id: newId(),
        userId: ctx.user.id,
        name: String(a.name),
        instruction: String(a.instruction),
        schedule: (a.schedule as Schedule) ?? { kind: 'daily', time: '09:00' },
        ...(a.trigger ? { trigger: a.trigger as Trigger } : {}),
        ...(a.perRecordDaily ? { perRecordDaily: Number(a.perRecordDaily) } : {}),
        timezone: (a.timezone as string) || 'Asia/Shanghai',
        enabled: true,
        adminPaused: false,
        runs: [],
        createdAt: now(),
        updatedAt: now(),
      }
      m.routines.unshift(r)
      return view(r)
    },
  })
  b.on('platform.agent.routine.update', (a, ctx) => {
    const r = own(a, ctx)
    if (typeof a.name === 'string') r.name = a.name
    if (typeof a.instruction === 'string') r.instruction = a.instruction
    if (a.schedule) r.schedule = a.schedule as Schedule
    if (a.trigger) r.trigger = a.trigger as Trigger
    if (a.perRecordDaily) r.perRecordDaily = Number(a.perRecordDaily)
    if (typeof a.timezone === 'string') r.timezone = a.timezone
    r.updatedAt = now()
    return view(r)
  })
  b.on('platform.agent.routine.pause', (a, ctx) => {
    const r = own(a, ctx)
    r.enabled = false
    return view(r)
  })
  b.on('platform.agent.routine.resume', (a, ctx) => {
    const r = own(a, ctx)
    if (r.adminPaused) throw new ApiFailure(409, 'conflict', '管理员已暂停这个定时任务，请联系管理员恢复')
    r.enabled = true
    return view(r)
  })
  b.on('platform.agent.routine.run_now', (a, ctx) => {
    const r = own(a, ctx)
    if (isEvent(r.trigger)) throw new ApiFailure(409, 'conflict', '这个定时任务在事件发生时自动运行，不能手动运行')
    if (r.trigger?.kind === 'date') return { checked: true, fired: 0 }
    r.conversationId ??= newId()
    const run: Run = {
      id: newId(),
      trigger: 'manual',
      status: 'done',
      at: now(),
      conversationId: r.conversationId,
      summary: '今天有 3 条待办，其中 1 条今天到期：跟进华东区客户报价。',
    }
    r.runs.unshift(run)
    return { runId: run.id, taskId: newId(), conversationId: r.conversationId }
  })
  b.on('platform.agent.routine.delete', (a, ctx) => {
    const r = own(a, ctx)
    m.routines = m.routines.filter((x) => x !== r)
    return { id: r.id, deleted: true }
  })
  b.on('platform.agent.routine.admin_list', {
    allowed: (u) => u.role === 'admin',
    handler: (a) => {
      // 与后端输入 Schema 一致：limit 1–100
      if (a.limit !== undefined && (Number(a.limit) < 1 || Number(a.limit) > 100))
        throw invalid('参数校验失败', [{ field: 'limit', reason: 'invalid', message: 'limit 超出范围' }])
      const st = a.status as string | undefined
      const items = m.routines.filter(
        (r) =>
          (!a.userId || r.userId === a.userId) &&
          (!st ||
            (st === 'admin_paused' && r.adminPaused) ||
            (st === 'paused' && !r.adminPaused && !r.enabled) ||
            (st === 'active' && !r.adminPaused && r.enabled)),
      )
      const runs = m.routines.flatMap((r) => r.runs)
      return {
        items: items.map((r) => view(r)),
        summary: {
          total: m.routines.length,
          active: m.routines.filter((r) => r.enabled && !r.adminPaused).length,
          paused: m.routines.filter((r) => !r.enabled && !r.adminPaused).length,
          adminPaused: m.routines.filter((r) => r.adminPaused).length,
          runs7d: runs.length,
          failed7d: runs.filter((x) => x.status === 'failed' || x.status === 'skipped').length,
        },
      }
    },
  })
  b.on('platform.agent.routine.admin_pause', {
    allowed: (u) => u.role === 'admin',
    risk: 'medium',
    handler: (a) => {
      const r = m.routines.find((x) => x.id === a.routineId)
      if (!r) throw notFound('定时任务不存在')
      r.adminPaused = a.paused === true
      r.adminPauseReason = r.adminPaused ? (a.reason as string | undefined) : undefined
      return view(r)
    },
  })
  return m
}

/** 模拟一次事件触发（写一条已完成的运行记录，带触发对象）。 */
export function fireEvent(m: RoutinesMock, routineId: string, subjectTitle: string, summary: string) {
  const r = m.routines.find((x) => x.id === routineId)
  if (!r) throw new Error('定时任务不存在')
  r.conversationId ??= newId()
  r.runs.unshift({
    id: newId(),
    trigger: 'event',
    subjectTitle,
    status: 'done',
    at: now(),
    conversationId: r.conversationId,
    summary,
  })
}
