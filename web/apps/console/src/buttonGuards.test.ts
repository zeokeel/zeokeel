import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 按钮规范的源码守卫（第 12.10.4 节 "按钮与操作区"、ADR-472）。
const ROOT = fileURLToPath(new URL('.', import.meta.url))

function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((d) => {
    const p = join(dir, d.name)
    if (d.isDirectory()) return sources(p)
    return /\.tsx$/.test(d.name) && !/\.test\.tsx$/.test(d.name) ? [p] : []
  })
}

/** 尚未迁移、由其他改动负责的文件（个人助理任务卡，另有改动进行中）；迁移后从这里删掉。 */
const PENDING: string[] = []

/** 每个 <Popconfirm …>…</Popconfirm> 片段。 */
function popconfirms(src: string): Array<{ text: string; line: number }> {
  const out: Array<{ text: string; line: number }> = []
  const re = /<Popconfirm\b/g
  for (let m = re.exec(src); m; m = re.exec(src)) {
    const rest = src.slice(m.index)
    const end = rest.indexOf('</Popconfirm>')
    out.push({ text: end >= 0 ? rest.slice(0, end) : rest, line: src.slice(0, m.index).split('\n').length })
  }
  return out
}

describe('需要二次确认的按钮统一用 ConfirmButton（第 12.10.4 节，ADR-472）', () => {
  it('页面不再手写 <Popconfirm> 包 <Button>（危险操作改为对话框 + 红色确认按钮，确认文字与操作同名）', () => {
    const hits: string[] = []
    for (const f of sources(ROOT)) {
      const rel = relative(ROOT, f)
      if (PENDING.some((p) => rel.startsWith(p))) continue
      for (const p of popconfirms(readFileSync(f, 'utf8'))) {
        if (/<Button\b/.test(p.text)) hits.push(`${rel}:${p.line}`)
      }
    }
    expect(hits).toEqual([])
  })
})

/** 从 open（指向 "{"）开始取配平的花括号内容。 */
function braced(src: string, open: number): string {
  let depth = 0
  for (let i = open; i < src.length; i++) {
    if (src[i] === '{') depth++
    else if (src[i] === '}' && --depth === 0) return src.slice(open + 1, i)
  }
  return src.slice(open + 1)
}

/** PageHeader / AdminPage 的 actions 属性内容。 */
function headerActions(src: string): Array<{ text: string; line: number }> {
  const out: Array<{ text: string; line: number }> = []
  const re = /<(PageHeader|AdminPage)\b/g
  for (let m = re.exec(src); m; m = re.exec(src)) {
    const tagEnd = src.indexOf('>\n', m.index)
    const at = src.indexOf('actions={', m.index)
    if (at < 0 || (tagEnd >= 0 && at > tagEnd && !src.slice(m.index, at).includes('={'))) continue
    out.push({ text: braced(src, at + 'actions='.length), line: src.slice(0, m.index).split('\n').length })
  }
  return out
}

describe('页头操作区与按钮样式的链接（第 12.10.4 节 PageHeader，ADR-472）', () => {
  it('PageHeader / AdminPage 的 actions 里不放文字链接（<Link>、type="link"），用 LinkButton / Button，与其他页头按钮同一样式', () => {
    const hits: string[] = []
    for (const f of sources(ROOT)) {
      const rel = relative(ROOT, f)
      if (PENDING.some((p) => rel.startsWith(p))) continue
      for (const a of headerActions(readFileSync(f, 'utf8'))) {
        if (/<Link\b|type="link"/.test(a.text)) hits.push(`${rel}:${a.line}`)
      }
    }
    expect(hits).toEqual([])
  })

  it('不写 <Link tabIndex={-1}><Button/></Link>（链接里套按钮，键盘与读屏重复），改用 LinkButton', () => {
    const hits: string[] = []
    for (const f of sources(ROOT)) {
      const rel = relative(ROOT, f)
      if (PENDING.some((p) => rel.startsWith(p))) continue
      const src = readFileSync(f, 'utf8')
      const re = /<Link\b[^>]*>\s*<Button\b/g
      for (let m = re.exec(src); m; m = re.exec(src)) hits.push(`${rel}:${src.slice(0, m.index).split('\n').length}`)
    }
    expect(hits).toEqual([])
  })

  it('守卫能识别页头里的文字链接', () => {
    const src = `<AdminPage\n  title="x"\n  actions={\n    <Link to="/a">去</Link>\n  }\n>`
    expect(headerActions(src).map((a) => /<Link\b/.test(a.text))).toEqual([true])
  })
})

/** <Modal …> 的属性部分（到单独一行的 ">" 或 "/>" 为止）。 */
function modalAttrs(src: string): Array<{ text: string; line: number }> {
  const out: Array<{ text: string; line: number }> = []
  const re = /<Modal\b/g
  for (let m = re.exec(src); m; m = re.exec(src)) {
    const rest = src.slice(m.index)
    const end = rest.search(/\n\s*\/?>\s*\n/)
    out.push({ text: end >= 0 ? rest.slice(0, end) : rest, line: src.slice(0, m.index).split('\n').length })
  }
  return out
}

describe('对话框确认按钮写明动作（第 12.10.4 节 按钮与操作区，ADR-472）', () => {
  it('有 onOk 的 <Modal> 都给 okText（保存 / 创建 / 完成或具体动作），不显示笼统的 "确定"', () => {
    const hits: string[] = []
    for (const f of sources(ROOT)) {
      const rel = relative(ROOT, f)
      if (PENDING.some((p) => rel.startsWith(p))) continue
      for (const a of modalAttrs(readFileSync(f, 'utf8'))) {
        if (/\bonOk=/.test(a.text) && !/\bokText=/.test(a.text) && !/\bfooter=/.test(a.text))
          hits.push(`${rel}:${a.line}`)
      }
    }
    expect(hits).toEqual([])
  })
  it('守卫能识别缺 okText 的对话框', () => {
    const [m] = modalAttrs('<Modal\n  open\n  onOk={save}\n>\n  x\n</Modal>')
    expect(m && /\bonOk=/.test(m.text) && !/\bokText=/.test(m.text)).toBe(true)
  })
})

/** 每个 modal.confirm({…}) / Modal.confirm({…}) 的参数对象。 */
function confirmCalls(src: string): Array<{ text: string; line: number }> {
  const out: Array<{ text: string; line: number }> = []
  const re = /\b[mM]odal\.confirm\(\{/g
  for (let m = re.exec(src); m; m = re.exec(src)) {
    out.push({ text: braced(src, m.index + m[0].length - 1), line: src.slice(0, m.index).split('\n').length })
  }
  return out
}

describe('确认对话框的确认按钮写明动作（第 12.10.4 节 确认与危险操作，ADR-480）', () => {
  it('modal.confirm 都给 okText（与操作同名），不显示笼统的 "确定"', () => {
    const hits: string[] = []
    for (const f of sources(ROOT)) {
      const rel = relative(ROOT, f)
      if (PENDING.some((p) => rel.startsWith(p))) continue
      for (const c of confirmCalls(readFileSync(f, 'utf8'))) {
        if (!/\bokText\b/.test(c.text)) hits.push(`${rel}:${c.line}`)
      }
    }
    expect(hits).toEqual([])
  })
  it('守卫能识别缺 okText 的确认框', () => {
    const [a, b] = confirmCalls(
      "modal.confirm({ title: 'x', onOk: () => f({ a: 1 }) })\nModal.confirm({ okText: '删除' })",
    )
    expect([/\bokText\b/.test(a?.text ?? ''), /\bokText\b/.test(b?.text ?? '')]).toEqual([false, true])
  })
})
