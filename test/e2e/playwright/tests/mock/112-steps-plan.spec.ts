// 步骤时间线与计划清单（第 21.3.4.3、21.3.4.4、21.3.4.6 节，ADR-327～330、367、368）：
// 员工：多步任务先出计划卡（进度 x/y）→ 回答上方一行 "处理过程 · N 步" → 展开看业务化步骤（命令用 description 作标题）、合并同类、命令与输出；
//       命令出错时步骤红色并给出退出码；任务详情时间线业务化（计划卡 + 步骤 + 相对时间，页头模型回合 / 执行步骤）；
//       手机端步骤折叠为一行摘要；深色主题可读。
// 管理员：同样是员工视角（个人助理），确认页面不出现能力 ID、英文术语。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

async function ask(page: Page, text: string) {
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

const TECH = /ui\.manifest|update_plan|search_capabilities|界面元数据|capabilityId|bash/

test('员工：计划卡、步骤摘要、合并同类与命令输出；任务详情业务化时间线 @mock', async ({
  page,
  context,
  backend,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await ask(page, '帮我巡检内存，再看看各应用页面能不能正常读取')
  const chat = page.locator('[data-zk="chat-entries"]')
  await expect(chat).toContainText('内存总量约 15.5 GB', { timeout: 15_000 })

  // 计划卡：每任务一张，完成后折叠显示进度
  const plan = chat.locator('[data-zk="chat-plan"]')
  await expect(plan).toHaveCount(1)
  await expect(plan).toContainText('已完成 3/3')
  await plan.locator('[data-action="plan-toggle"]').click()
  await expect(plan).toContainText('查看内存与交换分区用量')

  // 处理过程一行：完成后 "处理过程 · 4 步"（计划不计入步骤），在回答上方
  const steps = chat.locator('[data-zk="chat-process"]').first()
  await expect(steps).toHaveAttribute('data-status', 'done')
  await expect(steps).toHaveAttribute('data-steps', '4')
  await expect(steps.locator('[data-zk="chat-process-label"]')).toContainText('处理过程 · 4 步')
  await expect(steps).not.toContainText('查看内存用量')
  await steps.locator('[data-action="assistant-process-toggle"]').click()
  // 步骤标题用 bash 的 description，而不是原始命令（U3）
  await expect(steps).toContainText('查看内存用量与占用最多的进程')
  await expect(steps).toContainText('查看了 3 个应用的页面结构')
  await expect(chat).not.toContainText(TECH)
  // 命令详情：终端块、前 8 行 + 展开全部
  await steps.locator('[data-action="step-toggle"]').first().click()
  const term = steps.locator('[data-zk="step-command"]')
  await expect(term).toContainText('$ free -m')
  await expect(term).toContainText('Mem:')
  await expect(term).not.toContainText('进程 9')
  await term.locator('[data-action="step-output-toggle"]').click()
  await expect(term).toContainText('进程 9')
  // 合并行可展开逐条
  await steps.locator('[data-action="step-merged-toggle"]').click()
  await expect(steps.locator('[data-zk="chat-step-merged"] [data-zk="chat-tool"]')).toHaveCount(3)
  await shot(page, 'r6steps-01-chat-done-1440', true)

  // 任务详情：页头模型回合 / 执行步骤；时间线有计划卡与业务化步骤
  const taskId = await page.locator('[data-zk="chat-plan"]').locator('xpath=..').getAttribute('data-task')
  expect(taskId).toBeTruthy()
  await page.goto(`/assistant/tasks/${taskId}`)
  await expect(page.locator('[data-zk="task-step-count"]')).toContainText('4')
  const tl = page.locator('[data-zk="task-timeline"]')
  await expect(tl.locator('[data-zk="chat-plan"]')).toContainText('已完成 3/3')
  await expect(tl).toContainText('查看内存用量与占用最多的进程')
  await expect(tl).toContainText('+')
  // 任务详情里的回答按 Markdown 渲染（B13）：不出现原始记号
  await expect(tl).not.toContainText('**')
  await expect(tl).not.toContainText(TECH)
  await shot(page, 'r6steps-02-task-detail-1440', true)
})

test('员工：任务还在运行时处理过程显示当前动作，计划展开显示进行中 @mock', async ({
  page,
  context,
  backend,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await ask(page, '持续巡检服务器内存')
  const chat = page.locator('[data-zk="chat-entries"]')
  const steps = chat.locator('[data-zk="chat-process"]').first()
  await expect(steps).toHaveAttribute('data-status', 'running', { timeout: 15_000 })
  await expect(steps.locator('[data-zk="chat-process-label"]')).toContainText('正在查看内存用量与占用最多的进程…')
  await expect(steps).not.toContainText('处理过程 ·')
  // 进行中的计划固定在输入框上方（ADR-501），一行显示当前步骤；对话流里不重复
  await expect(chat.locator('[data-zk="chat-plan"]')).toHaveCount(0)
  const dockPlan = page.locator('[data-zk="dock-plan"]')
  await expect(dockPlan).toContainText('已完成 0/3')
  await expect(dockPlan).toContainText('查看内存与交换分区用量')
  await shot(page, 'r6steps-03-running-1440')
})

test('员工：命令出错时这一步标红并给出退出码（任务完成时处理过程不标红） @mock', async ({
  page,
  context,
  backend,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await ask(page, '命令出错也没关系，帮我看看内存')
  const chat = page.locator('[data-zk="chat-entries"]')
  await expect(chat).toContainText('没有 memstat 这个命令', { timeout: 15_000 })
  const steps = chat.locator('[data-zk="chat-process"]').first()
  // 任务本身完成：处理过程是 ✓ + 灰色附注，不标红（r6 复验 N3，ADR-373）；展开后失败的那一步仍标 "未成功"
  await expect(steps).toHaveAttribute('data-status', 'done')
  await expect(steps.locator('[data-zk="chat-process-retried"]')).toContainText('其中 1 步出错')
  await steps.locator('[data-action="assistant-process-toggle"]').click()
  // 没有 description：标题按主程序概括，不显示原始命令行（U3）
  await expect(steps.locator('[data-zk="chat-tool"]').first()).toContainText('运行 memstat')
  await expect(steps.locator('[data-step-state="error"]')).toContainText('未成功')
  await steps.locator('[data-action="step-toggle"]').click()
  await expect(steps.locator('[data-zk="step-exit-code"]')).toContainText('退出码 127')
  await expect(steps).toContainText('command not found')
  await shot(page, 'r6steps-04-error-1440')
})

test('手机端：处理过程折叠为一行，展开后业务化；计划卡 @mock', async ({ page, context, backend, loginAs }) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/assistant/new')
  await page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])').fill('帮我巡检内存')
  await page.locator('[data-action="m-assistant-send"]').click()
  const group = page.locator('[data-zk="m-chat-process"]').first()
  await expect(group).toContainText('处理过程 · 4 步', { timeout: 15_000 })
  // 默认折叠：不逐条平铺
  await expect(page.locator('[data-zk="m-chat-tool"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="m-chat-plan"]')).toContainText('已完成 3/3')
  await group.locator('[data-action="m-process-toggle"]').click()
  await expect(group).toContainText('查看内存用量与占用最多的进程')
  await expect(group).toContainText('查看了 3 个应用的页面结构')
  await expect(group.locator('[data-zk="m-step-command"]')).toContainText('$ free -m')
  await expect(page.locator('body')).not.toContainText(TECH)
  await shot(page, 'r6steps-05-mobile-375', true)
})

test('管理员（深色主题）：步骤与计划卡可读、无技术词 @mock', async ({ page, context, backend, loginAs }) => {
  await installAssistant(backend, context)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/assistant')
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await ask(page, '巡检内存')
  const chat = page.locator('[data-zk="chat-entries"]')
  await expect(chat).toContainText('内存总量约 15.5 GB', { timeout: 15_000 })
  await chat.locator('[data-action="plan-toggle"]').click()
  const steps = chat.locator('[data-zk="chat-process"]').first()
  await steps.locator('[data-action="assistant-process-toggle"]').click()
  await steps.locator('[data-action="step-toggle"]').first().click()
  await expect(steps.locator('[data-zk="step-command"]')).toBeVisible()
  await expect(chat).not.toContainText(TECH)
  await shot(page, 'r6steps-06-admin-dark-1440', true)
})
