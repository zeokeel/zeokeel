// 打印（ADR-087，规格第 12.3.9 节）：详情页与列表选中行工具栏的 "打印" → 选择打印样式 → <obj>.print 取回 HTML →
// 沙箱 iframe 预览（不允许脚本）→ 浏览器打印；跳过的记录有提示；未配置 PDF 转换服务时 "下载 PDF" 提示改用浏览器打印；
// 没有打印能力或没有模板时不显示入口。
import type { Page } from '@playwright/test'
import { ApiFailure, type MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const templates = {
  opp_confirm: { title: '商机确认单', object: 'opportunity', mode: 'record', paper: 'A4', orientation: 'portrait' },
  opp_label: { title: '商机标签', object: 'opportunity', mode: 'list', paper: '60x40mm', orientation: 'portrait' },
}

/** 与后端 internal/data/printtpl 的文档结构一致：<div class="zk-doc"> 包住全部内容。 */
const doc = (body: string) =>
  `<!DOCTYPE html>\n<html lang="zh-CN"><head><meta charset="utf-8"><title>商机确认单</title><style>@page { size: A4 portrait; }</style></head><body><div class="zk-doc">${body}</div></body></html>\n`

function withPrint(backend: MockBackend, crm: CrmScenario, opts: { templates?: boolean; skip?: number } = {}) {
  const manifest = backend.caps.get('crm.ui.manifest')
  if (!manifest) throw new Error('缺少 crm.ui.manifest')
  backend.on('crm.ui.manifest', (a, ctx) => {
    const m = manifest.handler(a, ctx) as Record<string, unknown>
    return opts.templates === false ? m : { ...m, printTemplates: templates }
  })
  backend.on('crm.opportunity.print', (a) => {
    if (a.format === 'pdf') {
      // 与后端一致：PDF 不可用标记为可重试（不是平台缺陷），界面显示原因
      throw new ApiFailure(503, 'unavailable', '未配置 PDF 转换服务，请使用浏览器打印（可另存为 PDF）', {
        retryable: true,
      })
    }
    const ids = (a.ids as string[]).slice(opts.skip ?? 0)
    const recs = ids.map((id) => crm.records.opportunity?.get(id)).filter((r) => r !== undefined)
    const body = recs
      .map((r) =>
        a.template === 'opp_label'
          ? `<div class="tag"><b>${String(r.name)}</b></div>`
          : `<div class="zk-header"><span class="zk-company">示例科技有限公司</span></div><h1>商机确认单</h1><p>商机：${String(r.name)}</p><script>parent.__leak = 1</script><div class="zk-sign"><div>经办人：</div><div>审批：</div></div>`,
      )
      .join('<div class="zk-pagebreak"></div>')
    return { html: doc(body), name: '商机确认单', title: '商机确认单', count: recs.length, skipped: (a.ids as string[]).length - recs.length }
  })
}

/** 预览 iframe 的 print() 由页面直接调用（iframe 内禁止脚本）；替换为计数。 */
async function stubPrint(page: Page) {
  await page.evaluate(() => {
    const f = document.querySelector<HTMLIFrameElement>('iframe[data-print-preview]')
    const w = window as unknown as { __printed?: number }
    w.__printed = 0
    if (f?.contentWindow) f.contentWindow.print = () => (w.__printed = (w.__printed ?? 0) + 1)
  })
}

test('详情页打印：选择打印样式、沙箱预览正式单据、浏览器打印，未配置 PDF 服务时提示改用浏览器打印 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  withPrint(backend, crm)
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  await page.locator('a[data-row-link]', { hasText: '甲公司扩容' }).click()
  await page.locator('[data-zk="page-header"]').getByRole('button', { name: '打印' }).click()

  const dialog = page.getByRole('dialog', { name: /打印商机/ })
  await expect(dialog).toBeVisible()
  await expect(dialog.locator('[data-print-paper]')).toHaveText('A4 纵向')
  const frame = dialog.locator('iframe[data-print-preview]')
  await expect(frame).toHaveAttribute('sandbox', 'allow-same-origin allow-modals')
  const preview = page.frameLocator('iframe[data-print-preview]')
  await expect(preview.getByText('商机：甲公司扩容')).toBeVisible()
  await expect(preview.getByText('示例科技有限公司')).toBeVisible()
  // iframe 内脚本不执行
  expect(await page.evaluate(() => (window as unknown as { __leak?: number }).__leak)).toBeUndefined()
  const call = backend.callsOf('crm.opportunity.print')[0]?.args
  expect(call?.template).toBe('opp_confirm')
  expect(call?.format).toBe('html')
  expect((call?.ids as string[]).length).toBe(1)

  await stubPrint(page)
  await dialog.getByRole('button', { name: '打印', exact: true }).click()
  expect(await page.evaluate(() => (window as unknown as { __printed?: number }).__printed)).toBe(1)

  // 换打印样式：重新取回
  await dialog.locator('[data-print-template]').click()
  await page.locator('.ant-select-item-option[title="商机标签"]').click()
  await expect(preview.locator('.tag')).toHaveText('甲公司扩容')
  expect(backend.callsOf('crm.opportunity.print').at(-1)?.args.template).toBe('opp_label')

  // PDF：未配置转换服务 → 显示原因，按钮不再可用
  await dialog.getByRole('button', { name: '下载 PDF' }).click()
  await expect(dialog.getByText('未配置 PDF 转换服务，请使用浏览器打印（可另存为 PDF）')).toBeVisible()
  await expect(dialog.getByRole('button', { name: '下载 PDF' })).toBeDisabled()
  expect(backend.callsOf('crm.opportunity.print').at(-1)?.args.format).toBe('pdf')
  await page.screenshot({ path: test.info().outputPath('print-dialog.png') })
})

test('列表批量打印：选中行工具栏打印，无法打印的记录有提示 @mock', async ({ page, backend, crm, loginAs }) => {
  withPrint(backend, crm, { skip: 1 })
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  const rows = page.locator('.ant-table-tbody tr.ant-table-row')
  await expect(rows).toHaveCount(3)
  await rows.nth(0).locator('.ant-checkbox-input').check()
  await rows.nth(1).locator('.ant-checkbox-input').check()
  await page.locator('[data-zk="bulk-toolbar"]').getByRole('button', { name: '打印' }).click()
  const dialog = page.getByRole('dialog', { name: /打印商机/ })
  await expect(dialog.locator('[data-print-skipped]')).toContainText('1 条记录无法打印')
  await expect(dialog.locator('[data-print-count]')).toHaveText('共 1 份')
  expect((backend.callsOf('crm.opportunity.print')[0]?.args.ids as string[]).length).toBe(2)
})

test('没有打印能力或没有打印模板时不显示打印 @mock', async ({ page, backend, crm, loginAs }) => {
  withPrint(backend, crm, { templates: false })
  await loginAs('admin')
  await page.goto('/a/crm/objects/opportunity')
  await page.locator('a[data-row-link]', { hasText: '甲公司扩容' }).click()
  await expect(page.locator('[data-zk="page-header"]').getByRole('button', { name: '编辑' })).toBeVisible()
  await expect(page.getByRole('button', { name: '打印' })).toHaveCount(0)

  withPrint(backend, crm)
  backend.caps.delete('crm.opportunity.print')
  await page.reload()
  await expect(page.locator('[data-zk="page-header"]').getByRole('button', { name: '编辑' })).toBeVisible()
  await expect(page.getByRole('button', { name: '打印' })).toHaveCount(0)
})
