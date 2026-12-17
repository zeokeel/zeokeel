// 自定义动作按钮（ADR-050）：manifest 下发的动作在详情页与列表选中行上显示；有参数时弹表单，需要确认时先确认，
// 结果按 output 列出，多条执行汇总成功与失败（ADR-041 显示原因）。桌面端与移动端。
// 级联选择（ADR-051）：引用字段按表单中上游字段筛选候选记录，上游变化后清掉不再匹配的值。
// 多语言显示名（ADR-052）：metadata.titles / x-zeokeel-titles 按界面语言显示，缺省回落 title。
import { ApiFailure, type MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const actions = {
  claim: {
    title: '领取',
    titles: { 'en-US': 'Claim' },
    object: 'customer',
    kind: 'mutation',
    risk: 'low',
    confirm: 'none',
    confirmText: '领取后由你负责跟进这些客户。确定领取？',
    bulk: true,
  },
  score: {
    title: '评分',
    object: 'customer',
    kind: 'query',
    risk: 'low',
    confirm: 'none',
    bulk: false,
    input: {
      type: 'object',
      required: ['reason'],
      properties: { reason: { type: 'string', title: '评分依据' } },
    },
    output: { type: 'object', properties: { score: { type: 'integer', title: '得分' } } },
  },
}

type Manifest = {
  objects: Record<string, { schema: { properties: Record<string, unknown> } } & Record<string, unknown>>
} & Record<string, unknown>

/** manifest 加上动作、多语言显示名与合同的级联字段；动作与查询的后端行为。 */
function install(backend: MockBackend, crm: CrmScenario) {
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as Manifest
    const customer = m.objects.customer as Manifest['objects'][string]
    customer.titles = { 'en-US': 'Customer' }
    customer.schema.properties.name = {
      ...(customer.schema.properties.name as object),
      'x-zeokeel-titles': { 'en-US': 'Customer Name' },
    }
    const contract = m.objects.contract as Manifest['objects'][string]
    contract.schema.properties = {
      name: contract.schema.properties.name,
      customer: { type: 'string', format: 'uuid', title: '客户', 'x-zeokeel-ref': { object: 'customer' } },
      opportunity: {
        type: 'string',
        format: 'uuid',
        title: '商机',
        'x-zeokeel-ref': { object: 'opportunity', match: { customer: 'customer' } },
      },
    }
    return { ...m, etag: '"m1a"', actions }
  })
  backend.on('crm.customer.claim', (a, ctx) => {
    const rec = crm.table('customer').get(String(a.id))
    if (!rec) throw new ApiFailure(404, 'not_found', '记录不存在')
    if (rec.level === 'B') throw new ApiFailure(403, 'forbidden', '只能领取公海客户')
    rec.owner_id = ctx.user.id
    return {}
  })
  backend.on('crm.customer.score', (a) => (a.reason ? { score: 88 } : {}))
  // 商机查询按 filter 中的 customer 等值条件与 id in 过滤（级联选择）
  const conds = (f: unknown): Array<{ field: string; op: string; value: unknown }> => {
    if (!f || typeof f !== 'object') return []
    const n = f as { field?: string; op?: string; value?: unknown; and?: unknown[] }
    if (n.and) return n.and.flatMap(conds)
    return n.field && n.op ? [{ field: n.field, op: n.op, value: n.value }] : []
  }
  backend.on('crm.opportunity.query', (a) => {
    const cs = conds(a.filter)
    const items = [...crm.table('opportunity').values()].filter((r) =>
      cs.every((c) =>
        c.op === 'eq'
          ? r[c.field] === c.value
          : c.op === 'in'
            ? (c.value as unknown[]).includes(r[c.field])
            : c.op === 'contains'
              ? String(r[c.field] ?? '').includes(String(c.value))
              : true,
      ),
    )
    return { items, hasMore: false, nextCursor: null }
  })
}

const customerId = (crm: CrmScenario, name: string) =>
  [...crm.table('customer').values()].find((r) => r.name === name)?.id as string

