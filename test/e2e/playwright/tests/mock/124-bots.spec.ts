// 企业机器人（第 23 章 5.7.5，ADR-391～396）：
// 管理员：空态 → 新建向导（基本信息必填校验 → 绑定知识库与可见范围提示 → 渠道：服务号缺凭据引导、开启飞书 → 试用：流式回答带引用、赞、
//   没查到回复提示语）→ 启用并完成 → 详情：对话记录、没答上来的问题补进知识库、用量；面向外部再提醒；手机宽度与深色模式。
// 知识库管理员：在知识库里看到绑定的机器人与「待补充的问题」并能补进本库；不能打开企业机器人管理页。
import type { Page } from '@playwright/test'
import { installBots } from '../../mock/bots.ts'
import { installKB, sampleKB } from '../../mock/kb.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/bots-${name}.png`, fullPage })
}

test('管理员：新建向导、渠道、试用、启用，详情里处理没答上来的问题 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const kb = installKB(backend, { kbs: [sampleKB([crm.users.manager.id], [])] })
  const bots = installBots(backend, kb, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/integrations/bots')

  // 1) 空态
  await expect(page.getByText('还没有企业机器人')).toBeVisible({ timeout: 15_000 })
  await shot(page, '01-empty')

  // 2) 向导第一步：名称必填
  await page.locator('[data-action="bot-create"]').first().click()
  await expect(page).toHaveURL(/\/admin\/integrations\/bots\/new$/)
  await page.getByRole('button', { name: '下一步' }).click()
  await expect(page.getByText('请填写名称')).toBeVisible()
  await page.locator('[data-field="name"]').fill('销售答疑')
  await page.locator('[data-field="intro"]').fill('回答报价与合同问题')
  await shot(page, '02-basic')
  await page.getByRole('button', { name: '下一步' }).click()

  // 3) 绑定知识库：选中后出现可见范围提示
  await expect(page.locator('[data-zk="bot-kb-none"]')).toBeVisible()
  await page.locator('[data-kb="销售手册"] .ant-checkbox-input').check()
  await expect(page.getByText('这些内容对所有能找到这个机器人的人可见')).toBeVisible()
  await expect(page.locator('[data-zk="bot-kb-external"]')).toHaveCount(0)
  await shot(page, '03-kbs')
  await page.getByRole('button', { name: '保存并继续' }).click()

  // 4) 渠道：服务号的凭据直接在渠道里填（用户追加 3）；飞书说明用登录方式里的应用凭据，开启并选应用
  await expect(page.locator('[data-zk="bot-channels"]')).toBeVisible()
  const mp = page.locator('[data-zk="bot-channel"][data-kind="mp"]')
  const cred = mp.locator('[data-zk="bot-channel-cred"]')
  await expect(cred).toContainText('未填写')
  await expect(cred.locator('[data-action="bot-channel-cred-save"]')).toBeDisabled()
  await cred.locator('[data-field="credId"]').fill('wx-demo')
  await cred.locator('[data-field="credSecret"]').fill('mp-secret')
  await cred.locator('[data-action="bot-channel-cred-save"]').click()
  await expect(cred).toContainText('已填写')
  await expect(cred).toContainText('AppID：wx-demo')
  expect(backend.callsOf('platform.enterprise_app.save').at(-1)?.args).toMatchObject({
    kind: 'wechat_mp',
    appId: 'wx-demo',
    secret: 'mp-secret',
  })
  const feishu = page.locator('[data-zk="bot-channel"][data-kind="feishu"]')
  await expect(feishu.locator('[data-zk="bot-channel-cred-note"]')).toContainText('使用飞书登录的应用凭据')
  await feishu.locator('[data-action="bot-channel-toggle"]').click()
  await expect(feishu.locator('[data-action="bot-channel-save"]')).toBeDisabled()
  await expect(feishu).toContainText('请选择使用的应用')
  await feishu.locator('.ant-select').click()
  await page.locator('.ant-select-item-option').filter({ hasText: '飞书（总部）' }).click()
  await feishu.locator('[data-action="bot-channel-save"]').click()
  await expect(feishu).toContainText('连接中')
  await shot(page, '04-channels', true)
  await page.getByRole('button', { name: '下一步' }).click()

  // 5) 试用：流式回答带引用；赞；没查到时回复提示语
  const trial = page.locator('[data-zk="bot-trial"]')
  await expect(trial).toContainText('机器人还没有启用')
  await trial.locator('[data-field="bot-trial-input"]').fill('标准版多少钱？')
  await trial.locator('[data-action="bot-trial-send"]').click()
  const first = trial.locator('[data-answer]').first()
  await expect(first).toContainText('根据「标准报价」')
  await expect(first.locator('[data-zk="bot-citations"] a')).toHaveAttribute('href', /\/assistant\/knowledge\/.+page=/)
  await first.locator('[data-action="bot-feedback-up"]').click()
  await expect.poll(() => bots.messages.find((m) => m.role === 'assistant')?.feedback).toBe(1)
  await trial.locator('[data-field="bot-trial-input"]').fill('食堂几点开门？')
  await trial.locator('[data-field="bot-trial-input"]').press('Enter')
  const second = trial.locator('[data-answer]').nth(1)
  await expect(second).toContainText('这个问题我暂时没有查到答案')
  await expect(second).toContainText('没查到答案')
  await shot(page, '05-trial')
  await page.getByRole('button', { name: '启用并完成' }).click()

  // 6) 详情：已启用；对话记录；没答上来的问题补进知识库
  await expect(page).toHaveURL(/\/admin\/integrations\/bots\/[0-9a-f-]+$/)
  await expect(page.locator('[data-zk="bot-detail"]')).toContainText('已启用')
  expect(bots.bots[0]?.enabled).toBe(true)
  await page.getByRole('tab', { name: '对话记录' }).click()
  await expect(page.locator('[data-zk="bot-conversations"]')).toContainText('网页试用')
  await page.locator('[data-zk="bot-conversations"] tbody tr.ant-table-row').first().click()
  await expect(page.locator('[data-zk="bot-conversation"]')).toContainText('食堂几点开门')
  await shot(page, '06-conversation')
  await page.keyboard.press('Escape')
  await page.getByRole('tab', { name: '没答上来的问题' }).click()
  const gap = page.locator('[data-zk="bot-gap"]').filter({ hasText: '食堂几点开门' })
  await expect(gap).toContainText('没查到')
  await gap.locator('[data-action="bot-gap-convert"]').click()
  await page.locator('[data-action="bot-gap-convert-ok"]').click()
  await expect(page.getByText('请写上答案')).toBeVisible()
  await page.locator('[data-field="gap-text"]').fill('问：食堂几点开门？\n答：工作日 11:30 开门。')
  await shot(page, '07-convert')
  await page.locator('[data-action="bot-gap-convert-ok"]').click()
  await expect(page.getByText('已导入，知识库正在整理')).toBeVisible()
  await expect(page.locator('[data-zk="bot-gap"]')).toHaveCount(0)
  expect(kb.kbs[0]?.sources.some((s) => s.text.includes('11:30'))).toBe(true)

  // 7) 用量
  await page.getByRole('tab', { name: '用量' }).click()
  await expect(page.locator('[data-zk="bot-usage"]')).toContainText('答复率')
  await expect(page.locator('[data-zk="bot-usage"]')).toContainText('50%')
  await shot(page, '08-usage')

  // 8) 改为面向外部：知识库处再提醒一次
  await page.getByRole('tab', { name: '配置' }).click()
  await page.locator('[data-field="audience"]').getByText('外部（客户、访客）').click()
  await expect(page.locator('[data-zk="bot-kb-external"]')).toBeVisible()
  await shot(page, '09-external', true)

  // 9) 列表：显示渠道与提问
  await page.goto('/admin/integrations/bots')
  const row = page.locator('[data-bot="销售答疑"]')
  await expect(row).toContainText('飞书')
  await shot(page, '10-list')

  // 10) 手机宽度 + 深色模式
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await page.goto(`/admin/integrations/bots/${bots.bots[0]?.id}?tab=trial`)
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await expect(page.locator('[data-zk="bot-trial"]')).toBeVisible()
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, '11-narrow-dark', true)
})

