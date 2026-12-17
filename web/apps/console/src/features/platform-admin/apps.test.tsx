import type { AppItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AppTable, appActions, appCreateInput, appRowActions, validAppKey } from './AppsPage.tsx'

describe('应用管理（platform.app.*，第 10.13 节）', () => {
  it('按状态可执行的操作', () => {
    expect(appActions('active')).toEqual(['disable', 'export', 'delete'])
    expect(appActions('disabled')).toEqual(['enable', 'export', 'delete'])
    expect(appActions('provisioning')).toEqual([])
    expect(appActions('deleting')).toEqual([])
    expect(appActions('deleted')).toEqual([])
  })

  it('行操作外露最常用的 "构建"，打开 / 停用 / 导出 / 删除收进 "⋯"（ADR-140）', async () => {
    expect(appRowActions('active')).toEqual(['build', 'open', 'disable', 'export', 'delete'])
    expect(appRowActions('disabled')).toEqual(['build', 'enable', 'export', 'delete'])
    expect(appRowActions('provisioning')).toEqual([])
    const html = await renderHtml(
      <AppTable items={[{ key: 'crm', name: '客户', status: 'active' } as AppItem]} onAction={() => {}} />,
    )
    const inline = /data-zk="row-actions"[\s\S]*?data-action="row-more"/.exec(html)?.[0] ?? ''
    expect(inline).toContain('data-action="app-build"')
    expect(inline).not.toContain('data-action="app-disable"')
  })

  it('应用 key：小写字母开头，小写字母与数字，2–24 个字符', () => {
    expect(validAppKey('crm')).toBe(true)
    expect(validAppKey('hr2')).toBe(true)
    expect(validAppKey('c')).toBe(false)
    expect(validAppKey('2crm')).toBe(false)
    expect(validAppKey('my_app')).toBe(false)
    expect(validAppKey('a'.repeat(25))).toBe(false)
  })

  it('新建输入：模板可选', () => {
    expect(appCreateInput({ key: 'hr', name: ' 人事 ', template: '' })).toEqual({ key: 'hr', name: '人事' })
    expect(appCreateInput({ key: 'hr', name: '人事', template: 'oa' })).toEqual({
      key: 'hr',
      name: '人事',
      template: 'oa',
    })
  })

  it('列表显示名称、key 与状态（与工作台一致：已上线 / 构建中 / 待发布）', async () => {
    const access = { prod: true, test: true, admin: true }
    const html = await renderHtml(
      <AppTable
        items={[
          {
            key: 'crm',
            name: '<b>客户</b>',
            status: 'active',
            createdAt: '2026-01-01T00:00:00Z',
            launchedAt: '2026-01-02T00:00:00Z',
            hasDraft: false,
            myAccess: access,
          } as AppItem,
          { key: 'oa', name: '办公', status: 'active', hasDraft: false, myAccess: access } as AppItem,
          { key: 'hr', name: '人事', status: 'provisioning' },
          { key: 'old', name: '旧', status: 'deleting' },
        ]}
        onAction={() => {}}
      />,
    )
    expect(html).toContain('&lt;b&gt;客户&lt;/b&gt;')
    expect(html).toContain('crm')
    expect(html).toContain('已上线')
    expect(html).toContain('构建中')
    expect(html).not.toContain('运行中')
    expect(html).toContain('创建中')
    expect(html).toContain('删除中')
    expect(html).not.toContain('2026-01-01T00:00:00Z')
    expect(html).toContain('构建')
  })

  it('负责人列：有 ownerCount 时显示，0 人标红 "无负责人"（ADR-235）', async () => {
    const html = await renderHtml(
      <AppTable
        items={[
          { key: 'crm', name: '客户', status: 'active', ownerCount: 0 },
          { key: 'oa', name: '办公', status: 'active', ownerCount: 2 },
        ]}
        onAction={() => {}}
        onTakeover={() => {}}
      />,
    )
    expect(html).toContain('负责人')
    expect(html).toContain('无负责人')
    expect(html).toContain('2 人')
  })
})
