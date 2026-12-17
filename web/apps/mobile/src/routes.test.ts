import { describe, expect, it } from 'vitest'
import { routeTable } from './routes.tsx'

type R = { path?: string; index?: boolean; children?: R[] }
function paths(rs: R[], prefix = ''): string[] {
  return rs.flatMap((r) => {
    const p = r.index
      ? prefix || '/'
      : r.path
        ? r.path.startsWith('/')
          ? r.path
          : `${prefix === '/' ? '' : prefix}/${r.path}`
        : prefix
    return [...(r.path || r.index ? [p] : []), ...paths(r.children ?? [], p)]
  })
}

describe('移动端路由表', () => {
  it('覆盖登录、应用、对象列表 / 详情 / 表单、视图、待办、审批、通知、我的、确认页', () => {
    const all = paths(routeTable as R[])
    for (const p of [
      '/login',
      '/confirm/:id',
      '/assistant',
      '/assistant/new',
      '/assistant/c/:conversationId',
      '/assistant/files',
      // 知识库与我的 MCP 连接（U14，ADR-370）
      '/assistant/knowledge',
      '/assistant/knowledge/:kbId',
      '/me/mcp',
      '/',
      '/todo',
      '/notifications',
      '/me',
      '/a/:app',
      '/a/:app/views/:view',
      '/a/:app/objects/:object',
      '/a/:app/objects/:object/new',
      '/a/:app/objects/:object/:id',
      '/a/:app/objects/:object/:id/edit',
      '/a/:app/approvals/:id',
      '/a/:app/todo',
      '/a/:app/me',
      '/t/:app',
      '/t/:app/views/:view',
      '/t/:app/objects/:object',
      '/t/:app/objects/:object/new',
      '/t/:app/objects/:object/:id',
      '/t/:app/objects/:object/:id/edit',
      '/t/:app/approvals/:id',
      '/t/:app/todo',
      '/t/:app/me',
      '/*',
    ]) {
      expect(all).toContain(p)
    }
  })
})

describe('移动端应用内检索路由（ADR-117）', () => {
  it('正式版与测试版站点都有 search', () => {
    const all = paths(routeTable as R[])
    expect(all).toContain('/a/:app/search')
    expect(all).toContain('/t/:app/search')
  })
})

describe('移动端个人设置子页（ADR-121）', () => {
  it('审批委托、通知设置、修改密码', () => {
    const all = paths(routeTable as R[])
    for (const p of ['/me/delegate', '/me/notification-settings', '/me/password']) expect(all).toContain(p)
  })
})
