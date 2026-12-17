// "主列 + 右侧栏" 布局在常见桌面宽度下不得水平溢出（第 12.11.2 节）。曾经的缺陷：1440×900、左导航展开时，
// （已取消的）工作台右侧栏 "我的待办""最近访问" 卡片超出视口右边缘被裁切。这里在 1280/1366/1440/1920 宽度、左导航展开与收起时，
// 断言每个卡片（.zk-card / .zk-section）右边界不超过视口宽度，且页面没有水平滚动。
import type { Page } from '@playwright/test'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const WIDTHS = [1280, 1366, 1440, 1920]
const COLLAPSE_KEY = 'zeokeel.console.siderCollapsed'

async function assertNoOverflow(page: Page, label: string) {
  const r = await page.evaluate(() => {
    const vw = document.documentElement.clientWidth
    const bad: string[] = []
    for (const el of document.querySelectorAll<HTMLElement>('main .zk-card, main .zk-section')) {
      const b = el.getBoundingClientRect()
      if (b.width === 0) continue
      if (b.right > vw + 0.5) bad.push(`${(el.textContent ?? '').trim().slice(0, 20)}（right=${Math.round(b.right)}）`)
    }
    return { vw, sw: document.documentElement.scrollWidth, bad }
  })
  expect(r.bad, `${label}：卡片超出视口 ${r.vw}`).toEqual([])
  expect(r.sw, `${label}：页面出现水平滚动`).toBeLessThanOrEqual(r.vw)
}

const recent = [
  { app: 'crm', env: 'prod', title: '客户关系管理', at: new Date().toISOString() },
  {
    app: 'crm',
    env: 'test',
    title: '客户关系管理（测试版）里一个名字很长很长很长很长的记录',
    at: new Date().toISOString(),
  },
]

const pages: Array<{ name: string; path: string; ready: (p: Page) => Promise<void> }> = [
  {
    // 取消工作台后的首页（ADR-440）：待办条、最近（含很长的标题）
    name: 'AI 首页',
    path: '/',
    ready: async (p) => {
      await expect(p).toHaveURL(/\/assistant$/)
      await expect(p.locator('#home-recent-title')).toBeVisible()
      await expect(p.locator('#home-todo-title')).toBeVisible()
    },
  },
  {
    name: '应用概览',
    path: '/studio/crm',
    ready: async (p) => {
      await expect(p.locator('[data-page="studio-overview"] aside .zk-section').first()).toBeVisible()
    },
  },
  // 其他两列布局的页面：AI 构建（对话 + 预览）、外观设置（表单 + 预览）、模板库（分类 + 网格）、我的应用
  ...(
    [
      ['AI 构建', '/studio/crm/build', 'studio-build'],
      ['外观设置', '/studio/crm/settings/appearance', 'studio-appearance'],
      ['模板库', '/templates', 'templates'],
      ['我的应用', '/apps', 'my-apps'],
    ] as const
  ).map(([name, path, id]) => ({
    name,
    path,
    ready: async (p: Page) => {
      await expect(p.locator(`[data-page="${id}"]`)).toBeVisible()
      await p.waitForLoadState('networkidle')
    },
  })),
]

for (const pg of pages) {
  for (const collapsed of [false, true]) {
    test(`${pg.name}：各宽度下不水平溢出（左导航${collapsed ? '收起' : '展开'}） @mock`, async ({
      page,
      backend,
      loginAs,
    }) => {
      backend.on('platform.ui.preferences.get', () => ({ preferences: { recent } }))
      await page.addInitScript(
        ([k, v]) => localStorage.setItem(k as string, v as string),
        [COLLAPSE_KEY, collapsed ? '1' : '0'],
      )
      await loginAs('admin')
      for (const width of WIDTHS) {
        await page.setViewportSize({ width, height: 900 })
        await page.goto(pg.path)
        await pg.ready(page)
        await assertNoOverflow(page, `${pg.name} ${width}px`)
      }
    })
  }
}
