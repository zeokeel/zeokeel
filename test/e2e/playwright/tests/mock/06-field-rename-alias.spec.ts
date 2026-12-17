// 第 17.3 节第 6 条：字段改名 → 旧名字在别名期内仍可用 → 期满后清理。
import { OPPORTUNITY_YAML } from '../../mock/crm.ts'
import {
  callInPage,
  confirmDialog,
  DslEditorPage,
  MigrationPage,
  ObjectListPage,
  RecordDetailPage,
} from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

// 改名：修改属性名，保持 x-zeokeel-id 不变（第 5.3 节）
const RENAMED = OPPORTUNITY_YAML.replace('      competitors:\n', '      rivals:\n')

test('路径 6：字段改名 → 别名期内旧名可用 → 期满清理 @mock', async ({ page, backend, crm, loginAs }) => {
  expect(RENAMED).not.toEqual(OPPORTUNITY_YAML)
  await loginAs('admin')
  const dsl = new DslEditorPage(page, 'crm')
  await dsl.goto()
  await dsl.replaceSource(RENAMED)
  const plan = await dsl.publish()
  // 迁移步骤在折叠的 "技术详情" 里（ADR-040）
  await plan.getByRole('button', { name: '技术详情' }).click()
  await expect(plan.getByText(/字段 competitors 改名为 rivals/)).toBeVisible()
  await dsl.confirmPublish(plan)
  await confirmDialog(page).approve()
  await new MigrationPage(page).expectCompleted()

  // 表单使用新字段名
  const opps = new ObjectListPage(page, 'crm', 'opportunity')
  await opps.goto()
  await expect(opps.columnHeader('竞争对手')).toBeVisible()
  const form = await opps.create()
  await form.fill('商机名称', '改名后新建')
  await form.fill('竞争对手', '友商甲')
  await form.submit()
  await expect(new RecordDetailPage(page).title()).toHaveText('改名后新建')
  expect(backend.callsOf('crm.opportunity.create').at(-1)?.args).toMatchObject({ rivals: '友商甲' })
  expect(backend.callsOf('crm.opportunity.create').at(-1)?.args).not.toHaveProperty('competitors')

  // 别名期内：旧名仍可用（写入映射到新名）
  const during = await callInPage(page, 'crm.opportunity.create', { name: '旧名写入', competitors: '友商乙' })
  expect(during.status, JSON.stringify(during.body)).toBe(200)
  expect(crm.findByName('opportunity', '旧名写入').rivals).toBe('友商乙')

  // 期满：清理任务移除别名，迁移记录中出现清理
  crm.expireAliases()
  await page.goto('/studio/crm/versions')
  // 全部迁移记录在默认折叠的技术详情中（ADR-043）
  await page.getByText('技术详情 · 全部迁移记录').click()
  const rows = page.locator('[data-migration-details]').getByRole('table').locator('tbody tr.ant-table-row')
  await expect(rows).toHaveCount(2)
  await expect(rows.first()).toContainText('已完成')
  const after = await callInPage(page, 'crm.opportunity.create', { name: '期满后旧名', competitors: '友商丙' })
  expect(after.status).toBe(400)
  expect(after.body).toMatchObject({ code: 'invalid_input' })
})
