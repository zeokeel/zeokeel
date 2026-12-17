// 助理 "总是允许" 规则（第 21.8.5 节，ADR-264～266）：读过网页后新建客户弹确认卡 → 选 "总是允许…（这类操作）" 保存并执行
// → 下次直接执行，对话里显示 "按你的规则自动执行：新建客户（撤销规则）" → 设置页查看命中记录并撤销 → 又弹确认卡；
// 管理员在 "AI 助理就绪" 页看到全员规则数量（不看内容）并可关闭。
import type { Page } from '@playwright/test'
import { installAdminAssistant } from '../../mock/adminAssistant.ts'
import { installAssistant } from '../../mock/assistant.ts'
import { installAutoRule } from '../../mock/autoRule.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

async function send(page: Page, text: string) {
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

test('总是允许新建客户 → 下次直接执行 → 撤销后又弹卡 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  const autoRule = installAutoRule(backend)
  await installAssistant(backend, context, { autoRule })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')

  // 1) 没有规则：读过网页后新建客户弹确认卡，卡上有 "总是允许…"
  await send(page, '根据网页资料新建客户华东精密')
  const card = page.locator('[data-zk="assistant-confirm-card"]')
  await expect(card).toBeVisible({ timeout: 15_000 })
  const always = card.locator('[data-action="assistant-always-allow"]')
  await expect(always).toHaveText('总是允许…')
  await shot(page, '01-confirm-card-always-allow')

  // 2) 选范围与有效期：默认 "这类操作"、90 天；不出现能力 ID
  await always.click()
  const form = page.locator('[data-zk="assistant-always-allow-form"]')
  await expect(form).toBeVisible()
  await expect(form).toContainText('这类操作：客户关系管理 · 新建/修改客户')
  await expect(form).toContainText('包括：新建客户、修改客户、转移客户负责人')
  await expect(form).toContainText('仅这一个操作：客户关系管理 · 新建客户')
  await expect(form).toContainText('90 天')
  await expect(form).toContainText('删除、高风险和需要你本人确认的操作仍会每次问你')
  await expect(form).not.toContainText('crm.customer')
  await expect(form.getByRole('radio', { name: /这类操作/ })).toBeChecked()
  await shot(page, '02-always-allow-form')
  await form.locator('[data-action="assistant-always-allow-save"]').click()
  await expect(page.getByText('已设为总是允许')).toBeVisible()
  const chat = page.locator('[data-zk="chat-entries"]')
  await expect(chat).toContainText('已新建客户「华东精密」', { timeout: 15_000 })
  expect(autoRule.rules).toHaveLength(1)

  // 3) 下一次：直接执行，对话里提示可撤销
  await send(page, '再根据网页资料新建客户华东精密')
  const notice = chat.locator('[data-code="auto_rule"]')
  await expect(notice).toContainText('按你的规则自动执行：新建客户', { timeout: 15_000 })
  await expect(notice.locator('[data-action="assistant-auto-rule-revoke"]')).toHaveText('撤销规则')
  await expect(chat).toContainText('已按网页资料新建客户「华东精密」')
  await expect(page.locator('[data-zk="assistant-confirm-card"] [data-action="approve"]')).toHaveCount(0)
  await shot(page, '03-auto-rule-applied')

  // 4) 设置页：规则、命中记录、撤销
  await page.goto('/me/assistant-rules')
  const rules = page.locator('[data-zk="auto-rules"]')
  await expect(rules).toContainText('客户关系管理 · 新建/修改客户')
  await expect(rules).toContainText('共 1 次')
  await expect(rules).toContainText('有效期至')
  await rules.locator('[data-action="auto-rule-hits"]').click()
  const drawer = page.getByRole('dialog')
  await expect(drawer).toContainText('新建客户')
  await expect(drawer.getByRole('link', { name: '查看对话' })).toBeVisible()
  await shot(page, '04-rules-page-hits')
  await page.keyboard.press('Escape')
  // 撤销是危险操作，在行内 "⋯" 菜单里，二次确认后生效
  await rules.locator('[data-action="row-more"]').click()
  await page.locator('[data-action="auto-rule-revoke"]').click()
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()
  await expect(page.getByText('已撤销，下次会先问你')).toBeVisible()
  await expect(rules).toContainText('还没有规则')
  await shot(page, '05-rules-page-empty')

  // 5) 撤销后又弹卡
  await page.goto('/assistant')
  await send(page, '根据网页资料新建客户华东精密')
  await expect(page.locator('[data-zk="assistant-confirm-card"]').last()).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="assistant-confirm-card"] [data-action="approve"]').last()).toBeVisible()
})

test('对话里一键撤销规则 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  const autoRule = installAutoRule(backend)
  await installAssistant(backend, context, { autoRule })
  autoRule.rules.push({
    id: 'rule-1',
    userId: backend.users.get('sales1')?.id ?? '',
    scope: 'object',
    app: 'crm',
    object: 'customer',
    label: '客户关系管理 · 新建/修改客户',
    covers: ['新建客户', '修改客户'],
    createdAt: new Date().toISOString(),
    expiresAt: new Date(Date.now() + 90 * 86_400_000).toISOString(),
    revoked: false,
    useCount: 0,
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await send(page, '根据网页资料新建客户华东精密')
  const notice = page.locator('[data-code="auto_rule"]')
  await expect(notice).toBeVisible({ timeout: 15_000 })
  await notice.locator('[data-action="assistant-auto-rule-revoke"]').click()
  await expect(notice).toContainText('已撤销，下次会先问你')
  expect(autoRule.rules[0]?.revoked).toBe(true)
})

test('管理员：全员规则数量与开关 @mock', async ({ page, context, backend, loginAs }) => {
  installAdminAssistant(backend)
  const autoRule = installAutoRule(backend)
  await installAssistant(backend, context, { autoRule })
  autoRule.rules.push({
    id: 'rule-2',
    userId: 'someone',
    scope: 'capability',
    app: 'crm',
    capabilityId: 'crm.customer.create',
    label: '客户关系管理 · 新建客户',
    covers: ['新建客户'],
    createdAt: new Date().toISOString(),
    expiresAt: new Date(Date.now() + 90 * 86_400_000).toISOString(),
    revoked: false,
    useCount: 2,
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/assistant')
  const card = page.locator('[data-zk="auto-rule-policy"]')
  await expect(card).toBeVisible({ timeout: 15_000 })
  await expect(card).toContainText('目前 1 位员工设置了 1 条生效中的规则')
  await expect(card).not.toContainText('新建客户')
  await card.scrollIntoViewIfNeeded()
  await shot(page, '06-admin-policy')
  await card.locator('[data-action="auto-rule-policy-enabled"]').click()
  await expect(page.getByText('已保存')).toBeVisible()
  expect(autoRule.policy.enabled).toBe(false)
})
