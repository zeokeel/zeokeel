// 第 17.3 节第 2 条：修改 DSL 增加字段和校验规则 → 发布 → 表单中出现新字段并校验生效。
import { OPPORTUNITY_YAML } from '../../mock/crm.ts'
import { confirmDialog, DslEditorPage, MigrationPage, ObjectListPage, RecordDetailPage } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const WITH_PRIORITY = `${OPPORTUNITY_YAML}      priority:
        type: integer
        title: 优先级
        x-zeokeel-validations:
          - rule: "self >= 1 && self <= 5"
            message: 优先级必须在 1 到 5 之间
`

test('路径 2：DSL 增加字段与校验 → 发布 → 表单出现新字段且校验生效 @mock', async ({ page, backend, crm, loginAs }) => {
  await loginAs('admin')
  const dsl = new DslEditorPage(page, 'crm')
  await dsl.goto()
  await dsl.replaceSource(WITH_PRIORITY)

  const plan = await dsl.publish()
  // 发布前先保存草稿，计划针对已保存的草稿生成
  // draft.save 的输入是整份多文档 YAML（{source}，第 5.16 节）
  const saved = backend.callsOf('crm.dsl.draft.save').at(-1)?.args.source as string
  expect(saved).toContain('priority:')
  expect(saved).toContain('优先级必须在 1 到 5 之间')
  // 摘要在前（资源变更），迁移步骤在折叠的 "技术详情" 里（ADR-040）
  await expect(plan.getByRole('listitem').filter({ hasText: 'opportunity' })).toBeVisible()
  await expect(plan.getByText('商机新增字段 priority')).toBeHidden()
  await plan.getByRole('button', { name: '技术详情' }).click()
  await expect(plan.getByText('商机新增字段 priority')).toBeVisible()

  // dsl.publish 为 Confirm = human：弹出确认对话框（第 10.6.2 节条件 1）
  await dsl.confirmPublish(plan)
  const confirm = confirmDialog(page)
  await confirm.approve()
  await expect(page).toHaveURL(/\/studio\/crm\/versions\/[^/]+$/)
  await new MigrationPage(page).expectCompleted()
  expect(backend.executed('crm.dsl.publish')).toBe(1)

  // 新字段出现在表单中
  const opps = new ObjectListPage(page, 'crm', 'opportunity')
  await opps.goto()
  const form = await opps.create()
  await expect(form.field('优先级')).toBeVisible()
  await form.fill('商机名称', '带优先级的商机')
  await form.fill('优先级', '9')
  await form.submit()
  // 校验规则在前端即时生效，不发出 create
  await expect(form.errorSummary()).toContainText('优先级必须在 1 到 5 之间')
  expect(backend.callsOf('crm.opportunity.create')).toHaveLength(0)

  await form.fill('优先级', '3')
  await form.submit()
  await expect(new RecordDetailPage(page).title()).toHaveText('带优先级的商机')
  expect(crm.findByName('opportunity', '带优先级的商机').priority).toBe(3)
})
