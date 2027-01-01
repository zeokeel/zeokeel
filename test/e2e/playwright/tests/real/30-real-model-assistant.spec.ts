// 真实模型的界面端到端用例（本地/手动，模型由部署的管理员在 AI 模型页配置；不写死地址与密钥）。
// 只在显式开启时运行：ZEOKEEL_E2E_LIVE_MODEL=1，且提供测试账号（ZEOKEEL_EVAL_USER_ALICE / ..._PASSWORD）。
// 注意：本文件只通过浏览器操作（登录、点击、输入、上传），不调用内部函数；断言以界面和最终文件为准。
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import type { Locator, Page } from '@playwright/test'
import { LoginPage } from '../../pages/index.ts'
import { expect, realTest as test } from '../../support/real.ts'

const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
const adminPass = process.env.ZEOKEEL_E2E_ADMIN_PASSWORD ?? ''
const live = process.env.ZEOKEEL_E2E_LIVE_MODEL === '1'
const modelName = process.env.ZEOKEEL_LLM_MODEL ?? ''

const fixture = (name: string) => fileURLToPath(new URL(`../../fixtures/office/${name}`, import.meta.url))

async function newPageFor(page: Page, baseURL: string): Promise<void> {
  void baseURL
  await page.setViewportSize({ width: 1440, height: 900 })
}

async function sendMessage(page: Page, message: string): Promise<void> {
  await page.locator('[data-zk="assistant-input"]').fill(message)
  await page.locator('[data-action="assistant-send"]').click()
}

/**
 * 等助理的最后一条回复：正文出现、光标消失、思考/等待状态消失，且 check 成立。
 * 状态通过界面的流式元素判断（不是服务端 API）。
 */
async function waitAssistant(page: Page, check: (text: string) => boolean, label: string, timeout = 300_000): Promise<string> {
  const deadline = Date.now() + timeout
  let last = ''
  while (Date.now() < deadline) {
    const caret = await page.locator('[data-zk="chat-assistant-caret"]').count()
    const waiting = await page.locator('[data-zk="assistant-thinking"]').count()
    const bubbles = page.locator('[data-zk="chat-assistant"], [data-zk="chat-result"]')
    const n = await bubbles.count()
    if (n > 0) {
      last = (await bubbles.nth(n - 1).innerText()).trim()
      if (caret === 0 && waiting === 0 && last !== '' && check(last)) return last
    }
    await page.waitForTimeout(500)
  }
  throw new Error(`等待助理回复超时（${label}）：最后内容：${last.slice(0, 500)}`)
}

async function newConversation(page: Page): Promise<void> {
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="assistant-input"]')).toBeVisible({ timeout: 30_000 })
}

async function uploadAndAsk(page: Page, sourceName: string, uploadName: string, mimeType: string, message: string): Promise<void> {
  await page.locator('[data-zk="assistant-upload-input"]').setInputFiles({
    name: uploadName,
    mimeType,
    buffer: readFileSync(fixture(sourceName)),
  })
  await expect(
    page.locator('[data-zk="assistant-attachment"][data-status="done"]').filter({ hasText: uploadName }),
  ).toBeVisible({ timeout: 60_000 })
  await sendMessage(page, message)
}

