// 模拟后端补齐：<app>.dsl.get、<app>.testenv.get、platform.system.status 的输出形状与真实后端一致
// （schema.Version、testenv.Info、internal/platform/system.go）。
import { callInPage } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('管理员读取已发布 DSL、测试环境与系统状态 @mock', async ({ page, loginAs }) => {
  await loginAs('admin')
  await page.goto('/')

  const dsl = await callInPage(page, 'crm.dsl.get')
  expect(dsl.status).toBe(200)
  expect(dsl.body).toMatchObject({
    status: 'published',
    versionNo: expect.any(Number),
    contentHash: expect.any(String),
  })
  expect((dsl.body as { content: { resources: unknown[] } }).content.resources.length).toBeGreaterThan(0)

  const env = await callInPage(page, 'crm.testenv.get')
  expect(env.status).toBe(200)
  expect(env.body).toMatchObject({ status: 'none', inSync: false, members: 0, usage: { mutations7d: 0 }, records: {} })

  const sys = await callInPage(page, 'platform.system.status')
  expect(sys.status).toBe(200)
  expect(sys.body).toMatchObject({
    checkedAt: expect.any(String),
    database: { serverVersion: expect.any(String), schemaVersion: expect.any(Number) },
    jobs: [],
  })
  expect((sys.body as { instances: Array<{ alive: boolean }> }).instances[0]?.alive).toBe(true)

  // 系统状态页能渲染（不再因未模拟的能力报 404）
  await page.goto('/admin/system')
  await expect(page.getByText('mock-1')).toBeVisible()
})

test('普通用户无权读取系统状态与 DSL @mock', async ({ page, loginAs }) => {
  await loginAs('sales1')
  await page.goto('/')
  expect((await callInPage(page, 'platform.system.status')).status).toBe(403)
  expect((await callInPage(page, 'crm.dsl.get')).status).toBe(403)
})
