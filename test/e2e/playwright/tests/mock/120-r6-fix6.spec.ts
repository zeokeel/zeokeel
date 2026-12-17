// r6 复验修复包 fix6（ADR-373、374；修 r6-rewalk N1、N3、N6、N7）：
// 员工：技能步骤确认卡说清 "哪个技能、第几步、做什么"，不露出 skill / step / summary 与内部标识；
//       等确认时停止，侧栏 "待我处理" 角标立即更新；
//       任务成功但中间有一步失败：处理过程仍是 ✓，失败只作灰色附注 "其中 1 步出错（fix8 X6 改为中性措辞）"；操作栏是任务总时长 "共 N 秒"。
// 手机 375 与深色模式同样检查。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installMySkills, personalSkill } from '../../mock/mySkills.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png` })
}

const STEPS = ['统计质数个数', '统计孪生质数', '统计区间分布', '生成图表', '写报告', '交付报告'].map((title) => ({
  title,
  gate: title === '交付报告' ? ('confirm' as const) : ('auto' as const),
}))

for (const v of [
  { name: '桌面', width: 1440, height: 900, dark: false },
  { name: '深色 1440', width: 1440, height: 900, dark: true },
]) {
  test(`员工（${v.name}）：技能步骤确认卡业务化；等确认时停止，待我处理角标立即更新 @mock`, async ({
    page,
    context,
    backend,
    crm,
    loginAs,
  }) => {
    await installAssistant(backend, context)
    installMySkills(backend, {
      skills: [
        personalSkill(crm.users.sales1.id, { name: 'personal-24b52a5238fe', title: '质数统计报告', steps: STEPS }),
      ],
    })
    // 待我处理：本对话的确认 + 1 件待办；停止后只剩待办（N7）
    backend.on('platform.me.pending', () => {
      const waiting = backend.callsOf('platform.agent.task.cancel').length === 0 ? 1 : 0
      return {
        total: waiting + 1,
        assistant: { count: 0, items: [] },
        confirmations: { count: waiting, items: [] },
        todos: { count: 1, approvals: 1, items: [] },
        browser: { count: 0 },
      }
    })
    if (v.dark) backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
    await page.setViewportSize({ width: v.width, height: v.height })
    await loginAs('sales1')
    await page.goto('/assistant')
    await page.locator('[data-zk="assistant-input"]').fill('按质数报告技能做一份报告')
    await page.locator('[data-action="assistant-send"]').click()

    const card = page.locator('[data-zk="assistant-confirm-card"]')
    await expect(card.locator('[data-zk="assistant-confirm-hint"]')).toHaveText(
      '技能「质数统计报告」执行到第 6 步，需要你确认后继续。',
      { timeout: 15_000 },
    )
    const params = card.locator('[data-section="params"]')
    await expect(params).toContainText('技能')
    await expect(params).toContainText('质数统计报告')
    await expect(params).toContainText('第 6 步：交付报告')
    await expect(params).toContainText('说明')
    await expect(card).not.toContainText('personal-24b52a5238fe')
    await expect(card).not.toContainText('修改数据')
    for (const raw of ['skill', 'step', 'summary'])
      await expect(params.getByRole('cell', { name: raw, exact: true })).toHaveCount(0)
    if (v.dark) await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')

    const count = page.locator('[data-zk="ai-pending-count"]')
    await expect(count).toHaveText('2')
    await shot(page, `fix6-01-skill-confirm-${v.dark ? 'dark' : 'light'}-1440`)

    // N7：等确认时停止 → 角标立即变为 1（不等 30 秒轮询，也不用刷新）
    await page.locator('[data-action="assistant-stop"]').click()
    await expect.poll(() => backend.callsOf('platform.agent.task.cancel').length).toBe(1)
    await expect(count).toHaveText('1', { timeout: 3_000 })
    await expect(page.locator('[data-zk="assistant-waiting-resolved"]')).toHaveAttribute('data-abandoned', 'true')
    await shot(page, `fix6-02-stopped-badge-${v.dark ? 'dark' : 'light'}-1440`)
  })
}

test('员工：任务成功但中间一步失败——处理过程 ✓ + 灰色 "其中 1 步出错"，操作栏 "共 N 秒" @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('检查文档环境，重试一步也没关系')
  await page.locator('[data-action="assistant-send"]').click()
  const proc = page.locator('[data-zk="chat-process"]').last()
  await expect(proc).toHaveAttribute('data-status', 'done', { timeout: 15_000 })
  await expect(proc.locator('[data-zk="chat-process-retried"]')).toHaveText('· 其中 1 步出错')
  await expect(proc).not.toContainText('未成功')
  await expect(proc.locator('.anticon-exclamation-circle')).toHaveCount(0)
  await expect(page.locator('[data-zk="msg-duration"]').last()).toContainText('共')
  await expect(page.locator('[data-zk="chat-entries"]')).not.toContainText('用时')
  // 展开后仍能看到失败的那一步（如实记录）
  await proc.locator('[data-action="assistant-process-toggle"]').click()
  await expect(proc).toContainText('检查 python-docx 是否可用')
  await expect(proc).toContainText('改用 python3 检查 python-docx')
  await shot(page, 'fix6-03-retried-1440')
})

test('手机 375（深色）：处理过程灰色附注；技能步骤确认页业务化 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  installMySkills(backend, {
    skills: [
      personalSkill(crm.users.sales1.id, { name: 'personal-24b52a5238fe', title: '质数统计报告', steps: STEPS }),
    ],
  })
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/assistant/new')
  const input = page.locator('[data-zk="m-assistant-input"] textarea:not([aria-hidden])')
  await input.fill('检查文档环境，重试一步也没关系')
  await page.locator('[data-action="m-assistant-send"]').click()
  const proc = page.locator('[data-zk="m-chat-process"]').last()
  await expect(proc).toHaveAttribute('data-status', 'done', { timeout: 15_000 })
  await expect(proc.locator('[data-zk="m-process-retried"]')).toContainText('其中 1 步出错')
  await expect(proc).not.toContainText('未成功')
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await page.evaluate(() => window.scrollTo(0, 0))
  await shot(page, 'fix6-04-m-retried-dark-375')

  await input.fill('按质数报告技能做一份报告')
  await page.locator('[data-action="m-assistant-send"]').click()
  await page.locator('[data-action="m-go-confirm"]').click({ timeout: 15_000 })
  const confirm = page.locator('.m-confirm')
  await expect(confirm).toContainText('技能「质数统计报告」执行到第 6 步，需要你确认后继续。', { timeout: 15_000 })
  await expect(confirm).toContainText('第 6 步：交付报告')
  await expect(confirm).toContainText('质数统计报告')
  await expect(confirm).not.toContainText('personal-24b52a5238fe')
  await expect(confirm.locator('[data-param="skill"]')).not.toContainText(/^skill/)
  await shot(page, 'fix6-05-m-skill-confirm-dark-375')
})
