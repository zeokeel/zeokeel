import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 错误显示一律经 describeError / errorText / ErrorState（第 12.10.6 节、ADR-041）：平台缺陷不显示原始消息。
// 这里扫描源码，防止再出现直接显示 e.message / q.error.message 的写法。
const ROOT = fileURLToPath(new URL('.', import.meta.url))
const RAW = [
  /\b\w+\.error\.message\b/,
  /title=\{err\.message\}/,
  /\? e\.message : String\(e\)/,
  /\? error\.message : String\(error\)/,
  /content: f\.message|message\.error\(f\.message\)/,
]
/** 允许的例外：不是把后端错误显示给用户（如解析本地 YAML / 表达式、协议转发）。 */
const ALLOW: ReadonlySet<string> = new Set([])

function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((d) => {
    const p = join(dir, d.name)
    if (d.isDirectory()) return sources(p)
    return /\.tsx?$/.test(d.name) && !/\.test\.tsx?$/.test(d.name) ? [p] : []
  })
}

describe('错误显示不直接使用原始消息（ADR-041）', () => {
  it('源码中没有 e.message / q.error.message 的直接显示', () => {
    const hits: string[] = []
    for (const f of sources(ROOT)) {
      const rel = relative(ROOT, f)
      readFileSync(f, 'utf8')
        .split('\n')
        .forEach((line, i) => {
          if (RAW.some((r) => r.test(line)) && !ALLOW.has(`${rel}:${i + 1}`) && !ALLOW.has(rel))
            hits.push(`${rel}:${i + 1}`)
        })
    }
    expect(hits).toEqual([])
  })
})

describe('空状态不只显示 "暂无数据"（第 12.10.4 节）', () => {
  it("源码中没有 t('common.empty') 的直接使用，改用 EmptyState 写清原因与去处", () => {
    const hits = sources(ROOT)
      .filter((f) => readFileSync(f, 'utf8').includes("t('common.empty')"))
      .map((f) => relative(ROOT, f))
    expect(hits).toEqual([])
  })
})

// 错误 / 空状态统一用 @zeokeel/ui 的线稿插画（EmptyState / ErrorView，ADR-146）：
// antd-mobile 的 ErrorBlock / Empty 自带彩色插画，与桌面端线稿风格冲突，不得直接使用。
describe('错误 / 空状态不用 antd-mobile 默认插画（ADR-146）', () => {
  it('源码中没有从 antd-mobile 引入 ErrorBlock / Empty / Result', () => {
    const hits: string[] = []
    for (const f of sources(ROOT)) {
      const text = readFileSync(f, 'utf8')
      for (const m of text.matchAll(/import\s*\{([^}]*)\}\s*from\s*'antd-mobile'/g)) {
        const names = (m[1] ?? '').split(',').map((s) => s.trim().split(/\s+as\s+/)[0])
        if (names.some((n) => n === 'ErrorBlock' || n === 'Empty' || n === 'Result')) hits.push(relative(ROOT, f))
      }
      if (/<(ErrorBlock|Empty)\b/.test(text)) hits.push(relative(ROOT, f))
    }
    expect([...new Set(hits)]).toEqual([])
  })
})
