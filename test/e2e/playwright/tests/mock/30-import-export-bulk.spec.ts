// 应用站点列表页的导入、导出与批量操作（规格第 7.11、7.12、12.3.6 节，ADR-053~055）：
// 导入对话框下载模板 → 上传（purpose: import）→ 预检显示列对应与逐行错误 → 确认导入并显示进度与结果；
// 导出按当前排序与可见列，完成后自动下载；多选后批量修改 / 流转 / 删除走确认对话框，显示任务结果；没有能力时不显示入口。
import type { Page } from '@playwright/test'
import { type Args, type MockBackend, newId } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

interface Job {
  status: string
  result?: unknown
  lastError?: string
  /** 第一次读取时返回 running（显示进度），之后为最终状态。 */
  polls: number
}

/** 注册导入、导出、批量与任务能力（与后端 internal/data/transfer.go、jobs.go 的输入输出一致）。 */
function withTransfer(backend: MockBackend, crm: CrmScenario, opts: { bulk?: boolean } = {}) {
  const jobs = new Map<string, Job>()
  const files = crm.files
  const job = (result: unknown, status = 'succeeded', lastError?: string) => {
    const id = newId()
    jobs.set(id, { status, result, polls: 0, ...(lastError ? { lastError } : {}) })
    return id
  }
  const saveFile = (name: string, mime: string, owner: string) => {
    const id = newId()
    files.set(id, { id, name, size: 10, mime, uploadedBy: owner, object: '', field: '', links: [] })
    return id
  }
  // 字段权限标注（真实后端的 manifest 按当前用户给出 x-zeokeel-access）
  const manifest = backend.caps.get('crm.ui.manifest')
  if (!manifest) throw new Error('缺少 crm.ui.manifest')
  backend.on('crm.ui.manifest', (a, ctx) => {
    const m = manifest.handler(a, ctx) as { objects: Record<string, { schema: { properties: Record<string, Args> } }> }
    for (const [name, p] of Object.entries(m.objects.opportunity?.schema.properties ?? {})) {
      if (name !== 'stage' && name !== 'contract_file') p['x-zeokeel-access'] = 'write'
    }
    return m
  })
  backend.on('crm.job.get', (a) => {
    const j = jobs.get(String(a.id))
    if (!j) throw new Error('任务不存在')
    j.polls += 1
    if (j.polls === 1) return { id: a.id, status: 'running', progress: { done: 1, total: 3 } }
    return { id: a.id, status: j.status, progress: { done: 3, total: 3 }, result: j.result, lastError: j.lastError }
  })
  const upload = backend.caps.get('crm.file.upload')
  backend.on('crm.file.upload', (a, ctx) => {
    if (a.purpose !== 'import') return upload?.handler(a, ctx)
    if (a.field !== undefined) throw new Error('导入文件不能带 field')
    const id = saveFile(String(a.name), String(a.mime), ctx.user.id)
    return { fileId: id, uploadUrl: `/files/${id}`, uploadToken: `upload-${id}`, expiresAt: new Date().toISOString() }
  })
  backend.on('crm.opportunity.import', (a, ctx) => {
    if (a.mode === 'template') {
      return {
        jobId: job({
          fileId: saveFile('商机-导入模板.xlsx', 'application/xlsx', ctx.user.id),
          name: '商机-导入模板.xlsx',
        }),
      }
    }
    if (!files.get(String(a.file_id))) throw new Error('文件不存在')
    const base = {
      total: 3,
      succeeded: 2,
      headers: ['商机名称', '客户', '备注'],
      mapping: { 商机名称: 'name', 客户: 'customer' },
      failed: [
        {
          row: 3,
          code: 'validation_failed',
          message: '客户：有 2 条客户的客户名称都是 “甲公司”，请改填编号',
          fieldErrors: [
            {
              field: 'customer',
              reason: 'FieldValueAmbiguous',
              message: '有 2 条客户的客户名称都是 “甲公司”，请改填编号',
            },
          ],
        },
      ],
    }
    if (a.mode === 'execute') {
      crm.insert('opportunity', { name: '导入商机一', stage: 'lead' }, ctx.user)
      crm.insert('opportunity', { name: '导入商机二', stage: 'lead' }, ctx.user)
      return { jobId: job({ ...base, mode: 'execute', created: 2, updated: 0 }) }
    }
    return { jobId: job({ ...base, mode: 'precheck', created: 0, updated: 0 }) }
  })
  backend.on('crm.opportunity.export', (a, ctx) => {
    const name = `opportunity.${String(a.format)}`
    return { jobId: job({ fileId: saveFile(name, 'text/csv', ctx.user.id), name, rows: 3 }), matched: 3 }
  })
  if (opts.bulk !== false) {
    const bulk = (verb: string) =>
      backend.on(`crm.opportunity.${verb}`, {
        title: verb,
        confirm: true, // bulk_*：Confirm = human（第 7.11 节）
        handler: (a, ctx) => {
          const ids = a.ids as string[]
          const t = crm.table('opportunity')
          if (verb === 'bulk_delete') for (const id of ids.slice(1)) t.delete(id)
          if (verb === 'bulk_update') {
            for (const id of ids.slice(1)) {
              const r = t.get(id)
              if (r) Object.assign(r, a.values as Args, { updated_by: ctx.user.id })
            }
          }
          const first = ids[0] ?? ''
          return {
            jobId: job({
              total: ids.length,
              succeeded: ids.length - 1,
              failed: [{ id: first, code: 'rule_violated', message: '赢单前必须填写赢单日期' }],
            }),
            matched: ids.length,
          }
        },
      })
    bulk('bulk_update')
    bulk('bulk_transition')
    bulk('bulk_delete')
  }
  return { jobs }
}

