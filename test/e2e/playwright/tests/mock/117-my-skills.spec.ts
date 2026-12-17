// 第六轮 r6skill：我的技能（第 21.3.9 节，ADR-335～338；步骤门控 / 输入输出 / 经验笔记 / 状态思路参考 SOP.md）。
// 员工：空态 → 新建（就地校验 → 步骤门控 "需要我确认"）→ 试用中 → 申请分享 → 删除；团队技能只为自己停用、只读查看；
//       完成多步任务后的轻提示 "存为技能" → 自动生成草稿 → 编辑器确认保存；从对话生成失败有原因；读取失败可重试；看不到别人的技能。
// 管理员：技能管理页只看到个人技能数量与分享申请，"设为团队技能"。手机端查看 / 停用 / 删除；深色模式与 375 宽度。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installMySkills, personalSkill, teamSkill } from '../../mock/mySkills.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

test('员工新建技能：空态 → 就地校验 → 步骤门控 → 保存 → 试用中 → 申请分享 → 删除 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  // 全站一套外壳（ADR-424）：能用个人助理的员工侧栏才是 AI 侧栏（两行小图标里有 "技能"）
  await installAssistant(backend, context)
  const m = installMySkills(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/skills')
  const root = page.locator('[data-zk="my-skills-page"]')
  await expect(root.getByRole('heading', { name: '我的技能' })).toBeVisible({ timeout: 15_000 })
  await expect(root).toContainText('还没有技能')
  await expect(root).toContainText('把对话总结成技能')
  // 侧栏第二行小图标里的 "技能" 指向本页
  await expect(page.locator('[data-nav="skills"], [data-action="ai-rail-skills"]').first()).toBeVisible()
  await shot(page, 'r6skill-01-empty')

  await root.locator('[data-action="skill-create"]').first().click()
  const drawer = page.locator('.ant-drawer').filter({ has: page.locator('[data-zk="skill-editor"]') })
  await drawer.locator('[data-action="skill-save"]').click()
  await expect(drawer).toContainText('请填写名称')
  await expect(drawer).toContainText('请写清楚什么时候用')
  await expect(drawer).toContainText('请至少写一个步骤或补充指引')
  await drawer.locator('[data-zk="skill-title"]').fill('月度报销汇总')
  await drawer.locator('[data-zk="skill-when"]').fill('每月初整理上月报销时')
  await drawer.locator('[data-action="skill-add-input"]').click()
  await drawer.locator('[data-zk="skill-input"] input').first().fill('月份')
  await drawer.locator('[data-action="skill-add-step"]').click()
  await drawer.locator('[data-zk="skill-step"] input').first().fill('导出上月报销单')
  await drawer.locator('[data-action="skill-add-step"]').click()
  await drawer.locator('[data-zk="skill-step"]').nth(1).locator('input').first().fill('把汇总表发邮件给财务')
  await drawer.locator('[data-zk="skill-step"]').nth(1).locator('[data-zk="skill-step-gate"]').click()
  await page.locator('.ant-select-dropdown:visible').getByText('需要我确认').click()
  await expect(drawer.locator('[data-zk="skill-step"]').nth(1)).toHaveAttribute('data-gate', 'confirm')
  await drawer.locator('[data-action="skill-add-output"]').click()
  await drawer.locator('[data-zk="skill-output"] input').last().fill('报销汇总表')
  await shot(page, 'r6skill-02-editor')
  await drawer.locator('[data-action="skill-save"]').click()
  await expect(page.locator('.ant-message')).toContainText('已保存')
  const saved = backend.callsOf('platform.skill.mine.save').at(-1)?.args
  expect(saved).toMatchObject({
    title: '月度报销汇总',
    steps: [
      { title: '导出上月报销单', gate: 'auto' },
      { title: '把汇总表发邮件给财务', gate: 'confirm' },
    ],
    inputs: [{ name: '月份', required: true }],
    outputs: [{ kind: 'file', description: '报销汇总表' }],
  })
  const card = root.locator('[data-zk="skill-card"]')
  await expect(card).toHaveCount(1)
  await expect(card).toContainText('月度报销汇总')
  await expect(card).toContainText('还没有成功使用过')
  await expect(card).toContainText('2 个步骤')
  await expect(root).toContainText('我创建的 1 / 100')
  await expect(page.locator('body')).not.toContainText('personal-')

  // 状态：试用中
  await card.locator('[data-zk="skill-status"]').click()
  await page.locator('.ant-select-dropdown:visible [data-status="trial"]').click()
  await expect(page.locator('.ant-message')).toContainText('已改为「试用中」')
  await expect(card).toHaveAttribute('data-status', 'trial')
  expect(m.skills[0]?.status).toBe('trial')

  // 申请分享
  await card.getByRole('button', { name: /更多|More/ }).click()
  await page.locator('[data-action="skill-share"]').click()
  await expect(page.locator('.ant-message')).toContainText('管理员确认后会成为团队技能')
  await expect(card.locator('[data-zk="skill-share-requested"]')).toBeVisible()
  await shot(page, 'r6skill-03-list')

  // 删除（二次确认）
  await card.getByRole('button', { name: /更多|More/ }).click()
  await page.locator('[data-action="skill-delete"]').click()
  await page
    .locator('.ant-modal-confirm')
    .getByRole('button', { name: /确\s*定|OK/ })
    .click()
  await expect(page.locator('.ant-message')).toContainText('已删除')
  await expect(root).toContainText('还没有技能')
})

