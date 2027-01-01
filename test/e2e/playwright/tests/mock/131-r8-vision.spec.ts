// 第八轮 r8vision（ADR-431、432）：输入框里的图片与文件统一为附件卡片（缩略图 / 图标 + 名称 + 大小，可删除），
// 回形针、粘贴截图、拖拽都能添加；正文不再插入 uploads/ 路径；发送时作为结构化附件，已发送消息也显示附件卡片，刷新后仍在。
// 当前模型不能看图时提示 "只能读取文件信息"；能看图时超过 5 张提示其余按文件处理。深色与 375 宽自查截图。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR
async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

// 1×1 PNG
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
)

/** 在元素上派发带文件的粘贴 / 拖放事件（浏览器里的 DataTransfer）。 */
async function dispatchFiles(page: Page, selector: string, type: 'paste' | 'drop', name: string) {
  await page.evaluate(
    ({ selector, type, name, b64 }) => {
      const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))
      const dt = new DataTransfer()
      dt.items.add(new File([bytes], name, { type: 'image/png' }))
      const el = document.querySelector(selector) as HTMLElement
      const ev =
        type === 'paste'
          ? new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true })
          : new DragEvent('drop', { dataTransfer: dt, bubbles: true, cancelable: true })
      el.dispatchEvent(ev)
    },
    { selector, type, name, b64: PNG.toString('base64') },
  )
}

test('桌面：附件卡片（选择 / 粘贴 / 拖拽）→ 发送结构化附件 → 气泡显示卡片，刷新仍在；不能看图时提示 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context, { personal: { available: true, seesImages: false } })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  const input = page.locator('[data-zk="assistant-input"]')
  await expect(input).toBeVisible()
  await page.locator('[data-zk="assistant-upload-input"]').setInputFiles([
    { name: '报价单.csv', mimeType: 'text/csv', buffer: Buffer.from('a,b\n1,2\n') },
    { name: '截图.png', mimeType: 'image/png', buffer: PNG },
  ])
  const cards = page.locator('[data-zk="assistant-attachments"] [data-zk="assistant-attachment"]')
  await expect(cards).toHaveCount(2)
  await expect(cards.filter({ hasText: '报价单.csv' })).toHaveAttribute('data-status', 'done')
  await expect(page.locator('[data-zk="assistant-attachment"][data-kind="image"] img')).toHaveCount(1)
  await expect(page.locator('[data-zk="assistant-attachment-hint"]')).toContainText(
    '当前模型不能直接看图，助理只能读取文件信息',
  )
  await expect(input).toHaveValue('')
  // 粘贴截图、拖拽图片
  await dispatchFiles(page, '[data-zk="assistant-input"]', 'paste', '粘贴.png')
  await dispatchFiles(page, '.zk-ai-composer', 'drop', '拖入.png')
  await expect(cards).toHaveCount(4)
  await expect(input).toHaveValue('')
  // 删除一个
  await cards.filter({ hasText: '拖入.png' }).locator('[data-action="assistant-attachment-remove"]').click()
  await expect(cards).toHaveCount(3)
  await shot(page, 'r8v-01-composer-cards-1440')

  await input.fill('帮我看看这些')
  await page.locator('[data-action="assistant-send"]').click()
  const user = page.locator('[data-zk="chat-user-attachments"]')
  await expect(user).toBeVisible()
  await expect(user.locator('[data-action="assistant-attachment-open"]')).toHaveCount(3)
  await expect(page.locator('[data-zk="assistant-attachments"]')).toHaveCount(0)
  const args = backend.callsOf('platform.assistant.personal.chat').at(-1)?.args
  expect(args).toMatchObject({
    message: '帮我看看这些',
    attachments: [
      { path: 'uploads/报价单.csv', name: '报价单.csv' },
      { path: 'uploads/截图.png', name: '截图.png' },
      { path: 'uploads/粘贴.png', name: '粘贴.png' },
    ],
  })
  await expect(page.locator('[data-zk="chat-user"]')).not.toContainText('uploads/')
  await shot(page, 'r8v-02-sent-1440')

  // 刷新：以服务端为准重建，附件卡片仍在
  await page.reload()
  await expect(page.locator('[data-zk="chat-user-attachments"] [data-action="assistant-attachment-open"]')).toHaveCount(
    3,
  )
  // 点开附件打开预览侧栏
  await page.locator('[data-zk="chat-user-attachments"] [data-action="assistant-attachment-open"]').first().click()
  await expect(page.locator('.ant-drawer')).toContainText('报价单.csv')
})

test('能看图：超过 5 张提示其余按文件处理；只发附件也能发送；深色 375 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context, { personal: { available: true, seesImages: true } })
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page
    .locator('[data-zk="assistant-upload-input"]')
    .setInputFiles(
      ['1', '2', '3', '4', '5', '6'].map((n) => ({ name: `图${n}.png`, mimeType: 'image/png', buffer: PNG })),
    )
  await expect(page.locator('[data-zk="assistant-attachment"][data-status="done"]')).toHaveCount(6)
  await expect(page.locator('[data-zk="assistant-attachment-hint"]')).toContainText(
    '最多 5 张图片会直接给助理看，其余按文件处理',
  )
  // 窄屏里附件卡两列排布，且输入区与发送键仍在首屏，不把发送前的主要操作挤出视口
  const boxes = await page.locator('[data-zk="assistant-attachment"]').evaluateAll((els) =>
    els.map((el) => {
      const r = el.getBoundingClientRect()
      return { x: r.x, y: r.y, w: r.width }
    }),
  )
  expect(boxes.length).toBe(6)
  expect(boxes[0]?.y).toBe(boxes[1]?.y)
  expect((boxes[0]?.w ?? 0) < 220).toBe(true)
  const sendBox = await page.locator('[data-action="assistant-send"]').boundingBox()
  expect(sendBox && sendBox.y + sendBox.height).toBeLessThanOrEqual(812)
  await shot(page, 'r8v-03-many-images-dark-375')
  const send = page.locator('[data-action="assistant-send"]')
  await expect(send).toBeEnabled()
  await send.click()
  await expect(page.locator('[data-zk="chat-user-attachments"]')).toBeVisible()
  expect(backend.callsOf('platform.assistant.personal.chat').at(-1)?.args).toMatchObject({ message: '' })
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth)
  expect(overflow).toBe(false)
  await shot(page, 'r8v-04-sent-dark-375')
})
