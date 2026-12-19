import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 查询缓存键约定（第 12 章 "查询缓存键" 一段、ADR-219）：同一个 QueryClient 里，同一 queryKey 只能对应一种缓存形状。
// 一个键在多处定义查询时，queryFn 的原始返回必须一致（形状差异用 select），最好收敛到与键常量同处定义的共享工厂。
// 曾出的事故：['platform.app.list'] 一处缓存数组、另两处缓存 { items }，侧栏读到对象后 "o.some is not a function"。
//
// 这里扫描源码，按应用（各自独立的 QueryClient）提取全部查询定义（含 useQueries 项、工厂返回的选项、只读观察者）
// 与 setQueryData 写入点，把键规范成签名：字符串字面量与常量保留，其余参数记作 *。
//  1. 同一签名出现在多处时必须已在 REVIEWED 中登记（核对过各处 queryFn 原始返回一致）——新增重复先收敛到工厂或核对后登记；
//  2. 同一签名不得混用 useInfiniteQuery（缓存 {pages}）与普通查询；
//  3. 不同签名不得只差 "某位置一处是字面量、另一处是参数"（如 ['capabilities', 'titles'] 与 ['capabilities', app]：
//     应用键恰为 titles 时两者撞到同一缓存）。

const HERE = fileURLToPath(new URL('.', import.meta.url))
const WEB = join(HERE, '..', '..', '..')
const RENDERER = join(WEB, 'packages', 'renderer', 'src')
/** 每个应用一个 QueryClient：console 与 mobile 各自独立，跨应用重复不算冲突。 */
const SCOPES: Record<string, string[]> = {
  console: [join(WEB, 'apps', 'console', 'src'), RENDERER],
  mobile: [join(WEB, 'apps', 'mobile', 'src'), RENDERER],
}

/**
 * 已核对的共享键（签名 → 结论）。各处 queryFn 原始返回一致（仅参数如 limit / signal 不同，或经 select 映射）。
 * 新增条目前先确认：同一能力、同一输出类型、没有一处解包 .items 而另一处不解包、没有 infinite 与普通混用。
 */
