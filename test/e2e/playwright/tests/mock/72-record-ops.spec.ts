// 记录的单条操作（ADR-115～118，第 12.3.2、12.3.6、12.6 节）：
// 桌面：详情页 "更多" 中更换负责人与删除（危险确认、"撤销"）、列表选中行 "更换负责人"（逐条调用，失败列出原因）、
// 列表页 "最近删除"（本人删除的记录，可恢复）；没有能力时不显示入口。
// 移动端：详情页更换负责人、删除、附件区块、评论（@ 提及）、应用内检索、单据转换（明细数量，完成后打开新单据）、打印。
import type { Page } from '@playwright/test'
import { type Args, ApiFailure, type MockBackend, notFound, newId } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

type Rec = Record<string, unknown> & { id: string; row_version: number; owner_id: string }
type Manifest = { etag: string; objects: Record<string, unknown>; objectIds: Record<string, string> } & Record<
  string,
  unknown
>

const MOBILE = { width: 390, height: 844 }

/** 客户的 assign / delete / restore（软删除，最近删除按 includeDeleted + deleted_by = $me 查询）只给管理员。 */
function install(backend: MockBackend, crm: CrmScenario, opts: { failAssign?: string } = {}) {
  const customers = crm.records.customer as Map<string, Rec>
  const admin = (u: { role: string }) => u.role === 'admin'
  const users = Object.values(crm.users)
  backend.on('platform.user.list', (a: Args) => ({
    items: users
      .filter((u) => !a.query || u.displayName.includes(String(a.query)))
      .map((u) => ({ id: u.id, username: u.username, displayName: u.displayName, status: 'active' })),
  }))
  // 人员选择器按 platform.org.search 搜人（ADR-111）
  backend.on('platform.org.search', (a: Args) => ({
    users: users
      .filter((u) => u.displayName.includes(String(a.query ?? '')))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  backend.on('platform.user.lookup', (a: Args) => ({
    items: users.filter((u) => (a.ids as string[]).includes(u.id)).map((u) => ({ id: u.id, displayName: u.displayName })),
  }))
  backend.on('crm.customer.query', (a, ctx) => {
    const f = JSON.stringify(a.filter ?? null)
    const items = [...customers.values()].filter((r) =>
      a.includeDeleted
        ? r.deleted_at && f.includes('"deleted_by"') && r.deleted_by === ctx.user.id
        : !r.deleted_at && crm.canSee(ctx.user, r),
    )
    return { items, hasMore: false, nextCursor: null }
  })
  backend.on('crm.customer.get', (a) => {
    const r = customers.get(String(a.id))
    if (!r || r.deleted_at) throw notFound()
    return r
  })
  backend.on('crm.customer.assign', {
    allowed: admin,
    title: '更换客户负责人',
    risk: 'low',
    handler: (a) => {
      const r = customers.get(String(a.id))
      if (!r || r.deleted_at) throw notFound()
      if (opts.failAssign && r.name === opts.failAssign) throw new ApiFailure(409, 'conflict', '记录已被他人修改')
      if (a.row_version !== r.row_version) throw new ApiFailure(409, 'conflict', '记录已被他人修改')
      Object.assign(r, { owner_id: a.owner_id, row_version: r.row_version + 1 })
      return { id: r.id, row_version: r.row_version }
    },
  })
  backend.on('crm.customer.delete', {
    allowed: admin,
    title: '删除客户',
    risk: 'medium',
    handler: (a, ctx) => {
      const r = customers.get(String(a.id))
      if (!r || r.deleted_at) throw notFound()
      Object.assign(r, { deleted_at: new Date().toISOString(), deleted_by: ctx.user.id, row_version: r.row_version + 1 })
      return { id: r.id, row_version: r.row_version }
    },
  })
  backend.on('crm.customer.restore', {
    allowed: admin,
    title: '恢复客户',
    risk: 'medium',
    handler: (a) => {
      const r = customers.get(String(a.id))
      if (!r?.deleted_at) throw notFound()
      r.deleted_at = undefined
      r.deleted_by = undefined
      r.row_version += 1
      return { id: r.id, row_version: r.row_version }
    },
  })
  const find = (name: string) => [...customers.values()].find((r) => r.name === name) as Rec
  return { find }
}

async function pickUser(page: Page, name: string) {
  const input = page.getByRole('combobox', { name: '新负责人', exact: true })
  await input.click()
  await input.fill(name.slice(0, 1))
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: name }).click()
}

// ---------- 桌面 ----------

test('详情页更换负责人：更多 → 更换负责人 → 选人后提交 assign（带行版本） @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const { find } = install(backend, crm)
  const jia = find('甲公司')
  await loginAs('admin')
  await page.goto(`/a/crm/objects/customer/${jia.id}`)
  await page.locator('[data-action="record-more"]').click()
  await page.locator('[data-action="assign"]').click()
  const dlg = page.getByRole('dialog', { name: '更换负责人' })
  await expect(dlg.getByText('新负责人将能查看并跟进这条记录')).toBeVisible()
  await pickUser(page, '李销售')
  await dlg.locator('[data-action="assign-submit"]').click()
  await expect(page.getByText('负责人已更换')).toBeVisible()
  await expect(dlg).toBeHidden()
  expect(backend.callsOf('crm.customer.assign').at(-1)?.args).toMatchObject({
    id: jia.id,
    row_version: 1,
    owner_id: crm.users.sales2.id,
  })
})

