import { describe, expect, it } from 'vitest'
import {
  actionArgs,
  canRunOn,
  confirmMessage,
  needsInput,
  objectActions,
  outputItems,
  runEach,
  summarizeBulk,
} from './actions.ts'
import type { ActionInfo, UiManifest } from './manifest.ts'

const base: Omit<ActionInfo, 'title'> = { kind: 'mutation', risk: 'low', confirm: 'none', bulk: false }
const m: UiManifest = {
  objects: { customer: { schema: { type: 'object' } } },
  actions: {
    claim: { ...base, title: '领取', object: 'customer', bulk: true },
    merge: { ...base, title: '合并', object: 'customer', risk: 'high' },
    other: { ...base, title: '其他', object: 'contact' },
    sync: { ...base, title: '同步' },
  },
}

describe('objectActions（对象的动作按钮，ADR-050）', () => {
  it('只列出该对象的对象级动作，保持 manifest 顺序', () => {
    expect(objectActions(m, 'customer').map((a) => a.name)).toEqual(['claim', 'merge'])
    expect(objectActions(m, 'nope')).toEqual([])
    expect(objectActions({ objects: {} }, 'customer')).toEqual([])
  })
  it('视图给出 actions 时只显示其中列出的动作，按列出的顺序（流转名忽略）', () => {
    const v = { spec: { object: 'customer', type: 'table' as const, actions: ['win', 'merge', 'claim'] } }
    expect(objectActions(m, 'customer', v).map((a) => a.name)).toEqual(['merge', 'claim'])
    const none = { spec: { object: 'customer', type: 'table' as const, actions: ['win'] } }
    expect(objectActions(m, 'customer', none)).toEqual([])
  })
})

describe('执行前：参数表单与确认', () => {
  it('needsInput：input 有属性时弹出参数表单', () => {
    expect(needsInput({ ...base, title: 'a' })).toBe(false)
    expect(needsInput({ ...base, title: 'a', input: { type: 'object', properties: {} } })).toBe(false)
    expect(needsInput({ ...base, title: 'a', input: { type: 'object', properties: { x: { type: 'string' } } } })).toBe(
      true,
    )
  })
  it('confirmMessage：有 confirmText 时用它；risk 为 high / critical 时用通用文案；否则不确认', () => {
    const generic = (title: string) => `确定要执行「${title}」吗？`
    expect(confirmMessage({ ...base, title: '领取', confirmText: '确定领取？' }, generic)).toBe('确定领取？')
    expect(confirmMessage({ ...base, title: '合并', risk: 'high' }, generic)).toBe('确定要执行「合并」吗？')
    expect(confirmMessage({ ...base, title: '清理', risk: 'critical' }, generic)).toBe('确定要执行「清理」吗？')
    expect(confirmMessage({ ...base, title: '计算', risk: 'medium' }, generic)).toBeUndefined()
  })
  it('canRunOn：bulk 的动作选中 1 条以上可执行，否则恰好 1 条', () => {
    expect(canRunOn({ ...base, title: 'a', bulk: true }, 3)).toBe(true)
    expect(canRunOn({ ...base, title: 'a', bulk: true }, 0)).toBe(false)
    expect(canRunOn({ ...base, title: 'a' }, 1)).toBe(true)
    expect(canRunOn({ ...base, title: 'a' }, 2)).toBe(false)
  })
  it('actionArgs：{id, ...填写的值}，省略空值', () => {
    expect(actionArgs('r1', { note: '甲', empty: '', nil: null, n: 0 })).toEqual({ id: 'r1', note: '甲', n: 0 })
  })
})

describe('执行结果', () => {
  it('outputItems：按 output 的字段顺序与显示名列出结果中出现的值', () => {
    const a: ActionInfo = {
      ...base,
      title: 'a',
      output: {
        type: 'object',
        properties: { total: { type: 'number', title: '合计' }, note: { type: 'string', title: '说明' } },
      },
    }
    expect(outputItems(a, { note: '好', total: 3, extra: 1 }).map((x) => [x.field.title, x.value])).toEqual([
      ['合计', 3],
      ['说明', '好'],
    ])
    expect(outputItems({ ...base, title: 'b' }, { x: 1 })).toEqual([])
    expect(outputItems(a, null)).toEqual([])
  })
  it('runEach：逐条执行，汇总成功条数与失败原因', async () => {
    const seen: string[] = []
    const r = await runEach(['a', 'b', 'c'], async (id) => {
      seen.push(id)
      if (id === 'b') throw new Error('不能领取')
    })
    expect(seen).toEqual(['a', 'b', 'c'])
    expect(r.ok).toBe(2)
    expect(r.failures.map((f) => f.id)).toEqual(['b'])
    expect(summarizeBulk(r)).toEqual({ ok: 2, failed: 1 })
  })
})
