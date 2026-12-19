import { describe, expect, it } from 'vitest'
import { listRowActions } from './list.tsx'

// 站点列表的行内操作（第 12.10.4 节 DataTable：首列为记录标题且可点击打开，ADR-480）：不再重复 "打开"
describe('listRowActions', () => {
  const t = (k: string) => k
  it('能编辑时只有 "编辑"，没有与首列重复的 "打开"', () => {
    const edited: string[] = []
    const actions = listRowActions(t, true, (id) => edited.push(id))
    const row = actions?.({ id: 'r1' }) ?? []
    expect(row.map((a) => a.key)).toEqual(['edit'])
    row[0]?.onClick()
    expect(edited).toEqual(['r1'])
  })
  it('不能编辑或没有编辑入口时没有操作列', () => {
    expect(listRowActions(t, false, () => {})).toBeUndefined()
    expect(listRowActions(t, true, undefined)).toBeUndefined()
  })
  it('记录没有 id 时该行没有操作', () => {
    expect(listRowActions(t, true, () => {})?.({})).toEqual([])
  })
})
