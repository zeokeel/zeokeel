import { describe, expect, it } from 'vitest'
import { legacyRedirect } from './redirects.ts'

describe('v1 旧地址重定向（第 12.2 节）', () => {
  it.each([
    ['/apps/crm', '/a/crm'],
    ['/apps/crm/', '/a/crm'],
    ['/apps/crm/objects/deal/0193', '/a/crm/objects/deal/0193'],
    ['/apps/crm/objects/deal/new', '/a/crm/objects/deal/new'],
    ['/apps/crm/views/pipeline', '/a/crm/views/pipeline'],
    ['/apps/crm/approvals', '/a/crm/approvals'],
    ['/apps/crm/search', '/a/crm/search'],
    ['/apps/crm/assistant', '/studio/crm/build'],
    ['/apps/crm/admin', '/studio/crm'],
    ['/apps/crm/admin/', '/studio/crm'],
    ['/apps/crm/admin/dsl', '/studio/crm/advanced/dsl'],
    ['/apps/crm/admin/migrations', '/studio/crm/versions'],
    ['/apps/crm/admin/migrations/m_01', '/studio/crm/versions/m_01'],
    ['/apps/crm/admin/roles', '/studio/crm/roles'],
    ['/apps/crm/admin/settings', '/studio/crm/settings'],
    ['/apps/crm/admin/drift', '/studio/crm/advanced/drift'],
    ['/apps/crm/admin/trash', '/studio/crm/advanced/trash'],
    ['/apps/crm/admin/secrets', '/studio/crm/settings/secrets'],
    ['/apps/crm/admin/bi', '/studio/crm/settings/bi'],
    ['/apps/crm/admin/modeling', '/studio/crm/model'],
    ['/apps/crm/admin/test', '/studio/crm/test'],
    ['/apps/crm/admin/whatever', '/studio/crm'],
  ])('%s → %s', (from, to) => {
    expect(legacyRedirect(from)).toBe(to)
  })
  it('保留查询串与片段', () => {
    expect(legacyRedirect('/apps/crm/approvals', '?instance=i1', '#x')).toBe('/a/crm/approvals?instance=i1#x')
    expect(legacyRedirect('/apps/crm/admin/dsl', '?line=3')).toBe('/studio/crm/advanced/dsl?line=3')
  })
  it('应用 key 编码保持原样', () => {
    expect(legacyRedirect('/apps/my_app/objects/a%2Fb')).toBe('/a/my_app/objects/a%2Fb')
  })
  it('不是旧地址时返回 undefined', () => {
    expect(legacyRedirect('/apps')).toBeUndefined()
    expect(legacyRedirect('/a/crm')).toBeUndefined()
    expect(legacyRedirect('/studio/crm')).toBeUndefined()
  })
})
