// 我的技能（第 21.3.9 节，ADR-335～338）的模拟：员工 platform.skill.mine.*（只看得到本人的个人技能与分发给本人的团队技能）、
// 管理员 platform.skill.personal.overview / platform.skill.promote，以及技能管理页需要的 platform.skill.list。
// 草稿：选中的对话 / 任务含 "失败" 时模拟模型不可用 → basic 草稿；mine.draft 抛错开关 failDraft。
import { ApiFailure, type Args, type CallCtx, invalid, type MockBackend, notFound } from './backend.ts'

const bad = (message: string) => invalid(message, [])

export interface MockSkill {
  id: string
  name: string
  ownerId: string | null
  title: string
  description?: string
  when: string
  scopeLevel: 'personal' | 'org' | 'department'
  status: 'enabled' | 'trial' | 'disabled'
  instructions: string
  steps: Array<{ title: string; detail?: string; gate: 'auto' | 'checkpoint' | 'confirm' }>
  inputs: Array<{ name: string; description?: string; required?: boolean }>
  outputs: Array<{ kind: 'file' | 'record' | 'message'; description: string }>
  files: Array<{ name: string; content: string }>
  notes: Array<{ text: string; verified?: string }>
  shareRequestedAt: string | null
  lastSuccessAt: string | null
  /** 团队技能：分发给哪些用户（空 = 全员）。 */
  grantedTo?: string[]
  createdAt: string
  updatedAt: string
}

export interface MySkillsMock {
  skills: MockSkill[]
  /** 团队技能的本人开关：userId → 已停用的技能 id。 */
  off: Map<string, Set<string>>
  failList: boolean
  failDraft: boolean
  limit: number
}

let seq = 0
const newId = () => `0193d0de-0000-7000-8000-${String(++seq).padStart(12, '0')}`
const now = () => new Date().toISOString()
const STALE_MS = 90 * 24 * 3600 * 1000

export function teamSkill(o: Partial<MockSkill> = {}): MockSkill {
  return {
    id: newId(),
    name: 'contract-review',
    ownerId: null,
    title: '合同审核',
    when: '审核合同、检查条款时',
    scopeLevel: 'org',
    status: 'enabled',
    instructions: '逐条检查付款、违约与保密条款。',
    steps: [],
    inputs: [],
    outputs: [],
    files: [],
    notes: [],
    shareRequestedAt: null,
    lastSuccessAt: null,
    createdAt: '2026-11-01T00:00:00Z',
    updatedAt: '2026-11-01T00:00:00Z',
    ...o,
  }
}

export function personalSkill(ownerId: string, o: Partial<MockSkill> = {}): MockSkill {
  const id = newId()
  return teamSkill({
    id,
    name: `personal-${id.slice(-12)}`,
    ownerId,
    scopeLevel: 'personal',
    title: '月度报销汇总',
    description: '整理上月报销并发给财务',
    when: '每月初整理上月报销',
    instructions: '',
    steps: [
      { title: '导出上月报销单', gate: 'auto' },
      { title: '按部门汇总金额', gate: 'checkpoint' },
      { title: '把汇总表发邮件给财务', gate: 'confirm' },
    ],
    inputs: [{ name: '月份', description: '例如 2026-11', required: true }],
    outputs: [{ kind: 'file', description: '报销汇总表' }],
    notes: [{ text: '财务邮箱改为 fin@corp.example', verified: '2026-11' }],
    lastSuccessAt: '2026-12-10T08:00:00Z',
    ...o,
  })
}

