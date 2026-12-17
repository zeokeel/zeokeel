import { type Dirent, readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 设计系统一致性的静态检查（第 12.10 节、第 12.7 节，ADR-125 / ADR-126）：扫描 web/apps/*/src 与 web/packages/*/src，防止回退。
const WEB = fileURLToPath(new URL('../../../', import.meta.url))

function sources(dir: string): string[] {
  let entries: Dirent[]
  try {
    entries = readdirSync(dir, { withFileTypes: true })
  } catch {
    return []
  }
  return entries.flatMap((d) => {
    const p = join(dir, d.name)
    if (d.isDirectory()) return d.name === 'node_modules' || d.name === 'generated' ? [] : sources(p)
    return /\.tsx?$/.test(d.name) && !/\.test\.tsx?$/.test(d.name) ? [p] : []
  })
}

function allSources(): string[] {
  return ['apps', 'packages'].flatMap((top) =>
    readdirSync(join(WEB, top), { withFileTypes: true })
      .filter((d) => d.isDirectory() && d.name !== 'node_modules')
      .flatMap((d) => sources(join(WEB, top, d.name, 'src'))),
  )
}

/** 逐个 JSX 开标签 <Tag …> 检查是否带 color 属性（跨行）。 */
function coloredTags(text: string): number[] {
  const lines: number[] = []
  for (const m of text.matchAll(/<Tag\b([^>]*?)>/gs)) {
    if (/\bcolor=/.test(m[1] ?? '')) lines.push(text.slice(0, m.index).split('\n').length)
  }
  return lines
}

/** 允许的例外（文件相对 web/）：环境标签用 DSL 配置的环境色，不是状态。 */
const TAG_ALLOW = new Set(['apps/console/src/shared/DeploymentTag.tsx'])

/** 日期格式器只允许出现在统一工具与内部计算（按时区取日期分量、日历 / 甘特刻度）中。 */
const DATE_ALLOW = new Set([
  'packages/ui/src/datetime.ts',
  'packages/renderer/src/format.ts',
  'packages/renderer/src/date.ts',
  'packages/renderer/src/sla.ts',
  'packages/renderer/src/calendar.ts',
  'packages/renderer/src/CalendarView.tsx',
  'packages/renderer/src/GanttView.tsx',
  'packages/renderer/src/gantt.ts',
  'packages/renderer/src/dashboard.ts',
  'packages/renderer/src/viewmodel.ts',
  'packages/cel/src/convert.ts',
  'packages/jsonforms-antd/src/device/image.ts',
])

describe('状态标签统一走 StatusTag（ADR-125）', () => {
  it('源码中没有带 color 的 <Tag>（antd 预设色或 antd-mobile 色），改用 StatusTag 的 tone', () => {
    const hits = allSources().flatMap((f) => {
      const rel = relative(WEB, f)
      if (TAG_ALLOW.has(rel)) return []
      return coloredTags(readFileSync(f, 'utf8')).map((n) => `${rel}:${n}`)
    })
    expect(hits).toEqual([])
  })
})

describe('日期时间统一走 @zeokeel/ui 的 datetime（ADR-126）', () => {
  it('源码中没有 toLocaleString / toLocaleDateString / toLocaleTimeString 与自建的 Intl.DateTimeFormat', () => {
    const hits = allSources().flatMap((f) => {
      const rel = relative(WEB, f)
      if (DATE_ALLOW.has(rel)) return []
      const out: string[] = []
      readFileSync(f, 'utf8')
        .split('\n')
        .forEach((line, i) => {
          // Intl.DateTimeFormat() 无参数只用来取浏览器时区，允许
          if (/\.toLocale(Date|Time)?String\(|new Intl\.(DateTimeFormat|RelativeTimeFormat)\(/.test(line))
            out.push(`${rel}:${i + 1}`)
        })
      return out
    })
    expect(hits).toEqual([])
  })
})
