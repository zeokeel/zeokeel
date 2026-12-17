// 第 17.1 节"安全测试"中与界面相关的部分：确认重复提交只执行一次；CSP 监听本身有效；
// 确认页只对发起人可用。
import { test as plain } from '@playwright/test'
import { PASSWORD } from '../../mock/crm.ts'
import { ConfirmPage, callInPage, Shell } from '../../pages/index.ts'
import { cspFromSpec } from '../../scripts/csp-spec.mjs'
import { watchCsp } from '../../support/csp.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('确认页：两个标签页与重复点击只执行一次 @mock', async ({ page, context, backend, loginAs }) => {
  await loginAs('admin')
  await page.goto('/')
  const r = await callInPage(page, 'crm.dsl.publish', {})
  expect(r.status).toBe(428)
  const id = (r.body as { confirmationId: string }).confirmationId

  const a = new ConfirmPage(page)
  const tab = await context.newPage()
  const b = new ConfirmPage(tab)
  await a.goto(id)
  await b.goto(id)
  await expect(a.panel.approveButton()).toBeVisible()
  await expect(b.panel.approveButton()).toBeVisible()

  // 标签页 A：快速双击
  await a.panel.approveButton().dblclick()
  await a.panel.expectStatus('executed')
  // 标签页 B 仍显示旧状态：提交后得到 conflict，刷新为当前状态，不再显示操作按钮
  const decide = tab.waitForResponse((res) => res.url().endsWith('/api/call/platform.confirmation.decide'))
  await b.panel.approve()
  expect((await decide).status()).toBe(409)
  await b.panel.expectStatus('executed')
  await expect(b.panel.approveButton()).toHaveCount(0)

  expect(backend.confirmations.get(id)?.executions).toBe(1)
  expect(backend.executed('crm.dsl.publish')).toBe(1)
})

test('确认页只对发起人可用 @mock', async ({ page, backend, loginAs }) => {
  await loginAs('admin')
  await page.goto('/')
  const r = await callInPage(page, 'crm.dsl.publish', {})
  const id = (r.body as { confirmationId: string }).confirmationId
  await new Shell(page).switchUser('sales1', PASSWORD, `/confirm/${id}`)
  await expect(page.locator('.ant-alert-error')).toBeVisible()
  await expect(page.locator('[data-action="approve"]')).toHaveCount(0)
  expect(backend.confirmations.get(id)?.status).toBe('pending')
})

plain('CSP 监听能捕获违规（监听器自检）@mock', async ({ context, page }) => {
  const violations = await watchCsp(context)
  await page.goto('/login')
  // 内联脚本违反 script-src 'self'
  await page.evaluate(() => {
    const s = document.createElement('script')
    s.textContent = 'window.__inline = 1'
    document.body.appendChild(s)
  })
  await expect.poll(() => violations.length).toBeGreaterThan(0)
  expect(violations[0]?.directive).toBe('script-src-elem')
})

plain('静态服务器的 CSP 与规格第 16.2 节一致 @mock', async ({ request }) => {
  const res = await request.get('/login')
  expect(res.headers()['content-security-policy']).toBe(cspFromSpec())
})
