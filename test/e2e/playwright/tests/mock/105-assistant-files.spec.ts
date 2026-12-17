// 第五轮 R5-7（ADR-299～302）："我的文件" 流式下载、打包下载、保存为记录附件；手机端 "我的文件"。
// ZEOKEEL_E2E_SHOTS_DIR 设置时保存截图（走查用）。
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
async function shot(page: Page, name: string) {
  if (!SHOTS) return
  mkdirSync(SHOTS, { recursive: true })
  await animationsSettled(page)
  await page.screenshot({ path: join(SHOTS, `${name}.png`) })
}

const FILES = [
  { path: 'reports/周报.csv', content: '客户,金额\n甲公司,800000\n', mime: 'text/csv' },
  { path: 'reports/合同草稿.pdf', content: '%PDF-1.7 mock', mime: 'application/pdf', bytes: 48 << 20 },
  { path: 'uploads/报价单.txt', content: '报价', mime: 'text/plain' },
]

const row = (page: Page, path: string) =>
  page.locator('[data-zk="files-table"] tr').filter({ has: page.locator(`[data-path="${path}"]`) })

test.describe('我的文件：下载、打包、保存到记录 @mock', () => {
  test('大文件经令牌直接下载（不再有 20MB 限制）@mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context, { files: FILES })
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs('sales1')
    await page.goto('/assistant/files')
    const r = row(page, 'reports/合同草稿.pdf')
    await expect(r).toContainText('48 MB')
    const dl = page.waitForEvent('download')
    await r.locator('[data-action="files-download"]').click()
    expect((await dl).suggestedFilename()).toBe('合同草稿.pdf')
    expect(backend.callsOf('platform.assistant.file.download').at(-1)?.args).toMatchObject({
      path: 'reports/合同草稿.pdf',
    })
    expect(backend.callsOf('platform.assistant.file.get')).toHaveLength(0)
  })

  test('多选打包下载与打包下载文件夹 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context, { files: FILES })
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs('sales1')
    await page.goto('/assistant/files')
    await expect(page.locator('[data-action="files-zip-selected"]')).toHaveCount(0)
    await row(page, 'reports/周报.csv').locator('input[type="checkbox"]').check()
    await row(page, 'uploads/报价单.txt').locator('input[type="checkbox"]').check()
    const zipBtn = page.locator('[data-action="files-zip-selected"]')
    await expect(zipBtn).toContainText('打包下载（2 个）')
    await shot(page, 'r5files-zip-selected-1440')
    let dl = page.waitForEvent('download')
    await zipBtn.click()
    expect((await dl).suggestedFilename()).toMatch(/^我的文件-\d{8}-\d{4}\.zip$/)
    expect(backend.callsOf('platform.assistant.file.download').at(-1)?.args).toMatchObject({
      paths: ['reports/周报.csv', 'uploads/报价单.txt'],
    })
    // 文件夹
    await page.locator('[data-action="files-zip-folder"]').click()
    dl = page.waitForEvent('download')
    await page.locator('[data-folder="reports"]').click()
    expect((await dl).suggestedFilename()).toBe('reports.zip')
    expect(backend.callsOf('platform.assistant.file.download').at(-1)?.args).toMatchObject({ dir: 'reports' })
  })

  test('保存到记录：应用 → 对象 → 记录搜索 → 附件字段，成功后可打开记录 @mock', async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context, { files: FILES })
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs('sales1')
    await page.goto('/assistant/files')
    // 第六轮 B11：保存到记录在每行的 "⋯" 菜单里
    await row(page, 'reports/合同草稿.pdf').locator('[data-action="files-more"]').click()
    await page.locator('.ant-dropdown-menu-item').filter({ hasText: '保存到' }).click()
    const dlg = page.locator('[data-zk="save-to-record-dialog"]')
    await expect(dlg).toContainText('合同草稿.pdf')
    // 只有一个应用有可写附件字段：自动选中
    await expect(dlg.locator('[data-zk="save-to-record-app"]')).toContainText('客户关系管理')
    // 对象：只列有附件字段的对象（商机）
    await dlg.locator('[data-zk="save-to-record-object"]').click()
    await page.locator('.ant-select-item-option').filter({ hasText: '商机' }).click()
    await dlg.locator('[data-zk="save-to-record-record"]').click()
    await page.keyboard.type('甲公司')
    await page.locator('.ant-select-item-option').filter({ hasText: '甲公司扩容' }).click()
    await expect(dlg.locator('[data-zk="save-to-record-field"]')).toContainText('合同扫描件')
    await expect(dlg.locator('[data-zk="save-to-record-hint"]')).toContainText('只能放一个文件，保存后会替换原有附件')
    await shot(page, 'r5files-save-to-record-1440')
    await page.locator('[data-action="save-to-record-ok"]').click()
    const done = page.locator('[data-zk="save-to-record-done"]')
    await expect(done).toContainText('已保存到「甲公司扩容」的「合同扫描件」')
    const call = backend.callsOf('platform.assistant.file.attach').at(-1)
    expect(call?.args).toMatchObject({
      path: 'reports/合同草稿.pdf',
      app: 'crm',
      object: 'opportunity',
      field: 'contract_file',
    })
    await shot(page, 'r5files-save-to-record-done-1440')
    await done.locator('[data-action="save-to-record-open"]').click()
    await expect(page).toHaveURL(new RegExp(`/a/crm/objects/opportunity/${String(call?.args.recordId)}$`))
  })

  test('手机端 "我的文件"：下载与保存到记录 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context, { files: FILES })
    await page.setViewportSize({ width: 375, height: 760 })
    await loginAs('sales1')
    await page.goto('/m/assistant')
    await page.locator('[data-action="m-assistant-files"]').click()
    await expect(page).toHaveURL(/\/m\/assistant\/files$/)
    await expect(page.locator('[data-zk="m-files-row"]')).toHaveCount(3)
    await shot(page, 'r5files-mobile-list-375')
    // 下载
    await page.locator('[data-zk="m-files-row"][data-path="reports/周报.csv"]').click()
    const dl = page.waitForEvent('download')
    await page.locator('.adm-action-sheet-button-item').filter({ hasText: '下载' }).click()
    expect((await dl).suggestedFilename()).toBe('周报.csv')
    // 保存到记录（全屏分步；只有一个应用、一个对象时自动跳过）
    await page.locator('[data-zk="m-files-row"][data-path="reports/合同草稿.pdf"]').click()
    await page.locator('.adm-action-sheet-button-item').filter({ hasText: '保存到…' }).click()
    const sheet = page.locator('[data-zk="m-save-to-record"]')
    await expect(sheet.locator('[data-zk="m-save-to-record-records"]')).toBeVisible()
    await sheet.locator('[data-action="m-save-to-record-pick"]').filter({ hasText: '甲公司扩容' }).click()
    await expect(sheet.locator('[data-zk="m-save-to-record-fields"]')).toContainText('合同扫描件')
    await shot(page, 'r5files-mobile-save-to-375')
    await sheet.locator('[data-action="m-save-to-record-ok"]').click()
    await expect(page.locator('[data-zk="m-save-to-record-done"]')).toContainText(
      '已保存到「甲公司扩容」的「合同扫描件」',
    )
    expect(backend.callsOf('platform.assistant.file.attach').at(-1)?.args).toMatchObject({
      path: 'reports/合同草稿.pdf',
      app: 'crm',
      object: 'opportunity',
      field: 'contract_file',
    })
    await shot(page, 'r5files-mobile-saved-375')
  })
})
