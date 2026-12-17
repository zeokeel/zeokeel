// 第六轮 r6ws（ADR-359～362）：工作区整理。"我的文件"默认隐藏助理过程文件（显示全部 / 一键清理 / 升级后一次性整理提示）；
// 对话里交付的文件立即出现、过程文件折叠成一行、长输出"查看完整输出"；手机端与深色模式；出错与空数据。
// ZEOKEEL_E2E_SHOTS_DIR 设置时保存截图（走查用）。
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { ApiFailure } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
async function shot(page: Page, name: string, fullPage = false) {
  if (!SHOTS) return
  mkdirSync(SHOTS, { recursive: true })
  await animationsSettled(page)
  await page.screenshot({ path: join(SHOTS, `${name}.png`), fullPage })
}

const C = '0193a5c0-0000-7000-8000-00000000c001'
const FILES = [
  { path: 'outputs/月度汇总.xlsx', content: 'xlsx', mime: 'application/octet-stream', role: 'deliverable' as const },
  { path: 'reports/周报.md', content: '# 周报\n', mime: 'text/markdown' },
  {
    path: `.zeokeel/work/${C}/tmp_merge.csv`,
    content: '客户\n甲\n',
    mime: 'text/csv',
    role: 'process' as const,
  },
  { path: 'step1_clean.py', content: 'print(1)\n', mime: 'text/x-python', role: 'process' as const, legacy: true },
  { path: 'tmp_rows.json', content: '[]', mime: 'application/json', role: 'process' as const, legacy: true },
]

const rows = (page: Page) => page.locator('[data-zk="files-table"] [data-zk="files-row"]')

