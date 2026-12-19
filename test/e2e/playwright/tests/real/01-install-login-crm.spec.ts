// 第 17.3 节第 1 条（真实后端）：首次安装（globalSetup：init + serve）→ 登录 → 从模板创建 CRM → 新建客户和商机。

import { HomePage, LoginPage, ObjectListPage, RecordDetailPage, selectRef } from '../../pages/index.ts'
import { cspFromSpec } from '../../scripts/csp-spec.mjs'
import { ensureCrmApp, expect, Session, realTest as test } from '../../support/real.ts'

test('主站响应带第 16.2 节的安全响应头 @real', async ({ request }) => {
  const res = await request.get('/login')
  const h = res.headers()
  // 未配置独立文件域名时与规格原文完全一致
  expect(h['content-security-policy']).toBe(cspFromSpec())
  expect(h['x-content-type-options']).toBe('nosniff')
  expect(h['referrer-policy']).toBe('strict-origin-when-cross-origin')
  expect(h['cross-origin-opener-policy']).toBe('same-origin-allow-popups')
  expect(h['strict-transport-security']).toContain('max-age=31536000')
})

test('路径 1：首次安装 → 登录 → 从模板创建 CRM → 新建客户和商机 @real', async ({ page, baseURL }) => {
  const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
  const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''
  await page.goto('/')
  await expect(page).toHaveURL(/\/login\?returnTo=/)
  await new LoginPage(page).login(adminUser, adminPass)

  const admin = await Session.login(baseURL ?? '', adminUser, adminPass)
  const home = new HomePage(page)
  if ((await admin.call('platform.app.get', { key: 'crm' })).status !== 200) {
    const via = await home.createAppFromTemplate('crm', '客户关系管理', 'crm')
    test.info().annotations.push({ type: 'create-app', description: via })
  } else {
    test.info().annotations.push({ type: 'create-app', description: '应用已存在（复用部署），跳过新建' })
  }
  await ensureCrmApp(admin)

  await home.openApp('客户关系管理', 'crm')
  await expect(page).toHaveURL(/\/a\/crm(\/|$)/)

  const stamp = Date.now().toString(36)
  const customers = new ObjectListPage(page, 'crm', 'customer')
  await customers.goto()
  let form = await customers.create()
  await form.fill('客户名称', `首装客户-${stamp}`)
  await form.submit()
  const detail = new RecordDetailPage(page)
  await expect(detail.title()).toHaveText(`首装客户-${stamp}`)

  const opps = new ObjectListPage(page, 'crm', 'opportunity')
  await opps.goto()
  form = await opps.create()
  await form.fill('商机名称', `首单-${stamp}`)
  await selectRef(form, '客户', `首装客户-${stamp}`)
  await form.submit()
  await expect(detail.title()).toHaveText(`首单-${stamp}`)
  await admin.dispose()
})
