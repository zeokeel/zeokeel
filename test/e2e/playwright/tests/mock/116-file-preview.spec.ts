// 第六轮 r6files（ADR-347～350）：预览侧栏、工作区浏览与改动标记、历史版本与恢复、导出 Word、B11 操作列、手机全屏预览、深色。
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

const REPORT_V1 = '# 本周销售周报\n\n- 新增商机 2 条\n- 合计 12 万元\n'
const REPORT =
  '# 本周销售周报\n\n- 新增商机 3 条\n- 合计 17.6 万元\n\n| 客户 | 金额 |\n| --- | --- |\n| 华东精密 | 120000 |\n'

const FILES = [
  {
    path: 'reports/周报.md',
    content: REPORT,
    mime: 'text/markdown',
    versions: [
      { content: REPORT, source: 'ai_write', createdAt: '2026-12-16T01:30:00Z' },
      { content: REPORT_V1, source: 'task', createdAt: '2026-12-15T09:00:00Z' },
    ],
  },
  {
    path: 'reports/方案.docx',
    content: 'docx',
    mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    preview: {
      kind: 'html',
      html: '<h1>年度合作方案</h1><p>面向<strong>华东精密</strong>的扩容方案，分三期实施。</p><table><tr><td>一期</td><td>3 月</td></tr><tr><td>二期</td><td>6 月</td></tr></table>',
    },
  },
  {
    path: 'reports/明细.xlsx',
    content: 'xlsx',
    mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    preview: {
      kind: 'table',
      table: {
        sheets: ['商机', '回款'],
        sheet: '商机',
        rows: [
          ['客户', '金额', '阶段'],
          ...Array.from({ length: 199 }, (_, i) => [`客户${i + 1}`, String((i + 1) * 1000), '洽谈']),
        ],
        offset: 0,
        totalRows: 420,
        columns: 3,
      },
    },
  },
  {
    path: 'reports/汇报.pptx',
    content: 'pptx',
    mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
    preview: {
      kind: 'slides',
      slides: [
        { index: 1, title: '第四季度回顾', texts: ['收入同比增长 18%', '新客户 42 家'], images: [] },
        { index: 2, title: '下季度计划', texts: ['重点拓展华东区域'], images: [] },
      ],
    },
  },
  { path: 'scripts/汇总.py', content: 'import csv\n\nprint("合计")\n', mime: 'text/x-python' },
  { path: 'archive/旧数据.bin', content: 'bin', mime: 'application/octet-stream' },
]

const row = (page: Page, path: string) =>
  page.locator('[data-zk="files-table"] tr').filter({ has: page.locator(`[data-path="${path}"]`) })

async function openFromList(page: Page, path: string) {
  await row(page, path).locator('[data-action="files-open"]').click()
  const drawer = page.locator('[data-zk="file-preview-drawer"]')
  await expect(drawer).toBeVisible()
  return drawer
}

