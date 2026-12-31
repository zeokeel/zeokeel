import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 设计 token 的源码守卫（第 12.10.3 节、ADR-472）：间距、字号、字重、圆角取刻度内的值时用 tokens，
// 不在页面里写数字字面量；刻度外的间距贴近最近一档，筛选 / 输入控件宽度用 tokens.control.width（ADR-480）。
const ROOT = fileURLToPath(new URL('.', import.meta.url))
const WEB = fileURLToPath(new URL('../../..', import.meta.url))
const MOBILE = join(WEB, 'apps/mobile/src')

/** 尚未迁移、由其他改动负责的文件（个人助理任务卡，另有改动进行中）；迁移后从这里删掉。 */
const PENDING: string[] = []

function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((d) => {
    const p = join(dir, d.name)
    if (d.isDirectory()) return sources(p)
    return /\.tsx?$/.test(d.name) && !/\.test\.tsx?$/.test(d.name) ? [p] : []
  })
}

const SPACING =
  'margin|marginTop|marginBottom|marginLeft|marginRight|marginInline|marginBlock|marginInlineStart|marginInlineEnd|marginBlockStart|marginBlockEnd|padding|paddingTop|paddingBottom|paddingLeft|paddingRight|paddingInline|paddingBlock|paddingInlineStart|paddingInlineEnd|paddingBlockStart|paddingBlockEnd|gap|rowGap|columnGap'
/** 有对应 token 的数字字面量：间距刻度、字号、字重、圆角。 */
const ON_SCALE = new RegExp(
  `\\b(?:(?:${SPACING}): (?:4|8|12|16|20|24|32|40|48|64)|fontSize: (?:12|13|14|16|20|24|30)|fontWeight: (?:400|500|600)|borderRadius: (?:4|8|12|16))(?=[,\\s}])`,
)

describe('间距、字号、字重、圆角用 tokens（第 12.10.3 节，ADR-472）', () => {
  it('控制台与移动端的页面不写刻度内的数字字面量', () => {
    const hits: string[] = []
    for (const f of [...sources(ROOT), ...sources(MOBILE)]) {
      const rel = relative(WEB, f)
      if (PENDING.some((p) => rel.startsWith(p))) continue
      readFileSync(f, 'utf8')
        .split('\n')
        .forEach((line, i) => {
          if (ON_SCALE.test(line)) hits.push(`${rel}:${i + 1}`)
        })
    }
    expect(hits).toEqual([])
  })

  it('守卫能识别写死的值，也放过 token 与刻度外的值', () => {
    expect(ON_SCALE.test('style={{ marginBottom: 16 }}')).toBe(true)
    expect(ON_SCALE.test('{ fontSize: 12, color }')).toBe(true)
    expect(ON_SCALE.test('{ fontSize: 13, color }')).toBe(true)
    expect(ON_SCALE.test('style={{ borderRadius: 16 }}')).toBe(true)
    expect(ON_SCALE.test('style={{ borderRadius: 6 }}')).toBe(false)
    expect(ON_SCALE.test('{ marginBottom: tokens.space[4] }')).toBe(false)
    expect(ON_SCALE.test('{ marginTop: 0 }')).toBe(false)
    expect(ON_SCALE.test('{ width: 160 }')).toBe(false)
  })
})

/** 筛选 / 输入控件（antd 与平台封装的选择器）。 */
const CONTROL = String.raw`(?:Select|TreeSelect|Cascader|AutoComplete|Input(?:\.\w+)?|InputNumber|DatePicker(?:\.\w+)?|RangePicker|TimePicker|DepartmentSelect|UserSearchSelect|EntitySelect)`