test('列表选中行更换负责人：逐条调用，失败的列出记录与原因 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm, { failAssign: '乙公司' })
  await loginAs('admin')
  await page.goto('/a/crm/objects/customer')
  const rows = page.locator('.ant-table-tbody tr.ant-table-row')
  await expect(rows).toHaveCount(2)
  await rows.nth(0).locator('.ant-checkbox-input').check()
  await rows.nth(1).locator('.ant-checkbox-input').check()
  const bar = page.locator('[data-zk="bulk-toolbar"]')
  await expect(bar).toContainText('已选 2 条')
  await bar.locator('[data-bulk-action="assign"]').click()
  const dlg = page.getByRole('dialog', { name: '更换负责人' })
  await expect(dlg.getByText('将为选中的 2 条记录更换负责人')).toBeVisible()
  await pickUser(page, '王经理')
  await dlg.locator('[data-action="assign-submit"]').click()
  const report = page.getByRole('dialog', { name: '以下记录未能更换负责人' })
  await expect(report.locator('[data-assign-summary]')).toHaveText('成功 1 条，失败 1 条')
  await expect(report.locator('[data-assign-failure]')).toContainText('乙公司')
  await expect(report.locator('[data-assign-failure]')).toContainText('记录已被他人修改')
  expect(backend.callsOf('crm.customer.assign')).toHaveLength(2)
})

test('详情页删除：危险确认写明可在最近删除中恢复，删除后回到列表，提示中 "撤销" 恢复并回到记录 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const { find } = install(backend, crm)
  const jia = find('甲公司')
  await loginAs('admin')
  await page.goto(`/a/crm/objects/customer/${jia.id}`)
  await page.locator('[data-action="record-more"]').click()
  await page.locator('[data-action="delete"]').click()
  const confirm = page.getByRole('dialog', { name: '删除「甲公司」？' })
  await expect(confirm.getByText('删除后可以在列表页的 “最近删除” 中恢复')).toBeVisible()
  await confirm.getByRole('button', { name: '删除' }).click()
  await expect(page).toHaveURL(/\/a\/crm\/objects\/customer$/)
  const toast = page.locator(`[data-record-deleted="${jia.id}"]`)
  await expect(toast).toContainText('已删除「甲公司」')
  await expect(page.locator('a[data-row-link]', { hasText: '甲公司' })).toHaveCount(0)
  expect(backend.callsOf('crm.customer.delete').at(-1)?.args).toMatchObject({ id: jia.id, row_version: 1 })
  await toast.locator('[data-action="undo-delete"]').click()
  await expect(page).toHaveURL(new RegExp(`/objects/customer/${jia.id}$`))
  await expect(page.locator('[data-zk="page-header"] h1')).toContainText('甲公司')
  expect(backend.callsOf('crm.customer.restore').at(-1)?.args).toMatchObject({ id: jia.id })
})

