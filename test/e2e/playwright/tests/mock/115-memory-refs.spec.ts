// 第六轮 r6memory：记忆管理页（ADR-345）+ 输入框 / @ # 引用（ADR-346）+ 记忆合并提示（ADR-344）。
// 员工：/ 技能与指令、@ 记录、# 文件 → 标签 → 发送带 refs；键盘上下 / 回车 / Esc；助理电脑未开启时 # 给说明。
// 记忆页：空态不显示 "全部清除"（B10）、类别筛选与时间分组、自动记忆开关、出错可重试；对话中 "已更新记忆" 可撤销恢复。
// 手机端：/m/me/memory 与对话页 @ / # 按钮。深色模式、375 宽度截图。管理员本人也能使用记忆页，管理端只有数量。
import type { Page } from '@playwright/test'
import { installAdminAssistant } from '../../mock/adminAssistant.ts'
import { installAssistant } from '../../mock/assistant.ts'
import { ApiFailure } from '../../mock/backend.ts'
import { installPersona } from '../../mock/persona.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage: false })
}

const FILES = [{ path: 'uploads/合同.docx', content: '合同正文', mime: 'application/msword' }]

test('输入框引用：/ 技能、@ 记录、# 文件 → 标签 → 发送带 refs @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context, { files: FILES })
  // / 技能读 "我的技能"（platform.skill.mine.list，r6skill ADR-336）
  backend.on('platform.skill.mine.list', () => ({
    items: [{ id: 's1', name: 'weekly_report', title: '写周报', when: '写周报时', status: 'enabled', source: 'team' }],
    mineCount: 0,
    mineLimit: 100,
  }))
  backend.on('platform.search', (a) => ({
    results: String(a.query).includes('张三')
      ? [
          {
            app: 'crm',
            appTitle: '客户关系管理',
            object: 'customer',
            objectTitle: '客户',
            id: 'c-1',
            title: '张三',
            snippet: '',
            score: 1,
          },
        ]
      : [],
    partial: false,
    skipped: [],
  }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  const input = page.locator('[data-zk="assistant-input"]')
  const picker = page.locator('[data-zk="assistant-ref-picker"]')

  // / ：常用指令 + 技能；↑ 循环到最后一项（技能），回车选中
  await input.pressSequentially('/')
  await expect(picker).toBeVisible()
  await expect(picker).toContainText('常用指令')
  await expect(picker.locator('[data-group="skill"]')).toHaveText(/写周报/)
  await shot(page, 'r6mem-01-slash')
  await input.press('ArrowUp')
  await expect(picker.locator('[data-group="skill"]')).toHaveAttribute('aria-selected', 'true')
  await input.press('Enter')
  await expect(picker).toHaveCount(0)
  await expect(page.locator('[data-zk="assistant-ref-chip"][data-type="skill"]')).toHaveText(/写周报/)
  await expect(input).toHaveValue('')
  expect(backend.callsOf('platform.assistant.personal.chat')).toHaveLength(0)

  // / 常用指令：插入文字模板
  await input.pressSequentially('/')
  await page.locator('[data-action="assistant-ref-option"][data-key="cmd:remember"]').click()
  await expect(input).toHaveValue('记住：')
  await input.fill('')

  // @ ：输入两个字后搜记录；回车选中
  await input.pressSequentially('@张三')
  await expect(picker.locator('[data-group="record"]')).toHaveText(/张三.*客户关系管理 · 客户/)
  await shot(page, 'r6mem-02-at-record')
  await input.press('Enter')
  await expect(page.locator('[data-zk="assistant-ref-chip"][data-type="record"]')).toHaveText(/张三/)
  await expect(input).toHaveValue('')

  // # ：Esc 关闭弹层，保留已输入的文字
  await input.pressSequentially('#')
  await expect(picker).toBeVisible()
  await input.press('Escape')
  await expect(picker).toHaveCount(0)
  await expect(input).toHaveValue('#')
  await input.pressSequentially('合同')
  await expect(picker).toBeVisible()
  await page.locator('[data-action="assistant-ref-option"][data-key="file:uploads/合同.docx"]').click()
  await expect(page.locator('[data-zk="assistant-ref-chip"]')).toHaveCount(3)

  // 发送：refs 作为结构化上下文；标签清空；助理回答复述引用
  await input.pressSequentially('看看这个客户最近怎么样')
  await shot(page, 'r6mem-03-chips')
  await input.press('Enter')
  const call = backend.callsOf('platform.assistant.personal.chat')[0]
  expect(call?.args).toMatchObject({
    message: '看看这个客户最近怎么样',
    refs: [
      { type: 'skill', name: 'weekly_report', label: '写周报' },
      { type: 'record', app: 'crm', object: 'customer', id: 'c-1', label: '张三' },
      { type: 'file', path: 'uploads/合同.docx', label: '合同.docx' },
    ],
  })
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('我看了你引用的：写周报、张三、合同.docx', {
    timeout: 15_000,
  })
  await expect(page.locator('[data-zk="assistant-ref-chip"]')).toHaveCount(0)
  await expect(page.locator('body')).not.toContainText('weekly_report')
})

test('输入框引用的空态与助理电脑未开启 @mock', async ({ page, context, backend, loginAs }) => {
  await installAssistant(backend, context, { runtimeOff: true })
  backend.on('platform.skill.mine.list', () => ({ items: [], mineCount: 0, mineLimit: 100 }))
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  const input = page.locator('[data-zk="assistant-input"]')
  await input.pressSequentially('#')
  await expect(page.locator('[data-zk="assistant-ref-picker"]')).toContainText('助理电脑未开启')
  await input.fill('')
  await input.pressSequentially('/没有这个')
  await expect(page.locator('[data-zk="assistant-ref-empty"]')).toHaveText('没有找到技能或指令')
  // 邮箱里的 @ 不触发
  await input.fill('')
  await input.pressSequentially('发到 a@b.com')
  await expect(page.locator('[data-zk="assistant-ref-picker"]')).toHaveCount(0)
})

test('记忆页：空态无 "全部清除"、新增、类别筛选与时间分组、自动记忆开关 @mock', async ({
  page,
  context,
  backend,
  loginAs,
}) => {
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  const me = backend.users.get('sales1')?.id ?? ''
  await page.goto('/assistant/memory')
  await expect(page.locator('[data-zk="assistant-memory-page"]')).toContainText('助理还没有记住什么')
  await expect(page.locator('[data-action="assistant-memory-more"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="assistant-memory-auto"]')).toContainText('自动记忆')
  await shot(page, 'r6mem-04-memory-empty')

  // 新增一条事实、一条偏好；再放一条较早的
  await page.locator('[data-action="assistant-memory-add"]').click()
  await page.locator('[data-zk="assistant-memory-add-input"]').fill('我负责华东区')
  await page.locator('[data-action="assistant-memory-add-save"]').click()
  await page.locator('[data-action="assistant-memory-add"]').click()
  await page.locator('[data-zk="assistant-memory-add-form"]').getByText('偏好').click()
  await page.locator('[data-zk="assistant-memory-add-input"]').fill('回答先给结论')
  await page.locator('[data-action="assistant-memory-add-save"]').click()
  persona.memories.push({
    id: 'old-1',
    userId: me,
    kind: 'fact',
    content: '去年负责西北区',
    source: 'conversation',
    createdAt: '2026-10-01T02:00:00Z',
    updatedAt: '2026-10-01T02:00:00Z',
  })
  await page.reload()
  const rows = page.locator('[data-zk="assistant-memory-row"]')
  await expect(rows).toHaveCount(3)
  await expect(page.locator('[data-zk="assistant-memory-group"][data-group="today"]')).toContainText('今天')
  await expect(page.locator('[data-zk="assistant-memory-group"][data-group="earlier"]')).toContainText('去年负责西北区')
  await expect(page.locator('[data-action="assistant-memory-more"]')).toBeVisible()
  await shot(page, 'r6mem-05-memory-list')
  // 类别筛选
  await page.locator('[data-zk="assistant-memory-filter"]').getByText('偏好').click()
  await expect(rows).toHaveCount(1)
  await expect(rows.first()).toContainText('回答先给结论')
  await page.locator('[data-zk="assistant-memory-filter"]').getByText('全部').click()
  await expect(rows).toHaveCount(3)

  // 自动记忆开关
  await page.locator('[data-action="assistant-memory-auto"]').click()
  await expect(page.getByText('已关闭自动记忆')).toBeVisible()
  await expect(page.locator('[data-zk="assistant-memory-auto"]')).toContainText('只有你明确说')
  expect(persona.profiles.get(me)?.memoryAuto).toBe(false)
  expect(backend.callsOf('platform.agent.profile.update').at(-1)?.args).toMatchObject({ memoryAuto: false })
})

test('对话中 "已更新记忆"：显示原内容，撤销即恢复；"管理" 直达记忆页 @mock', async ({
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
  const input = page.locator('[data-zk="assistant-input"]')
  await input.fill('记住：我负责华东区')
  await input.press('Enter')
  await expect(page.locator('[data-zk="chat-memory-saved"]').first()).toContainText('已记住：我负责华东区', {
    timeout: 15_000,
  })
  await input.fill('记住：我负责华东区和华南区')
  await input.press('Enter')
  const note = page.locator('[data-zk="chat-memory-saved"][data-state="updated"]')
  await expect(note).toContainText('已更新记忆：我负责华东区和华南区', { timeout: 15_000 })
  await expect(note).toContainText('原来是：我负责华东区')
  expect(persona.memories.filter((m) => m.kind !== 'daily')).toHaveLength(1)
  await shot(page, 'r6mem-06-memory-updated')
  await note.locator('[data-action="chat-memory-undo"]').click()
  await expect(page.locator('[data-zk="chat-memory-saved"]').last()).toContainText('已恢复为原来的内容')
  expect(persona.memories[0]?.content).toBe('我负责华东区')
  await page.locator('[data-action="chat-memory-view"]').last().click()
  await expect(page).toHaveURL(/\/assistant\/memory$/)
})

test('记忆页读取失败：业务化错误提示，可重试 @mock', async ({ page, context, backend, loginAs }) => {
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  let fail = true
  backend.on('platform.agent.memory.list', () => {
    if (fail) throw new ApiFailure(503, 'unavailable', '服务暂时不可用')
    return { items: persona.memories, total: persona.memories.length }
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/memory')
  const retry = page.getByRole('button', { name: /重\s*试/ })
  await expect(retry).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('body')).not.toContainText('unavailable')
  await shot(page, 'r6mem-07-memory-error')
  fail = false
  await retry.click()
  await expect(page.locator('[data-zk="assistant-memory-page"]')).toContainText('助理还没有记住什么')
})

test('深色模式与 375 宽度：记忆页与引用弹层 @mock', async ({ page, context, backend, crm: _crm, loginAs }) => {
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  const me = () => backend.users.get('sales1')?.id ?? ''
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  persona.save(me(), '我负责华东区')
  await page.goto('/assistant/memory')
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await expect(page.locator('[data-zk="assistant-memory-row"]')).toHaveCount(1)
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, 'r6mem-08-memory-dark-375')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').pressSequentially('@')
  await expect(page.locator('[data-zk="assistant-ref-picker"]')).toBeVisible()
  await shot(page, 'r6mem-09-picker-dark')
})

test('手机端：我的 → 助理记得什么；对话页 @ 按钮引用应用 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  await page.setViewportSize({ width: 375, height: 760 })
  await loginAs('sales1')
  await page.goto('/m/me')
  await page.getByText('助理记得什么').click()
  await expect(page).toHaveURL(/\/m\/me\/memory$/)
  await expect(page.locator('[data-zk="m-memory"]')).toContainText('助理还没有记住什么')
  await expect(page.locator('[data-action="m-memory-clear"]')).toHaveCount(0)
  await page.locator('[data-action="m-memory-add"]').click()
  await page.locator('[data-zk="m-memory-editor"]').getByRole('textbox').fill('我负责华东区')
  await page.locator('[data-action="m-memory-save"]').click()
  await expect(page.locator('[data-zk="m-memory-row"]')).toHaveCount(1)
  await expect(page.locator('[data-action="m-memory-clear"]')).toBeVisible()
  await shot(page, 'r6mem-10-mobile-memory')

  await page.goto('/m/assistant/new')
  await page.locator('[data-action="m-ref-at"]').click()
  await expect(page.locator('[data-zk="m-ref-picker"]')).toBeVisible()
  await page.locator('[data-action="m-ref-option"][data-key="app:crm"]').click()
  await expect(page.locator('[data-zk="m-ref-chip"]')).toHaveText(/客户关系管理/)
  await page.locator('[data-zk="m-assistant-input"]').getByRole('textbox').fill('这个应用里有多少客户')
  await shot(page, 'r6mem-11-mobile-refs')
  await page.locator('[data-action="m-assistant-send"]').click()
  await expect
    .poll(() => backend.callsOf('platform.assistant.personal.chat')[0]?.args.refs)
    .toEqual([{ type: 'app', app: 'crm', label: '客户关系管理' }])
})

test('管理员：本人记忆页可用；管理端只看到数量 @mock', async ({ page, context, backend, loginAs }) => {
  installAdminAssistant(backend)
  const persona = installPersona(backend)
  await installAssistant(backend, context, { persona })
  persona.save(backend.users.get('sales1')?.id ?? '', '我负责华东区')
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/assistant/memory')
  await expect(page.locator('[data-zk="assistant-memory-page"]')).toContainText('助理还没有记住什么')
  await expect(page.locator('[data-action="assistant-memory-more"]')).toHaveCount(0)
  await page.goto('/admin/assistant')
  const card = page.locator('[data-zk="persona-policy"]')
  await card.scrollIntoViewIfNeeded()
  await expect(card.locator('[data-zk="persona-stat-longterm"]')).toContainText('1')
  await expect(card).not.toContainText('华东区')
})
