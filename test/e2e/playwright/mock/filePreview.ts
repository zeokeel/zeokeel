// 第六轮 r6files（ADR-347～350）：文件预览、改动对比、历史版本、恢复、导出 Word 的 mock。
// 预览按扩展名给出近似后端的结构；文件可带 preview 覆盖（docx/xlsx/pptx 等由测试直接给出预览结果）。
import { type Args, type MockBackend, newId, notFound } from './backend.ts'

export interface PreviewFile {
  path: string
  name: string
  bytes: number
  mime: string
  content: string
  modifiedAt: string
  taskId?: string
  preview?: Record<string, unknown>
  versions?: Array<{ content: string; source: string; createdAt: string }>
}

type Downloads = Map<string, { name: string; body: Buffer; mime: string }>

const ext = (name: string) => name.split('.').pop()?.toLowerCase() ?? ''
const now = () => new Date().toISOString()

function csvRows(text: string): string[][] {
  return text
    .split('\n')
    .filter((l) => l !== '')
    .map((l) => l.split(','))
}

function unifiedDiff(a: string, b: string): { diff: string; added: number; removed: number } {
  const x = a.split('\n')
  const y = b.split('\n')
  const out = ['--- 早先', '+++ 现在', `@@ -1,${x.length} +1,${y.length} @@`]
  let added = 0
  let removed = 0
  for (const l of x)
    if (!y.includes(l)) {
      out.push(`-${l}`)
      removed++
    } else out.push(` ${l}`)
  for (const l of y)
    if (!x.includes(l)) {
      out.push(`+${l}`)
      added++
    }
  return { diff: out.join('\n'), added, removed }
}

/** 注册 platform.assistant.file.preview / diff / versions / restore / export。 */
export function installFilePreview(b: MockBackend, workspace: PreviewFile[], downloads: Downloads) {
  const versions = new Map<string, Array<{ id: string; content: string; source: string; createdAt: string }>>()
  for (const f of workspace)
    if (f.versions?.length)
      versions.set(
        f.path,
        f.versions.map((v) => ({ id: newId(), ...v })),
      )
  const find = (p: unknown) => {
    const f = workspace.find((x) => x.path === p)
    if (!f) throw notFound('文件不存在')
    return f
  }
  const item = (f: PreviewFile) => ({
    path: f.path,
    name: f.name,
    bytes: f.bytes,
    mime: f.mime,
    modifiedAt: f.modifiedAt,
    previewable: true,
    source: 'workspace',
  })
  const capture = (path: string, content: string, source: string) => {
    const list = versions.get(path) ?? []
    if (list[0]?.content === content) return
    list.unshift({ id: newId(), content, source, createdAt: now() })
    versions.set(path, list)
  }

  b.on('platform.assistant.file.preview', (a: Args) => {
    const vid = a.versionId ? String(a.versionId) : ''
    let f: PreviewFile | undefined = workspace.find((x) => x.path === a.path)
    if (vid) {
      const v = versions.get(String(a.path))?.find((x) => x.id === vid)
      if (!v) throw notFound('版本不存在')
      const name = String(a.path).split('/').pop() ?? ''
      f = {
        path: String(a.path),
        name,
        bytes: v.content.length,
        mime: 'text/plain',
        content: v.content,
        modifiedAt: v.createdAt,
      }
    }
    if (!f) throw notFound('文件不存在')
    const base = { ...item(f), ...(vid ? { versionId: vid } : {}) }
    if (f.preview && !vid) return { ...base, ...f.preview }
    const e = ext(f.name)
    if (e === 'md' || e === 'markdown') return { ...base, kind: 'markdown', text: f.content }
    if (e === 'csv') {
      const all = csvRows(f.content)
      const offset = Number(a.offset ?? 0)
      const page = all.slice(offset, offset + 200)
      return {
        ...base,
        kind: 'table',
        table: {
          sheets: [],
          rows: page,
          offset,
          totalRows: all.length,
          columns: Math.max(0, ...page.map((r) => r.length)),
        },
      }
    }
    if (e === 'pdf' || e === 'png' || e === 'jpg') {
      const tok = newId()
      downloads.set(tok, { name: f.name, body: Buffer.from(f.content, 'utf8'), mime: f.mime })
      return { ...base, kind: e === 'pdf' ? 'pdf' : 'image', url: `/agent/files/${tok}` }
    }
    if (['txt', 'json', 'py', 'js', 'ts', 'go', 'yaml', 'yml', 'sql', 'log'].includes(e)) {
      const lang = e === 'txt' || e === 'log' ? '' : e
      return { ...base, kind: 'text', text: f.content, language: lang, lines: f.content.split('\n').length }
    }
    return { ...base, kind: 'unsupported' }
  })

  b.on('platform.assistant.file.versions', (a: Args) => {
    const f = workspace.find((x) => x.path === a.path)
    const list = versions.get(String(a.path)) ?? []
    return {
      path: a.path,
      exists: f !== undefined,
      items: list.map((v, i) => ({
        id: v.id,
        bytes: v.content.length,
        source: v.source,
        createdAt: v.createdAt,
        current: i === 0 && f !== undefined && f.content === v.content,
      })),
    }
  })

  b.on('platform.assistant.file.diff', (a: Args) => {
    const f = find(a.path)
    const list = versions.get(f.path) ?? []
    const from = a.versionId ? list.find((v) => v.id === a.versionId) : list.find((v) => v.content !== f.content)
    if (!from) return { diff: '', added: 0, removed: 0 }
    return { ...unifiedDiff(from.content, f.content), from: { versionId: from.id, createdAt: from.createdAt } }
  })

  b.on('platform.assistant.file.restore', (a: Args) => {
    const path = String(a.path)
    const v = versions.get(path)?.find((x) => x.id === a.versionId)
    if (!v) throw notFound('版本不存在')
    let f = workspace.find((x) => x.path === path)
    if (f) capture(path, f.content, 'before_edit')
    else {
      f = { path, name: path.split('/').pop() ?? path, bytes: 0, mime: 'text/plain', content: '', modifiedAt: now() }
      workspace.unshift(f)
    }
    f.content = v.content
    f.bytes = Buffer.byteLength(v.content)
    f.modifiedAt = now()
    f.preview = undefined
    capture(path, v.content, 'restore')
    return item(f)
  })

  b.on('platform.assistant.file.export', (a: Args) => {
    const f = find(a.path)
    if (!['md', 'markdown'].includes(ext(f.name))) throw notFound('只有 Markdown 报告可以导出为 Word')
    const path = f.path.replace(/\.[^.]+$/, '.docx')
    const body = `DOCX:${f.content}`
    let out = workspace.find((x) => x.path === path)
    if (out) {
      capture(path, out.content, 'before_edit')
      out.content = body
      out.bytes = body.length
      out.modifiedAt = now()
    } else {
      out = {
        path,
        name: path.split('/').pop() ?? path,
        bytes: body.length,
        mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
        content: body,
        modifiedAt: now(),
        preview: { kind: 'html', html: `<p>${f.content.replace(/[<>&]/g, '')}</p>` },
      }
      workspace.unshift(out)
    }
    capture(path, body, 'export')
    // 导出结果直接带下载地址（B11）：界面不再另调下载接口
    const tok = newId()
    downloads.set(tok, { name: out.name, body: Buffer.from(body, 'utf8'), mime: out.mime })
    return {
      ...item(out),
      downloadUrl: `/agent/files/${tok}`,
      downloadExpiresAt: new Date(Date.now() + 600_000).toISOString(),
    }
  })
}
