// 主从单据（ADR-060）的界面：明细子表（增删行、行内编辑、合计实时显示、行级错误定位）、带值预填（ADR-064）、
// 单据转换（ADR-066）与移动端卡片式明细（第 12.3.3、12.3.4、12.6 节）。
// 采购申请 purchase_request 带明细 lines（request_line：物品、数量、单价、金额=数量×单价），
// 物品选择后单价按物品价格预填（可改）；"生成采购订单"把未下单的数量转换为采购订单。
import { type Args, invalid, type MockBackend, newId } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

type Rec = Record<string, unknown> & { id: string; row_version: number }
type Manifest = { etag: string; objects: Record<string, unknown>; objectIds: Record<string, string> } & Record<
  string,
  unknown
>

const money = (title: string, extra: Record<string, unknown> = {}) => ({
  type: 'string',
  title,
  'x-zeokeel-type': 'money',
  'x-zeokeel-precision': 18,
  'x-zeokeel-scale': 2,
  ...extra,
})

const objects = {
  product: {
    id: 'obj_product',
    title: '物品',
    titleField: 'name',
    history: false,
    schema: {
      type: 'object',
      required: ['name'],
      properties: { name: { type: 'string', title: '物品名称' }, price: money('参考价') },
    },
  },
  purchase_request: {
    id: 'obj_pr',
    title: '采购申请',
    titleField: 'title',
    history: false,
    schema: {
      type: 'object',
      required: ['title'],
      properties: {
        title: { type: 'string', title: '申请事由' },
        total: money('申请总额', {
          readOnly: true,
          'x-zeokeel-rollup': { relation: 'lines', aggregate: 'sum', field: 'amount' },
        }),
      },
    },
    relations: { lines: { object: 'request_line', field: 'request', title: '申请明细' } },
    compositions: [
      {
        name: 'lines',
        object: 'request_line',
        fk: 'request',
        title: '申请明细',
        minItems: 1,
        maxItems: 50,
        editable: true,
      },
    ],
  },
  request_line: {
    id: 'obj_rl',
    title: '申请明细',
    titleField: 'product',
    history: false,
    schema: {
      type: 'object',
      required: ['request', 'product', 'quantity'],
      properties: {
        request: { type: 'string', format: 'uuid', title: '采购申请', 'x-zeokeel-ref': { object: 'purchase_request' } },
        product: { type: 'string', format: 'uuid', title: '物品', 'x-zeokeel-ref': { object: 'product' } },
        quantity: { type: 'number', title: '数量' },
        unit_price: money('单价', { 'x-zeokeel-lookup': { ref: 'product', field: 'price', editable: true } }),
        amount: money('金额', { readOnly: true, 'x-zeokeel-formula': 'self.quantity * self.unit_price' }),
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

const toOrder = {
  title: '生成采购订单',
  object: 'purchase_request',
  kind: 'conversion',
  risk: 'low',
  confirm: 'none',
  bulk: false,
  to: 'purchase_order',
  lines: { from: 'lines', to: 'lines', quantity: 'quantity', converted: 'ordered_qty' },
}

class Store {
  readonly products = new Map<string, Rec>()
  readonly requests = new Map<string, Rec>()
  readonly lines = new Map<string, Rec>()
  readonly orders = new Map<string, Rec>()

  product(name: string, price: string): Rec {
    const r = { id: newId(), row_version: 1, name, price }
    this.products.set(r.id, r)
    return r
  }
  productId(name: string): string {
    return [...this.products.values()].find((p) => p.name === name)?.id ?? ''
  }
  linesOf(id: string): Rec[] {
    return [...this.lines.values()].filter((l) => l.request === id)
  }
  withLines(r: Rec): Rec {
    const lines = this.linesOf(r.id)
    const total = lines.reduce((a, l) => a + Number(l.amount ?? 0), 0).toFixed(2)
    return { ...r, total, lines }
  }
  addLine(request: string, v: Args): Rec {
    const q = Number(v.quantity ?? 0)
    const p = Number(v.unit_price ?? this.products.get(String(v.product))?.price ?? 0)
    const l: Rec = {
      ordered_qty: 0,
      ...v,
      id: newId(),
      row_version: 1,
      request,
      unit_price: p.toFixed(2),
      amount: (q * p).toFixed(2),
    }
    this.lines.set(l.id, l)
    return l
  }
}

const filterIds = (a: Args): string[] | undefined => {
  const f = a.filter as { field?: string; op?: string; value?: unknown } | undefined
  return f?.field === 'id' && f.op === 'in' && Array.isArray(f.value) ? (f.value as string[]) : undefined
}

function install(backend: MockBackend, crm: CrmScenario): Store {
  const s = new Store()
  s.product('A4 打印纸', '25.00')
  s.product('签字笔', '3.50')
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as Manifest
    m.objects = { ...m.objects, ...structuredClone(objects) }
    for (const [name, o] of Object.entries(objects)) m.objectIds[o.id] = name
    m.actions = { ...(m.actions as object), to_order: toOrder }
    return { ...m, etag: `${m.etag}-m2` }
  })
  const list = (rows: Iterable<Rec>, a: Args) => {
    const ids = filterIds(a)
    const items = [...rows].filter((r) => !ids || ids.includes(r.id))
    return { items, hasMore: false, nextCursor: null }
  }
  backend.on('crm.product.query', (a) => list(s.products.values(), a))
  backend.on('crm.product.get', (a) => s.products.get(String(a.id)))
  backend.on('crm.purchase_order.query', (a) => list(s.orders.values(), a))
  backend.on('crm.purchase_order.get', (a) => s.orders.get(String(a.id)))
  backend.on('crm.purchase_request.query', (a) =>
    list(
      [...s.requests.values()].map((r) => s.withLines(r)),
      a,
    ),
  )
  backend.on('crm.purchase_request.get', (a) => {
    const r = s.requests.get(String(a.id))
    return r ? s.withLines(r) : undefined
  })
  backend.on('crm.purchase_request.create', {
    title: '新建采购申请',
    risk: 'low',
    handler: (a) => {
      const lines = Array.isArray(a.lines) ? (a.lines as Args[]) : []
      // 与服务端一致：明细错误路径为请求数组下标 lines[i].field
      const bad = lines.findIndex((l) => Number(l.quantity) > 100)
      if (bad >= 0) {
        throw invalid(`申请明细第 ${bad + 1} 行：单次申请数量不能超过 100`, [
          { field: `lines[${bad}].quantity`, reason: 'FieldValueInvalid', message: '单次申请数量不能超过 100' },
        ])
      }
      const r: Rec = { id: newId(), row_version: 1, title: a.title }
      s.requests.set(r.id, r)
      for (const l of lines) s.addLine(r.id, l)
      return s.withLines(r)
    },
  })
  backend.on('crm.purchase_request.to_order', (a) => {
    const req = s.requests.get(String(a.id))
    const o: Rec = { id: newId(), row_version: 1, title: `${String(req?.title)}订单` }
    s.orders.set(o.id, o)
    for (const x of (a.lines as Array<{ source: string; qty: number }> | undefined) ?? []) {
      const l = s.lines.get(x.source)
      if (l) l.ordered_qty = Number(l.ordered_qty ?? 0) + x.qty
    }
    return { object: 'purchase_order', id: o.id, row_version: 1 }
  })
  return s
}

test('新建采购申请：增删明细行、物品带出单价、合计实时显示；保存后详情按表格显示明细 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const s = install(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/a/crm/objects/purchase_request/new')
  await page.locator('[data-field="title"] input').fill('办公用品')
  const lines = page.locator('[data-field="lines"]')
  await expect(lines.locator('[data-lines-empty]')).toBeVisible()

  const cell = (row: number, field: string) => lines.locator(`[data-field="lines.${row}.${field}"]`)
  const pick = async (row: number, name: string) => {
    const field = cell(row, 'product')
    await field.locator('.ant-select').click()
    await page
      .locator('.ant-select-dropdown:not(.ant-select-dropdown-hidden)')
      .last()
      .locator('.ant-select-item-option')
      .filter({ hasText: name })
      .click()
    // 选中后等带值预填完成，再填数量：否则数量先于 unit_price 到达时，金额/合计的实时预览会读到尚未预填的价格。
    await expect(cell(row, 'unit_price').locator('input')).not.toHaveValue('')
  }
  for (const [i, name, qty] of [
    [0, 'A4 打印纸', '4'],
    [1, '签字笔', '10'],
    [2, '签字笔', '1'],
  ] as const) {
    await lines.locator('[data-action="add-row"]').click()
    await pick(i, name)
    await cell(i, 'quantity').locator('input').fill(qty)
  }
  // 单价按物品参考价预填，可改
  await expect(cell(0, 'unit_price').locator('input')).toHaveValue(/25/)
  await expect(cell(1, 'unit_price').locator('input')).toHaveValue(/3\.5/)
  await cell(1, 'unit_price').locator('input').fill('3')
  await expect(lines.locator('[data-total="amount"]')).toContainText('133')

  // 删除第 3 行：合计随之变化，可撤销
  await lines.locator('tr[data-row="2"] [data-action="remove-row"]').click()
  await expect(lines.locator('tr[data-row]')).toHaveCount(2)
  await expect(lines.locator('[data-lines-removed]')).toBeVisible()
  await expect(lines.locator('[data-total="amount"]')).toContainText('130')

  await page.locator('[data-action="submit"]').click()
  await expect(page).toHaveURL(/\/objects\/purchase_request\/[^/]+$/)
  const args = backend.callsOf('crm.purchase_request.create').at(-1)?.args as Args
  expect(args.lines).toEqual([
    { product: s.productId('A4 打印纸'), quantity: 4, unit_price: '25.00' },
    { product: s.productId('签字笔'), quantity: 10, unit_price: '3' },
  ])
  const detail = page.locator('[data-lines-table]').first()
  await expect(detail).toContainText('A4 打印纸')
  await expect(detail).toContainText('签字笔')
  await expect(detail).toContainText('130')
})