const SHARED_RENDERER: Record<string, string> = {
  "['get', *, *, *]": 'loadRecord：记录对象（含组成明细与引用展开）',
  "['aggregate', *, *, *]": '{object}.aggregate：AggregateOutput',
  "['query', *, *, 'gantt', *, *]": '{ items, capped }；setQueryData 乐观更新写回同一形状',
  "['capabilities', *]": '/api/capabilities → Set<能力 ID>（console useNav 以 app || undefined 调用，等价）',
  "['platform.user.me']": 'platform.user.me 原始 PlatformUser（各处只是类型声明宽窄不同）',
}
const REVIEWED: Record<string, Record<string, string>> = {
  console: {
    ...SHARED_RENDERER,
    "['platform.app.get', *]": 'platform.app.get → AppItemV2',
    "['capabilities']": 'client.capabilities() 原始数组（审计页能力名称与技能表单的操作选择，同一 queryFn）',
    "['platform.company.list']": 'CompanyListOutput',
    "['platform.ui.appearance.default']":
      '全站默认外观：只由 usePreferences 写入 preferences.get 的 defaults.appearance，useSiteAppearance 只读（enabled: false）',
    "['platform.assistant.status']":
      'getAssistantStatus → AssistantStatusOutput（AI 首页与输入框读图提示，同一 queryFn）',
    "[*, 'dsl.get']": '{app}.dsl.get → DslVersion',
    "['dsl.source', *]": 'loadSource → { source, fromDraft }；保存后 setQueryData 同形状',
    "['modeling.source', *]": 'loadSource → { source, fromDraft }；保存后 setQueryData 同形状',
    "['modeling.schema', *]": 'kindSchemasOf(dsl.schema)',
    "[*, 'role.list']": '{ roles }',
    "['migration.get', *, *]": 'Migration',
    "['migration.list', *]": 'MigrationListOutput',
    '[<taskFilesKey(*)>]': 'listAssistantFiles({ taskId })',
    '[<taskDetailKey(*)>]': 'getAgentTask',
    '[<botKey(*)>]': 'getBot → BotDetail（机器人详情与新建向导第三、四步）',
    '[...botEmbedKey(*), *]': 'getBotEmbed / resetBotEmbedKey → BotEmbedInfo（重置后写回同一形状）',
    '[<taskEventsKey(*)>]': 'getAgentTaskEvents',
    '[<builderKeys.app(*)>]': 'platform.app.get → AppItemV2（含 fetchQuery 复用）',
    "['platform.federation', 'list']": 'FederationListOutput',
    "['platform.federation.connections']":
      'FederationConnectionsOutput（外部服务授权页与 AI 首页 "授权外部服务" 建议，同一 queryFn）',
    '[<skillDetailKey(*)>]': 'fetchSkillDetail → SkillDetail；更新/启停返回 SkillDetail 后 setQueryData',
    '[<commandRuleKey(*)>]':
      'getAssistantConversation → commandRule.allowCommands === true（boolean）；撤销后 setQueryData(false)',
    "['platform.notification.preferences']": 'NotificationPreferencesOutput；set 返回同形状',
    "['auth.session']": 'client.auth.session()',
    "['platform.ui.preferences.get']": 'normalizePreferences 后的偏好对象；写入方展开旧值或写 normalize 结果',
    "['platform.browser.admin.overview']": 'BrowserOverview；setQueryData 用更新函数只改 enabled',
    '[<AGENT_PROFILE_KEY>]':
      'getAgentProfile → AgentProfile；profile.update 返回同一视图（后端同一 view 函数）后 setQueryData',
    '[<ADMIN_PERSONA_KEY>]': 'getAdminPersona → AdminPersona；admin.persona.set 返回同一视图后 setQueryData',
    "['platform.system.status']": 'SystemStatusOutput',
    "['platform.billing.account.list']": 'fetchBillingAccounts',
    "['platform.billing.price.list']":
      'fetchBillingPrices → BillingPriceListOutput（计费价目页签与 "模型与用途" 页模型行的价目，同一 queryFn，ADR-491）',
    "['platform.browser.policy.get']": 'BrowserPolicy；保存/读回后 setQueryData 同形状',
    "['platform.user.get', *]": 'PlatformUser',
    "['platform.group.list', 'names']": 'GroupListOutput（limit 200）',
    "['platform.org.search', *]": 'OrgSearchOutput（limit 10/20 只影响条数）',
    "['manifest', *]": 'loadManifest 原始 UiManifest；本地化/明细注入都在 select 中，不写回缓存',
    '[<WECHAT_KEY>]': 'getWechat → WechatView；绑定/解绑等操作返回同一 WechatView 后 setQueryData',
    "['platform.connector.mine']":
      'platform.connector.mine → { customAllowed, items: Card[] }；set_enabled / disconnect / 授权返回的 Card 用 replaceCard 换入（ADR-386）',
    "['platform.connector.catalog']":
      'platform.connector.catalog → Catalog 原样；目录页与技能管理页只读，不写回（ADR-419）',
    '[<WECHAT_ADMIN_KEY>]': 'getWechatAdmin → WechatAdminView；admin.set 返回同一视图后 setQueryData',
    '[<feedbackKey(*)>]':
      'listAssistantFeedback → { items: FeedbackItem[] }；点赞/点踩乐观更新写回同形状 { items }，失败时写回原值',
    '[<kbPageKey(*)>]':
      'getKbPage → KbPage；page.save / page.rollback 返回同一 KbPage（后端都走 loadKBPageTx）后 setQueryData',
    '[<KB_LIST_KEY>]': 'listKnowledgeBases → { items, canCreate }（列表页与详情页同一 queryFn）',
    '[<MY_SKILLS_KEY>]': 'listMySkills → MySkillList；启停乐观更新展开旧值只改 items[].status',
    "['platform.toolskill.list']":
      'platform.toolskill.list → ToolSkillList（useToolSkillList）；开关乐观更新用 toggleToolSkill 展开旧值只改 skills[].enabled，失败时写回原值（ADR-459）',
    '[<mySkillKey(*)>]':
      'getMySkill → MySkillDetail；skill.mine.save 返回同一详情（后端都走 loadSkillMine）后 setQueryData',
  },
  mobile: {
    ...SHARED_RENDERER,
    "['platform.ui.appearance.default']":
      '全站默认外观：只由 usePreferences 写入 preferences.get 的 defaults.appearance，useSiteAppearance 只读（enabled: false）',
    "['platform.org.search', *]": 'OrgSearchOutput（me/pages 只声明了 users 字段）',
    "['platform.user.lookup', *]": '{ items: [{ id, displayName }] }',
    "['platform.federation.mine.list']":
      'platform.federation.mine.list → { allowed, servers }；启停乐观更新展开旧值只改 servers[].enabled',
    "['platform.connector.mine']":
      'platform.connector.mine → { customAllowed, items }（与桌面端同一形状）；开关乐观更新展开旧值只改 items[].enabled',
    '[<WECHAT_KEY>]': 'getWechat → WechatView（我的页与连接器页同一 queryFn）',
    "['platform.app.list']": 'platform.app.list 的 items 数组（AppsPage 与我的文件同一 queryFn 形状）',
    "['manifest', *]": 'loadManifest 原始 UiManifest；本地化在 select 中，不写回缓存',
    "['platform.notification.count']": 'NotificationCountOutput',
    "['platform.notification.preferences']": 'NotificationPreferencesOutput；set 返回同形状',
    '[<commandRuleKey(*)>]':
      'getAssistantConversation → commandRule.allowCommands === true（boolean）；撤销后 setQueryData(false)（ADR-290）',
    "['platform.ui.preferences.get']": '偏好对象（preferences ?? {}）；写入方展开旧值',
    "['sla', *, *, *, *]": 'SLAGetOutput',
    "['related', *, *, *, *]": 'QueryResult（渲染器的关系区块在移动端不渲染）',
    "['history', *, *, *]": 'RecordHistoryOutput（普通查询，limit 20/50）',
    '[<feedbackKey(*)>]':
      'listAssistantFeedback → { items: FeedbackItem[] }；点赞/点踩乐观更新写回同形状 { items }，失败时写回原值',
    '[<AGENT_PROFILE_KEY>]': 'getAgentProfile → AgentProfile；updateAgentProfile 返回同一视图后 setQueryData',
    '[<MY_SKILLS_KEY>]': 'listMySkills → MySkillList；启停乐观更新展开旧值只改 items[].status',
  },
}

