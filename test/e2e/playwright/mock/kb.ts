// 企业知识库（第 22 章，ADR-355～358）的模拟能力。结构按后端 internal/platform/kb*.go：
// 角色：role=admin 为平台管理员；kbAdmins 中的人为知识库管理员；授权命中者只读；其余人看不到（not_found）。
// 导入资料后立即生成一次 "已完成" 的整理（模拟 AI：按资料标题新建一页并更新总览）；测试可用 failNextCompile / scanned 文件名模拟失败。
import {
  ApiFailure,
  type Args,
  type CallCtx,
  forbidden,
  invalid,
  type MockBackend,
  type MockUser,
  newId,
  notFound,
} from './backend.ts'

interface Page {
  path: string
  title: string
  summary: string
  content: string
  sources: string[]
  locked: boolean
  version: number
  editedBy: 'ai' | 'human'
  editorId?: string
  humanEditedAt?: string
  updatedAt: string
  history: Array<{
    version: number
    title: string
    summary: string
    path: string
    content: string
    editedBy: 'ai' | 'human'
    editorId?: string
    note?: string
    createdAt: string
  }>
}

interface Source {
  id: string
  title: string
  kind: 'text' | 'file'
  fileName?: string
  bytes: number
  text: string
  status: 'pending' | 'compiled' | 'failed'
  error?: string
  importedBy: string
  importedAt: string
}

interface Compile {
  id: string
  mode: 'incremental' | 'rebuild'
  status: 'queued' | 'running' | 'done' | 'failed'
  requestedBy: string
  sourceIds: string[]
  summary: string
  error?: string
  changes: Array<{ op: string; path: string; title: string; humanEdited?: boolean }>
  log: Array<{ at: string; text: string }>
  createdAt: string
}

export interface MockKB {
  id: string
  name: string
  description: string
  admins: string[]
  grants: Array<{ type: 'user' | 'group' | 'department' | 'all'; id?: string }>
  pages: Page[]
  sources: Source[]
  compiles: Compile[]
  createdAt: string
}

export interface KBMock {
  kbs: MockKB[]
  /** 下一次整理失败（模拟余额不足等）。 */
  failNextCompile?: string
  /** 下一次整理停在 "正在整理"。 */
  holdNextCompile?: boolean
}

const now = () => new Date().toISOString()

