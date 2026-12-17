import { describe, expect, it } from 'vitest'
import { collapseDiff, lineDiff } from './diff.ts'

describe('lineDiff', () => {
  it('按行比较，带新旧行号', () => {
    expect(lineDiff('a\nb\nc', 'a\nx\nc\nd')).toEqual([
      { op: 'equal', text: 'a', oldNo: 1, newNo: 1 },
      { op: 'del', text: 'b', oldNo: 2 },
      { op: 'add', text: 'x', newNo: 2 },
      { op: 'equal', text: 'c', oldNo: 3, newNo: 3 },
      { op: 'add', text: 'd', newNo: 4 },
    ])
  })

  it('新增资源：全部为 add；删除资源：全部为 del', () => {
    expect(lineDiff(undefined, 'a\nb').map((l) => l.op)).toEqual(['add', 'add'])
    expect(lineDiff('a\nb', undefined).map((l) => l.op)).toEqual(['del', 'del'])
  })

  it('忽略末尾换行差异', () => {
    expect(lineDiff('a\n', 'a').map((l) => l.op)).toEqual(['equal'])
  })
})

describe('collapseDiff', () => {
  it('折叠超过上下文的相同行', () => {
    const before = Array.from({ length: 20 }, (_, i) => `l${i}`).join('\n')
    const after = before.replace('l10', 'L10')
    const rows = collapseDiff(lineDiff(before, after), 2)
    expect(rows.map((r) => (r.op === 'skip' ? `skip${r.count}` : r.text))).toEqual([
      'skip8',
      'l8',
      'l9',
      'l10',
      'L10',
      'l11',
      'l12',
      'skip7',
    ])
  })

  it('没有变化时整体折叠', () => {
    expect(collapseDiff(lineDiff('a\nb', 'a\nb'), 3)).toEqual([{ op: 'skip', count: 2 }])
  })
})
