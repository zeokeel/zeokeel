import { describe, expect, it } from 'vitest'
import { DESKTOP_CHOICE_KEY, mobilePathFor, shouldUseMobile } from './mobileRedirect.ts'

describe('手机访问桌面地址自动进入手机版（B12，ADR-354）', () => {
  it('知识库、我的 MCP 连接、记忆、我的技能在手机上用手机版页面（U14，ADR-370）', () => {
    expect(mobilePathFor('/assistant/knowledge')).toBe('/m/assistant/knowledge')
    expect(mobilePathFor('/assistant/knowledge/k1', '?page=index')).toBe('/m/assistant/knowledge/k1?page=index')
    expect(mobilePathFor('/assistant/knowledge/k1/')).toBe('/m/assistant/knowledge/k1')
    expect(mobilePathFor('/me/mcp-connections')).toBe('/m/me/mcp')
    expect(mobilePathFor('/me/connectors')).toBe('/m/me/connectors')
    expect(mobilePathFor('/assistant/memory')).toBe('/m/me/memory')
    expect(mobilePathFor('/assistant/skills')).toBe('/m/me/skills')
  })

  it('有手机版的页面映射到 /m 下的同一页面，保留查询与锚点', () => {
    expect(mobilePathFor('/')).toBe('/m/')
    expect(mobilePathFor('/assistant')).toBe('/m/assistant')
    expect(mobilePathFor('/assistant/c/c1', '?task=t1')).toBe('/m/assistant/c/c1?task=t1')
    expect(mobilePathFor('/assistant/files')).toBe('/m/assistant/files')
    expect(mobilePathFor('/assistant/tasks')).toBe('/m/assistant')
    expect(mobilePathFor('/assistant/tasks/t1')).toBe('/m/assistant')
    expect(mobilePathFor('/assistant/routines')).toBe('/m/assistant')
    expect(mobilePathFor('/todo')).toBe('/m/todo')
    expect(mobilePathFor('/apps')).toBe('/m/')
    expect(mobilePathFor('/me')).toBe('/m/me')
    expect(mobilePathFor('/me/notifications')).toBe('/m/notifications')
    expect(mobilePathFor('/me/delegate')).toBe('/m/me/delegate')
    expect(mobilePathFor('/me/notification-settings')).toBe('/m/me/notification-settings')
    expect(mobilePathFor('/me/assistant-rules')).toBe('/m/me/assistant-rules')
    expect(mobilePathFor('/assistant', '', '#h')).toBe('/m/assistant#h')
  })

  it('没有手机版的页面（平台管理、构建工作室、登录、确认等）不跳转', () => {
    // 应用站点由后端按 User-Agent 跳转（能到这里说明选了桌面版）
    for (const p of [
      '/a/crm',
      '/t/crm/views/x',
      '/admin/users',
      '/studio/crm',
      '/me/api-tokens',
      '/login',
      '/confirm/x',
      '/new',
      '/m/assistant',
    ])
      expect(mobilePathFor(p), p).toBeUndefined()
  })

  it('只有触屏且宽度 < 768 才跳；选过 "电脑版"（desktop=1 或本次会话记住）不跳', () => {
    expect(DESKTOP_CHOICE_KEY).toBe('zeokeel.preferDesktop')
    expect(shouldUseMobile({ coarse: true, width: 390, search: '', preferDesktop: false })).toBe(true)
    expect(shouldUseMobile({ coarse: false, width: 390, search: '', preferDesktop: false })).toBe(false)
    expect(shouldUseMobile({ coarse: true, width: 1024, search: '', preferDesktop: false })).toBe(false)
    expect(shouldUseMobile({ coarse: true, width: 390, search: '?desktop=1', preferDesktop: false })).toBe(false)
    expect(shouldUseMobile({ coarse: true, width: 390, search: '', preferDesktop: true })).toBe(false)
  })
})
