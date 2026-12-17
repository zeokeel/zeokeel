import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { designerMessages } from './messages.ts'
import { LOGICAL_TYPES } from './object.ts'
import { PALETTE, type TaskType } from './workflow.ts'

type Tree = { [k: string]: string | Tree }

function leaves(t: Tree, prefix = ''): string[] {
  return Object.entries(t).flatMap(([k, v]) =>
    typeof v === 'string' ? [`${prefix}${k}`] : leaves(v, `${prefix}${k}.`),
  )
}
function get(t: Tree, key: string): unknown {
  return key.split('.').reduce<unknown>((o, k) => (o as Tree | undefined)?.[k], t)
}

const zh = designerMessages['zh-CN'] as unknown as Tree
const en = designerMessages['en-US'] as unknown as Tree

describe('设计器文案（第 12.7 节）', () => {
  it('内置导航项与运行时同名：我的待办 / 我发起的审批（第 12.3.5 节）', () => {
    expect(get(zh, 'designer.nav.builtins.my_tasks')).toBe('我的待办')
    expect(get(zh, 'designer.nav.builtins.my_approvals')).toBe('我发起的审批')
  })

  it('两种语言键集合一致、没有空文案', () => {
    expect(leaves(en).sort()).toEqual(leaves(zh).sort())
    for (const t of [zh, en]) for (const k of leaves(t)) expect(String(get(t, k)).trim(), k).not.toBe('')
  })

  it('界面代码中用到的静态文案键都存在', () => {
    const dir = join(import.meta.dirname, 'ui')
    const used = new Set<string>()
    for (const f of readdirSync(dir).filter((x) => x.endsWith('.tsx'))) {
      const src = readFileSync(join(dir, f), 'utf8')
      for (const m of src.matchAll(/t\('(designer\.[a-zA-Z0-9_.]+)'/g)) used.add(m[1] as string)
    }
    expect(used.size).toBeGreaterThan(100)
    for (const k of used) expect(typeof get(zh, k), k).toBe('string')
  })

  it('每个 DSL kind 都有中英文资源分组名（含 M4 的 Inbound、PublicForm、PrintTemplate）', () => {
    const dir = join(import.meta.dirname, '../../../../dsl/schemas')
    const kinds = readdirSync(dir)
      .filter((f) => f.endsWith('.schema.json'))
      .map(
        (f) =>
          (JSON.parse(readFileSync(join(dir, f), 'utf8')) as { properties: { kind: { const: string } } }).properties
            .kind.const,
      )
    expect(kinds).toContain('PrintTemplate')
    for (const k of kinds) {
      expect(typeof get(zh, `designer.kinds.${k}`), k).toBe('string')
      expect(typeof get(en, `designer.kinds.${k}`), k).toBe('string')
    }
  })

  it('动态文案键（逻辑类型、任务类型）齐全', () => {
    for (const t of LOGICAL_TYPES) expect(typeof get(zh, `designer.types.${t}`), t).toBe('string')
    const tasks: TaskType[] = [...PALETTE, 'call_mcp', 'call_other', 'run_script', 'run_other', 'unknown']
    for (const t of tasks) expect(typeof get(zh, `designer.wf.types.${t}`), t).toBe('string')
  })
})