test('最近删除：列出本人删除的记录，恢复后回到列表 @mock', async ({ page, backend, crm, loginAs }) => {
  const { find } = install(backend, crm)
  const yi = find('乙公司')
  Object.assign(yi, { deleted_at: new Date().toISOString(), deleted_by: crm.users.admin.id })
  await loginAs('admin')
  await page.goto('/a/crm/objects/customer')
  await expect(page.locator('a[data-row-link]', { hasText: '乙公司' })).toHaveCount(0)
  await page.locator('[data-zk="page-header"] [data-action="list-more"]').click()
  await page.locator('[data-action="recently-deleted"]').click()
  const drawer = page.locator('.ant-drawer').filter({ hasText: '最近删除的客户' })
  const item = drawer.locator(`[data-deleted-record="${yi.id}"]`)
  await expect(item).toContainText('乙公司')
  await expect(item).toContainText('删除于')
  const q = backend.callsOf('crm.customer.query').find((c) => c.args.includeDeleted)?.args
  expect(q).toMatchObject({
    includeDeleted: true,
    filter: { and: [{ field: 'deleted_at', op: 'is_null', value: false }, { field: 'deleted_by', value: '$me' }] },
    sort: [{ field: 'deleted_at', dir: 'desc' }],
  })
  await item.locator('[data-action="restore"]').click()
  await expect(page.getByText('已恢复「乙公司」')).toBeVisible()
  await expect(drawer.getByText('没有你删除的客户')).toBeVisible()
  await drawer.getByRole('button', { name: /Close|关闭/ }).click()
  await expect(page.locator('a[data-row-link]', { hasText: '乙公司' })).toBeVisible()
})

test('没有更换负责人、删除、恢复能力时不显示 "更多" 与 "最近删除" @mock', async ({ page, backend, crm, loginAs }) => {
  const { find } = install(backend, crm)
  await loginAs('sales1')
  await page.goto(`/a/crm/objects/customer/${find('甲公司').id}`)
  await expect(page.locator('[data-zk="page-header"] h1')).toContainText('甲公司')
  await expect(page.locator('[data-action="record-more"]')).toHaveCount(0)
  await page.goto('/a/crm/objects/customer')
  await expect(page.locator('a[data-row-link]', { hasText: '甲公司' })).toBeVisible()
  await expect(page.locator('[data-action="list-more"]')).toHaveCount(0)
})

// ---------- 移动端 ----------

async function openSheet(page: Page, text: string) {
  await page.locator('[data-action="transitions"]').click()
  await page.locator('.adm-action-sheet-button-item').filter({ hasText: text }).click()
}

test('移动端详情：更换负责人（底部弹层选人）与删除（确认后回到列表） @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const { find } = install(backend, crm)
  const jia = find('甲公司')
  await loginAs('admin')
  await page.setViewportSize(MOBILE)
  await page.goto(`/m/a/crm/objects/customer/${jia.id}`)
  await openSheet(page, '更换负责人')
  await expect(page.getByText('新负责人将能查看并跟进这条记录')).toBeVisible()
  await page.locator('.m-trigger').first().click()
  await page.locator('.adm-check-list-item').filter({ hasText: '李销售' }).click()
  await page.locator('[data-action="assign-submit"]').click()
  await expect(page.getByText('负责人已更换')).toBeVisible()
  expect(backend.callsOf('crm.customer.assign').at(-1)?.args).toMatchObject({
    id: jia.id,
    owner_id: crm.users.sales2.id,
  })

  await openSheet(page, '删除')
  await expect(page.getByText('删除「甲公司」？')).toBeVisible()
  await page.locator('[data-action="delete-confirm"]').click()
  await expect(page).toHaveURL(/\/m\/a\/crm\/objects\/customer$/)
  await expect(page.getByText('已删除「甲公司」')).toBeVisible()
  expect(backend.callsOf('crm.customer.delete')).toHaveLength(1)
})

