// 助理文件工具（第 21.8.7 节，ADR-311～314）：员工让助理分析上传的 YAML → 对话步骤显示
// "读取 固定资产源码.yaml（第 1–2000 行，共 2368 行）"、"在工作区搜索 'depreciation'（12 处）"、"修改了 分析报告.md（+3 / −1 行）"，
// 可展开命中文件与改动差异；手机端同样。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

const ASK = '请处理我上传的文件 uploads/固定资产源码.yaml，帮我分析一下'

test('桌面：文件步骤显示业务化标题，可展开命中文件与改动差异 @mock', async ({ page, context, backend, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill(ASK)
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-assistant"]').last()).toContainText('固定资产', { timeout: 15_000 })
  const toggles = page.locator('[data-action="assistant-process-toggle"]')
  for (let i = 0; i < (await toggles.count()); i++) await toggles.nth(i).click()
  const body = page.locator('[data-zk="chat-entries"]')
  await expect(body).toContainText('读取 固定资产源码.yaml（第 1–2000 行，共 2368 行）')
  await expect(body).toContainText('读取 固定资产源码.yaml（第 2001–2368 行，共 2368 行）')
  await expect(body).toContainText("在工作区搜索 'depreciation'（12 处）")
  await expect(body).toContainText('修改了 分析报告.md（+3 / −1 行）')
  // 不出现工具名
  await expect(body).not.toContainText('read_file')
  await expect(body).not.toContainText('edit_file')
  await body.locator('[data-zk="chat-file-hits"] summary').click()
  await expect(body.locator('[data-zk="chat-file-hits"]')).toContainText('reports/折旧说明.md')
  await body.locator('[data-zk="chat-file-diff"] summary').click()
  const diff = body.locator('[data-zk="chat-file-diff"]')
  await expect(diff).toContainText('+- 采用年限平均法，残值率 5%')
  await expect(diff).toContainText('-待补充')
  await expect(diff).not.toContainText('+++ b/')
  await shot(page, 'r5ftools-chat-file-steps-1440')
})

test('手机端：文件步骤同样业务化，可展开改动 @mock', async ({ page, context, backend, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 760 })
  await loginAs('sales1')
  await page.goto('/m/assistant/new')
  await page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])').fill(ASK)
  await page.locator('[data-action="m-assistant-send"]').click()
  // 手机端处理过程默认折叠为一行（ADR-330、367）：逐组展开
  const toggles = page.locator('[data-action="m-process-toggle"]')
  await expect(toggles.first()).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="m-chat-entry"][data-kind="assistant"]').last()).toBeVisible({ timeout: 15_000 })
  for (let i = 0; i < (await toggles.count()); i++) await toggles.nth(i).click()
  const steps = page.locator('[data-zk="m-chat-tool"]')
  await expect(steps.filter({ hasText: '读取 固定资产源码.yaml（第 1–2000 行，共 2368 行）' })).toBeVisible({
    timeout: 15_000,
  })
  await expect(steps.filter({ hasText: "在工作区搜索 'depreciation'（12 处）" })).toBeVisible()
  const edit = steps.filter({ hasText: '修改了 分析报告.md（+3 / −1 行）' })
  await expect(edit).toBeVisible()
  await edit.locator('[data-zk="m-chat-file-diff"] summary').click()
  await expect(edit.locator('[data-zk="m-chat-file-diff"]')).toContainText('电子设备 3 年')
  await shot(page, 'r5ftools-mobile-file-steps-375', true)
})
