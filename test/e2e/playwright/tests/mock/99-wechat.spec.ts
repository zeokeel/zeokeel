// 微信 ClawBot（第 21.12.5 节，ADR-303～306）：
// 员工：连接器页的微信卡片（/me/connectors#wechat，ADR-386；助理设置里只留链接）→ 绑定微信 → 扫码弹窗（二维码 + 进度）→ 手机确认后显示已绑定 → 提醒开关 → 提醒发不出去时给出做法 → 解除绑定。
// 管理员：/admin/assistant「微信 ClawBot」卡片开启渠道、看到绑定人数；未开启时员工看到入口与"需要管理员开启"的说明，没有绑定按钮。
import type { Page } from '@playwright/test'
import { installAdminAssistant } from '../../mock/adminAssistant.ts'
import { installAssistant } from '../../mock/assistant.ts'
import { installPersona } from '../../mock/persona.ts'
import { installWechat } from '../../mock/wechat.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

test('员工扫码绑定微信 → 提醒开关 → 解除绑定 @mock', async ({ page, context, backend, loginAs }) => {
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  const wechat = installWechat(backend)
  const me = backend.users.get('sales1')?.id ?? ''
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')

  // 助理设置里只有去连接器页的链接
  await page.locator('[data-action="assistant-settings-open"]').click()
  await page.locator('.zk-assistant-settings [data-action="assistant-wechat-open"]').click()
  await expect(page).toHaveURL(/\/me\/connectors#wechat$/)
  const section = page.locator('[data-zk="connectors-wechat"] [data-zk="assistant-settings-wechat"]')
  await section.scrollIntoViewIfNeeded()
  await expect(section).toContainText('在微信里使用助理')
  await expect(section).toContainText('在微信里收到待确认的事时，直接回复"同意"或"取消"就行')
  await shot(page, '01-settings-unbound')

  await section.locator('[data-action="assistant-wechat-bind"]').click()
  const modal = page.locator('.ant-modal').filter({ hasText: '用微信扫码绑定' })
  await expect(modal.locator('[data-zk="assistant-wechat-qr"] canvas')).toBeVisible()
  await expect(modal.locator('[data-zk="assistant-wechat-scan-state"]')).toHaveText('用微信扫一扫，然后在手机上确认')
  await shot(page, '02-scan-qr')

  wechat.scan(me)
  await expect(modal.locator('[data-zk="assistant-wechat-scan-state"]')).toHaveText('已扫码，请在手机上确认', {
    timeout: 10_000,
  })
  await shot(page, '03-scanned')

  wechat.confirm(me)
  await expect(modal).toBeHidden({ timeout: 10_000 })
  await expect(page.getByText('绑定好了，在微信里给助理发一条消息试试')).toBeVisible()
  await expect(section.locator('[data-zk="assistant-wechat-bound"]')).toContainText('已绑定微信')
  const notify = section.locator('[data-action="assistant-wechat-notify"]')
  await expect(notify).toHaveAttribute('aria-checked', 'true')
  await shot(page, '04-bound')

  await notify.click()
  await expect(notify).toHaveAttribute('aria-checked', 'false')
  expect(wechat.bindings.get(me)?.notify).toBe(false)

  // 提醒发不出去：告诉员工怎么做（不出现内部表示）
  wechat.problem(me, 'need_message')
  await page.reload()
  await section.scrollIntoViewIfNeeded()
  await expect(section.locator('[data-zk="assistant-wechat-problem"]')).toContainText('请先在微信里给助理发一条消息')
  await expect(section).not.toContainText('context_token')
  await shot(page, '05-need-message')

  await section.locator('[data-action="assistant-wechat-unbind"]').click()
  // 危险操作：对话框 + 红色确认按钮（ADR-480）
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()
  await expect(page.getByText('已解除微信绑定')).toBeVisible()
  await expect(section.locator('[data-action="assistant-wechat-bind"]')).toBeVisible()
  expect(wechat.bindings.has(me)).toBe(false)
})

test('扫码中取消：回到未绑定 @mock', async ({ page, context, backend, loginAs }) => {
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  const wechat = installWechat(backend)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/me/connectors?desktop=1#wechat')
  const section = page.locator('[data-zk="connectors-wechat"] [data-zk="assistant-settings-wechat"]')
  await section.scrollIntoViewIfNeeded()
  await section.locator('[data-action="assistant-wechat-bind"]').click()
  const modal = page.locator('.ant-modal').filter({ hasText: '用微信扫码绑定' })
  await expect(modal.locator('[data-zk="assistant-wechat-qr"] canvas')).toBeVisible()
  await shot(page, '06-scan-375')
  await modal.locator('.ant-modal-close').click()
  await expect(modal).toBeHidden()
  await expect(section.locator('[data-action="assistant-wechat-bind"]')).toBeVisible()
  expect(wechat.bindings.size).toBe(0)
})

test('管理员未开启：员工看到说明但不能绑定；管理员开启后可见 @mock', async ({ page, context, backend, loginAs }) => {
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  installAdminAssistant(backend)
  const wechat = installWechat(backend, { enabled: false })
  wechat.bindings.set('someone', { status: 'active', notify: true })
  wechat.bindings.set('another', { status: 'expired', notify: true, problem: 'session_expired' })
  await page.setViewportSize({ width: 1440, height: 900 })

  await loginAs('sales1')
  await page.goto('/me/connectors#wechat')
  const section = page.locator('[data-zk="connectors-wechat"]')
  await expect(section).toHaveAttribute('data-muted', 'true', { timeout: 15_000 })
  await expect(section).toContainText('管理员还没有开通')
  await expect(section.locator('[data-action="assistant-wechat-bind"]')).toHaveCount(0)

  await loginAs('admin')
  await page.goto('/admin/assistant')
  const card = page.locator('[data-zk="wechat-channel"]')
  await card.scrollIntoViewIfNeeded()
  await expect(card).toContainText('微信 ClawBot')
  await expect(card).toContainText('ilinkai.weixin.qq.com')
  await expect(card.locator('[data-zk="wechat-stat-active"]')).toContainText('1')
  await expect(card.locator('[data-zk="wechat-stat-problem"]')).toContainText('1')
  await card.locator('[data-action="wechat-channel-toggle"]').click()
  await expect(page.getByText('已保存')).toBeVisible()
  expect(wechat.enabled).toBe(true)
  await shot(page, '07-admin-card')
})