/**
 * 判别符相撞的已知例外（a ⇄ b → 理由）：参数的类型不可能取到那个字面量。
 */
const COLLISION_OK: Record<string, Record<string, string>> = {
  console: {
    "['platform.org.tree', *] ⇄ ['platform.org.tree', 'members']": 'includeArchived 是布尔值',
  },
  mobile: {
    "['capabilities', ''] ⇄ ['capabilities', *]": '同一能力列表：app 为空时两者本就是同一查询（Set）',
    "['query', *, *, *, *, *, *, 'mobile'] ⇄ ['query', *, *, *, *, *, *, *]": '渲染器列表末位是数字 limit',
  },
}

interface Site {
  file: string
  line: number
  sig: string
  kind: 'query' | 'infinite' | 'observe' | 'set'
}

function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((d) => {
    const p = join(dir, d.name)
    if (d.isDirectory()) return d.name === 'node_modules' ? [] : sources(p)
    return /\.tsx?$/.test(d.name) && !/\.test\.tsx?$/.test(d.name) && !/\.d\.ts$/.test(d.name) ? [p] : []
  })
}

/** 从 start 起截取一个表达式：到顶层的 , } ) 或换行为止。 */
function takeExpr(s: string, start: number): string {
  let depth = 0
  let i = start
  let quote = ''
  for (; i < s.length; i++) {
    const c = s[i] as string
    if (quote) {
      if (c === '\\') i++
      else if (c === quote) quote = ''
      continue
    }
    if (c === "'" || c === '"' || c === '`') quote = c
    else if ('([{'.includes(c)) depth++
    else if (')]}'.includes(c)) {
      if (depth === 0) break
      depth--
    } else if ((c === ',' || c === '\n') && depth === 0) break
  }
  return s.slice(start, i).trim()
}

/** 顶层逗号切分（数组字面量内部）。 */
function splitTop(s: string): string[] {
  const out: string[] = []
  let depth = 0
  let quote = ''
  let cur = ''
  for (let i = 0; i < s.length; i++) {
    const c = s[i] as string
    if (quote) {
      cur += c
      if (c === '\\') cur += s[++i] ?? ''
      else if (c === quote) quote = ''
      continue
    }
    if (c === "'" || c === '"' || c === '`') quote = c
    if ('([{'.includes(c)) depth++
    if (')]}'.includes(c)) depth--
    if (c === ',' && depth === 0) {
      out.push(cur.trim())
      cur = ''
    } else cur += c
  }
  if (cur.trim()) out.push(cur.trim())
  return out
}