/** 浏览器下载（POST /files/<id> 表单）：返回附件，触发 download 事件。 */
async function serveDownloads(page: Page) {
  await page.route(/\/files\/[^/?#]+$/, (route) => {
    if (route.request().method() !== 'POST') return route.fallback()
    return route.fulfill({
      status: 200,
      headers: { 'content-type': 'text/csv', 'content-disposition': 'attachment; filename="x.csv"' },
      body: '名称\n',
    })
  })
}

test('导入：下载模板、上传文件、预检显示列对应与逐行错误、确认导入后刷新列表 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  withTransfer(backend, crm)
  await serveDownloads(page)
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  // 导入、导出、最近删除在页头 "更多" 菜单里（ADR-140：页头只有一个主按钮）
  await page.locator('[data-zk="page-header"] [data-action="list-more"]').click()
  await page.getByRole('menuitem', { name: '导入' }).click()
  const dialog = page.getByRole('dialog', { name: '导入商机' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByText('人员可填用户名、姓名或邮箱')).toBeVisible()

  // 下载模板：import mode = template → 任务 → file.get → 浏览器下载
  const download = page.waitForEvent('download')
  await dialog.getByRole('button', { name: '下载导入模板' }).click()
  await download
  expect(backend.callsOf('crm.opportunity.import')[0]?.args.mode).toBe('template')

  // 选择文件并检查：先以 purpose: import 上传，再预检
  await expect(dialog.getByRole('button', { name: '开始检查' })).toBeDisabled()
  await dialog.locator('input[type=file]').setInputFiles({
    name: '商机.csv',
    mimeType: 'text/csv',
    buffer: Buffer.from('商机名称,客户,备注\n甲,甲公司,\n乙,乙公司,\n丙,甲公司,\n'),
  })
  await expect(dialog.getByText('已选择：商机.csv')).toBeVisible()
  await dialog.getByRole('button', { name: '开始检查' }).click()
  await expect(dialog.locator('[data-import-mapping]')).toContainText('商机名称 → 商机名称')
  await expect(dialog.locator('[data-import-mapping]')).toContainText('备注 → 不导入')
  await expect(dialog.locator('[data-import-summary]')).toContainText('2 行可以导入')
  await expect(dialog.locator('[data-import-summary]')).toContainText('1 行有问题，导入时会跳过')
  const failures = dialog.locator('[data-failures]')
  await expect(failures).toContainText('有 2 条客户的客户名称都是 “甲公司”，请改填编号')
  await expect(failures.locator('tbody tr').first()).toContainText('3')
  const upload = backend.callsOf('crm.file.upload')[0]?.args
  expect(upload?.purpose).toBe('import')
  expect(upload?.field).toBeUndefined()
  const precheck = backend.callsOf('crm.opportunity.import')[1]?.args
  expect(precheck?.mode).toBe('precheck')
  expect(precheck?.file_id).toBeTruthy()

  // 确认导入：同一个文件 execute，完成后显示结果并刷新列表（导入不弹确认对话框）
  await dialog.getByRole('button', { name: '导入 2 行' }).click()
  await expect(dialog.getByText('导入完成：新建 2 条，更新 0 条，跳过 1 条')).toBeVisible()
  const execute = backend.callsOf('crm.opportunity.import')[2]?.args
  expect(execute?.mode).toBe('execute')
  expect(execute?.file_id).toBe(precheck?.file_id)
  await dialog.getByRole('button', { name: '关闭' }).last().click()
  await expect(page.locator('a[data-row-link]', { hasText: '导入商机一' })).toBeVisible()
})

