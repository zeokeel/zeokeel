// 第 17.3 节第 6 条（真实后端）：字段改名 → 旧名字在别名期内仍可用 → 期满后清理。
// 期满：平台定时任务每天 03:00 清理期满别名（retention.aliasDays）；用例把 aliasDays 改为 0 发布（该次发布即去掉
// 全部别名，第 6.5 节第 5 条），调用立即触发入口 <app>.dsl.alias.expire（幂等，无可移除），再断言旧名被拒绝。
// 部署在各次运行（含 --repeat-each）间共用：开始时把 aliasDays 恢复为模板的 30（上一次运行留下 0），
// "竞争对手" 字段按标题找到当前名称，改名为带时间戳的新名称。
import {
  confirmDialog,
  DslEditorPage,
  MigrationPage,
  ObjectListPage,
  RecordDetailPage,
  selectRef,
} from '../../pages/index.ts'
import { fieldNameByTitle, renameField, setAliasDays } from '../../support/dsl-transforms.ts'
import { currentSource, editDraft, expect, perDoc, realTest as test, waitLatestMigration } from '../../support/real.ts'
import { editSourceInUi } from './dsl.ts'

const ALIAS_DAYS = 30

test('路径 6：字段改名 → 别名期内旧名可用 → 期满清理 @real', async ({ page, world, loginAs }) => {
  const admin = world.admin
  // 基线：别名期为模板的 30 天（上一次运行在末尾改成了 0）
  if (!new RegExp(`aliasDays: ${ALIAS_DAYS}\\b`).test(await currentSource(admin))) {
    await editDraft(admin, perDoc(setAliasDays(ALIAS_DAYS)))
    await admin.confirmAndCall('crm.dsl.publish', {})
    await waitLatestMigration(admin)
  }
  const stamp = Date.now().toString(36)
  const oldName = fieldNameByTitle(await currentSource(admin), '竞争对手')
  expect(oldName, '商机对象没有标题为 竞争对手 的字段').toBeTruthy()
  const from = oldName ?? ''
  const to = `rivals_${stamp}`

  await loginAs(process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin', world.adminPassword)
  const dsl = new DslEditorPage(page, 'crm')
  await dsl.goto()
  await editSourceInUi(dsl, admin, renameField(from, to))
  const plan = await dsl.publish()
  await dsl.confirmPublish(plan)
  await confirmDialog(page).approve()
  await new MigrationPage(page).expectCompleted()

  const cust = await admin.must('crm.customer.create', { name: `改名客户-${stamp}` })
  const opps = new ObjectListPage(page, 'crm', 'opportunity')
  await opps.goto()
  const form = await opps.create()
  await form.fill('商机名称', `改名后-${stamp}`)
  await form.fill('竞争对手', '友商甲')
  const created = page.waitForRequest((r) => r.url().endsWith('/api/call/crm.opportunity.create'))
  await selectRef(form, '客户', `改名客户-${stamp}`)
  await form.submit()
  expect((await created).postDataJSON()).toMatchObject({ [to]: '友商甲' })
  await expect(new RecordDetailPage(page).title()).toHaveText(`改名后-${stamp}`)

  // 别名期内：旧名写入与查询仍可用
  const old = await admin.call('crm.opportunity.create', {
    name: `旧名-${stamp}`,
    customer: cust.id,
    [from]: '友商乙',
  })
  expect(old.status, JSON.stringify(old.body)).toBe(200)
  const got = await admin.must('crm.opportunity.get', { id: old.body.id })
  expect(got[to]).toBe('友商乙')

  // 期满：aliasDays = 0
  await editDraft(admin, perDoc(setAliasDays(0)))
  await admin.confirmAndCall('crm.dsl.publish', {})
  await waitLatestMigration(admin)
  // 第 6.5 节第 5 条：aliasDays 改为 0 时该次发布即去掉全部别名，清理入口没有可移除的别名（幂等）
  const expired = await admin.must('crm.dsl.alias.expire', {})
  expect(expired.removed, JSON.stringify(expired)).toBe(0)

  // 迁移完成后各实例按 NOTIFY 异步加载新快照（注册表随之更新），轮询到旧名被拒绝为止
  let after = { status: 0, body: {} as Record<string, unknown> }
  await expect
    .poll(
      async () => {
        after = await admin.call('crm.opportunity.create', {
          name: `期满-${stamp}`,
          customer: cust.id,
          [from]: 'x',
        })
        return after.status
      },
      { message: '期满后旧名被拒绝', timeout: 30_000 },
    )
    .not.toBe(200)
  expect([400, 422], JSON.stringify(after.body)).toContain(after.status)
  expect(after.body.code).toBe('invalid_input')
  // 新名不受影响
  const ok = await admin.call('crm.opportunity.create', { name: `期满新名-${stamp}`, customer: cust.id, [to]: 'y' })
  expect(ok.status, JSON.stringify(ok.body)).toBe(200)
})