test.describe('真实模型界面走查', () => {
  test.skip(!live, '需要 ZEOKEEL_E2E_LIVE_MODEL=1（真实模型已配置的本地部署）')

  test('管理员模型页：真实模型连接测试与上下文窗口配置 @real', async ({ page, baseURL }) => {
    test.setTimeout(180_000)
    await newPageFor(page, baseURL ?? '')
    await new LoginPage(page).goto('/admin/models')
    await new LoginPage(page).login(adminUser, adminPass)
    await expect(page).toHaveURL(/\/admin\/models$/)

    const root = page.locator('[data-page="admin-ai"]')
    await expect(root).toBeVisible({ timeout: 30_000 })
    const row = root.locator('[data-zk="ai-model-row"][data-default="true"]')
    await expect(row).toBeVisible({ timeout: 30_000 })
    if (modelName) await expect(row).toContainText(modelName)

    await row.locator('[data-action="ai-model-edit"]').click()
    const dialog = page.locator('.ant-modal').filter({ has: page.locator('[data-zk="ai-model-dialog"]') })
    await expect(dialog).toBeVisible()
    const wantWindow = process.env.ZEOKEEL_E2E_EXPECT_CONTEXT_WINDOW
    if (wantWindow) await expect(dialog.locator('#aim-contextWindow')).toHaveValue(wantWindow)

    // 测试连接走真实模型（平台服务端经出站客户端访问），只断言连接成功，不要求模型必须回复某个词
    await dialog.locator('[data-action="ai-model-dialog-test"]').click()
    const result = dialog.locator('[data-zk="ai-test-result"]')
    await expect(result).toHaveAttribute('data-ok', 'true', { timeout: 120_000 })
    await expect(result).toContainText('连接成功')
    // 推理模型会先输出思考内容再输出正文：连接测试要能显示模型回复，不能只有“连接成功”和空的“回复：”
    await expect(result, '推理模型也应返回非空正文回复').toContainText(/回复：\s*\S/)

    await dialog.getByRole('button', { name: '取消' }).click()
    await expect(dialog).toBeHidden()
  })

  test('员工对话：真实模型回答与刷新保留 @real', async ({ page, baseURL }) => {
    test.setTimeout(300_000)
    const username = process.env.ZEOKEEL_EVAL_USER_ALICE
    const password = process.env.ZEOKEEL_EVAL_USER_ALICE_PASSWORD
    test.skip(!username || !password, '缺少 ZEOKEEL_EVAL_USER_ALICE / ..._PASSWORD')
    if (!username || !password) return
    await newPageFor(page, baseURL ?? '')
    await new LoginPage(page).goto('/assistant')
    await new LoginPage(page).login(username, password)
    await expect(page.locator('[data-zk="assistant-input"]')).toBeVisible({ timeout: 30_000 })

    await sendMessage(page, '请直接回答：1+1 等于几？只回答数字，不要提问，不要调用工具。')
    await expect(page).toHaveURL(/\/assistant\/c\/[^/]+$/, { timeout: 30_000 })
    const reply = await waitAssistant(page, (text) => text.includes('2'), '1+1')
    expect(reply).not.toMatch(/platform\.[a-z]+\.[a-z]/)

    // 刷新后仍保留本轮问答（服务端持久化，界面重建）
    await page.reload()
    await expect(page.locator('[data-zk="chat-user"]').first()).toContainText('1+1')
    await expect(page.locator('[data-zk="chat-assistant"], [data-zk="chat-result"]').last()).toContainText('2')
  })

  test('员工文件工具：新建工作区文件并出现在“我的文件” @real', async ({ page, baseURL }) => {
    test.setTimeout(300_000)
    const username = process.env.ZEOKEEL_EVAL_USER_ALICE
    const password = process.env.ZEOKEEL_EVAL_USER_ALICE_PASSWORD
    test.skip(!username || !password, '缺少 ZEOKEEL_EVAL_USER_ALICE / ..._PASSWORD')
    if (!username || !password) return
    await newPageFor(page, baseURL ?? '')
    await new LoginPage(page).goto('/assistant')
    await new LoginPage(page).login(username, password)
    await expect(page.locator('[data-zk="assistant-input"]')).toBeVisible({ timeout: 30_000 })
    await newConversation(page)

    const mdName = `真实模型评测-${Date.now().toString(36)}.md`
    await sendMessage(
      page,
      `请在本会话工作区创建文件 outputs/${mdName}，内容写“真实模型评测通过”，完成后回复：已创建。不要提问。`,
    )
    await waitAssistant(page, (text) => text.includes('已创建') || text.includes(mdName), '写文件')

    // 最终结果以界面文件列表为准（不是只相信助理的自述）
    await page.goto('/assistant/files')
    await expect(page.locator('[data-zk="assistant-files-page"]')).toBeVisible({ timeout: 30_000 })
    await expect(page.locator('[data-zk="files-row"][data-path="outputs/' + mdName + '"]')).toBeVisible({
      timeout: 60_000,
    })
  })

  test('员工 Office 文件：上传 Excel / Word 后由真实模型读取并总结 @real', async ({ page, baseURL }) => {
    test.setTimeout(420_000)
    const username = process.env.ZEOKEEL_EVAL_USER_ALICE
    const password = process.env.ZEOKEEL_EVAL_USER_ALICE_PASSWORD
    test.skip(!username || !password, '缺少 ZEOKEEL_EVAL_USER_ALICE / ..._PASSWORD')
    if (!username || !password) return
    await newPageFor(page, baseURL ?? '')
    await new LoginPage(page).goto('/assistant')
    await new LoginPage(page).login(username, password)
    await expect(page.locator('[data-zk="assistant-input"]')).toBeVisible({ timeout: 30_000 })

    const stamp = Date.now().toString(36).slice(-5)
    const xlsxName = `销售数据-${stamp}.xlsx`
    await newConversation(page)
    await uploadAndAsk(
      page,
      '销售数据.xlsx',
      xlsxName,
      'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
      `请读取上传的${xlsxName}，告诉我金额最高的客户和金额。只回答客户名与数字，不要提问。`,
    )
    await expect(page.locator('[data-zk="chat-user-attachments"]')).toBeVisible({ timeout: 30_000 })
    const xlsxReply = await waitAssistant(
      page,
      (text) => text.includes('乙公司') && /1[,，]?200[,，]?000|120\s*万/.test(text),
      'Excel 读取',
    )
    expect(xlsxReply).toContain('乙公司')

    const docxName = `项目计划-${stamp}.docx`
    await newConversation(page)
    await uploadAndAsk(
      page,
      '项目计划.docx',
      docxName,
      'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
      `请读取上传的${docxName}，告诉我项目代号和负责人。只回答这两个信息，不要提问。`,
    )
    const docxReply = await waitAssistant(
      page,
      (text) => text.includes('蓝鲸') && text.includes('李四'),
      'Word 读取',
    )
    expect(docxReply).toContain('蓝鲸')
    expect(docxReply).toContain('李四')
  })
})
