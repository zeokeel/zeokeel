import type { AppItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { SiteLoadingShell, SiteStatusPage } from './SiteStatusPage.tsx'

describe('站点状态页（ADR-133）', () => {
  it('应用不存在与无权限分开提示', async () => {
    const nf = await renderHtml(<SiteStatusPage status="not_found" app="nosuchapp" />)
    expect(nf).toContain('找不到这个应用')
    expect(nf).not.toContain('你没有访问该应用的权限')
    expect(nf).not.toContain('nosuchapp')
    expect(await renderHtml(<SiteStatusPage status="forbidden" app="crm" />)).toContain('你没有访问该应用的权限')
  })
  it('测试版尚未创建：应用管理员看到 "去创建测试版"，指向构建工作室的测试版页', async () => {
    const s = await renderHtml(<SiteStatusPage status="test_missing" app="crm" />)
    expect(s).toContain('测试版尚未创建')
    expect(s).toContain('去创建测试版')
    expect(s).toContain('href="/studio/crm/test"')
    expect(s).not.toContain('你不是该应用测试版的成员')
  })
  it('测试版不存在（非管理员）', async () => {
    const s = await renderHtml(<SiteStatusPage status="test_not_found" app="crm" />)
    expect(s).toContain('这个应用的测试版不可用')
    expect(s).not.toContain('去创建测试版')
  })
})

describe('站点加载外壳（ADR-133）', () => {
  const app = { key: 'crm', name: '客户关系管理', status: 'active' } as AppItem
  it('先渲染顶栏（应用名）与侧栏，内容区为骨架，不整屏骨架', async () => {
    const s = await renderHtml(<SiteLoadingShell app={app} />)
    expect(s).toContain('data-zk="site-loading"')
    expect(s).toContain('客户关系管理')
    expect(s).toContain('data-zk="site-loading-sider"')
    expect(s).toContain('ant-skeleton')
  })
  it('应用信息未知时顶栏用占位', async () => {
    const s = await renderHtml(<SiteLoadingShell />)
    expect(s).toContain('data-zk="site-loading"')
    expect(s).toContain('ant-skeleton')
  })
})
