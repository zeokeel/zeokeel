// 助理人设与记忆（第 21.14 节，ADR-256～259）：
// 员工：顶栏助理头像打开设置 → 改名字、头像、守则（组织守则只读）→ 首屏问候用新名字 →
// 对话里 "记住：我负责华东区" 出现 "已记住" 与撤销 → 新对话问 "我负责哪个区" 能答出 → "助理记得什么" 页查看、编辑、删除、清除；
// 撤销后助理不再记得；关闭记忆后页面提示可重新开启。
// 管理员：/admin/assistant 设置默认名字与组织守则，统计只有数量。
import type { Page } from '@playwright/test'
import { installAdminAssistant } from '../../mock/adminAssistant.ts'
import { installAssistant } from '../../mock/assistant.ts'
import { installPersona } from '../../mock/persona.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

async function send(page: Page, text: string) {
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

test('设置助理名字与守则 → 记住一件事 → 新对话能答出 → 记忆页管理 @mock', async ({
  page,
  context,
  backend,
  loginAs,
}) => {
  const persona = installPersona(backend)
  persona.policy.orgGuidelines = '不得对外发送客户数据'
  await installAssistant(backend, context, { persona })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')

  // 1) 首屏：默认名字自我介绍
  await expect(page.locator('[data-zk="ai-agent-intro"]')).toHaveText('我是小舟，今天想让我帮你做什么？')

  // 2) 顶栏助理按钮 → 设置抽屉：组织守则只读；改名字、头像、守则
  await page.locator('[data-action="assistant-settings-open"]').click()
  const drawer = page.locator('.zk-assistant-settings')
  await expect(drawer.locator('[data-zk="assistant-org-guidelines"]')).toHaveText('不得对外发送客户数据')
  await drawer.locator('[data-zk="assistant-name-input"]').fill('阿福')
  await drawer.locator('[data-action="assistant-avatar-pick"][data-avatar="robot"]').click()
  await drawer.locator('[data-zk="assistant-guidelines-input"]').fill('金额用万元\n发邮件前先给我看')
  await shot(page, '01-settings-drawer')
  await drawer.locator('[data-action="assistant-settings-save"]').click()
  await expect(page.getByText('已保存')).toBeVisible()
  await expect(drawer).toBeHidden()
  await expect(page.locator('[data-zk="ai-agent-intro"]')).toHaveText('我是阿福，今天想让我帮你做什么？')
  await expect(page.locator('[data-zk="assistant-empty"] [data-zk="agent-avatar"]')).toHaveAttribute(
    'data-avatar',
    'robot',
  )
  expect(persona.profiles.get(backend.users.get('sales1')?.id ?? '')?.guidelines).toBe('金额用万元\n发邮件前先给我看')

  // 3) 告诉助理一件事：对话里出现 "已记住" 与撤销（不折叠进步骤）
  await send(page, '记住：我负责华东区')
  const saved = page.locator('[data-zk="chat-memory-saved"]')
  await expect(saved).toContainText('已记住：我负责华东区', { timeout: 15_000 })
  await expect(saved.locator('[data-action="chat-memory-undo"]')).toBeVisible()
  await expect(page.locator('body')).not.toContainText('memory_save')
  await shot(page, '02-memory-saved')

  // 4) 新对话：问 "我负责哪个区" 能答出
  await page.goto('/assistant')
  await send(page, '我负责哪个区？')
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('我负责华东区', { timeout: 15_000 })
  await shot(page, '03-new-chat-recall')

  // 5) 助理记得什么：来源标记、编辑、新增、删除
  await page.goto('/assistant/memory')
  const rows = page.locator('[data-zk="assistant-memory-row"]')
  await expect(rows).toHaveCount(1)
  await expect(rows.first()).toContainText('对话中记住')
  await expect(rows.first()).toContainText('我负责华东区')
  await rows.first().locator('[data-action="assistant-memory-edit"]').click()
  await page.locator('[data-zk="assistant-memory-edit-input"]').fill('我负责华东区和华南区')
  await page.locator('[data-action="assistant-memory-edit-save"]').click()
  await expect(rows.first()).toContainText('你写的')
  await expect(rows.first()).toContainText('我负责华东区和华南区')
  await page.locator('[data-action="assistant-memory-add"]').click()
  await page.locator('[data-zk="assistant-memory-add-input"]').fill('周报发给王经理')
  await page.locator('[data-action="assistant-memory-add-save"]').click()
  await expect(rows).toHaveCount(2)
  await shot(page, '04-memory-page')
  await rows.filter({ hasText: '周报' }).locator('[data-action="assistant-memory-delete"]').click()
  // 危险操作：对话框 + 红色确认按钮（ADR-480）
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()
  await expect(rows).toHaveCount(1)

  // 6) 全部清除（收在 "⋯" 菜单里，二次确认，ADR-345）
  await page.locator('[data-action="assistant-memory-more"]').click()
  await page.locator('[data-action="assistant-memory-clear"]').click()
  await expect(page.getByText('长期记忆和工作日志都会被删除，不可恢复。')).toBeVisible()
  await page.locator('[data-action="assistant-memory-clear-ok"]').click()
  await expect(page.locator('[data-zk="assistant-memory-page"]')).toContainText('助理还没有记住什么')
  expect(persona.memories).toHaveLength(0)
  // 没有任何记忆时不再提供 "全部清除"（B10）
  await expect(page.locator('[data-action="assistant-memory-more"]')).toHaveCount(0)
})

test('撤销 "已记住" → 助理不再记得；关闭记忆后可在记忆页重新开启 @mock', async ({
  page,
  context,
  backend,
  loginAs,
}) => {
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await send(page, '记住：我负责华东区')
  const saved = page.locator('[data-zk="chat-memory-saved"]')
  await saved.locator('[data-action="chat-memory-undo"]').click({ timeout: 15_000 })
  await expect(saved).toHaveAttribute('data-state', 'undone')
  await expect(saved).toContainText('已撤销')
  expect(persona.memories).toHaveLength(0)

  // 关闭记忆
  await page.locator('[data-action="assistant-settings-open"]').click()
  await page.locator('[data-action="assistant-memory-toggle"]').click()
  await page.locator('[data-action="assistant-settings-save"]').click()
  await page.goto('/assistant/memory')
  await expect(page.locator('[data-zk="assistant-memory-off"]')).toBeVisible()
  await shot(page, '05-memory-off')
  await page.locator('[data-action="assistant-memory-on"]').click()
  await expect(page.locator('[data-zk="assistant-memory-off"]')).toHaveCount(0)
})

test('375 宽度：设置抽屉与记忆页不溢出 @mock', async ({ page, context, backend, loginAs }) => {
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  persona.save(backend.users.get('sales1')?.id ?? '', '我负责华东区')
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/assistant/memory')
  await expect(page.locator('[data-zk="assistant-memory-row"]')).toHaveCount(1)
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
  // 窄屏：助理设置入口在侧栏抽屉底部（ADR-287）
  await page.locator('[data-action^="sider-"]').click()
  await page.locator('[data-action="assistant-settings-open"]').click()
  await expect(page.locator('.zk-assistant-settings [data-zk="assistant-name-input"]')).toBeVisible()
  await shot(page, '06-settings-375')
})

test('管理员：默认名字与组织守则；记忆只有数量 @mock', async ({ page, backend, loginAs }) => {
  installAdminAssistant(backend)
  const persona = installPersona(backend)
  persona.save(backend.users.get('sales1')?.id ?? 'u', '我负责华东区')
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/assistant')
  const card = page.locator('[data-zk="persona-policy"]')
  await card.scrollIntoViewIfNeeded()
  await expect(card.locator('[data-zk="persona-stat-longterm"]')).toContainText('1')
  await expect(card).not.toContainText('华东区')
  await card.locator('[data-zk="persona-default-name"]').fill('小帆')
  await card.locator('[data-zk="persona-org-guidelines"]').fill('不得对外发送客户数据')
  await card.locator('[data-action="persona-policy-save"]').click()
  await expect(page.getByText('已保存')).toBeVisible()
  expect(persona.policy).toMatchObject({ defaultName: '小帆', orgGuidelines: '不得对外发送客户数据' })
  await shot(page, '07-admin-persona')
})