test('导出：选择 Excel，按当前排序与可见列导出，完成后自动下载 @mock', async ({ page, backend, crm, loginAs }) => {
  withTransfer(backend, crm)
  await serveDownloads(page)
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  await page.getByRole('columnheader', { name: '商机名称' }).click()
  await page.locator('[data-zk="page-header"] [data-action="list-more"]').click()
  const download = page.waitForEvent('download')
  await page.getByRole('menuitem', { name: '导出为 Excel' }).click()
  await download
  await expect(page.getByText('已导出 3 条，开始下载')).toBeVisible()
  const args = backend.callsOf('crm.opportunity.export')[0]?.args
  expect(args?.format).toBe('xlsx')
  expect(args?.sort).toEqual([{ field: 'name', dir: 'asc' }])
  expect(args?.fields).toContain('name')
  // 导出不需要确认
  expect(backend.confirmations.size).toBe(0)
})

test('批量操作：多选后批量修改、流转、删除走确认对话框，显示成功数与未处理的记录 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  withTransfer(backend, crm)
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  const rows = page.locator('.ant-table-tbody tr.ant-table-row')
  await expect(rows).toHaveCount(3)
  await expect(page.locator('[data-zk="bulk-toolbar"]')).toHaveCount(0)
  await rows.nth(0).locator('.ant-checkbox-input').check()
  await rows.nth(1).locator('.ant-checkbox-input').check()
  const bar = page.locator('[data-zk="bulk-toolbar"]')
  await expect(bar).toContainText('已选 2 条')

  // 批量修改：选择字段 → 填写新值 → 确认执行 → 结果
  await bar.getByRole('button', { name: '批量修改' }).click()
  const edit = page.getByRole('dialog', { name: '批量修改 2 条商机' })
  await edit.locator('[data-bulk-field]').click()
  await page.locator('.ant-select-item-option[title="竞争对手"]').click()
  await edit.getByRole('textbox').fill('丙公司')
  await edit.getByRole('button', { name: '提交' }).click()
  await page.getByRole('button', { name: '确认执行' }).click()
  const result = page.getByRole('dialog', { name: '批量修改', exact: true })
  await expect(result).toContainText('已完成：成功 1 条，未处理 1 条')
  await expect(result.locator('[data-failures]')).toContainText('赢单前必须填写赢单日期')
  const upd = backend.callsOf('crm.opportunity.bulk_update').at(-1)?.args
  expect(upd?.ids).toHaveLength(2)
  expect(Object.values((upd?.values ?? {}) as Args)).toEqual(['丙公司'])
  await result.getByRole('button', { name: '关闭' }).last().click()
  await expect(page.locator('[data-zk="bulk-toolbar"]')).toHaveCount(0) // 完成后清除选择

  // 批量流转：菜单中列出流转
  await rows.nth(0).locator('.ant-checkbox-input').check()
  await bar.getByRole('button', { name: '批量流转' }).click()
  await page.getByRole('menuitem', { name: '进入谈判' }).click()
  await page.getByRole('dialog', { name: '对 1 条记录执行 “进入谈判”' }).getByRole('button', { name: '提交' }).click()
  await page.getByRole('button', { name: '确认执行' }).click()
  await expect(page.getByRole('dialog', { name: '进入谈判', exact: true })).toContainText('已完成')
  expect(backend.callsOf('crm.opportunity.bulk_transition').at(-1)?.args.transition).toBe('negotiate')
  await page.getByRole('dialog', { name: '进入谈判', exact: true }).getByRole('button', { name: '关闭' }).last().click()

  // 批量删除：危险操作，二次确认
  await rows.nth(0).locator('.ant-checkbox-input').check()
  await bar.getByRole('button', { name: '批量删除' }).click()
  await page.getByRole('dialog', { name: '删除选中的 1 条商机？' }).getByRole('button', { name: '批量删除' }).click()
  await page.getByRole('button', { name: '确认执行' }).click()
  await expect(page.getByRole('dialog', { name: '批量删除', exact: true })).toContainText('已完成')
})

test('没有导入、导出、批量能力时不显示入口，也没有选择框 @mock', async ({ page, backend, crm, loginAs }) => {
  withTransfer(backend, crm, { bulk: false })
  for (const c of ['crm.opportunity.import', 'crm.opportunity.export']) backend.caps.delete(c)
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  await expect(page.locator('.ant-table-tbody tr.ant-table-row')).toHaveCount(3)
  await expect(page.locator('[data-zk="page-header"] [data-action="list-more"]')).toHaveCount(0)
  await expect(page.locator('.ant-table-tbody .ant-checkbox-input')).toHaveCount(0)
})
