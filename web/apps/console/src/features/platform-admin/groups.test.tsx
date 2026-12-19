import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { GroupMembersView, groupUpdateInput } from './GroupsPage.tsx'

describe('用户组（platform.group.*）', () => {
  it('groupUpdateInput：只提交变化的字段；说明清空时传 null', () => {
    const g = { id: 'g1', name: '财务组', description: '说明', memberCount: 1 }
    expect(groupUpdateInput(g, { name: '财务组', description: '说明' })).toBeUndefined()
    expect(groupUpdateInput(g, { name: '财务', description: '说明' })).toEqual({ id: 'g1', name: '财务' })
    expect(groupUpdateInput(g, { name: '财务组', description: '' })).toEqual({ id: 'g1', description: null })
  })

  it('groupUpdateInput：归属部门变化时提交，清空时传 null（ADR-096）', () => {
    const g = { id: 'g1', name: '财务组', description: null, memberCount: 1, ownerDeptId: 'd1' }
    expect(groupUpdateInput(g, { name: '财务组', description: '', ownerDeptId: 'd1' })).toBeUndefined()
    expect(groupUpdateInput(g, { name: '财务组', description: '', ownerDeptId: 'd2' })).toEqual({
      id: 'g1',
      ownerDeptId: 'd2',
    })
    expect(groupUpdateInput(g, { name: '财务组', description: '' })).toEqual({ id: 'g1', ownerDeptId: null })
  })

  it('成员列表：显示名、用户名、停用状态（中英文）', async () => {
    const members = [
      { id: 'u1', username: 'zhang', displayName: '张三', status: 'active' },
      { id: 'u2', username: 'li', displayName: '李四', status: 'disabled' },
    ]
    const html = await renderHtml(<GroupMembersView members={members} onRemove={() => {}} />)
    expect(html).toContain('张三')
    expect(html).toContain('zhang')
    expect(html).toContain('已停用')
    expect(await renderHtml(<GroupMembersView members={members} onRemove={() => {}} />, 'en-US')).toContain('Disabled')
  })

  it('组列表上方的搜索框放在列表工具栏（Toolbar），不各自写下边距（第 12.10.4 节，ADR-480）', () => {
    const page = readFileSync(fileURLToPath(new URL('./GroupsPage.tsx', import.meta.url)), 'utf8')
    expect(page).toMatch(/<Toolbar>\s*<Input\.Search\b/)
    expect(page).not.toMatch(/<Input\.Search\b[^>]*marginBottom/)
  })
})
