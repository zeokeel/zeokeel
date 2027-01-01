// 真实模型「一句话新建应用」（本地/手动）：应用构建者登录 /new，输入业务需求，等待真实模型分批生成、
// 自动修复、全部接受提议，并在预览里看到对象、表单、列表与流程。只通过浏览器界面操作。
import type { Page } from '@playwright/test'
import { ConfirmPanel, LoginPage } from '../../pages/index.ts'
import { liveEnabled, liveUser } from '../../support/live.ts'
import { expect, realTest as test } from '../../support/real.ts'

const REQUIREMENT =
  '我需要一个设备报修管理应用：员工提交报修单，填写设备名称、故障描述、紧急程度与期望完成日期；维修人员接单并填写维修记录；主管审批后关闭。'

async function answerQuestions(page: Page): Promise<boolean> {
  const card = page.locator('[data-zk="answer-card"]').first()
  if ((await card.count()) === 0 || !(await card.isVisible())) return false
  const command = card.locator('[data-zk="answer-command"]')
  if ((await command.count()) > 0 && (await command.first().isVisible())) return false
  const inputs = card.locator('[data-zk="answer-question"] input')
  const n = await inputs.count()
  for (let i = 0; i < n; i++) await inputs.nth(i).fill('请按合理默认直接完成，不要追问。')
  await card.locator('[data-action="answer-submit"]').click()
  return true
}

test.describe('真实模型应用构建', () => {
  test('一句话新建设备报修应用：真实模型生成提议 → 全部接受 → 预览 @real', async ({ page, baseURL }) => {
    test.skip(!liveEnabled, '需要 ZEOKEEL_E2E_LIVE_MODEL=1')
    const user = liveUser('mgr')
    test.skip(!user, '缺少测试账号 mgr（.env）')
    if (!user) return
    test.setTimeout(900_000)
    void baseURL

    await page.setViewportSize({ width: 1440, height: 900 })
    const login = new LoginPage(page)
    await login.goto('/new')
    await login.login(user.username, user.password)
    await expect(page).toHaveURL(/\/new$/)

    const key = `fix${Date.now().toString(36).slice(-5)}`
    const describe = page.locator('[data-zk="describe"]')
    await describe.getByLabel('需求描述').fill(REQUIREMENT)
    await describe.locator('[data-zk="identity-advanced"] summary').click()
    await describe.getByLabel('应用名称').fill('设备报修')
    await describe.getByLabel('应用标识').fill(key)
    await describe.locator('[data-action="create"]').click()
    const confirm = page.getByRole('dialog', { name: '确认操作' })
    const generating = page.locator('[data-page="new-app"][data-step="1"]')
    await expect(confirm.or(generating)).toBeVisible({ timeout: 30_000 })
    if (await confirm.isVisible()) await new ConfirmPanel(page, confirm).approve()

    await expect(page).toHaveURL(new RegExp(`[?&]app=${key}`), { timeout: 120_000 })
    await expect(generating).toBeVisible({ timeout: 30_000 })

    // 真实模型可能需要多轮分批提交与自动修复；若它追问则用界面回答框回答。等待最终的提议卡片。
    const proposed = page.locator('[data-part="proposal"]').last()
    const deadline = Date.now() + 780_000
    let answered = 0
    for (;;) {
      if ((await proposed.count()) > 0 && (await proposed.first().isVisible())) {
        const accept = proposed.locator('[data-action="accept"]').first()
        if ((await accept.count()) > 0 && (await accept.isVisible())) break
      }
      const failed = page.getByText(/生成失败|无法生成|模型调用失败/).first()
      if ((await failed.count()) > 0 && (await failed.isVisible())) {
        throw new Error(`应用生成失败：${(await failed.innerText()).slice(0, 500)}`)
      }
      if (answered < 5 && (await answerQuestions(page))) {
        answered++
        await page.waitForTimeout(1200)
        continue
      }
      if (Date.now() > deadline) throw new Error('等待真实模型生成应用超时（13 分钟）')
      await page.waitForTimeout(1500)
    }

    const accept = proposed.locator('[data-action="accept"]').first()
    await expect(accept).toHaveText(/全部接受/)
    await accept.click()
    await expect(proposed.getByText(/已全部接受/)).toBeVisible({ timeout: 60_000 })

    const next = page.getByRole('button', { name: '下一步：预览' })
    await expect(next).toBeEnabled({ timeout: 60_000 })
    await next.click()
    await expect(page.locator('[data-page="new-app"][data-step="2"]')).toBeVisible({ timeout: 60_000 })
    const tabs = page.locator('[data-zk="draft-preview"]')
    for (const name of ['对象关系图', '表单预览', '列表预览', '流程图']) {
      await expect(tabs.getByRole('tab', { name })).toBeVisible({ timeout: 30_000 })
    }
    await expect(tabs.getByText(/报修/).first()).toBeVisible({ timeout: 30_000 })
  })
})