test('服务端明细错误定位到行与单元格：错误汇总写明第几行，单元格标红 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  install(backend, crm)
  await loginAs('admin')
  await page.goto('/a/crm/objects/purchase_request/new')
  await page.locator('[data-field="title"] input').fill('大批量采购')
  const lines = page.locator('[data-field="lines"]')
  for (const [i, qty] of [
    [0, '5'],
    [1, '500'],
  ] as const) {
    await lines.locator('[data-action="add-row"]').click()
    const field = lines.locator(`[data-field="lines.${i}.product"]`)
    await field.locator('.ant-select').click()
    await page
      .locator('.ant-select-dropdown:not(.ant-select-dropdown-hidden)')
      .last()
      .locator('.ant-select-item-option')
      .filter({ hasText: 'A4 打印纸' })
      .click()
    await lines.locator(`[data-field="lines.${i}.quantity"] input`).fill(qty)
  }
  await page.locator('[data-action="submit"]').click()
  await expect(lines.locator('[data-cell-error="lines.1.quantity"]')).toContainText('单次申请数量不能超过 100')
  await expect(lines.locator('tr[data-row="1"]')).toHaveAttribute('data-row-error', '')
  await expect(lines.locator('tr[data-row="0"]')).not.toHaveAttribute('data-row-error', '')
  await expect(page.getByRole('alert').filter({ hasText: '第 2 行' }).first()).toBeVisible()
  await expect(page).toHaveURL(/\/new$/)
})