/** 控件开标签的属性部分（按花括号配平找到标签结束的 ">"）。 */
function openTags(src: string, name: string): Array<{ text: string; line: number }> {
  const out: Array<{ text: string; line: number }> = []
  const re = new RegExp(`<${name}\\b`, 'g')
  for (let m = re.exec(src); m; m = re.exec(src)) {
    let depth = 0
    let end = src.length
    for (let i = m.index + 1; i < src.length; i++) {
      const ch = src[i]
      if (ch === '{') depth++
      else if (ch === '}') depth--
      else if (ch === '>' && depth === 0) {
        end = i
        break
      }
    }
    out.push({ text: src.slice(m.index, end), line: src.slice(0, m.index).split('\n').length })
  }
  return out
}

/** 控件或直接包住控件的 div 上写死的宽度（像素数字）。 */
function controlWidthHits(src: string): number[] {
  const lines = openTags(src, CONTROL)
    .filter((t) => /\bwidth: \d+/.test(t.text))
    .map((t) => t.line)
  const wrap = new RegExp(
    String.raw`<div style=\{\{ width: \d+[^}]*\}\}>\s*(?:<Form\.Item\b[^>]*>\s*)?<${CONTROL}\b`,
    'g',
  )
  for (let m = wrap.exec(src); m; m = wrap.exec(src)) lines.push(src.slice(0, m.index).split('\n').length)
  return lines
}

/** 间距属性写了刻度外的数字（0 与负的 token 表达式除外）。 */
const OFF_SCALE = new RegExp(`\\b(?:${SPACING}): (?!(?:0|4|8|12|16|20|24|32|40|48|64)(?=[,\\s}]))\\d+(?=[,\\s}])`)

describe('控件宽度与刻度外间距（第 12.10.3 节，ADR-480）', () => {
  const files = () =>
    [...sources(ROOT), ...sources(MOBILE)]
      .map((f) => ({ f, rel: relative(WEB, f) }))
      .filter(({ rel }) => !PENDING.some((p) => rel.startsWith(p)))

  it('筛选 / 输入控件的宽度用 tokens.control.width.{sm,md,lg}，不写像素数字', () => {
    const hits: string[] = []
    for (const { f, rel } of files())
      for (const l of controlWidthHits(readFileSync(f, 'utf8'))) hits.push(`${rel}:${l}`)
    expect(hits).toEqual([])
  })

  it('间距不写刻度外的数字（贴近最近一档并用 tokens.space）', () => {
    const hits: string[] = []
    for (const { f, rel } of files())
      readFileSync(f, 'utf8')
        .split('\n')
        .forEach((line, i) => {
          if (OFF_SCALE.test(line)) hits.push(`${rel}:${i + 1}`)
        })
    expect(hits).toEqual([])
  })

  it('守卫能识别控件上与包裹 div 上的宽度，放过 token、表格列宽与其他元素', () => {
    expect(controlWidthHits('<Select\n  allowClear\n  style={{ width: 180 }}\n/>')).toEqual([1])
    expect(controlWidthHits('<Input.Search onSearch={(v) => go({ q: v })} style={{ width: 240 }} />')).toEqual([1])
    expect(controlWidthHits('<div style={{ width: 240 }}>\n  <DepartmentSelect value={v} />')).toEqual([1])
    expect(controlWidthHits('<Select style={{ width: tokens.control.width.md }} />')).toEqual([])
    expect(controlWidthHits("columns={[{ title: 'a', width: 120 }]}")).toEqual([])
    expect(controlWidthHits('<div style={{ width: 360 }}>\n  <List />')).toEqual([])
    expect(controlWidthHits('<SelectionBar style={{ width: 100 }} />')).toEqual([])
    expect(OFF_SCALE.test('{ gap: 6 }')).toBe(true)
    expect(OFF_SCALE.test('{ marginTop: 2, color }')).toBe(true)
    expect(OFF_SCALE.test('{ gap: 8 }')).toBe(false)
    expect(OFF_SCALE.test('{ marginTop: 0 }')).toBe(false)
    expect(OFF_SCALE.test('{ gap: tokens.space[1] + 2 }')).toBe(false)
    expect(OFF_SCALE.test('{ width: 6 }')).toBe(false)
  })
})
