// 内置模板（采购、进销存、报销）使用主从单据的新 DSL（组成关系、constraints、x-zeokeel-lookup、Posting、Conversion，
// ADR-060～066）：设计器能列出、分组、显示与编辑，不报错。
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { catalog } from './catalog.ts'
import { designerMessages } from './messages.ts'
import { fieldsOf, setFieldProp } from './object.ts'
import { renameFieldEverywhere } from './references.ts'
import { relationGraph } from './relations.ts'
import { editResource, listResources, resourceText } from './source.ts'

const root = join(import.meta.dirname, '../../../../dsl/templates')

/** 模板目录下全部资源 YAML（不含 template.yaml 与示例数据），合成一份多文档源文本。 */
function templateSource(name: string): string {
  const dir = join(root, name)
  const files: string[] = []
  const walk = (d: string) => {
    for (const f of readdirSync(d).sort()) {
      const p = join(d, f)
      if (statSync(p).isDirectory()) {
        if (f !== 'samples') walk(p)
      } else if (f.endsWith('.yaml') && f !== 'template.yaml') files.push(p)
    }
  }
  walk(dir)
  return files.map((p) => readFileSync(p, 'utf8').trim()).join('\n---\n')
}

describe('设计器显示主从单据模板（ADR-060～066）', () => {
  for (const [name, kinds] of [
    ['purchase', ['Conversion']],
    ['inventory', ['Posting']],
    ['expense', ['Posting']],
  ] as const) {
    it(`${name}：资源分组含 ${kinds.join('、')}，关系图与字段列表可构造，编辑一个字段不影响其他资源`, () => {
      const src = templateSource(name)
      const rs = listResources(src)
      const groups = catalog(rs).map((g) => g.kind)
      for (const k of kinds) expect(groups).toContain(k)
      const g = relationGraph(rs)
      expect(g.edges.length).toBeGreaterThan(0)
      for (const r of rs.filter((x) => x.kind === 'Object')) expect(() => fieldsOf(r.value as never)).not.toThrow()
      // 在第一个对象上改字段标题：其他资源（含 Posting / Conversion）文本不变
      const obj = rs.find((x) => x.kind === 'Object')
      if (!obj) throw new Error('没有对象')
      const field = fieldsOf(obj.value as never)[0]?.name ?? ''
      const out = editResource(src, obj.index, (d) => setFieldProp(d, field, 'title', '改过的标题'))
      for (const r of rs.filter((x) => x.kind === 'Posting' || x.kind === 'Conversion')) {
        expect(resourceText(out, r.index)).toBe(resourceText(src, r.index))
      }
    })
  }

  it('Posting、Conversion 有中英文分组名', () => {
    for (const lng of ['zh-CN', 'en-US'] as const) {
      const kinds = (designerMessages[lng] as unknown as { designer: { kinds: Record<string, string> } }).designer.kinds
      expect(kinds.Posting).toBeTruthy()
      expect(kinds.Conversion).toBeTruthy()
    }
  })

  it('字段改名同步更新 Conversion 中的数量字段与映射表达式', () => {
    const src = templateSource('purchase')
    const out = renameFieldEverywhere(src, 'request_line', 'quantity', 'req_qty')
    const conv = listResources(out).find((r) => r.kind === 'Conversion' && r.name === 'to_order')
    const text = conv ? resourceText(out, conv.index) : ''
    expect(text).toContain('req_qty')
    expect(text).not.toMatch(/\bline\.quantity\b/)
  })

  it('字段改名同步更新 Posting：明细表达式 line.<字段> 与目标对象的增量字段名', () => {
    const src = templateSource('inventory')
    let out = renameFieldEverywhere(src, 'stock_in_line', 'quantity', 'in_qty')
    out = renameFieldEverywhere(out, 'stock_balance', 'qty', 'on_hand_qty')
    const p = listResources(out).find((r) => r.kind === 'Posting' && r.name === 'stock_in_post')
    const text = p ? resourceText(out, p.index) : ''
    expect(text).toContain('line.in_qty')
    expect(text).toContain('on_hand_qty: "line.in_qty"')
    expect(text).not.toMatch(/\bline\.quantity\b/)
  })
})