export function installKB(b: MockBackend, seed: { kbs?: MockKB[] } = {}): KBMock {
  const m: KBMock = { kbs: seed.kbs ?? [] }
  const isPA = (u: MockUser) => u.role === 'admin'
  const roleOf = (u: MockUser, kb: MockKB): 'admin' | 'reader' | undefined => {
    if (isPA(u) || kb.admins.includes(u.id)) return 'admin'
    if (
      kb.grants.some(
        (g) =>
          g.type === 'all' || (g.type === 'user' && g.id === u.id) || (g.type === 'department' && g.id === 'dep_root'),
      )
    )
      return 'reader'
    return undefined
  }
  const find = (ctx: CallCtx, id: unknown, manage = false) => {
    const kb = m.kbs.find((k) => k.id === id)
    const role = kb && roleOf(ctx.user, kb)
    if (!kb || !role) throw notFound('知识库不存在或你没有查看权限')
    if (manage && role !== 'admin') throw forbidden('只有这个知识库的管理员可以操作')
    return { kb, role }
  }
  const name = (id?: string) => (id ? (b.userById(id)?.displayName ?? '') : '')
  const lastCompile = (kb: MockKB) => kb.compiles[0]
  const item = (u: MockUser, kb: MockKB) => ({
    id: kb.id,
    name: kb.name,
    description: kb.description,
    icon: '',
    role: roleOf(u, kb),
    pages: kb.pages.length,
    sources: kb.sources.length,
    compileStatus: lastCompile(kb)?.status ?? '',
    createdAt: kb.createdAt,
    updatedAt: kb.createdAt,
  })
  const brief = (p: Page) => ({
    path: p.path,
    title: p.title,
    summary: p.summary,
    editedBy: p.editedBy,
    humanEdited: Boolean(p.humanEditedAt),
    locked: p.locked,
    version: p.version,
    updatedAt: p.updatedAt,
  })
  const pageView = (kb: MockKB, p: Page) => ({
    kbId: kb.id,
    path: p.path,
    title: p.title,
    summary: p.summary,
    content: p.content,
    sources: p.sources
      .map((id) => ({ id, title: kb.sources.find((s) => s.id === id)?.title ?? '' }))
      .filter((s) => s.title),
    locked: p.locked,
    version: p.version,
    editedBy: p.editedBy,
    ...(p.editorId ? { editorName: name(p.editorId) } : {}),
    ...(p.humanEditedAt ? { humanEditedAt: p.humanEditedAt } : {}),
    createdAt: p.updatedAt,
    updatedAt: p.updatedAt,
  })
  const grantView = (g: MockKB['grants'][number]) => ({
    ...g,
    name:
      g.type === 'user'
        ? name(g.id)
        : g.type === 'department'
          ? g.id === 'dep_root'
            ? '总部'
            : ''
          : g.type === 'group'
            ? '项目组'
            : '',
  })
  const compileView = (kb: MockKB, c: Compile) => ({
    ...c,
    kbId: kb.id,
    requesterName: name(c.requestedBy),
    modelCalls: 4,
    inputTokens: 12000,
    outputTokens: 3000,
  })
  const detail = (u: MockUser, kb: MockKB) => {
    const role = roleOf(u, kb)
    return {
      kb: item(u, kb),
      pages: kb.pages.map(brief),
      ...(role === 'admin'
        ? {
            admins: kb.admins.map((id) => ({ id, name: name(id) })),
            grants: kb.grants.map(grantView),
            ...(lastCompile(kb) ? { lastCompile: compileView(kb, lastCompile(kb) as Compile) } : {}),
          }
        : {}),
    }
  }
  const write = (p: Page, patch: Partial<Page>, editedBy: 'ai' | 'human', editorId?: string, note?: string) => {
    Object.assign(p, patch)
    p.version += 1
    p.editedBy = editedBy
    if (editorId) p.editorId = editorId
    else delete p.editorId
    if (editedBy === 'human') p.humanEditedAt = now()
    p.updatedAt = now()
    p.history.unshift({
      version: p.version,
      title: p.title,
      summary: p.summary,
      path: p.path,
      content: p.content,
      editedBy,
      ...(editorId ? { editorId } : {}),
      ...(note ? { note } : {}),
      createdAt: p.updatedAt,
    })
  }
  const newPage = (
    path: string,
    title: string,
    content: string,
    sources: string[],
    editedBy: 'ai' | 'human',
    editorId?: string,
  ): Page => {
    const at = now()
    return {
      path,
      title,
      summary: '',
      content,
      sources,
      locked: false,
      version: 1,
      editedBy,
      ...(editorId ? { editorId } : {}),
      ...(editedBy === 'human' ? { humanEditedAt: at } : {}),
      updatedAt: at,
      history: [
        { version: 1, title, summary: '', path, content, editedBy, ...(editorId ? { editorId } : {}), createdAt: at },
      ],
    }
  }
  /** 模拟 AI 整理：每份待整理资料生成 "资料/<标题>" 一页，并重写总览。 */
  const compile = (kb: MockKB, by: string, mode: Compile['mode']) => {
    const pending = kb.sources.filter((s) => s.status === 'pending' || (mode === 'rebuild' && s.status === 'compiled'))
    const c: Compile = {
      id: newId(),
      mode,
      status: 'done',
      requestedBy: by,
      sourceIds: pending.map((s) => s.id),
      summary: '',
      changes: [],
      log: [],
      createdAt: now(),
    }
    kb.compiles.unshift(c)
    if (m.holdNextCompile) {
      m.holdNextCompile = false
      c.status = 'running'
      c.log.push({ at: now(), text: `阅读资料「${pending[0]?.title ?? ''}」` })
      return
    }
    if (m.failNextCompile) {
      c.status = 'failed'
      c.error = m.failNextCompile
      m.failNextCompile = undefined
      return
    }
    for (const s of pending) {
      c.log.push({ at: now(), text: `阅读资料「${s.title}」` })
      const path = `资料/${s.title}`
      const existing = kb.pages.find((p) => p.path === path)
      const content = `# ${s.title}\n\n${s.text}\n\n来源：${s.title}\n\n相关：[[index|总览]]`
      if (existing) {
        if (!existing.locked) {
          write(existing, { content, sources: [s.id] }, 'ai')
          c.changes.push({
            op: 'update',
            path,
            title: existing.title,
            ...(existing.humanEditedAt ? { humanEdited: true } : {}),
          })
        }
      } else {
        kb.pages.push(newPage(path, s.title, content, [s.id], 'ai'))
        c.changes.push({ op: 'create', path, title: s.title })
      }
      s.status = 'compiled'
    }
    const toc = kb.pages
      .filter((p) => p.path !== 'index')
      .map((p) => `- [[${p.path}|${p.title}]]`)
      .join('\n')
    const indexContent = `# ${kb.name}\n\n${kb.description}\n\n## 目录\n\n${toc}`
    const index = kb.pages.find((p) => p.path === 'index')
    if (!index) {
      kb.pages.unshift(newPage('index', '总览', indexContent, [], 'ai'))
      c.changes.push({ op: 'create', path: 'index', title: '总览' })
    } else if (!index.locked) {
      write(index, { content: indexContent }, 'ai')
      c.changes.push({ op: 'update', path: 'index', title: '总览' })
    }
    c.summary = `整理了 ${pending.length} 份资料，${c.changes.length} 处页面变化`
    c.log.push({ at: now(), text: '整理完成' })
  }

  b.on('platform.kb.list', (_a: Args, ctx: CallCtx) => ({
    items: m.kbs.filter((k) => roleOf(ctx.user, k)).map((k) => item(ctx.user, k)),
    canCreate: isPA(ctx.user),
  }))
  b.on('platform.kb.get', (a: Args, ctx: CallCtx) => detail(ctx.user, find(ctx, a.id).kb))
  b.on('platform.kb.create', (a: Args, ctx: CallCtx) => {
    if (!isPA(ctx.user)) throw forbidden('只有平台管理员可以新建知识库')
    const nm = String(a.name ?? '').trim()
    if (!nm) throw invalid('请填写名称', [{ field: 'name', reason: 'required', message: '请填写名称' }])
    if (m.kbs.some((k) => k.name.toLowerCase() === nm.toLowerCase()))
      throw new ApiFailure(409, 'conflict', `已有名为「${nm}」的知识库`)
    const kb: MockKB = {
      id: newId(),
      name: nm,
      description: String(a.description ?? ''),
      admins: (a.adminIds as string[] | undefined) ?? [],
      grants: [],
      pages: [],
      sources: [],
      compiles: [],
      createdAt: now(),
    }
    m.kbs.push(kb)
    return item(ctx.user, kb)
  })
  b.on('platform.kb.update', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.id, true)
    if (a.name !== undefined) kb.name = String(a.name)
    if (a.description !== undefined) kb.description = String(a.description)
    return item(ctx.user, kb)
  })
  b.on('platform.kb.delete', (a: Args, ctx: CallCtx) => {
    if (!isPA(ctx.user)) throw forbidden('只有平台管理员可以删除知识库')
    const { kb } = find(ctx, a.id)
    m.kbs.splice(m.kbs.indexOf(kb), 1)
    return { id: kb.id, deleted: true }
  })
  b.on('platform.kb.admins.set', (a: Args, ctx: CallCtx) => {
    if (!isPA(ctx.user)) throw forbidden('只有平台管理员可以指定知识库管理员')
    const { kb } = find(ctx, a.id)
    kb.admins = [...new Set((a.userIds as string[]) ?? [])]
    return { admins: kb.admins.map((id) => ({ id, name: name(id) })) }
  })
  b.on('platform.kb.grants.set', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.id, true)
    kb.grants = ((a.grants as MockKB['grants']) ?? []).map((g) =>
      g.type === 'all' ? { type: 'all' } : { type: g.type, id: g.id as string },
    )
    return { grants: kb.grants.map(grantView) }
  })
  b.on('platform.kb.page.get', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.kbId)
    const p = kb.pages.find((x) => x.path === a.path)
    if (!p) throw notFound('页面不存在')
    return pageView(kb, p)
  })
  b.on('platform.kb.page.save', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.kbId, true)
    const path = String(a.path ?? '').trim()
    const p = kb.pages.find((x) => x.path === path)
    const title = String(a.title ?? '') || path.split('/').pop() || path
    if (!p) {
      const np = newPage(path, title, String(a.content ?? ''), [], 'human', ctx.user.id)
      np.summary = String(a.summary ?? '')
      np.locked = Boolean(a.locked)
      kb.pages.push(np)
      return pageView(kb, np)
    }
    if (a.baseVersion !== undefined && a.baseVersion !== p.version) {
      throw new ApiFailure(409, 'conflict', '页面已被修改，请刷新后再编辑')
    }
    const patch: Partial<Page> = {
      title,
      content: String(a.content ?? ''),
      summary: String(a.summary ?? ''),
      locked: Boolean(a.locked),
    }
    if (a.newPath) patch.path = String(a.newPath)
    write(p, patch, 'human', ctx.user.id)
    return pageView(kb, p)
  })
  b.on('platform.kb.page.delete', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.kbId, true)
    if (a.path === 'index') throw invalid('总览页不能删除', [])
    const i = kb.pages.findIndex((x) => x.path === a.path)
    if (i < 0) throw notFound('页面不存在')
    kb.pages.splice(i, 1)
    return { path: a.path, deleted: true }
  })
  b.on('platform.kb.page.versions', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.kbId, true)
    const p = kb.pages.find((x) => x.path === a.path)
    if (!p) throw notFound('页面不存在')
    const items = p.history.map((h) => ({
      version: h.version,
      path: h.path,
      title: h.title,
      editedBy: h.editedBy,
      ...(h.editorId ? { editorName: name(h.editorId) } : {}),
      ...(h.note ? { note: h.note } : {}),
      chars: h.content.length,
      createdAt: h.createdAt,
    }))
    if (a.version) {
      const h = p.history.find((x) => x.version === a.version)
      if (!h) throw notFound('版本不存在')
      return {
        items,
        content: h.content,
        version: { version: h.version, title: h.title, summary: h.summary, path: h.path },
      }
    }
    return { items }
  })
  b.on('platform.kb.page.rollback', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.kbId, true)
    const p = kb.pages.find((x) => x.path === a.path)
    const h = p?.history.find((x) => x.version === a.version)
    if (!p || !h) throw notFound('版本不存在')
    write(
      p,
      { title: h.title, content: h.content, summary: h.summary },
      'human',
      ctx.user.id,
      `回滚到第 ${h.version} 版`,
    )
    return pageView(kb, p)
  })
  b.on('platform.kb.search', (a: Args, ctx: CallCtx) => {
    const q = String(a.query ?? '').trim()
    const kbs = m.kbs.filter((k) => roleOf(ctx.user, k) && (!a.kbId || k.id === a.kbId))
    const items = kbs.flatMap((kb) =>
      kb.pages
        .filter((p) => p.title.includes(q) || p.content.includes(q))
        .map((p) => {
          const i = p.content.indexOf(q)
          return {
            kbId: kb.id,
            kbName: kb.name,
            path: p.path,
            title: p.title,
            summary: p.summary,
            snippet: i >= 0 ? p.content.slice(Math.max(0, i - 20), i + 40) : '',
          }
        }),
    )
    return { items }
  })
  const sourceView = (s: Source, withText = false) => ({
    id: s.id,
    title: s.title,
    kind: s.kind,
    ...(s.fileName ? { fileName: s.fileName } : {}),
    bytes: s.bytes,
    chars: s.text.length,
    status: s.status,
    ...(s.error ? { error: s.error } : {}),
    importerName: name(s.importedBy),
    importedAt: s.importedAt,
    ...(withText ? { text: s.text } : {}),
  })
  b.on('platform.kb.source.list', (a: Args, ctx: CallCtx) => ({
    items: find(ctx, a.kbId, true).kb.sources.map((s) => sourceView(s)),
  }))
  b.on('platform.kb.source.get', (a: Args, ctx: CallCtx) => {
    for (const kb of m.kbs) {
      const s = kb.sources.find((x) => x.id === a.id)
      if (s) {
        find(ctx, kb.id, Boolean(a.withFile))
        return {
          ...sourceView(s, true),
          ...(a.withFile ? { contentBase64: Buffer.from(s.text).toString('base64'), mime: 'text/plain' } : {}),
        }
      }
    }
    throw notFound('资料不存在')
  })
  b.on('platform.kb.source.import', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.kbId, true)
    const s: Source = {
      id: newId(),
      title: String(a.title),
      kind: 'text',
      bytes: 0,
      text: String(a.text),
      status: 'pending',
      importedBy: ctx.user.id,
      importedAt: now(),
    }
    kb.sources.unshift(s)
    compile(kb, ctx.user.id, 'incremental')
    return sourceView(s)
  })
  b.on('platform.kb.source.upload', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.kbId, true)
    const fileName = String(a.name ?? '')
    const text = Buffer.from(String(a.contentBase64 ?? ''), 'base64').toString('utf8')
    const scanned = /扫描/.test(fileName)
    const s: Source = {
      id: newId(),
      title: fileName.replace(/\.[^.]+$/, ''),
      kind: 'file',
      fileName,
      bytes: text.length,
      text: scanned ? '' : text,
      status: scanned ? 'failed' : 'pending',
      ...(scanned
        ? { error: '这份 PDF 是扫描件（图片），读不出文字；暂不支持图片文字识别（OCR），请导入文字版或粘贴文本' }
        : {}),
      importedBy: ctx.user.id,
      importedAt: now(),
    }
    kb.sources.unshift(s)
    if (!scanned) compile(kb, ctx.user.id, 'incremental')
    return sourceView(s)
  })
  b.on('platform.kb.source.delete', (a: Args, ctx: CallCtx) => {
    for (const kb of m.kbs) {
      const i = kb.sources.findIndex((x) => x.id === a.id)
      if (i >= 0) {
        find(ctx, kb.id, true)
        kb.sources.splice(i, 1)
        return { id: a.id, deleted: true }
      }
    }
    throw notFound('资料不存在')
  })
  b.on('platform.kb.compile.start', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.kbId, true)
    compile(kb, ctx.user.id, (a.mode as Compile['mode']) ?? 'rebuild')
    return compileView(kb, kb.compiles[0] as Compile)
  })
  b.on('platform.kb.compile.list', (a: Args, ctx: CallCtx) => {
    const { kb } = find(ctx, a.kbId, true)
    return { items: kb.compiles.map((c) => compileView(kb, c)) }
  })
  return m
}

