// 助理人设与记忆（第 21.14 节，ADR-256～259）的模拟能力。结构按后端 internal/platform/agent_persona.go、agent_memory.go：
// profile.get / update（名字、头像、守则、记忆开关；组织守则只读）、memory.list / create / update / delete / clear、
// admin.persona.get / set（默认模板、组织守则、只有数量的统计）。
// 剧本见 assistant.ts：消息含 "记住" 时助理调用 memory_save（对话里出现 "已记住"）；含 "哪个区" 时按记忆回答。
import { type Args, type CallCtx, type MockBackend, newId, notFound } from './backend.ts'

export interface MockMemory {
  id: string
  userId: string
  kind: 'fact' | 'preference' | 'daily'
  day?: string
  content: string
  source: 'user' | 'conversation' | 'external'
  createdAt: string
  updatedAt: string
}

interface MockProfile {
  name: string
  avatar: string
  guidelines: string
  guidelinesSet: boolean
  memoryEnabled: boolean
  /** 自动记忆（ADR-345）。 */
  memoryAuto: boolean
}

export interface PersonaMock {
  memories: MockMemory[]
  profiles: Map<string, MockProfile>
  policy: { defaultName: string; defaultGuidelines: string; orgGuidelines: string }
  /** 助理保存一条记忆（memory_save），返回条目；关闭记忆、或关闭自动记忆且不是明确指令时返回 undefined。
   * 与已有条目说的是同一件事（二字词重合度 ≥ 0.5）时原地更新（ADR-344）。 */
  save: (userId: string, content: string, kind?: 'fact' | 'preference', goal?: string) => MockMemory | undefined
  /** 会被合并更新的已有条目（返回旧值的副本）。 */
  similar: (userId: string, content: string) => MockMemory | undefined
  /** 按关键词（任意两个连续字相同）检索本人的长期记忆。 */
  search: (userId: string, query: string) => MockMemory[]
}

const now = () => new Date().toISOString()

function bigrams(s: string): Set<string> {
  const out = new Set<string>()
  const chars = [...s.replace(/[\s，。？！、,.?!：:]/g, '')]
  for (let i = 0; i + 1 < chars.length; i++) out.add(`${chars[i]}${chars[i + 1]}`)
  return out
}