test('团队技能只为自己停用、只读查看；看不到别人的个人技能；超过 90 天的提示 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const m = installMySkills(backend)
  m.skills.push(
    teamSkill(),
    personalSkill(crm.users.sales1.id, { title: '周报整理', lastSuccessAt: '2026-06-01T00:00:00Z' }),
    personalSkill(crm.users.sales2.id, { title: '别人的技能' }),
  )
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/skills')
  const root = page.locator('[data-zk="my-skills-page"]')
  await expect(root.locator('[data-zk="skill-card"]')).toHaveCount(2, { timeout: 15_000 })
  await expect(root).not.toContainText('别人的技能')
  await expect(root.locator('[data-zk="skill-card"][data-source="mine"] [data-zk="skill-stale"]')).toBeVisible()
  const team = root.locator('[data-zk="skill-card"][data-source="team"]')
  await expect(team).toContainText('全公司')
  await team.locator('[data-action="skill-team-toggle"]').click()
  await expect(page.locator('.ant-message')).toContainText('其他同事不受影响')
  await expect(team).toHaveAttribute('data-status', 'disabled')
  expect(backend.callsOf('platform.skill.mine.set_status').at(-1)?.args).toMatchObject({ status: 'disabled' })

  // 筛选
  await root.locator('[data-zk="skill-filter"]').getByText('团队分发').click()
  await expect(root.locator('[data-zk="skill-card"]')).toHaveCount(1)
  await expect(page).toHaveURL(/tab=team/)

  // 只读查看
  await team.locator('[data-action="skill-view"]').click()
  const drawer = page.locator('.ant-drawer').filter({ has: page.locator('[data-zk="skill-editor"]') })
  await expect(drawer).toContainText('团队技能由管理员维护')
  await expect(drawer.locator('[data-action="skill-save"]')).toHaveCount(0)
  await expect(drawer.locator('[data-action="skill-add-step"]')).toHaveCount(0)
  await expect(drawer).not.toContainText('crm.contract.get')
  await shot(page, 'r6skill-04-team-view')
})

test('完成多步任务后提示 "存为技能" → 自动生成草稿 → 确认保存；"不再提示" 记住偏好 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  const m = installMySkills(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page
    .locator('[data-zk="assistant-input"]')
    .fill('用 python 计算 1 到 100 的和写到 sum.txt，然后告诉我 node 版本')
  await page.locator('[data-action="assistant-send"]').click()
  const hint = page.locator('[data-zk="skill-suggest"]')
  await expect(hint).toContainText('要把这次做法存为技能吗？', { timeout: 15_000 })
  await shot(page, 'r6skill-05-suggest')
  await hint.locator('[data-action="skill-suggest-save"]').click()
  await expect(page).toHaveURL(/\/assistant\/skills/)
  const drawer = page.locator('.ant-drawer').filter({ has: page.locator('[data-zk="skill-editor"]') })
  await expect(drawer).toContainText('这是根据对话整理的草稿', { timeout: 15_000 })
  expect(backend.callsOf('platform.skill.mine.draft').at(-1)?.args.taskIds).toHaveLength(1)
  // 不可逆步骤默认 "需要我确认"
  await expect(drawer.locator('[data-zk="skill-step"]').nth(2)).toHaveAttribute('data-gate', 'confirm')
  await shot(page, 'r6skill-06-draft')
  await drawer.locator('[data-action="skill-save"]').click()
  await expect(page.locator('[data-zk="skill-card"]')).toContainText('计算并记录结果')
  expect(m.skills).toHaveLength(1)
  expect(backend.callsOf('platform.skill.mine.save').at(-1)?.args.sourceTaskIds).toHaveLength(1)

  // 下一次：不再提示
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('再计算一次 1 到 100 的和')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="skill-suggest"]')).toBeVisible({ timeout: 15_000 })
  await page.locator('[data-action="skill-suggest-dismiss"]').click()
  await expect(page.locator('[data-zk="skill-suggest"]')).toHaveCount(0)
  await expect
    .poll(() => backend.callsOf('platform.ui.preferences.set').at(-1)?.args)
    .toEqual({ key: 'assistant.skillSuggest', value: false })
})