test('移动端详情：附件区块列出文件；评论可 @ 同事并发表 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  const opp = [...(crm.records.opportunity as Map<string, Rec>).values()].find((r) => r.name === '甲公司扩容') as Rec
  const fileId = newId()
  crm.files.set(fileId, {
    id: fileId,
    name: '扩容合同.pdf',
    size: 2048,
    mime: 'application/pdf',
    uploadedBy: crm.users.admin.id,
    object: 'opportunity',
    field: 'contract_file',
    links: [{ object: 'opportunity', id: opp.id }],
  })
  opp.contract_file = fileId
  const comments: Array<Record<string, unknown>> = [
    { id: newId(), author_id: crm.users.sales1.id, body: '客户下周签约', created_at: new Date().toISOString() },
  ]
  backend.on('crm.comment.list', () => ({ items: comments, hasMore: false }))
  backend.on('crm.comment.create', (a, ctx) => {
    const c = { id: newId(), author_id: ctx.user.id, body: a.body, mentions: a.mentions, created_at: new Date().toISOString() }
    comments.push(c)
    return c
  })
  backend.on('crm.comment.delete', (a) => ({ id: a.id, deleted: true }))
  backend.on('platform.org.search', (a: Args) => ({
    users: Object.values(crm.users)
      .filter((u) => u.displayName.includes(String(a.query)))
      .map((u) => ({ id: u.id, displayName: u.displayName, departments: [] })),
    departments: [],
  }))
  await loginAs('admin')
  await page.setViewportSize(MOBILE)
  await page.goto(`/m/a/crm/objects/opportunity/${opp.id}`)
  const files = page.locator('[data-section="files"]')
  await expect(files.locator(`[data-file="${fileId}"]`)).toContainText('扩容合同.pdf')
  await expect(files).toContainText('2.0 KB')

  const section = page.locator('[data-section="comments"]')
  await expect(section).toContainText('客户下周签约')
  await section.locator('textarea:not([aria-hidden])').fill('请跟进')
  await section.locator('[data-action="comment-mention"]').click()
  await page.locator('.adm-popup-body .adm-search-bar input').fill('王')
  await page.locator(`[data-mention-user="${crm.users.manager.id}"]`).click()
  await expect(section.locator('textarea:not([aria-hidden])')).toHaveValue('请跟进 @王经理 ')
  await section.locator('[data-action="comment-send"]').click()
  await expect(section).toContainText('请跟进 @王经理')
  expect(backend.callsOf('crm.comment.create').at(-1)?.args).toMatchObject({
    object: 'opportunity',
    record_id: opp.id,
    body: '请跟进 @王经理',
    mentions: [crm.users.manager.id],
  })
})

test('移动端应用内检索：首页检索框 → 结果（对象、标题、命中摘要）→ 打开记录 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const { find } = install(backend, crm)
  const jia = find('甲公司')
  backend.on('crm.search', (a) => ({
    results: String(a.query).includes('甲')
      ? [{ object: 'customer', id: jia.id, title: '甲公司', snippet: '【甲】公司 A 级客户', score: 1 }]
      : [],
  }))
  await loginAs('admin')
  await page.setViewportSize(MOBILE)
  await page.goto('/m/a/crm')
  const box = page.locator('[data-site-search] input')
  await box.fill('甲')
  await box.press('Enter')
  await expect(page).toHaveURL(/\/m\/a\/crm\/search\?q=/)
  const hit = page.locator(`[data-search-result="${jia.id}"]`)
  await expect(hit).toContainText('客户')
  await expect(hit).toContainText('甲公司')
  await expect(hit.locator('mark')).toHaveText('甲')
  await hit.click()
  await expect(page).toHaveURL(new RegExp(`/m/a/crm/objects/customer/${jia.id}$`))
  expect(backend.callsOf('crm.search').at(-1)?.args).toMatchObject({ query: '甲' })
})

test('移动端打印：有打印样式时 "更多操作" 中可打印，预览为沙箱 iframe @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const { find } = install(backend, crm)
  const jia = find('甲公司')
  const manifest = backend.caps.get('crm.ui.manifest')
  if (!manifest) throw new Error('缺少 crm.ui.manifest')
  backend.on('crm.ui.manifest', (a, ctx) => ({
    ...(manifest.handler(a, ctx) as Record<string, unknown>),
    printTemplates: { cust_card: { title: '客户卡片', object: 'customer', mode: 'record', paper: 'A4' } },
  }))
  backend.on('crm.customer.print', (a) => ({
    html: `<!DOCTYPE html><html><body><div class="zk-doc"><h1>客户：${String(find('甲公司').name)}</h1></div></body></html>`,
    count: (a.ids as string[]).length,
    skipped: 0,
  }))
  await loginAs('admin')
  await page.setViewportSize(MOBILE)
  await page.goto(`/m/a/crm/objects/customer/${jia.id}`)
  await openSheet(page, '打印')
  const frame = page.locator('iframe[data-print-preview]')
  await expect(frame).toHaveAttribute('sandbox', 'allow-same-origin allow-modals')
  await expect(page.frameLocator('iframe[data-print-preview]').getByText('客户：甲公司')).toBeVisible()
  expect(backend.callsOf('crm.customer.print').at(-1)?.args).toMatchObject({
    template: 'cust_card',
    ids: [jia.id],
    format: 'html',
  })
})

