// "我的应用"（第 12.11.2 节）：按最近使用排序——本人最近访问（个人偏好 recent）与应用最近更新（updatedAt）
// 中较晚者在前。曾经的缺陷：按 key 排序取前 6 个，新建或常用的应用被挤出工作台。第八轮取消工作台（ADR-440）后
// 应用列表在 "全部应用"（/apps）。
import { expect, mockTest as test } from '../../support/fixtures.ts'

const day = (d: number) => new Date(Date.UTC(2026, 10, d)).toISOString()

test('我的应用：新建的应用排在首位，最近访问的应用其次 @mock', async ({ page, backend, loginAs }) => {
  // 7 个较早的应用（key 排在前面）+ 1 个刚新建的应用（key 排在最后）
  const old = ['alpha', 'bravo', 'charlie', 'delta', 'echo', 'foxtrot', 'golf'].map((key, i) => ({
    key,
    name: `应用 ${key}`,
    createdAt: day(1),
    updatedAt: day(2 + i),
  }))
  const created = { key: 'zvisit', name: '访客登记', createdAt: new Date().toISOString() }
  const view = (a: { key: string; name: string; createdAt: string; updatedAt?: string }) => ({
    ...a,
    status: 'active',
    origin: 'blank',
    hasDraft: false,
    testEnvStatus: 'none',
    myAccess: { prod: true, test: true, admin: true },
    ...(a.updatedAt ? {} : { updatedAt: a.createdAt, launchedAt: null }),
  })
  backend.on('platform.app.list', () => ({ items: [...old, created].map(view) }))
  // 最近访问过 alpha（比其他应用的更新时间都晚，但早于新建）
  backend.on('platform.ui.preferences.get', () => ({
    preferences: { recent: [{ app: 'alpha', env: 'prod', title: '应用 alpha', at: day(20) }] },
  }))
  await loginAs('admin')
  await page.goto('/apps')
  const all = page.locator('[data-page="my-apps"] [data-zk="app-card"]')
  await expect(all).toHaveCount(8)
  await expect(all.nth(0)).toHaveAttribute('aria-label', '访客登记')
  await expect(all.nth(7)).toHaveAttribute('aria-label', '应用 bravo')
})