test('生成采购订单：只列出还有剩余数量的明细，可改本次数量，完成后打开新订单 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const s = install(backend, crm)
  const req: Rec = { id: newId(), row_version: 1, title: '季度办公用品' }
  s.requests.set(req.id, req)
  const paper = s.addLine(req.id, { product: s.productId('A4 打印纸'), quantity: 10, ordered_qty: 4 })
  s.addLine(req.id, { product: s.productId('签字笔'), quantity: 5, ordered_qty: 5 })
  await loginAs('admin')
  await page.goto(`/a/crm/objects/purchase_request/${req.id}`)
  await page.locator('[data-action-name="to_order"]').first().click()
  const dialog = page.getByRole('dialog', { name: '生成采购订单' })
  await expect(dialog).toContainText('A4 打印纸')
  const qty = dialog.getByLabel('第 1 行 本次数量')
  await expect(qty).toHaveValue('6')
  await expect(page.locator('[data-convert-qty]')).toHaveCount(1)
  await qty.fill('9')
  await expect(page.locator('[data-action="convert-submit"]')).toBeDisabled()
  await qty.fill('3')
  await page.locator('[data-action="convert-submit"]').click()
  await expect(page).toHaveURL(/\/objects\/purchase_order\/[^/]+$/)
  await expect(page.locator('[data-zk="page-header"] h1')).toContainText('季度办公用品订单')
  expect(backend.callsOf('crm.purchase_request.to_order').at(-1)?.args).toMatchObject({
    id: req.id,
    lines: [{ source: paper.id, qty: 3 }],
  })
})

