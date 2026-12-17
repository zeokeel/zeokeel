import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { TestEnvEntry } from './StudioLayout.tsx'

describe('工作室页头的测试版入口', () => {
  it('还没有测试版：不显示 "打开测试版"，引导去创建', async () => {
    const html = await renderHtml(<TestEnvEntry app="crm" testenv={{ status: 'none' } as never} />)
    expect(html).not.toContain('打开测试版')
    expect(html).toContain('创建测试版')
    expect(html).toContain('href="/studio/crm/test"')
  })
  it('已有测试版：打开测试版站点', async () => {
    const html = await renderHtml(<TestEnvEntry app="crm" testenv={{ status: 'ready', inSync: true } as never} />)
    expect(html).toContain('打开测试版')
    expect(html).toContain('href="/t/crm/"')
  })
})

describe('工作室页头的应用名（复查第 5 项）', () => {
  it('用应用名称（与左栏、工作台一致），不用品牌标题', async () => {
    const { studioTitle } = await import('./StudioLayout.tsx')
    expect(studioTitle({ name: 'crm', branding: { title: '客户关系管理' } } as never, 'crm')).toBe('crm')
    expect(studioTitle(undefined, 'crm')).toBe('crm')
  })
})

describe('工作室页头不换行：次要入口可收进溢出菜单（ADR-139）', () => {
  it('studioLinks：未上线时 "继续向导"，已上线时 "打开正式版"；测试版入口按状态', async () => {
    const { studioLinks } = await import('./StudioLayout.tsx')
    expect(studioLinks('crm', { launched: false, info: true, testenv: { status: 'none' } as never })).toEqual([
      { key: 'wizard', href: '/new?app=crm', label: 'builder.studio.continueWizard' },
      { key: 'test', href: '/studio/crm/test', label: 'builder.studio.createTest' },
    ])
    expect(studioLinks('crm', { launched: true, info: true, testenv: { status: 'ready' } as never })).toEqual([
      { key: 'test', href: '/t/crm/', label: 'builder.studio.openTest', external: true },
      { key: 'prod', href: '/a/crm/', label: 'builder.studio.openProd', external: true },
    ])
  })

  it('studioLinks：手机宽度（narrow）时 "发布到正式版" 也收进溢出菜单；没有草稿时不可点', async () => {
    const { studioLinks } = await import('./StudioLayout.tsx')
    const links = studioLinks('crm', {
      launched: true,
      info: true,
      testenv: { status: 'ready' } as never,
      narrow: { hasDraft: false },
    })
    expect(links.at(-1)).toEqual({
      key: 'publish',
      href: '/studio/crm/publish',
      label: 'builder.studio.publish',
      disabled: true,
    })
    expect(studioLinks('crm', { launched: true, info: true, testenv: undefined }).map((l) => l.key)).not.toContain(
      'publish',
    )
  })

  it('页头应用名：悬停显示应用标识，标识不常驻在名称下方', async () => {
    const { StudioName } = await import('./StudioLayout.tsx')
    const html = await renderHtml(<StudioName name="客户关系管理" app="crm" />)
    expect(html).toContain('title="客户关系管理（crm）"')
    expect(html).not.toContain('>crm<')
    expect(html).toContain('zk-ellipsis')
  })

  it('溢出菜单按钮：带 "更多" 名称，默认由样式隐藏（页头变窄时显示）', async () => {
    const { StudioOverflow } = await import('./StudioLayout.tsx')
    const html = await renderHtml(
      <StudioOverflow links={[{ key: 'prod', href: '/a/crm/', label: 'builder.studio.openProd', external: true }]} />,
    )
    expect(html).toContain('zk-studio-overflow')
    expect(html).toContain('aria-label="更多"')
  })
})
