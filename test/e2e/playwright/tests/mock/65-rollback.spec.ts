// 多环境发布（ADR-097、ADR-104）：构建工作室版本历史 "恢复到此版本" → 只读预览计划（之后新增的字段进入回收站）→ 恢复并发布（人工确认）；
// 已有未发布的修改时预览提示会被覆盖；控制台与应用站点顶栏显示部署环境标识（deployment.env_label / env_color）。
import { OPPORTUNITY_YAML } from '../../mock/crm.ts'
import { confirmDialog, MigrationPage } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const WITH_PRIORITY = `${OPPORTUNITY_YAML}      priority:
        type: integer
        title: 优先级
`

test('版本历史：恢复到此版本 → 只读预览计划（不写草稿）→ 恢复并发布 @mock', async ({ page, backend, crm, loginAs }) => {
  // v2 新增了 priority（当前版本）；v1 没有
  crm.published = WITH_PRIORITY
  crm.draft = WITH_PRIORITY
  crm.snapshot = 2
  crm.versionSources.set(2, WITH_PRIORITY)
  await loginAs('admin')
  await page.goto('/studio/crm/versions')

  const history = page.locator('[data-page="studio-versions"] .zk-card')
  await expect(history.locator('[data-action="rollback"]')).toHaveCount(1) // 当前版本没有该操作
  await history.locator('[data-rollback-version="1"]').click()

  const dlg = page.getByRole('dialog', { name: /^恢复到版本/ })
  await expect(dlg).toBeVisible()
  await expect(dlg.getByText('本次发布：删除 1 个字段（进入回收站，可恢复）。')).toBeVisible()
  await expect(dlg.getByText('30 天内可恢复')).toBeVisible()
  // 打开对话框只预览：不写草稿
  expect(backend.callsOf('crm.dsl.rollback').map((c) => c.args)).toEqual([{ toVersion: 1, dryRun: true }])
  expect(crm.draft).toBe(WITH_PRIORITY)

  await dlg.locator('[data-action="rollback-publish"]').click()
  await confirmDialog(page).approve()
  await expect(page).toHaveURL(/\/studio\/crm\/versions\/[^/]+$/)
  await new MigrationPage(page).expectCompleted()
  expect(backend.callsOf('crm.dsl.rollback').at(-1)?.args).toMatchObject({ toVersion: 1, replaceDraft: false })
  expect(backend.executed('crm.dsl.publish')).toBe(1)
  expect(crm.published).toBe(OPPORTUNITY_YAML)
})

test('版本历史：已有未发布的修改时预览提示会被覆盖；取消不改动，仅保存时覆盖草稿 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  crm.published = WITH_PRIORITY
  crm.snapshot = 2
  crm.versionSources.set(2, WITH_PRIORITY)
  const mine = `${WITH_PRIORITY}      note:\n        type: string\n        title: 备注\n` // 未发布的修改
  crm.draft = mine
  await loginAs('admin')
  await page.goto('/studio/crm/versions')
  await page.locator('[data-rollback-version="1"]').click()

  const dlg = page.getByRole('dialog', { name: /^恢复到版本/ })
  await expect(dlg.locator('[data-rollback-replaces]')).toBeVisible()
  await dlg.locator('[data-action="rollback-cancel"]').click()
  await expect(dlg).toBeHidden()
  expect(crm.draft).toBe(mine)

  await page.locator('[data-rollback-version="1"]').click()
  await dlg.locator('[data-action="rollback-later"]').click()
  await expect(page.getByText('已保存为待发布的修改')).toBeVisible()
  expect(backend.callsOf('crm.dsl.rollback').map((c) => [c.args.dryRun, c.args.replaceDraft])).toEqual([
    [true, undefined],
    [true, undefined],
    [undefined, true],
  ])
  expect(crm.draft).toBe(OPPORTUNITY_YAML)
  expect(backend.executed('crm.dsl.publish')).toBe(0)
})

test('部署环境标识：控制台与应用站点顶栏显示 @mock', async ({ page, backend, crm, loginAs }) => {
  backend.on('platform.deployment.info', () => ({ envLabel: '测试环境', envColor: 'orange' }))
  await loginAs('sales1')
  await page.goto('/')
  const tag = page.locator('[data-zk="deployment-env"]')
  await expect(tag).toHaveText('测试环境')
  await expect(tag).toHaveAttribute('title', '当前环境：测试环境')
  await page.goto('/a/crm/')
  await expect(page.locator('[data-zk="site-shell"] [data-zk="deployment-env"]')).toHaveText('测试环境')
})

test('部署环境标识：未设置时不显示 @mock', async ({ page, crm, loginAs }) => {
  await loginAs('sales1')
  await page.goto('/')
  await expect(page.locator('[data-zk="site-shell"], [data-zk="app-shell"], body').first()).toBeVisible()
  await expect(page.locator('[data-zk="deployment-env"]')).toHaveCount(0)
})