test.describe('文件预览、版本与导出 @mock', () => {
  test('我的文件：B11 操作列对齐；Word / Excel / PPT / 代码 / 不支持的预览 @mock', async ({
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
    await expect(page.locator('[data-zk="files-row"]')).toHaveCount(FILES.length)
    // B11：每行一个下载图标 + 一个 "⋯"，右对齐、x 坐标一致
    const xs = await page
      .locator('[data-action="files-more"]')
      .evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().x)))
    expect(new Set(xs).size).toBe(1)
    await expect(page.locator('[data-zk="files-table"]')).not.toContainText('platform.')
    await shot(page, 'r6f-01-files-1440')

    // Word
    let drawer = await openFromList(page, 'reports/方案.docx')
    await expect(drawer.locator('[data-zk="file-preview-doc"]')).toContainText('年度合作方案')
    await expect(drawer.locator('[data-zk="file-preview-doc"] table')).toBeVisible()
    await shot(page, 'r6f-02-docx-1440')
    await page.keyboard.press('Escape')
    await expect(drawer).toHaveCount(0)

    // Excel：工作表切换与分页
    drawer = await openFromList(page, 'reports/明细.xlsx')
    const table = drawer.locator('[data-zk="file-preview-table"]')
    await expect(table).toContainText('客户1')
    await expect(drawer.locator('[data-sheet="回款"]')).toBeVisible()
    await expect(drawer.locator('[data-zk="file-preview-rows"]')).toContainText('420')
    await shot(page, 'r6f-03-xlsx-1440')
    await drawer.locator('[data-action="file-preview-next"]').click()
    expect(backend.callsOf('platform.assistant.file.preview').at(-1)?.args).toMatchObject({
      path: 'reports/明细.xlsx',
      offset: 200,
    })
    await drawer.locator('[data-sheet="回款"]').click()
    expect(backend.callsOf('platform.assistant.file.preview').at(-1)?.args).toMatchObject({ sheet: '回款' })
    await page.keyboard.press('Escape')

    // PPT
    drawer = await openFromList(page, 'reports/汇报.pptx')
    await expect(drawer.locator('[data-zk="file-preview-slide"]')).toHaveCount(2)
    await expect(drawer).toContainText('第四季度回顾')
    await shot(page, 'r6f-04-pptx-1440')
    await page.keyboard.press('Escape')

    // 代码：带行号
    drawer = await openFromList(page, 'scripts/汇总.py')
    await expect(drawer.locator('[data-zk="file-preview-code"]')).toContainText('print("合计")')
    await page.keyboard.press('Escape')

    // 不支持：说明 + 下载
    drawer = await openFromList(page, 'archive/旧数据.bin')
    await expect(drawer.locator('[data-zk="file-preview-notice"]')).toContainText('暂不支持在线预览')
    await shot(page, 'r6f-05-unsupported-1440')
    const dl = page.waitForEvent('download')
    await drawer.locator('[data-zk="file-preview-notice"] button').click()
    expect((await dl).suggestedFilename()).toBe('旧数据.bin')
  })

  test('Markdown：历史版本查看与恢复、查看改动、导出 Word @mock', async ({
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
    const drawer = await openFromList(page, 'reports/周报.md')
    await expect(drawer.locator('[data-zk="file-preview-markdown"]')).toContainText('本周销售周报')
    await expect(drawer.locator('[data-zk="file-preview-markdown"] table')).toBeVisible()
    await shot(page, 'r6f-06-markdown-1440')

    // 历史版本：选早先的版本 → 横幅 → 恢复（需确认）
    await drawer.locator('[data-action="file-preview-versions"]').click()
    await expect(drawer.locator('[data-zk="file-version"]')).toHaveCount(2)
    await shot(page, 'r6f-07-versions-1440')
    await drawer.locator('[data-zk="file-version"]').nth(1).click()
    await expect(drawer.locator('[data-zk="file-preview-version-banner"]')).toBeVisible()
    await expect(drawer.locator('[data-zk="file-preview-markdown"]')).toContainText('新增商机 2 条')
    await shot(page, 'r6f-08-old-version-1440')
    await drawer.locator('[data-action="file-preview-restore"]').click()
    await page.locator('.ant-popconfirm .ant-btn-primary').click()
    await expect(page.locator('.ant-message')).toContainText('已恢复')
    expect(backend.callsOf('platform.assistant.file.restore')).toHaveLength(1)
    await expect(drawer.locator('[data-zk="file-preview-version-banner"]')).toHaveCount(0)
    await expect(drawer.locator('[data-zk="file-preview-markdown"]')).toContainText('新增商机 2 条')

    // 查看改动（相对恢复前的版本）
    await drawer.locator('[data-action="file-preview-more"]').click()
    await page.locator('.ant-dropdown-menu-item').filter({ hasText: '查看改动' }).click()
    await expect(drawer.locator('[data-zk="file-diff"]')).toContainText('新增商机 3 条')
    await shot(page, 'r6f-09-diff-1440')
    await drawer.locator('[data-action="file-preview-back"]').click()

    // 导出 Word：生成同名 .docx 并开始下载；导出结果直接带下载地址，不再另调下载接口（B11：一次点击一条审计）
    const downloadsBefore = backend.callsOf('platform.assistant.file.download').length
    const dl = page.waitForEvent('download')
    await drawer.locator('[data-action="file-preview-export"]').click()
    expect((await dl).suggestedFilename()).toBe('周报.docx')
    expect(backend.callsOf('platform.assistant.file.export').at(-1)?.args).toMatchObject({
      path: 'reports/周报.md',
      format: 'docx',
    })
    expect(backend.callsOf('platform.assistant.file.download')).toHaveLength(downloadsBefore)
    await page.keyboard.press('Escape')
    await expect(page.locator('[data-path="reports/周报.docx"]').first()).toBeVisible()
  })

  test('对话：文件卡片打开预览，工作区树标出新建，只看本对话改动 @mock', async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context, { files: FILES })
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs('sales1')
    await page.goto('/assistant')
    const input = page.locator('[data-zk="assistant-input"]')
    await input.fill('帮我看看本周的商机')
    await page.locator('[data-action="assistant-send"]').click()
    const card = page.locator('[data-zk="assistant-file-card"]').first()
    await expect(card).toContainText('本周商机.csv')
    await expect(card.locator('[data-zk="file-change-tag"]')).toContainText('新建')
    await card.locator('[data-action="assistant-file-open"]').click()
    const drawer = page.locator('[data-zk="file-preview-drawer"]')
    await expect(drawer.locator('[data-zk="file-preview-table"]')).toContainText('华东精密')
    await shot(page, 'r6f-10-chat-preview-1440')
    await page.keyboard.press('Escape')

    // 工作区浏览在 "本对话" 抽屉里（ADR-425）
    await page.locator('[data-action="assistant-open-right"]').click()
    await page.locator('[data-action="assistant-browse-workspace"]').click()
    const tree = page.locator('[data-zk="workspace-browser"]')
    await expect(tree.locator('[data-zk="workspace-dir"]').first()).toBeVisible()
    await expect(tree.locator('[data-zk="workspace-file"][data-path="reports/本周商机.csv"]')).toContainText('新建')
    await tree.locator('[data-action="workspace-only-changed"]').check()
    await expect(tree.locator('[data-zk="workspace-file"]')).toHaveCount(1)
    await shot(page, 'r6f-11-workspace-tree-1440')
    await tree.locator('[data-zk="workspace-file"][data-path="reports/本周商机.csv"]').click()
    await expect(drawer.locator('[data-zk="file-preview-table"]')).toBeVisible()
  })

  test('出错：预览失败可重试；助理电脑未启用时不能预览 @mock', async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context, { files: FILES })
    let fail = true
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs('sales1')
    await page.route(/\/api\/call\/platform\.assistant\.file\.preview$/, (route) => {
      if (!fail) return route.fallback()
      return route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({ error: { code: 'internal', message: '读取文件失败' } }),
      })
    })
    await page.goto('/assistant/files')
    const drawer = await openFromList(page, 'reports/周报.md')
    const retry = drawer.getByRole('button', { name: /重试/ })
    await expect(retry).toBeVisible()
    await shot(page, 'r6f-12-error-1440')
    fail = false
    await retry.click()
    await expect(drawer.locator('[data-zk="file-preview-markdown"]')).toBeVisible()
  })

  test('深色模式与窄屏：侧栏全宽、表格可读 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context, { files: FILES })
    backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs('sales1')
    await page.goto('/assistant/files')
    await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
    let drawer = await openFromList(page, 'reports/方案.docx')
    await expect(drawer.locator('[data-zk="file-preview-doc"]')).toBeVisible()
    await shot(page, 'r6f-13-docx-dark-1440')
    await page.keyboard.press('Escape')
    drawer = await openFromList(page, 'reports/明细.xlsx')
    await expect(drawer.locator('[data-zk="file-preview-table"]')).toBeVisible()
    await shot(page, 'r6f-14-xlsx-dark-1440')
    await page.keyboard.press('Escape')
    await page.setViewportSize({ width: 700, height: 900 })
    drawer = await openFromList(page, 'reports/周报.md')
    const box = await drawer.boundingBox()
    expect(Math.round(box?.width ?? 0)).toBeGreaterThanOrEqual(690)
    await shot(page, 'r6f-15-narrow-dark-700')
  })

  test('手机：我的文件 → 全屏预览，历史版本与导出 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context, { files: FILES })
    await page.setViewportSize({ width: 375, height: 760 })
    await loginAs('sales1')
    await page.goto('/m/assistant/files')
    await page.locator('[data-zk="m-files-row"][data-path="reports/周报.md"]').click()
    await page.locator('.adm-action-sheet-button-item').filter({ hasText: '预览' }).click()
    await expect(page).toHaveURL(/\/m\/assistant\/files\/view\?path=/)
    await expect(page.locator('[data-zk="file-preview-markdown"]')).toContainText('本周销售周报')
    await shot(page, 'r6f-16-mobile-markdown-375')
    await page.locator('[data-action="m-preview-versions"]').click()
    await expect(page.locator('[data-zk="m-file-version"]')).toHaveCount(2)
    await shot(page, 'r6f-17-mobile-versions-375')
    await page.locator('[data-zk="m-file-version"]').nth(1).click()
    await expect(page.locator('[data-zk="m-preview-version"]')).toBeVisible()
    await expect(page.locator('[data-zk="file-preview-markdown"]')).toContainText('新增商机 2 条')
    await page.locator('[data-action="m-preview-restore"]').click()
    await page
      .locator('.adm-dialog-button')
      .filter({ hasText: /确定|确认/ })
      .click()
    await expect(page.locator('[data-zk="m-preview-version"]')).toHaveCount(0)
    expect(backend.callsOf('platform.assistant.file.restore')).toHaveLength(1)
    // 表格：横向滚动不撑破页面
    await page.goBack()
    await page.locator('[data-zk="m-files-row"][data-path="reports/明细.xlsx"]').click()
    await page.locator('.adm-action-sheet-button-item').filter({ hasText: '预览' }).click()
    await expect(page.locator('[data-zk="file-preview-table"]')).toContainText('客户1')
    const sw = await page.evaluate(() => document.documentElement.scrollWidth)
    expect(sw).toBeLessThanOrEqual(376)
    await shot(page, 'r6f-18-mobile-xlsx-375')
  })
})
