// 入站接口页（ADR-081、086，第 10.4.2 节）：构建工作室 → 设置 → 入站接口，显示地址、测试版地址、
// 需要设置的密钥、最近 24 小时计数与接收记录（按结果过滤、加载更多）。后端能力在 spec 内模拟。
import type { Args } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const log = (i: number, outcome: string, error: string | null = null) => ({
  id: `log-${i}`,
  kind: 'inbound',
  name: 'mail_in',
  at: new Date(Date.UTC(2026, 11, 12, 8, 60 - i)).toISOString(),
  status: outcome === 'rejected' ? 401 : 202,
  outcome,
  remoteIp: '10.1.2.3',
  eventId: null,
  recordId: null,
  error,
  durationMs: 4,
})

test('入站接口：地址与密钥提示、接收记录过滤与翻页 @mock', async ({ page, backend, loginAs }) => {
  backend.on('crm.inbound.list', () => ({
    items: [
      {
        kind: 'inbound',
        name: 'mail_in',
        title: '服务台邮箱',
        enabled: true,
        mode: 'emit',
        accept: 'email',
        auth: 'token',
        secretRef: 'mail_gateway',
        url: 'https://paas.example.com/hooks/crm/mail_in',
        testUrl: 'https://paas.example.com/hooks/crm/mail_in/test',
        ok24h: 18,
        failed24h: 2,
        lastAt: '2026-12-12T08:59:00Z',
      },
      {
        kind: 'public_form',
        name: 'contact_us',
        title: '联系我们',
        enabled: true,
        mode: 'form',
        object: 'lead',
        url: 'https://paas.example.com/p/crm/contact_us',
        ok24h: 0,
        failed24h: 0,
        lastAt: null,
      },
    ],
  }))
  backend.on('crm.inbound.logs', (a: Args) => {
    const all = [log(1, 'accepted'), log(2, 'rejected', '令牌不正确'), log(3, 'accepted')]
    const rows = a.outcome ? all.filter((r) => r.outcome === a.outcome) : all
    if (a.before) return { items: [log(9, 'failed', '能力返回错误')] }
    return a.outcome ? { items: rows } : { items: rows, nextBefore: rows[rows.length - 1]?.at }
  })
  await loginAs('admin')
  await page.goto('/studio/crm/settings/inbound')
  const mail = page.locator('[data-inbound="mail_in"]')
  await expect(mail).toContainText('服务台邮箱')
  await expect(mail).toContainText('https://paas.example.com/hooks/crm/mail_in/test')
  await expect(mail).toContainText('请在 “密钥” 中设置名为 mail_gateway 的密钥')
  await expect(mail).toContainText('成功 18')
  await expect(mail).toContainText('失败 2')
  await expect(mail).toContainText('交给流程')
  const form = page.locator('[data-inbound="contact_us"]')
  await expect(form).toContainText('公开表单')
  await expect(form).toContainText('尚未收到')
  await expect(form.getByRole('link', { name: '打开' })).toHaveAttribute(
    'href',
    'https://paas.example.com/p/crm/contact_us',
  )

  await expect(page.getByText('令牌不正确')).toBeVisible()
  await page.getByRole('button', { name: '加载更多' }).click()
  await expect(page.getByText('能力返回错误')).toBeVisible()

  await page.getByRole('combobox').nth(1).click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '已拒绝' }).click()
  await expect.poll(() => backend.callsOf('crm.inbound.logs').some((c) => c.args.outcome === 'rejected')).toBe(true)
  await expect(page.getByText('能力返回错误')).toHaveCount(0)
})

test('没有入站接口时显示说明 @mock', async ({ page, backend, loginAs }) => {
  backend.on('crm.inbound.list', () => ({ items: [] }))
  backend.on('crm.inbound.logs', () => ({ items: [] }))
  await loginAs('admin')
  await page.goto('/studio/crm/settings/inbound')
  await expect(page.getByText('本应用还没有入站接口或公开表单')).toBeVisible()
})