export function installPersona(b: MockBackend): PersonaMock {
  const m: PersonaMock = {
    memories: [],
    profiles: new Map(),
    policy: { defaultName: '', defaultGuidelines: '', orgGuidelines: '' },
    save(userId, content, kind = 'fact', goal = '记住') {
      const p = profileOf(userId)
      if (!p.memoryEnabled) return undefined
      if (!p.memoryAuto && !/记住|记一下|记下|别忘|不要忘|remember/i.test(goal)) return undefined
      const same = m.memories.find((x) => x.userId === userId && x.content === content)
      if (same) return same
      const sim = m.similar(userId, content)
      if (sim) {
        const cur = m.memories.find((x) => x.id === sim.id) as MockMemory
        cur.content = content
        cur.kind = kind
        cur.source = 'conversation'
        cur.updatedAt = now()
        return cur
      }
      const item: MockMemory = { id: newId(), userId, kind, content, source: 'conversation', createdAt: now(), updatedAt: now() }
      m.memories.unshift(item)
      return item
    },
    similar(userId, content) {
      const a = bigrams(content)
      const hit = m.memories.find((x) => {
        if (x.userId !== userId || x.kind === 'daily' || x.content === content) return false
        const b = bigrams(x.content)
        const inter = [...a].filter((g) => b.has(g)).length
        const union = new Set([...a, ...b]).size
        return union > 0 && inter / union >= 0.5
      })
      return hit ? { ...hit } : undefined
    },
    search(userId, query) {
      const q = bigrams(query)
      return m.memories.filter(
        (x) => x.userId === userId && x.kind !== 'daily' && [...bigrams(x.content)].some((g) => q.has(g)),
      )
    },
  }
  const profileOf = (userId: string): MockProfile =>
    m.profiles.get(userId) ?? {
      name: '',
      avatar: '',
      guidelines: '',
      guidelinesSet: false,
      memoryEnabled: true,
      memoryAuto: true,
    }
  const view = (userId: string) => {
    const p = profileOf(userId)
    const mine = m.memories.filter((x) => x.userId === userId)
    return {
      ...p,
      effectiveName: p.name.trim() || m.policy.defaultName || '小舟',
      defaults: { name: m.policy.defaultName || '小舟', guidelines: m.policy.defaultGuidelines },
      orgGuidelines: m.policy.orgGuidelines,
      memory: { longTerm: mine.filter((x) => x.kind !== 'daily').length, daily: mine.filter((x) => x.kind === 'daily').length },
    }
  }
  const mine = (ctx: CallCtx, id: string) => {
    const x = m.memories.find((y) => y.id === id)
    if (!x || x.userId !== ctx.user.id) throw notFound('记忆不存在')
    return x
  }

  b.on('platform.agent.profile.get', (_a: Args, ctx) => view(ctx.user.id))
  b.on('platform.agent.profile.update', (a: Args, ctx) => {
    const p = { ...profileOf(ctx.user.id) }
    if (typeof a.name === 'string') p.name = a.name.trim()
    if (typeof a.avatar === 'string') p.avatar = a.avatar
    if (a.resetGuidelines === true) {
      p.guidelines = ''
      p.guidelinesSet = false
    } else if (typeof a.guidelines === 'string') {
      p.guidelines = a.guidelines.trim()
      p.guidelinesSet = true
    }
    if (typeof a.memoryEnabled === 'boolean') p.memoryEnabled = a.memoryEnabled
    if (typeof a.memoryAuto === 'boolean') p.memoryAuto = a.memoryAuto
    m.profiles.set(ctx.user.id, p)
    return view(ctx.user.id)
  })
  b.on('platform.agent.memory.list', (a: Args, ctx) => {
    const kind = String(a.kind ?? 'all')
    const kinds = kind === 'long_term' ? ['fact', 'preference'] : kind === 'all' ? ['fact', 'preference', 'daily'] : [kind]
    const q = typeof a.query === 'string' ? a.query.trim() : ''
    const items = m.memories.filter(
      (x) =>
        x.userId === ctx.user.id &&
        kinds.includes(x.kind) &&
        (!q || x.content.includes(q) || [...bigrams(x.content)].some((g) => bigrams(q).has(g))),
    )
    return { items, total: items.length }
  })
  b.on('platform.agent.memory.create', (a: Args, ctx) => {
    const item: MockMemory = {
      id: newId(),
      userId: ctx.user.id,
      kind: a.kind === 'preference' ? 'preference' : 'fact',
      content: String(a.content ?? '').trim(),
      source: 'user',
      createdAt: now(),
      updatedAt: now(),
    }
    m.memories.unshift(item)
    return item
  })
  b.on('platform.agent.memory.update', (a: Args, ctx) => {
    const x = mine(ctx, String(a.id))
    x.content = String(a.content ?? '').trim()
    if (a.kind === 'fact' || a.kind === 'preference') x.kind = a.kind
    x.source = 'user'
    x.updatedAt = now()
    return x
  })
  b.on('platform.agent.memory.delete', (a: Args, ctx) => {
    const x = mine(ctx, String(a.id))
    m.memories.splice(m.memories.indexOf(x), 1)
    return { id: x.id, deleted: true }
  })
  b.on('platform.agent.memory.clear', (_a: Args, ctx) => {
    const before = m.memories.length
    m.memories = m.memories.filter((x) => x.userId !== ctx.user.id)
    return { deleted: before - m.memories.length }
  })
  const adminView = () => ({
    ...m.policy,
    stats: {
      employees: new Set(m.memories.map((x) => x.userId)).size,
      longTerm: m.memories.filter((x) => x.kind !== 'daily').length,
      daily: m.memories.filter((x) => x.kind === 'daily').length,
      disabled: [...m.profiles.values()].filter((p) => !p.memoryEnabled).length,
    },
  })
  b.on('platform.agent.admin.persona.get', () => adminView())
  b.on('platform.agent.admin.persona.set', (a: Args) => {
    for (const k of ['defaultName', 'defaultGuidelines', 'orgGuidelines'] as const) {
      if (typeof a[k] === 'string') m.policy[k] = (a[k] as string).trim()
    }
    return adminView()
  })
  return m
}