test('知识库管理员：在知识库里处理机器人没答上来的问题；不能打开企业机器人管理 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const sample = sampleKB([crm.users.manager.id], [])
  const kb = installKB(backend, { kbs: [sample] })
  const bots = installBots(backend, kb, context)
  const at = new Date().toISOString()
  bots.bots.push({
    id: '0193aaaa-0000-7000-8000-000000000001',
    name: '销售答疑',
    avatar: '',
    intro: '',
    greeting: '',
    persona: '',
    modelKey: '',
    fallbackText: '没查到',
    audience: 'external',
    enabled: true,
    kbIds: [sample.id],
    channels: [],
    createdAt: at,
    updatedAt: at,
  })
  bots.conversations.push({
    id: 'c1',
    botId: bots.bots[0]?.id ?? '',
    channel: 'web',
    peer: 'visitor',
    createdAt: at,
    lastAt: at,
  })
  bots.messages.push({
    id: 'g1',
    conversationId: 'c1',
    botId: bots.bots[0]?.id ?? '',
    channel: 'web',
    role: 'assistant',
    content: '没查到',
    question: '可以开发票吗？',
    citations: [],
    answered: false,
    error: '',
    feedback: 0,
    gapStatus: 'open',
    createdAt: at,
  })
  await page.setViewportSize({ width: 1280, height: 860 })
  await loginAs('manager1')

  // 机器人管理页：没有权限
  await page.goto('/admin/integrations/bots')
  await expect(page.getByText('你没有权限访问这个页面')).toBeVisible({ timeout: 15_000 })
  expect(backend.callsOf('platform.bot.list')).toHaveLength(0)
  await shot(page, '20-kbadmin-denied')

  // 知识库设置里看到绑定的机器人
  await page.goto(`/assistant/knowledge/${sample.id}?tab=settings`)
  const section = page.locator('[data-zk="kb-bots"]')
  await expect(section).toContainText('销售答疑')
  await expect(section).toContainText('面向外部')
  await shot(page, '21-kbadmin-settings')

  // 待补充的问题：补进本库
  await page.getByRole('tab', { name: '待补充的问题' }).click()
  const gap = page.locator('[data-zk="bot-gap"]').filter({ hasText: '可以开发票吗' })
  await expect(gap).toContainText('来自 销售答疑')
  await gap.locator('[data-action="bot-gap-convert"]').click()
  await page.locator('[data-field="gap-text"]').fill('问：可以开发票吗？\n答：可以，付款后 3 个工作日内开具。')
  await shot(page, '22-kbadmin-convert')
  await page.locator('[data-action="bot-gap-convert-ok"]').click()
  await expect(page.getByText('已导入，知识库正在整理')).toBeVisible()
  expect(bots.messages[0]?.gapStatus).toBe('converted')
  expect(sample.sources.some((s) => s.text.includes('3 个工作日'))).toBe(true)
})
