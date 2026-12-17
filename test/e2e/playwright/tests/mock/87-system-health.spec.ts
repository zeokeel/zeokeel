// 系统状态页的助理 / 用量与计费 / 运行环境健康卡（第 15.8 节，ADR-248）。
import type { CapabilityDef } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('系统状态页显示三张健康卡并可点去处理 @mock', async ({ page, loginAs }) => {
  await loginAs('admin')
  await page.goto('/admin/system')
  const cards = page.getByTestId('system-health')
  await expect(cards).toBeVisible()
  await expect(page.getByTestId('system-health-assistant')).toContainText('助理任务')
  await expect(page.getByTestId('system-health-billing')).toContainText('只记录用量，不拦截')
  await expect(page.getByTestId('system-health-runtime')).toContainText('未启用')
  await page.getByTestId('system-health-billing').getByRole('link').click()
  // 计费并入 "模型与计费"（ADR-421）：/admin/billing 旧地址跳转到这里
  await expect(page).toHaveURL(/\/admin\/models\/billing$/)
})

test('运行环境卡显示磁盘配额为软限制及处置（ADR-270） @mock', async ({ page, loginAs, backend }) => {
  await loginAs('admin')
  // 包一层 mock 的 platform.system.status：运行环境改为"已启用、磁盘配额软限制"，其它字段保持 mock 原值
  const caps = (backend as unknown as { caps: Map<string, CapabilityDef> }).caps
  const orig = caps.get('platform.system.status')
  if (!orig) throw new Error('mock 未注册 platform.system.status')
  backend.on('platform.system.status', {
    ...orig,
    handler: (args, ctx) => {
      const out = orig.handler(args, ctx) as { health: { runtime: unknown } }
      out.health.runtime = {
        status: 'ok',
        enabled: true,
        active: 2,
        failed15m: 0,
        diskMode: 'measure',
        diskReason: '磁盘配额为软限制（本机不能使用磁盘镜像：缺少 mkfs.ext4）',
      }
      return out
    },
  })
  await page.goto('/admin/system')
  const card = page.getByTestId('system-health-runtime')
  await expect(card).toContainText('磁盘配额')
  await expect(card).toContainText('软限制')
  await expect(card).toContainText('zeokeel runtime doctor')
  await expect(card).toContainText('正常')
})