test('移动端：明细为卡片，点卡片在弹层中编辑一行，合计随之更新 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/m/a/crm/objects/purchase_request/new')
  const lines = page.locator('[data-subtable="lines"]')
  await expect(lines.locator('[data-lines-empty]')).toBeVisible()
  await lines.locator('[data-action="add-row"]').click()
  const popup = page.locator('.adm-popup-body').filter({ hasText: '第 1 行' })
  await expect(popup).toBeVisible()
  await popup.locator('[data-field="quantity"] input').fill('2')
  await popup.locator('[data-field="unit_price"] input').fill('8')
  await popup.locator('[data-action="row-done"]').click()
  const card = lines.locator('[data-line-card="0"]')
  await expect(card).toContainText('数量：2')
  await expect(lines.locator('[data-lines-total]')).toContainText('16')
})

test('移动端：选择物品后单价按物品参考价预填（带值），与桌面一致 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/m/a/crm/objects/purchase_request/new')
  const lines = page.locator('[data-subtable="lines"]')
  await lines.locator('[data-action="add-row"]').click()
  const popup = page.locator('.adm-popup-body').filter({ hasText: '第 1 行' })
  await expect(popup).toBeVisible()
  await popup.locator('[data-field="product"] .m-trigger').click()
  await page.locator('.m-picker .adm-check-list-item', { hasText: '签字笔' }).click()
  await expect(popup.locator('[data-field="unit_price"] input')).toHaveValue(/3\.5/)
})

test('移动端：单据不满足明细可编辑条件时明细只读（editableWhen），与桌面一致 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const s = install(backend, crm)
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as Manifest
    const objs = structuredClone(objects) as typeof objects & {
      purchase_request: { compositions: Array<Record<string, unknown>> }
    }
    const comp = objs.purchase_request.compositions[0]
    if (comp) comp.editableWhen = "self.title != '已提交的申请'"
    m.objects = { ...m.objects, ...objs }
    for (const [name, o] of Object.entries(objects)) m.objectIds[o.id] = name
    return { ...m, etag: `${m.etag}-m2-lock` }
  })
  const mk = (title: string) => {
    const r: Rec = { id: newId(), row_version: 1, title }
    s.requests.set(r.id, r)
    s.addLine(r.id, { product: s.productId('签字笔'), quantity: 2 })
    return r
  }
  const locked = mk('已提交的申请')
  const open = mk('草稿申请')
  await loginAs('admin')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(`/m/a/crm/objects/purchase_request/${open.id}/edit`)
  await expect(page.locator('[data-subtable="lines"] [data-line-card="0"]')).toBeVisible()
  await expect(page.locator('[data-subtable="lines"] [data-action="add-row"]')).toBeVisible()
  await page.goto(`/m/a/crm/objects/purchase_request/${locked.id}/edit`)
  await expect(page.locator('[data-subtable="lines"] [data-line-card="0"]')).toBeVisible()
  await expect(page.locator('[data-subtable="lines"] [data-action="add-row"]')).toHaveCount(0)
})