// 单据转换：采购申请（明细数量）→ 采购订单（同 40-subtable-conversion 的桌面用例）。
const objects = {
  purchase_request: {
    id: 'obj_pr',
    title: '采购申请',
    titleField: 'title',
    history: false,
    schema: { type: 'object', properties: { title: { type: 'string', title: '申请事由' } } },
    relations: { lines: { object: 'request_line', field: 'request', title: '申请明细' } },
    compositions: [{ name: 'lines', object: 'request_line', fk: 'request', title: '申请明细', editable: true }],
  },
  request_line: {
    id: 'obj_rl',
    title: '申请明细',
    titleField: 'item',
    history: false,
    schema: {
      type: 'object',
      properties: {
        request: { type: 'string', format: 'uuid', title: '采购申请', 'x-zeokeel-ref': { object: 'purchase_request' } },
        item: { type: 'string', title: '物品' },
        quantity: { type: 'number', title: '数量' },
        ordered_qty: { type: 'number', title: '已下单数量', readOnly: true },
      },
    },
  },
  purchase_order: {
    id: 'obj_po',
    title: '采购订单',
    titleField: 'title',
    history: false,
    schema: { type: 'object', properties: { title: { type: 'string', title: '订单名称' } } },
  },
}

test('移动端单据转换：弹层列出可转明细与本次数量，超过可转数量时不能提交，完成后打开新单据 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const req: Rec = { id: newId(), row_version: 1, owner_id: crm.users.admin.id, title: '季度办公用品' }
  const paper = { id: newId(), row_version: 1, request: req.id, item: 'A4 打印纸', quantity: 10, ordered_qty: 4 }
  const pen = { id: newId(), row_version: 1, request: req.id, item: '签字笔', quantity: 5, ordered_qty: 5 }
  const orders = new Map<string, Rec>()
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as Manifest
    m.objects = { ...m.objects, ...structuredClone(objects) }
    for (const [name, o] of Object.entries(objects)) m.objectIds[o.id] = name
    m.actions = {
      to_order: {
        title: '生成采购订单',
        object: 'purchase_request',
        kind: 'conversion',
        risk: 'low',
        confirm: 'none',
        bulk: false,
        to: 'purchase_order',
        lines: { from: 'lines', to: 'lines', quantity: 'quantity', converted: 'ordered_qty' },
      },
    }
    return { ...m, etag: `${m.etag}-ro` }
  })
  backend.on('crm.purchase_request.get', () => ({ ...req, lines: [paper, pen] }))
  backend.on('crm.purchase_order.get', (a) => orders.get(String(a.id)))
  backend.on('crm.purchase_request.to_order', () => {
    const o: Rec = { id: newId(), row_version: 1, owner_id: crm.users.admin.id, title: '季度办公用品订单' }
    orders.set(o.id, o)
    return { object: 'purchase_order', id: o.id, row_version: 1 }
  })
  await loginAs('admin')
  await page.setViewportSize(MOBILE)
  await page.goto(`/m/a/crm/objects/purchase_request/${req.id}`)
  await openSheet(page, '生成采购订单')
  const popup = page.locator('[data-conversion="to_order"]')
  await expect(popup).toContainText('A4 打印纸')
  await expect(popup.locator('[data-convert-qty]')).toHaveCount(1)
  const qty = popup.locator(`[data-convert-qty="${paper.id}"] input`)
  await expect(qty).toHaveValue('6')
  await qty.fill('9')
  await expect(popup).toContainText('不能超过可转数量 6')
  await expect(popup.locator('[data-action="convert-submit"]')).toBeDisabled()
  await qty.fill('3')
  await popup.locator('[data-action="convert-submit"]').click()
  await expect(page.getByText('已生成采购订单')).toBeVisible()
  await expect(page).toHaveURL(/\/m\/a\/crm\/objects\/purchase_order\/[^/]+$/)
  expect(backend.callsOf('crm.purchase_request.to_order').at(-1)?.args).toMatchObject({
    id: req.id,
    lines: [{ source: paper.id, qty: 3 }],
  })
})