const CONST_RE =
  /(?:^|\n)[ \t]*(export )?const (\w+)\s*(?::[^=\n]+)?=\s*(\[[^\n]*\]|'[^'\n]*')(?: as const)?[ \t]*(?=\n)/g

/** 导出的键常量（跨文件可见）。 */
function exportedConsts(files: string[]): Map<string, string> {
  const out = new Map<string, string>()
  for (const f of files) {
    for (const m of readFileSync(f, 'utf8').matchAll(CONST_RE)) if (m[1]) out.set(m[2] as string, m[3] as string)
  }
  return out
}

/** 标识符解析：同文件中使用点之前最近的 const 定义，其次导出常量。 */
function resolveIdent(name: string, text: string, pos: number, global: Map<string, string>): string | undefined {
  let found: string | undefined
  for (const m of text.slice(0, pos).matchAll(CONST_RE)) if (m[2] === name) found = m[3]
  if (found === undefined) {
    // 文件后部的顶层常量（模块级，使用点在函数体内）
    for (const m of text.matchAll(CONST_RE)) if (m[2] === name && !m[0].startsWith('\n ')) found = m[3]
  }
  return found ?? global.get(name)
}

function normElems(expr: string, text: string, pos: number, global: Map<string, string>, depth = 0): string[] {
  const e = expr.replace(/\s+/g, ' ').replace(/ as const$/, '')
  if (e.startsWith('[') && e.endsWith(']')) {
    return splitTop(e.slice(1, -1)).flatMap((el) => {
      if (/^'[^']*'$/.test(el)) return [el]
      if (el.startsWith('`')) return [el]
      if (el.startsWith('...')) {
        const inner = el.slice(3)
        if (/^\w+$/.test(inner)) {
          const v = depth < 3 ? resolveIdent(inner, text, pos, global) : undefined
          if (v?.startsWith('[')) return normElems(v, text, pos, global, depth + 1)
        }
        return [`...${inner.replace(/\(.*\)$/, '(*)')}`]
      }
      if (/^[A-Z][A-Z0-9_]*$/.test(el)) {
        const v = depth < 3 ? resolveIdent(el, text, pos, global) : undefined
        if (v?.startsWith("'")) return [v]
        return [el]
      }
      const idx = /^([A-Z][A-Z0-9_]*)\[0\]$/.exec(el)
      if (idx && depth < 3) {
        const v = resolveIdent(idx[1] as string, text, pos, global)
        if (v?.startsWith('[')) return [normElems(v, text, pos, global, depth + 1)[0] ?? '*']
      }
      return ['*']
    })
  }
  if (/^\w+$/.test(e) && depth < 3) {
    const v = resolveIdent(e, text, pos, global)
    if (v?.startsWith('[')) return normElems(v, text, pos, global, depth + 1)
    return [`<${e}>`]
  }
  // 键工厂调用：按函数名归并
  const call = /^([\w.]+)\(/.exec(e)
  if (call) return [`<${call[1]}(*)>`]
  return [`<${e}>`]
}

/** 光标前最近的未闭合 { 与其匹配的 }，返回对象字面量文本。 */
function enclosingObject(s: string, pos: number): { start: number; text: string } {
  let depth = 0
  let start = pos
  for (let i = pos - 1; i >= 0; i--) {
    const c = s[i]
    if (c === '}') depth++
    else if (c === '{') {
      if (depth === 0) {
        start = i
        break
      }
      depth--
    }
  }
  depth = 0
  let end = s.length
  for (let i = start; i < s.length; i++) {
    const c = s[i]
    if (c === '{') depth++
    else if (c === '}') {
      depth--
      if (depth === 0) {
        end = i + 1
        break
      }
    }
  }
  return { start, text: s.slice(start, end) }
}

function scan(roots: string[]): Site[] {
  const files = roots.flatMap(sources)
  const global = exportedConsts(files)
  const out: Site[] = []
  for (const f of files) {
    const text = readFileSync(f, 'utf8')
    const lineOf = (i: number) => text.slice(0, i).split('\n').length
    const rel = relative(WEB, f)
    for (const m of text.matchAll(/\bqueryKey\s*:/g)) {
      const pos = m.index
      const obj = enclosingObject(text, pos)
      const before = text.slice(Math.max(0, obj.start - 40), obj.start)
      const hasFn = /\bqueryFn\s*:/.test(obj.text)
      const observer = !hasFn && /\buse(?:Infinite)?Query(?:<[^(]*>)?\(\s*$/.test(before)
      if (!hasFn && !observer) continue // invalidate / cancel 等过滤条件
      const sig = `[${normElems(takeExpr(text, pos + m[0].length), text, pos, global).join(', ')}]`
      const kind = observer
        ? 'observe'
        : /\b(getNextPageParam|initialPageParam)\b/.test(obj.text) || /useInfiniteQuery(?:<[^(]*>)?\(\s*$/.test(before)
          ? 'infinite'
          : 'query'
      out.push({ file: rel, line: lineOf(pos), sig, kind })
    }
    for (const m of text.matchAll(/\.setQueryData(?:<[^>]*>)?\(/g)) {
      const pos = m.index + m[0].length
      const sig = `[${normElems(takeExpr(text, pos), text, pos, global).join(', ')}]`
      out.push({ file: rel, line: lineOf(pos), sig, kind: 'set' })
    }
  }
  return out
}

function groups(sites: Site[]): Map<string, Site[]> {
  const g = new Map<string, Site[]>()
  for (const s of sites) g.set(s.sig, [...(g.get(s.sig) ?? []), s])
  return g
}

const where = (ss: Site[]) => ss.map((s) => `${s.file}:${s.line}(${s.kind})`).join(' ')

describe.each(Object.keys(SCOPES))('查询缓存键形状一致（%s，ADR-219）', (scope) => {
  const sites = scan(SCOPES[scope] as string[])
  const g = groups(sites)

  it('扫描到查询定义', () => {
    expect(sites.length).toBeGreaterThan(30)
  })

  it('多处共用的键都已核对登记（新增重复请收敛到共享工厂，或核对 queryFn 原始返回一致后登记）', () => {
    const reviewed = REVIEWED[scope] ?? {}
    const missing = [...g]
      .filter(([sig, ss]) => ss.length > 1 && !(sig in reviewed))
      .map(([sig, ss]) => `${sig} ← ${where(ss)}`)
    expect(missing).toEqual([])
  })

  it('同一键不混用 useInfiniteQuery 与普通查询', () => {
    const mixed = [...g]
      .filter(([, ss]) => {
        const kinds = new Set(ss.filter((s) => s.kind === 'query' || s.kind === 'infinite').map((s) => s.kind))
        return kinds.size > 1
      })
      .map(([sig, ss]) => `${sig} ← ${where(ss)}`)
    expect(mixed).toEqual([])
  })

  it('字面量判别符与参数不在同一位置相撞', () => {
    const sigs = [...g.keys()].filter((s) => !s.includes('<'))
    const parsed = sigs.map((s) => ({ s, el: splitTop(s.slice(1, -1)) }))
    const hits: string[] = []
    for (let i = 0; i < parsed.length; i++) {
      for (let j = i + 1; j < parsed.length; j++) {
        const a = parsed[i] as { s: string; el: string[] }
        const b = parsed[j] as { s: string; el: string[] }
        if (a.el.length !== b.el.length || a.el[0] !== b.el[0]) continue
        // 一方是另一方的特化（每个位置相同，或一方字面量、另一方参数，且方向一致）时，参数取到该字面量即撞键
        const lit = (v: string) => v.startsWith("'")
        const dirs = new Set<string>()
        let ok = true
        a.el.forEach((x, k) => {
          const y = b.el[k] as string
          if (x === y) return
          if (lit(x) && y === '*') dirs.add('a')
          else if (x === '*' && lit(y)) dirs.add('b')
          else ok = false
        })
        const clash = dirs.size === 1
        const ok2 = COLLISION_OK[scope] ?? {}
        if (ok && clash && !(`${a.s} ⇄ ${b.s}` in ok2) && !(`${b.s} ⇄ ${a.s}` in ok2))
          hits.push(`${a.s} ← ${where(g.get(a.s) ?? [])} ⇄ ${b.s} ← ${where(g.get(b.s) ?? [])}`)
      }
    }
    expect(hits).toEqual([])
  })
})
