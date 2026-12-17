import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 布局约定的源码守卫（第 12.10.4 节、ADR-135）：管理列表的行内操作统一用 RowActions，
// 危险操作（删除、停用、撤销等）不在每一行外露红色小按钮，收进 "更多" 菜单并二次确认。
const ROOT = fileURLToPath(new URL('.', import.meta.url))
const ADMIN_DIRS = ['features/platform-admin', 'features/app-admin', 'features/me', 'features/federation', 'shared']

function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((d) => {
    const p = join(dir, d.name)
    if (d.isDirectory()) return sources(p)
    return /\.tsx$/.test(d.name) && !/\.test\.tsx$/.test(d.name) ? [p] : []
  })
}

/** 每个 <Button …>…</Button> 或 <Button … /> 片段（足以识别属性组合）。 */
function buttons(src: string): Array<{ text: string; line: number }> {
  const out: Array<{ text: string; line: number }> = []
  const re = /<Button\b/g
  for (let m = re.exec(src); m; m = re.exec(src)) {
    const rest = src.slice(m.index)
    const end = Math.min(...['</Button>', '/>'].map((s) => rest.indexOf(s)).filter((i) => i >= 0))
    out.push({ text: rest.slice(0, end), line: src.slice(0, m.index).split('\n').length })
  }
  return out
}

describe('管理列表行内操作（ADR-135）', () => {
  it('管理页面不在表格行内外露红色小按钮（危险操作进 RowActions 的 "更多" 菜单）', () => {
    const hits: string[] = []
    for (const d of ADMIN_DIRS) {
      for (const f of sources(join(ROOT, d))) {
        for (const b of buttons(readFileSync(f, 'utf8'))) {
          if (/\bdanger\b/.test(b.text) && /size="small"/.test(b.text)) hits.push(`${relative(ROOT, f)}:${b.line}`)
        }
      }
    }
    expect(hits).toEqual([])
  })
})

describe('并排的栅格列在窄屏堆叠（第 12.12.5 节，375 宽度走查）', () => {
  it('<Col span={N}>（N < 24）同时声明 xs 断点，手机上不挤成两窄列', () => {
    const bad: string[] = []
    for (const f of sources(join(ROOT, 'features'))) {
      const src = readFileSync(f, 'utf8')
      const re = /<Col\b[^>]*>/g
      for (let m = re.exec(src); m; m = re.exec(src)) {
        const span = /\bspan=\{(\d+)\}/.exec(m[0])?.[1]
        if (span && Number(span) < 24 && !/\bxs=/.test(m[0])) {
          bad.push(`${relative(ROOT, f)}:${src.slice(0, m.index).split('\n').length}`)
        }
      }
    }
    expect(bad).toEqual([])
  })
})
