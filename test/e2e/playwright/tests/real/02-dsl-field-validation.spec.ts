// 第 17.3 节第 2 条（真实后端）：修改 DSL 增加字段和校验规则 → 发布 → 表单中出现新字段并校验生效。
// 部署在各次运行（含 --repeat-each）间共用：每次运行新增一个名称、标题都带时间戳的字段，保证 DSL 有变化、表单标签唯一。
import {
  confirmDialog,
  DslEditorPage,
  MigrationPage,
  ObjectListPage,
  RecordDetailPage,
  selectRef,
} from '../../pages/index.ts'
import { addIntField } from '../../support/dsl-transforms.ts'
import { expect, realTest as test } from '../../support/real.ts'
import { editSourceInUi } from './dsl.ts'

test('路径 2：DSL 增加字段与校验 → 发布 → 表单出现新字段且校验生效 @real', async ({ page, world, loginAs }) => {
  await loginAs(process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin', world.adminPassword)
  const dsl = new DslEditorPage(page, 'crm')
  await dsl.goto()
  const stamp = Date.now().toString(36)
  const field = `priority_${stamp}`
  const label = `优先级-${stamp}`
  const message = '优先级必须在 1 到 5 之间'
  await editSourceInUi(dsl, world.admin, addIntField(field, label, 'self >= 1 && self <= 5', message))

  const plan = await dsl.publish()
  await dsl.confirmPublish(plan)
  // dsl.publish 为 Confirm = human
  await confirmDialog(page).approve()
  await expect(page).toHaveURL(/\/studio\/crm\/versions\/[^/]+$/)
  await new MigrationPage(page).expectCompleted()

  // 模板中商机的客户为必填（缺少时是 400 invalid_input，到不了校验规则）
  const cust = await world.admin.must('crm.customer.create', { name: `优先级客户-${stamp}` })
  const opps = new ObjectListPage(page, 'crm', 'opportunity')
  await opps.goto()
  const form = await opps.create()
  await expect(form.field(label)).toBeVisible()
  await form.fill('商机名称', `带优先级-${stamp}`)
  await selectRef(form, '客户', `优先级客户-${stamp}`)
  await form.fill(label, '9')
  await form.submit()
  await expect(form.errorSummary()).toContainText(message)

  // 绕过前端直接调用：后端同样拒绝（后端结果为准）
  const r = await world.admin.call('crm.opportunity.create', { name: '后端校验', customer: cust.id, [field]: 9 })
  expect(r.status, JSON.stringify(r.body)).toBe(422)
  expect(JSON.stringify(r.body)).toContain(message)

  await form.fill(label, '3')
  await form.submit()
  await expect(new RecordDetailPage(page).title()).toContainText('带优先级-')
})