test('列表：选中多条后执行 "领取"，先确认，汇总成功与失败并列出原因 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.goto('/a/crm/objects/customer')
  await expect(page.locator('[data-zk="bulk-toolbar"]')).toHaveCount(0)
  await page.locator('.ant-table-tbody tr.ant-table-row').nth(0).locator('.ant-checkbox-input').check()
  await page.locator('.ant-table-tbody tr.ant-table-row').nth(1).locator('.ant-checkbox-input').check()
  const bar = page.locator('[data-zk="bulk-toolbar"]')
  await expect(bar).toContainText('已选 2 条')
  // 非 bulk 的 "评分" 在选中多条时不可用
  await expect(bar.locator('[data-action-name="score"]')).toBeDisabled()
  await bar.locator('[data-action-name="claim"]').click()
  await expect(page.locator('[data-action-confirm-text]')).toHaveText('领取后由你负责跟进这些客户。确定领取？')
  await page.locator('[data-action="action-confirm"]').click()
  await expect(page.locator('[data-action-bulk-summary]')).toHaveText('领取：成功 1 条，失败 1 条')
  const failure = page.locator(`[data-action-failure="${customerId(crm, '乙公司')}"]`)
  await expect(failure).toContainText('乙公司')
  await expect(failure).toContainText('只能领取公海客户')
  await page.locator('[data-action="action-report-close"]').click()
  expect(crm.table('customer').get(customerId(crm, '甲公司'))?.owner_id).toBe(backend.session?.id)
  expect(backend.callsOf('crm.customer.claim')).toHaveLength(2)
  // 执行后清空选择
  await expect(page.locator('[data-zk="bulk-toolbar"]')).toHaveCount(0)
})

test('详情页：有参数的动作先弹表单（必填校验），结果按 output 的字段显示名列出 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  install(backend, crm)
  await loginAs('admin')
  await page.goto(`/a/crm/objects/customer/${customerId(crm, '甲公司')}`)
  const header = page.locator('[data-zk="page-header"]')
  await expect(header.locator('[data-action-name="claim"]')).toHaveText('领取')
  await header.locator('[data-action-name="score"]').click()
  const dialog = page.getByRole('dialog', { name: '评分' })
  await dialog.locator('[data-action="action-submit"]').click()
  await expect(dialog.getByRole('alert')).toBeVisible()
  expect(backend.callsOf('crm.customer.score')).toHaveLength(0)
  await dialog.getByLabel('评分依据').fill('近一年成交额')
  await dialog.locator('[data-action="action-submit"]').click()
  await expect(page.locator('[data-action-output]')).toContainText('得分')
  await expect(page.locator('[data-action-output]')).toContainText('88')
  expect(backend.callsOf('crm.customer.score')[0]?.args).toMatchObject({
    id: customerId(crm, '甲公司'),
    reason: '近一年成交额',
  })
})

test('级联选择：商机只列所选客户的；换客户后清掉不匹配的商机并提示 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.goto('/a/crm/objects/contract/new')
  const field = (name: string) => page.locator(`[data-field="${name}"]`)
  await field('customer').locator('.ant-select').click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option', { hasText: '甲公司' }).click()
  await field('opportunity').locator('.ant-select').click()
  const options = page.locator('.ant-select-dropdown:visible .ant-select-item-option')
  await expect(options).toHaveText(['甲公司扩容'])
  await options.first().click()
  await expect(field('opportunity')).toContainText('甲公司扩容')

  await field('customer').locator('.ant-select').click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option', { hasText: '乙公司' }).click()
  await expect(field('opportunity')).not.toContainText('甲公司扩容')
  await expect(field('opportunity').locator('[data-cascade-cleared]')).toBeVisible()
  const last = backend.callsOf('crm.opportunity.query').at(-1)
  expect(JSON.stringify(last?.args.filter)).toContain(customerId(crm, '乙公司'))
})

test('移动端详情页：动作在操作面板中，确认后执行 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(`/m/a/crm/objects/customer/${customerId(crm, '甲公司')}`)
  await page.locator('[data-action="transitions"]').click()
  await page.getByRole('option', { name: '领取' }).click()
  await expect(page.locator('[data-action-confirm-text]')).toHaveText('领取后由你负责跟进这些客户。确定领取？')
  await page.locator('.adm-dialog-footer').getByText('领取').click()
  await expect(page.getByText('已完成：领取')).toBeVisible()
  expect(backend.callsOf('crm.customer.claim')).toHaveLength(1)
})

test.describe('英文界面', () => {
  test.use({ locale: 'en-US' })
  test('对象、字段、动作按 titles 显示英文，没有 titles 的回落中文 title @mock', async ({
    page,
    backend,
    crm,
    loginAs,
  }) => {
    install(backend, crm)
    await loginAs('admin')
    await page.goto('/a/crm/objects/customer')
    await expect(page.locator('[data-zk="page-header"] h1')).toHaveText('Customer')
    await expect(page.getByRole('columnheader', { name: 'Customer Name' })).toBeVisible()
    await expect(page.getByRole('columnheader', { name: '等级' })).toBeVisible()
    await page.locator('.ant-table-tbody tr.ant-table-row').first().locator('.ant-checkbox-input').check()
    await expect(page.locator('[data-zk="bulk-toolbar"] [data-action-name="claim"]')).toHaveText('Claim')
    await expect(page.locator('[data-zk="bulk-toolbar"] [data-action-name="score"]')).toHaveText('评分')
  })
})
