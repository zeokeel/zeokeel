// 第 12.2 节 "发布与版本"：/studio/:app/versions 以版本号、发布人、时间与业务语言摘要为主（ADR-043）；
// 迁移 ID、步骤（create_table 等）与计划说明在默认折叠的 "技术详情" 中，步骤显示中文名称。
import { expect, mockTest as test } from '../../support/fixtures.ts'

const MIG = 'mig_01KAAAAAAAAAAAAAAAAAAAAAAA'

test('版本历史：主列为 vN、发布人与摘要，迁移细节折叠 @mock', async ({ page, crm, loginAs }) => {
  crm.snapshot = 2
  crm.migrations.unshift({
    id: MIG,
    kind: 'publish',
    status: 'completed',
    risk: 'low',
    planText: '生成汇总函数 rollup_xsr15（对象 opportunity）',
    createdAt: new Date(Date.UTC(2026, 11, 5)).toISOString(),
    toVersionNo: 2,
    steps: [
      { seq: 1, phase: 'expand', kind: 'create_table', status: 'done', attempts: 1, statements: [] },
      { seq: 2, phase: 'switch', kind: 'add_foreign_key', status: 'done', attempts: 1, statements: [] },
    ],
  })
  await loginAs('admin')
  await page.goto('/studio/crm/versions')

  const history = page.locator('[data-page="studio-versions"] .zk-card')
  await expect(history.getByRole('link', { name: 'v2' })).toBeVisible()
  await expect(history.getByText('v1', { exact: true })).toBeVisible()
  await expect(history.getByText('当前版本')).toBeVisible()
  await expect(history.getByText('管理员').first()).toBeVisible()
  await expect(history.getByText('本次发布：修改 1 个对象，不影响已有数据。')).toBeVisible()
  await expect(history).not.toContainText('mig_')

  // 技术详情（全部迁移记录）默认折叠，展开后才有迁移 ID
  await expect(page.getByText(MIG)).toHaveCount(0)
  await page.getByText('技术详情 · 全部迁移记录').click()
  await expect(page.getByRole('link', { name: MIG })).toBeVisible()

  // 发布详情：标题为版本号；步骤以中文显示，计划说明折叠
  await history.getByRole('link', { name: 'v2' }).click()
  await expect(page.getByRole('heading', { name: '版本 v2' })).toBeVisible()
  await expect(page.locator('[data-page="studio-version"]')).not.toContainText('rollup_xsr15')
  await page.locator('[data-migration-details]').getByText('技术详情').click()
  await expect(page.getByText('新建数据表')).toBeVisible()
  await expect(page.getByText('建立关联')).toBeVisible()
  await expect(page.locator('[data-page="studio-version"]')).not.toContainText('create_table')
})
