import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { NoPagesState } from './AppPages.tsx'

describe('应用没有页面（ADR-133）', () => {
  it('应用管理员：引导去构建工作室设计页面', async () => {
    const s = await renderHtml(<NoPagesState app="crm" admin />)
    expect(s).toContain('这个应用还没有页面')
    expect(s).toContain('去设计页面')
    expect(s).toContain('href="/studio/crm/pages"')
    expect(s).not.toContain('请联系应用管理员')
  })
  it('使用者：请应用管理员分配角色', async () => {
    const s = await renderHtml(<NoPagesState app="crm" admin={false} />)
    expect(s).toContain('这个应用还没有你可以访问的页面')
    expect(s).toContain('请联系应用管理员')
    expect(s).not.toContain('去设计页面')
  })
})