test('从对话生成：多选对话 → 生成失败有原因；读取失败可重试 @mock', async ({
  page,
  context,
  backend,
  crm: _crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  const m = installMySkills(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  await page.locator('[data-zk="assistant-input"]').fill('用 python 计算 1 到 100 的和')
  await page.locator('[data-action="assistant-send"]').click()
  await expect(page.locator('[data-zk="chat-entries"]')).toContainText('5050', { timeout: 15_000 })

  m.failDraft = true
  await page.goto('/assistant/skills')
  await page.locator('[data-action="skill-from-chat"]').first().click()
  const modal = page.locator('.ant-modal').filter({ has: page.locator('[data-zk="skill-draft-tabs"]') })
  await expect(modal.locator('[data-zk="skill-draft-option"]').first()).toBeVisible({ timeout: 15_000 })
  await expect(modal.locator('[data-action="skill-draft-generate"]')).toBeDisabled()
  await modal.locator('[data-zk="skill-draft-option"]').first().click()
  await modal.locator('[data-action="skill-draft-generate"]').click()
  await expect(modal.locator('[data-zk="skill-draft-error"]')).toContainText('所选对话里没有可以总结的内容')
  await shot(page, 'r6skill-07-draft-error')
  m.failDraft = false
  await modal.locator('[data-action="skill-draft-generate"]').click()
  await expect(page.locator('[data-zk="skill-draft-hint"]')).toBeVisible()
  expect(backend.callsOf('platform.skill.mine.draft').at(-1)?.args.conversationIds).toHaveLength(1)

  // 读取失败：重试
  m.failList = true
  await page.goto('/assistant/skills')
  const retry = page.getByRole('button', { name: /重\s*试/ })
  await expect(retry).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('body')).not.toContainText('unavailable')
  await shot(page, 'r6skill-08-error')
  m.failList = false
  await retry.click()
  await expect(page.locator('[data-zk="my-skills-page"]')).toContainText('还没有技能')
})

test('管理员：只看到个人技能数量与分享申请，设为团队技能 @mock', async ({ page, backend, crm, loginAs }) => {
  const m = installMySkills(backend)
  m.skills.push(
    personalSkill(crm.users.sales1.id, { shareRequestedAt: '2026-12-15T08:00:00Z' }),
    personalSkill(crm.users.sales2.id, { title: '客户回访' }),
  )
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/skills')
  const ov = page.locator('[data-zk="personal-skills-overview"]')
  await expect(ov).toContainText('2 位员工共创建了 2 个个人技能', { timeout: 15_000 })
  await expect(ov.locator('[data-zk="share-request"]')).toHaveCount(1)
  // 不显示没有申请分享的个人技能内容
  await expect(page.locator('body')).not.toContainText('客户回访')
  await shot(page, 'r6skill-09-admin')
  await ov.locator('[data-action="skill-promote"]').click()
  const dlg = page.locator('.ant-modal').filter({ has: page.locator('[data-zk="skill-promote-name"]') })
  await expect(dlg.locator('[data-zk="skill-promote-name"]')).toHaveValue(/^team-skill-/)
  await dlg.locator('[data-zk="skill-promote-name"]').fill('monthly-expense')
  await dlg.locator('[data-action="skill-promote-confirm"]').click()
  await expect(page.locator('.ant-message')).toContainText('已设为团队技能')
  await expect(ov.locator('[data-zk="share-requests-empty"]')).toBeVisible()
  expect(m.skills.some((s) => s.name === 'monthly-expense' && s.status === 'disabled')).toBe(true)
  // 管理员本人也有 "我的技能"
  await page.goto('/assistant/skills')
  await expect(page.locator('[data-zk="my-skills-page"]')).toContainText('还没有技能')
})

test('员工调用管理员接口被拒绝：技能管理页不显示概况 @mock', async ({ page, backend, crm: _crm, loginAs }) => {
  installMySkills(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/skills')
  await expect(page.locator('[data-zk="my-skills-page"]')).toBeVisible({ timeout: 15_000 })
  await expect(page.locator('[data-zk="personal-skills-overview"]')).toHaveCount(0)
  const r = await page.evaluate(async () => {
    const res = await fetch('/api/call/platform.skill.personal.overview', { method: 'POST', body: '{}' })
    return res.status
  })
  expect(r).toBe(403)
})

test('手机端：我的 → 我的技能（查看、停用、删除）；深色模式 375 宽度 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const m = installMySkills(backend)
  m.skills.push(teamSkill(), personalSkill(crm.users.sales1.id))
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/m/me')
  await page.getByText('我的技能').click()
  await expect(page).toHaveURL(/\/m\/me\/skills$/)
  const rows = page.locator('[data-zk="m-skill-row"]')
  await expect(rows).toHaveCount(2)
  await shot(page, 'r6skill-10-mobile')
  await rows.filter({ hasText: '合同审核' }).locator('[data-action="m-skill-toggle"]').click()
  await expect.poll(() => m.off.get(crm.users.sales1.id)?.size ?? 0).toBe(1)
  await rows.filter({ hasText: '月度报销汇总' }).locator('[data-action="m-skill-delete"]').click()
  await page
    .locator('.adm-dialog')
    .getByText(/确定|OK/)
    .click()
  await expect(rows).toHaveCount(1)

  // 桌面页在 375 宽度、深色模式下不溢出
  await page.goto('/assistant/skills')
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await expect(page.locator('[data-zk="skill-card"]')).toHaveCount(1, { timeout: 15_000 })
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, 'r6skill-11-dark-375')
})
