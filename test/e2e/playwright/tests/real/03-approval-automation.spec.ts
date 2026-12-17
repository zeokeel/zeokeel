// 第 17.3 节第 3 条（真实后端）：商机赢单触发审批 → 审批人同意 → 状态变更 → 自动化流程创建合同。
// 内置 CRM 模板没有合同对象与"赢单建合同"的流程：先经 DSL 发布追加（第 11 章 Workflow，事件 record.transitioned）。
import { ApprovalCenterPage, RecordDetailPage, Shell } from '../../pages/index.ts'
import {
  editDraft,
  eventually,
  expect,
  PASSWORDS,
  type Session,
  realTest as test,
  waitLatestMigration,
} from '../../support/real.ts'

const CONTRACT = `apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: contract
  title: 合同
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 合同名称}
      opportunity: {type: string, format: uuid, title: 商机, x-zeokeel-ref: {object: opportunity}}
      amount: {type: string, title: 合同金额, x-zeokeel-type: money, x-zeokeel-precision: 18, x-zeokeel-scale: 2}
`

const WORKFLOW = `apiVersion: paas.example.com/v1
kind: Workflow
metadata:
  name: create_contract_on_win
  title: 赢单生成合同
spec:
  document: {dsl: '1.1.0', namespace: crm, name: create-contract-on-win, version: '1.0.0'}
  evaluate: {language: cel}
  schedule:
    on:
      one:
        with:
          type: com.example.paas.record.transitioned
          subject: crm/opportunity
          data: {transition: win}
  do:
    - createContract:
        call: zeokeel:1.0.0@default
        with:
          capability: crm.contract.create
          args:
            name: \${ event.data.record.name + "合同" }
            opportunity: \${ event.data.record.id }
            amount: \${ string(event.data.record.total) }
`

async function ensureContractAutomation(admin: Session): Promise<void> {
  if ((await admin.call('crm.contract.query', {})).status === 200) return
  await editDraft(admin, (src) => `${src.trimEnd()}\n---\n${CONTRACT}---\n${WORKFLOW}`)
  await admin.confirmAndCall('crm.dsl.publish', {})
  await waitLatestMigration(admin)
  await eventually('合同能力已注册', 60_000, async () => (await admin.call('crm.contract.query', {})).status === 200)
}

test('路径 3：赢单触发审批 → 经理同意 → 赢单 → 自动创建合同 @real', async ({ page, world, loginAs }) => {
  await ensureContractAutomation(world.admin)
  const stamp = Date.now().toString(36)

  // 销售准备一条报价阶段、成交金额 ≥ 50 万的商机（明细合计由汇总字段计算）
  const sales = await loginAs('sales1', PASSWORDS.sales1)
  const cust = await sales.must('crm.customer.create', { name: `审批客户-${stamp}` })
  let opp = await sales.must('crm.opportunity.create', { name: `大单-${stamp}`, customer: cust.id })
  await sales.must('crm.opportunity_line.create', {
    opportunity: opp.id,
    product: '平台授权',
    quantity: 1,
    unit_price: '800000.00',
  })
  opp = await sales.must('crm.opportunity.qualify', { id: opp.id, row_version: opp.row_version })
  opp = await sales.must('crm.opportunity.quote', { id: opp.id, row_version: opp.row_version })

  const detail = new RecordDetailPage(page)
  await detail.goto('crm', 'opportunity', String(opp.id))
  await detail.runTransition('win', async (form) => {
    await form.upload('合同扫描件', {
      name: '合同.pdf',
      mimeType: 'application/pdf',
      buffer: Buffer.from('%PDF-1.4\n%e2e\n'),
    })
    await form.fill('赢单日期', '2026-12-11')
    await form.field('赢单日期').press('Enter')
  })
  await expect(page.getByText('已提交审批')).toBeVisible()

  // 直属上级在审批中心同意
  await new Shell(page).switchUser('manager1', PASSWORDS.manager1)
  const center = new ApprovalCenterPage(page, 'crm')
  await center.goto()
  // 待办列表项只有审批标题（第 10.4.2 节）；详情中的记录摘要确认是这条商机
  await center.approve('大额商机审批', '同意', `大单-${stamp}`)

  // 状态变更为赢单；自动化创建合同
  await eventually('商机赢单', 60_000, async () => {
    const r = await world.admin.must('crm.opportunity.get', { id: opp.id })
    return r.stage === 'won'
  })
  await detail.goto('crm', 'opportunity', String(opp.id))
  await expect(page.getByText('赢单', { exact: true }).first()).toBeVisible()
  // CRM 模板的流程 create_contract_on_win 以 "<商机名> 合同" 创建合同并交给商机负责人
  let contract: Record<string, unknown> | undefined
  await eventually('自动化创建合同', 30_000, async () => {
    const r = await world.admin.must('crm.contract.query', {
      filter: { field: 'opportunity', op: 'eq', value: opp.id },
    })
    contract = (r.items as Array<Record<string, unknown>>)[0]
    return contract !== undefined
  })
  expect(String(contract?.name)).toBe(`大单-${stamp} 合同`)
  expect(contract?.owner_id).toBe(world.users.sales1)
})
