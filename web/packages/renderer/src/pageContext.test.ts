import { describe, expect, it } from 'vitest'
import { currentPageContext, publishPageContext, subscribePageContext } from './pageContext.ts'

describe('页面上下文（问助理用，ADR-207）', () => {
  it('发布后可读取并通知订阅者；撤回只撤自己发布的那份', () => {
    const seen: unknown[] = []
    const off = subscribePageContext(() => seen.push(currentPageContext()))
    const a = publishPageContext({ app: 'crm', object: 'opportunity', selected: ['1', '2'] })
    expect(currentPageContext()).toEqual({ app: 'crm', object: 'opportunity', selected: ['1', '2'] })
    const b = publishPageContext({ app: 'crm', object: 'customer', recordId: 'c1' })
    a() // 旧页面卸载晚于新页面发布：不应清掉新页面的上下文
    expect(currentPageContext()).toEqual({ app: 'crm', object: 'customer', recordId: 'c1' })
    b()
    expect(currentPageContext()).toBeUndefined()
    off()
    expect(seen.length).toBe(3)
  })
})