/** 一个已有内容的示例知识库（总览 + 两页 + 一份资料）。 */
export function sampleKB(adminIds: string[], grants: MockKB['grants']): MockKB {
  const at = now()
  const src: Source = {
    id: newId(),
    title: '2026 报价规范',
    kind: 'text',
    bytes: 0,
    text: '标准版每年 2 万元，专业版每年 5 万元。超过 50 人按每人 300 元加收。',
    status: 'compiled',
    importedBy: adminIds[0] ?? '',
    importedAt: at,
  }
  const pg = (path: string, title: string, content: string, sources: string[] = []): Page => ({
    path,
    title,
    summary: '',
    content,
    sources,
    locked: false,
    version: 1,
    editedBy: 'ai',
    updatedAt: at,
    history: [{ version: 1, title, summary: '', path, content, editedBy: 'ai', createdAt: at }],
  })
  return {
    id: newId(),
    name: '销售手册',
    description: '报价、折扣与合同流程，销售同事日常查阅。',
    admins: adminIds,
    grants,
    pages: [
      pg(
        'index',
        '总览',
        '# 销售手册\n\n本手册汇总报价与合同流程。\n\n- [[报价/标准报价|标准报价]]\n- [[合同/审批流程]]',
      ),
      pg(
        '报价/标准报价',
        '标准报价',
        '## 版本与价格\n\n| 版本 | 年费 |\n| --- | --- |\n| 标准版 | 2 万元 |\n| 专业版 | 5 万元 |\n\n超过 50 人按每人 300 元加收（待核实：旧版资料写的是 280 元）。\n\n来源：2026 报价规范',
        [src.id],
      ),
      pg('合同/审批流程', '审批流程', '合同金额 10 万元以上需销售总监审批。\n\n参见 [[报价/标准报价]]。'),
    ],
    sources: [src],
    compiles: [],
    createdAt: at,
  }
}