test.describe('工作区整理：助理过程文件不再污染"我的文件" @mock', () => {
  test('默认只列常规文件；显示全部后带"过程文件"标签，可一键清理 @mock', async ({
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
    await expect(rows(page)).toHaveCount(2)
    const bar = page.locator('[data-zk="files-process-bar"]')
    await expect(bar).toContainText('已隐藏 3 个助理过程文件')
    // 升级后的一次性提示：只说明、不删除
    const hint = page.locator('[data-zk="files-tidy-hint"]')
    await expect(hint).toContainText('没有删除')
    await shot(page, 'r6ws-01-files-default-1440')

    await hint.locator('[data-action="files-tidy-review"]').click()
    await expect(rows(page)).toHaveCount(5)
    await expect(page.locator('[data-zk="file-role-process"]')).toHaveCount(3)
    await expect(hint).toHaveCount(0)
    // 草稿区不露出内部路径与对话编号，用业务说法
    await expect(page.locator('[data-zk="files-table"]')).not.toContainText('.zeokeel')
    await expect(page.locator('[data-zk="files-table"]')).toContainText('助理草稿区')
    await shot(page, 'r6ws-02-files-show-all-1440')

    await bar.locator('[data-action="files-clean-process"]').click()
    await page.locator('[data-action="files-clean-process-confirm"]').click()
    await expect(page.getByText('已删除 3 个过程文件')).toBeVisible()
    await expect(rows(page)).toHaveCount(2)
    expect(backend.callsOf('platform.assistant.file.delete').map((c) => c.args.path)).toEqual([
      `.zeokeel/work/${C}/tmp_merge.csv`,
      'step1_clean.py',
      'tmp_rows.json',
    ])
    // 提示关掉后刷新不再出现
    await page.reload()
    await expect(rows(page)).toHaveCount(2)
    await expect(page.locator('[data-zk="files-tidy-hint"]')).toHaveCount(0)
  })

  test('清理时部分失败：如实告知成功与失败数 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context, { files: FILES })
    backend.on('platform.assistant.file.delete', (a) => {
      if (a.path === 'step1_clean.py') throw new ApiFailure(409, 'conflict', '文件正在使用')
      return { path: a.path, deleted: true }
    })
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs('sales1')
    await page.goto('/assistant/files')
    await page.locator('[data-action="files-show-all"]').click()
    await page.locator('[data-action="files-clean-process"]').click()
    await page.locator('[data-action="files-clean-process-confirm"]').click()
    await expect(page.getByText('已删除 2 个，还有 1 个没删掉')).toBeVisible()
    await shot(page, 'r6ws-03-clean-partial-1440')
  })

  test('空数据：没有文件时是引导空态，不出现整理条 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
    await installAssistant(backend, context, { files: [] })
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs('sales1')
    await page.goto('/assistant/files')
    await expect(page.locator('[data-zk="files-process-bar"]')).toHaveCount(0)
    await expect(page.locator('[data-zk="files-tidy-hint"]')).toHaveCount(0)
    await shot(page, 'r6ws-04-files-empty-1440')
  })

  test('对话：交付文件立即出现，过程文件折叠成一行，长输出可查看完整内容 @mock', async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context, { files: [] })
    await page.setViewportSize({ width: 1440, height: 900 })
    await loginAs('sales1')
    await page.goto('/assistant')
    await page.locator('[data-zk="assistant-input"]').fill('帮我整理客户名单，去掉重复的')
    await page.locator('[data-action="assistant-send"]').click()
    const files = page.locator('[data-zk="assistant-task-files"]').first()
    await expect(files).toContainText('客户名单（整理后）.csv')
    await expect(files).not.toContainText('clean_step1.csv')
    const fold = files.locator('[data-action="task-files-process"]')
    await expect(fold).toContainText('另有 3 个过程文件')
    await shot(page, 'r6ws-05-chat-files-1440')
    await fold.click()
    await expect(files).toContainText('clean_step1.csv')
    await expect(files).toContainText('dedupe.py')

    const steps = page.locator('[data-zk="chat-process"]').first()
    await steps.locator('[data-action="assistant-process-toggle"]').click()
    await expect(steps).toContainText('交给你：客户名单（整理后）.csv')
    await steps.locator('[data-action="step-toggle"]').first().click()
    const full = steps.locator('[data-action="step-full-output"]')
    await expect(full).toContainText('查看完整输出')
    await shot(page, 'r6ws-06-chat-steps-1440', true)
    await full.click()
    const drawer = page.locator('[data-zk="file-preview-drawer"]')
    await expect(drawer).toContainText('第 400 行')
    await expect(page.locator('body')).not.toContainText('.zeokeel')
    await shot(page, 'r6ws-07-full-output-1440')
  })

  test('手机端 + 深色模式：默认隐藏、显示全部、不横向溢出 @mock', async ({
    page,
    context,
    backend,
    crm: _crm,
    loginAs,
  }) => {
    await installAssistant(backend, context, { files: FILES })
    backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
    await page.setViewportSize({ width: 375, height: 812 })
    await loginAs('sales1')
    await page.goto('/m/assistant/files')
    await expect(page.locator('[data-zk="m-files-row"]')).toHaveCount(2)
    await expect(page.locator('[data-zk="m-files-process-bar"]')).toContainText('已隐藏 3 个助理过程文件')
    await expect(page.locator('[data-zk="m-files-tidy-hint"]')).toBeVisible()
    await shot(page, 'r6ws-08-mobile-default-375')
    await page.locator('[data-action="m-files-show-all"]').click()
    await expect(page.locator('[data-zk="m-files-row"]')).toHaveCount(5)
    await expect(page.locator('[data-zk="m-file-role-process"]')).toHaveCount(3)
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    expect(overflow).toBeLessThanOrEqual(1)
    await shot(page, 'r6ws-09-mobile-show-all-375')

    // 桌面深色
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/assistant/files')
    await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
    await page.locator('[data-action="files-show-all"]').click()
    await expect(page.locator('[data-zk="file-role-process"]')).toHaveCount(3)
    await shot(page, 'r6ws-10-files-dark-1440')
  })
})
