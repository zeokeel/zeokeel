// 服务时限（ADR-091）：对象声明了 SLA 时，记录详情显示各时限的状态、剩余工作时间与截止时间；
// 暂停与超时有明确提示。后端 <app>.sla.get 在 spec 内模拟。
import type { Args, MockBackend } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

function withSLA(backend: MockBackend, items: Array<Record<string, unknown>>) {
  const manifest = backend.caps.get('crm.ui.manifest')
  if (!manifest) throw new Error('缺少 crm.ui.manifest')
  backend.on('crm.ui.manifest', (a, ctx) => {
    const m = manifest.handler(a, ctx) as { objects: Record<string, Record<string, unknown>> }
    const objects = {
      ...m.objects,
      opportunity: {
        ...m.objects.opportunity,
        sla: [
          { name: 'contact', title: '首次联系' },
          { name: 'close', title: '成交时限' },
        ],
      },
    }
    return { ...m, objects }
  })
  backend.on('crm.sla.get', (a: Args) => {
    if (a.object !== 'opportunity') return { items: [] }
    return { items }
  })
}

const inHours = (h: number) => new Date(Date.now() + h * 3600_000).toISOString()

test('记录详情显示服务时限：已完成、计时中（剩余工作时间与截止时间） @mock', async ({ page, backend, loginAs }) => {
  withSLA(backend, [
    {
      name: 'contact',
      title: '首次联系',
      status: 'met',
      startedAt: inHours(-5),
      stoppedAt: inHours(-4),
      targetSeconds: 14400,
    },
    {
      name: 'close',
      title: '成交时限',
      status: 'running',
      startedAt: inHours(-5),
      dueAt: inHours(3),
      remainingSeconds: 5400,
      targetSeconds: 57600,
    },
  ])
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  await page.locator('a[data-row-link]', { hasText: '甲公司扩容' }).click()
  const panel = page.locator('[data-zk="sla-panel"]')
  await expect(panel).toBeVisible()
  await expect(panel.locator('[data-sla="contact"]')).toContainText('按时完成')
  await expect(panel.locator('[data-sla="close"]')).toContainText('计时中')
  await expect(panel.locator('[data-sla="close"]')).toContainText('剩余 1 小时 30 分')
  await expect(panel.locator('[data-sla="close"]')).toContainText('截止')
  await expect(panel).toContainText('按工作时间计算')
  const call = backend.callsOf('crm.sla.get')[0]?.args
  expect(call).toMatchObject({ object: 'opportunity' })
  expect(typeof call?.id).toBe('string')
  await page.screenshot({ path: test.info().outputPath('sla-panel.png') })
})

test('服务时限：暂停与已超时 @mock', async ({ page, backend, loginAs }) => {
  withSLA(backend, [
    {
      name: 'contact',
      title: '首次联系',
      status: 'breached',
      remainingSeconds: -7200,
      breachedAt: inHours(-2),
      targetSeconds: 3600,
    },
    {
      name: 'close',
      title: '成交时限',
      status: 'paused',
      remainingSeconds: 1800,
      targetSeconds: 57600,
      pausedSeconds: 600,
    },
  ])
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  await page.locator('a[data-row-link]', { hasText: '甲公司扩容' }).click()
  const panel = page.locator('[data-zk="sla-panel"]')
  await expect(panel.locator('[data-sla="contact"]')).toContainText('已超时 2 小时')
  await expect(panel.locator('[data-sla="contact"]')).toHaveAttribute('data-sla-status', 'breached')
  await expect(panel.locator('[data-sla="close"]')).toContainText('已暂停')
  await expect(panel.locator('[data-sla="close"]')).toContainText('暂停期间不计时')
})

test('没有服务时限的对象不显示时限区块 @mock', async ({ page, backend, loginAs }) => {
  backend.on('crm.sla.get', () => ({ items: [] }))
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  await page.locator('a[data-row-link]', { hasText: '甲公司扩容' }).click()
  await expect(page.locator('[data-zk="page-header"]')).toBeVisible()
  await expect(page.locator('[data-zk="sla-panel"]')).toHaveCount(0)
  expect(backend.callsOf('crm.sla.get')).toHaveLength(0)
})
