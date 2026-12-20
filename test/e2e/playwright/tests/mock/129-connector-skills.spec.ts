// 随连接器提供的技能（第 23.5.3.2 节，ADR-419）：员工"我的技能"里按连接器分组只读显示，
// 未授权时"暂未生效 + 去授权"，授权后"已生效"；点开看全文；公司没开通时不显示；连接器卡片说明带几项技能。
// 管理员技能页看到已导入连接器的全部技能。手机端只读列出；375 深色不溢出。
import type { Page } from '@playwright/test'
import { installConnectors } from '../../mock/connectors.ts'
import { installMySkills } from '../../mock/mySkills.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
const TECH = /token|OAuth|scope|\bCLI\b|\bMCP\b|connector_|platform\.|load_skill/i

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

test('员工：未授权 → 暂未生效 + 去授权；授权后已生效；点开看全文 @mock', async ({ page, backend, crm, loginAs }) => {
  installMySkills(backend)
  const m = installConnectors(backend)
  m.grants.set('demo', [{ subjectType: 'all', label: '全员' }])
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/skills')
  const sec = page.locator('[data-zk="connector-skills"]')
  await expect(sec).toContainText('随连接器提供的技能', { timeout: 15_000 })
  const g = sec.locator('[data-zk="connector-skill-group"][data-connector="demo"]')
  await expect(g).toContainText('随演示连接器连接器提供')
  await expect(g.locator('[data-zk="connector-skill-state"]')).toHaveText('暂未生效')
  await expect(g.locator('[data-zk="connector-skill-hint"]')).toContainText('授权演示连接器后')
  await expect(g.locator('[data-action="connector-skill-authorize"]')).toHaveAttribute('href', '/me/connectors')
  await expect(g.locator('[data-zk="connector-skill"]')).toHaveCount(2)
  // 只开放了 demo：没开通的 demo_org 不出现
  await expect(sec.locator('[data-connector="demo_org"]')).toHaveCount(0)
  expect(await sec.innerText()).not.toMatch(TECH)
  await shot(page, 'r7pack-01-skills-unauthorized')

  m.accounts.set(`${crm.users.sales1.id}:demo`, { status: 'connected', mode: 'personal' })
  await page.reload()
  await expect(g.locator('[data-zk="connector-skill-state"]')).toHaveText('已生效', { timeout: 15_000 })
  await expect(g.locator('[data-zk="connector-skill-hint"]')).toHaveCount(0)
  await g.locator('[data-zk="connector-skill"][data-key="demo/im"]').click()
  const drawer = page.locator('.ant-drawer').filter({ hasText: '演示消息' })
  await expect(drawer).toContainText('发消息前把草稿给员工看', { timeout: 10_000 })
  await expect(drawer).toContainText('只能查看，不能修改')
  await shot(page, 'r7pack-02-skill-drawer')

  // 连接器卡片：带几项技能 + 查看技能
  await page.goto('/me/connectors')
  const card = page.locator('[data-zk="connector-card"][data-name="demo"]')
  await expect(card.locator('[data-zk="connector-skills-note"]')).toContainText('带 2 项技能', { timeout: 15_000 })

  // 员工关掉连接器：技能不再生效，提示打开
  m.disabled.add(`${crm.users.sales1.id}:demo`)
  await page.goto('/assistant/skills')
  await expect(g.locator('[data-zk="connector-skill-state"]')).toHaveText('暂未生效', { timeout: 15_000 })
  await expect(g.locator('[data-zk="connector-skill-hint"]')).toContainText('打开演示连接器后')
})

test('管理员关闭了连接器：我的技能里没有连接器技能分组 @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  installMySkills(backend)
  const m = installConnectors(backend)
  for (const p of m.packages)
    m.options.set(p.name, { enabled: false, allowPersonalAuth: false, allowSessionRule: true })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/skills')
  await expect(page.locator('[data-zk="my-skills-page"]')).toContainText('我的技能', { timeout: 15_000 })
  await expect(page.locator('[data-zk="connector-skills"]')).toHaveCount(0)
})

test('管理员：技能页列出已导入连接器的技能，可查看全文 @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  installMySkills(backend)
  installConnectors(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/skills')
  const sec = page.locator('[data-zk="connector-skills"]')
  await expect(sec).toContainText('随演示连接器连接器提供', { timeout: 15_000 })
  await expect(sec.locator('[data-zk="connector-skill-state"]')).toHaveCount(0)
  await expect(sec.locator('[data-action="connector-skill-authorize"]')).toHaveCount(0)
  await sec.locator('[data-zk="connector-skill"][data-key="demo/overview"]').click()
  await expect(page.locator('.ant-drawer').filter({ hasText: '演示连接器使用总览' })).toContainText('先查清楚再动手', {
    timeout: 10_000,
  })
  await shot(page, 'r7pack-03-admin-skills')
})

test('手机端只读列出；375 深色桌面页不溢出 @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  installMySkills(backend)
  const m = installConnectors(backend)
  m.grants.set('demo', [{ subjectType: 'all', label: '全员' }])
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/me/skills')
  const grp = page.locator('[data-zk="m-connector-skills"][data-connector="demo"]')
  await expect(grp).toContainText('随演示连接器连接器提供', { timeout: 15_000 })
  await expect(grp.locator('[data-zk="m-connector-skill"]')).toHaveCount(2)
  await expect(grp).toContainText('去授权')
  await shot(page, 'r7pack-04-mobile')

  await page.goto('/assistant/skills')
  await expect(page.locator('[data-zk="connector-skills"]')).toBeVisible({ timeout: 15_000 })
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, 'r7pack-05-dark-375', true)
})
