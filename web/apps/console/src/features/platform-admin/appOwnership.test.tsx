import type { UserAppAccessOutput } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { OwnerCountCell, takeoverArgs, UserAppAccessView } from './AppOwnership.tsx'

describe('/admin/apps 负责人列（ADR-235）', () => {
  it('0 人标红 "无负责人"', async () => {
    const html = await renderHtml(<OwnerCountCell count={0} />)
    expect(html).toContain('无负责人')
    expect(html).toContain('data-zk="owner-count"')
    expect(html).toMatch(/red|error/)
  })
  it('有负责人时显示人数；旧后端没有该字段时不显示', async () => {
    expect(await renderHtml(<OwnerCountCell count={2} />)).toContain('2 人')
    expect(await renderHtml(<OwnerCountCell count={undefined} />)).not.toContain('owner-count')
  })
})

describe('接管应用参数', () => {
  it('原因必填（去掉首尾空白）', () => {
    expect(takeoverArgs('crm', 'u1', '  ')).toBeUndefined()
    expect(takeoverArgs('crm', 'u1', ' 负责人离职 ')).toEqual({ app: 'crm', userId: 'u1', reason: '负责人离职' })
    expect(takeoverArgs('crm', undefined, '原因')).toBeUndefined()
  })
})

describe('人员详情 "应用与角色"（ADR-239）', () => {
  it('按应用列出有效角色与来源，没有负责人的应用可接管', async () => {
    const data: UserAppAccessOutput = {
      apps: [
        {
          key: 'crm',
          name: '客户管理',
          roles: [
            {
              id: 'rol_admin',
              name: 'admin',
              title: '应用负责人',
              level: 'owner',
              sources: [{ type: 'group', name: '销售组' }],
            },
          ],
        },
        { key: 'asset', name: '固定资产', roles: [] },
      ],
    }
    const html = await renderHtml(
      <UserAppAccessView data={data} ownerCounts={{ asset: 0, crm: 1 }} canTakeover onTakeover={() => {}} />,
    )
    expect(html).toContain('客户管理')
    expect(html).toContain('应用负责人')
    expect(html).toContain('经用户组「销售组」')
    expect(html).toContain('固定资产')
    expect(html).toContain('无负责人')
    expect(html).toContain('data-action="app-takeover"')
  })
  it('没有任何应用角色时说明', async () => {
    const html = await renderHtml(
      <UserAppAccessView data={{ apps: [] }} ownerCounts={{}} canTakeover={false} onTakeover={() => {}} />,
    )
    expect(html).toContain('不在任何应用的角色中')
  })
})
