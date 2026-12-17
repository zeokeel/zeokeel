// 员工自行完成外部服务的 OAuth 授权（第 10.14.4 节、12.11.5 节，ADR-236）：
// 助理给出的 "去授权" 链接（/me/connections?connect=<id>）→ 去授权 → 外部授权页（模拟）→ /federation/callback（connect_finish）
// → 回到本页显示 "已授权"；失败 / 拒绝显示原因与 "重新授权"；过期显示 "已过期" 与 "重新授权"。
import { FederationScenario } from '../../mock/perm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const JIRA = '0193fed0-0000-7000-8000-000000000001'

test('助理的 "去授权" 链接 → 外部授权 → 回到本页 "已授权" @mock', async ({ page, context, backend, loginAs }) => {
  const fed = new FederationScenario(backend)
  await fed.installIdp(context)
  await loginAs('sales1')
  await page.goto(`/me/connections?connect=${JIRA}`)
  // 首屏业务说明，技术细节折叠
  await expect(page.locator('[data-zk="page-guide"]')).toContainText('需要用你自己的账号授权一次')
  await expect(page.locator('[data-zk="for-tech"]')).toContainText('给技术人员')
  await expect(page.getByRole('cell', { name: 'jira', exact: true })).toBeHidden()
  const need = page.locator('[data-zk="connection-needed"]')
  await expect(need).toContainText('助理需要使用「工单系统」')
  await expect(page.locator('[data-highlight="true"]')).toContainText('未授权')
  await need.locator('[data-action="connection-connect-top"]').click()
  // 外部授权服务器的页面
  await expect(page).toHaveURL(/\/mock-idp\/authorize/)
  await expect(page.getByRole('heading')).toContainText('工单系统 请求访问你的账号')
  await page.locator('#allow').click()
  await expect(page).toHaveURL(new RegExp(`/me/connections\\?connected=${JIRA}`))
  await expect(page.locator('[data-zk="connection-done"]')).toContainText('已授权「工单系统」')
  await expect(page.getByRole('row').filter({ hasText: '工单系统' })).toContainText('已授权')
  expect(backend.callsOf('platform.federation.connect_finish').at(-1)?.args).toMatchObject({
    state: 'st-1',
    code: 'ok-code',
  })
})

test('外部授权失败：显示原因与 "重新授权"；在外部页面拒绝也说明原因 @mock', async ({
  page,
  context,
  backend,
  loginAs,
}) => {
  const fed = new FederationScenario(backend)
  await fed.installIdp(context, 'bad-code')
  await loginAs('sales1')
  await page.goto('/me/connections')
  await page.getByRole('row').filter({ hasText: '工单系统' }).locator('[data-action="connection-connect"]').click()
  await page.locator('#allow').click()
  const failed = page.locator('[data-zk="federation-callback-failed"]')
  await expect(failed).toContainText('外部授权失败：外部服务拒绝了授权码（invalid_grant）')
  // 重新授权：再次发起并去外部授权页
  await failed.locator('[data-action="connection-retry"]').click()
  await expect(page).toHaveURL(/\/mock-idp\/authorize\?state=st-2/)
  await page.locator('#deny').click()
  await expect(failed).toContainText('你在外部服务的页面上取消了授权')
  await failed.getByRole('button', { name: '返回' }).click()
  await expect(page).toHaveURL(/\/me\/connections$/)
})

test('授权已过期：显示 "已过期" 与 "重新授权" @mock', async ({ page, backend, crm, loginAs }) => {
  const fed = new FederationScenario(backend)
  fed.grant(crm.users.sales1, '0193fed0-0000-7000-8000-000000000002', true)
  await loginAs('sales1')
  await page.goto('/me/connections')
  const row = page.getByRole('row').filter({ hasText: '知识库' })
  await expect(row).toContainText('已过期')
  await expect(row.locator('[data-action="connection-connect"]')).toHaveText(/重新授权/)
  await expect(page.getByRole('row').filter({ hasText: '天气' })).toContainText('无需授权')
})