export function installMySkills(b: MockBackend, init: Partial<MySkillsMock> = {}): MySkillsMock {
  const m: MySkillsMock = { skills: [], off: new Map(), failList: false, failDraft: false, limit: 100, ...init }
  const offOf = (u: string) => {
    let s = m.off.get(u)
    if (!s) {
      s = new Set()
      m.off.set(u, s)
    }
    return s
  }
  const visible = (s: MockSkill, ctx: CallCtx) =>
    s.scopeLevel === 'personal'
      ? s.ownerId === ctx.user.id
      : s.status === 'enabled' && (!s.grantedTo || s.grantedTo.includes(ctx.user.id))
  const item = (s: MockSkill, ctx: CallCtx) => {
    const mine = s.scopeLevel === 'personal'
    const status = mine ? s.status : offOf(ctx.user.id).has(s.id) ? 'disabled' : 'enabled'
    return {
      id: s.id,
      name: s.name,
      title: s.title,
      ...(s.description ? { description: s.description } : {}),
      when: s.when,
      source: mine ? 'mine' : 'team',
      scopeLevel: s.scopeLevel,
      ownerDeptId: null,
      status,
      shareRequested: !!s.shareRequestedAt,
      fileCount: mine ? s.files.length : 0,
      noteCount: mine ? s.notes.length : 0,
      stepCount: s.steps.length,
      lastSuccessAt: s.lastSuccessAt,
      stale: Date.now() - new Date(s.lastSuccessAt ?? s.createdAt).getTime() > STALE_MS,
      createdAt: s.createdAt,
      updatedAt: s.updatedAt,
    }
  }
  const detail = (s: MockSkill, ctx: CallCtx) => ({
    ...item(s, ctx),
    instructions: s.instructions,
    steps: s.steps,
    inputs: s.inputs,
    outputs: s.outputs,
    files: s.scopeLevel === 'personal' ? s.files : [],
    notes: s.scopeLevel === 'personal' ? s.notes : [],
    ...(s.scopeLevel === 'personal' ? {} : { capabilities: ['crm.contract.get'] }),
  })
  const get = (ctx: CallCtx, id: unknown) => {
    const s = m.skills.find((x) => x.id === id && visible(x, ctx))
    if (!s) throw notFound('技能不存在')
    return s
  }
  const own = (ctx: CallCtx, id: unknown) => {
    const s = get(ctx, id)
    if (s.scopeLevel !== 'personal') throw notFound('技能不存在')
    return s
  }

  b.on('platform.skill.mine.list', (_a, ctx) => {
    if (m.failList) throw new ApiFailure(503, 'unavailable', '服务暂时不可用')
    const items = m.skills.filter((s) => visible(s, ctx))
    items.sort((a, z) => Number(z.scopeLevel === 'personal') - Number(a.scopeLevel === 'personal'))
    return {
      items: items.map((s) => item(s, ctx)),
      mineCount: items.filter((s) => s.scopeLevel === 'personal').length,
      mineLimit: m.limit,
    }
  })
  b.on('platform.skill.mine.get', (a: Args, ctx) => detail(get(ctx, a.id), ctx))
  b.on('platform.skill.mine.save', (a: Args, ctx) => {
    const title = String(a.title ?? '').trim()
    if (!title) throw bad('请填写名称')
    let s: MockSkill
    if (a.id) {
      s = own(ctx, a.id)
    } else {
      if (m.skills.filter((x) => x.ownerId === ctx.user.id).length >= m.limit)
        throw bad(`个人技能最多 ${m.limit} 个`)
      s = personalSkill(ctx.user.id, { lastSuccessAt: null, notes: [], steps: [], inputs: [], outputs: [], createdAt: now() })
      m.skills.push(s)
    }
    Object.assign(s, {
      title,
      description: (a.description as string) || undefined,
      when: String(a.when ?? ''),
      instructions: String(a.instructions ?? ''),
      status: (a.status as MockSkill['status']) ?? s.status,
      steps: (a.steps as MockSkill['steps']) ?? [],
      inputs: (a.inputs as MockSkill['inputs']) ?? [],
      outputs: (a.outputs as MockSkill['outputs']) ?? [],
      files: (a.files as MockSkill['files']) ?? [],
      notes: (a.notes as MockSkill['notes']) ?? s.notes,
      updatedAt: now(),
    })
    return detail(s, ctx)
  })
  b.on('platform.skill.mine.set_status', (a: Args, ctx) => {
    const s = get(ctx, a.id)
    const st = a.status as MockSkill['status']
    if (s.scopeLevel === 'personal') s.status = st
    else if (st === 'trial') throw bad('团队技能只能启用或停用')
    else if (st === 'disabled') offOf(ctx.user.id).add(s.id)
    else offOf(ctx.user.id).delete(s.id)
    return detail(s, ctx)
  })
  b.on('platform.skill.mine.delete', (a: Args, ctx) => {
    const s = own(ctx, a.id)
    m.skills = m.skills.filter((x) => x !== s)
    return { id: s.id, deleted: true }
  })
  b.on('platform.skill.mine.share', (a: Args, ctx) => {
    const s = own(ctx, a.id)
    s.shareRequestedAt = a.cancel ? null : now()
    return detail(s, ctx)
  })
  b.on('platform.skill.mine.draft', (a: Args) => {
    if (m.failDraft) throw bad('所选对话里没有可以总结的内容')
    const conv = (a.conversationIds as string[] | undefined) ?? []
    const tasks = (a.taskIds as string[] | undefined) ?? []
    if (conv.length + tasks.length === 0) throw bad('请至少选择一个对话或任务')
    return {
      title: '计算并记录结果',
      description: '用脚本计算后把结果写入文件',
      when: '我让你算一组数并保存结果时',
      instructions: '结果保留整数。',
      steps: [
        { title: '用 Python 计算 1 到 100 的和', gate: 'auto' },
        { title: '把结果写入 sum.txt', gate: 'checkpoint' },
        { title: '把结果发邮件给主管', gate: 'confirm' },
      ],
      inputs: [{ name: '数字范围', required: true }],
      outputs: [{ kind: 'file', description: 'sum.txt' }],
      files: [{ name: 'steps.sh', content: 'python3 -c "print(sum(range(1, 101)))" > sum.txt\n' }],
      generated: 'model',
      sourceConversationIds: conv,
      sourceTaskIds: tasks,
    }
  })
  // 管理员
  const adminOnly = (u: { role: string }) => u.role === 'admin'
  b.on('platform.skill.personal.overview', {
    allowed: adminOnly,
    handler: () => {
      const personal = m.skills.filter((s) => s.scopeLevel === 'personal')
      return {
        total: personal.length,
        owners: new Set(personal.map((s) => s.ownerId)).size,
        shareRequests: personal
          .filter((s) => s.shareRequestedAt)
          .map((s) => ({
            id: s.id,
            title: s.title,
            when: s.when,
            ownerId: s.ownerId,
            ownerName: b.userById(s.ownerId ?? '')?.displayName ?? '',
            requestedAt: s.shareRequestedAt,
          })),
      }
    },
  })
  b.on('platform.skill.promote', {
    allowed: adminOnly,
    handler: (a: Args) => {
      const s = m.skills.find((x) => x.id === a.id && x.shareRequestedAt)
      if (!s) throw notFound('分享申请不存在')
      if (m.skills.some((x) => x.name === a.name)) throw bad('技能标识已被使用')
      s.shareRequestedAt = null
      const t = teamSkill({ ...s, id: newId(), name: String(a.name), ownerId: null, scopeLevel: 'org', status: 'disabled' })
      m.skills.push(t)
      return { id: t.id, name: t.name }
    },
  })
  b.on('platform.skill.list', {
    allowed: adminOnly,
    handler: () => ({
      items: m.skills
        .filter((s) => s.scopeLevel !== 'personal')
        .map((s) => ({
          id: s.id,
          name: s.name,
          version: 1,
          title: s.title,
          scopeLevel: s.scopeLevel,
          ownerDeptId: null,
          enabled: s.status === 'enabled',
          createdBy: '',
          updatedAt: s.updatedAt,
        })),
    }),
  })
  return m
}
