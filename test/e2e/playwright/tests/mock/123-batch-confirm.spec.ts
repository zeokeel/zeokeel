// 批量确认卡（第 23.5.7.4 节，ADR-387、388）：员工在确认页看到一批 12 人的群发——名单前 3 人可展开、正文折叠可看全文、
// 差异高亮、会话内免确认勾选；"全部发送" 后显示 "已发送 N / 12" 进度，结束后列出失败的并可 "重试失败的"；
// "修改" 在卡内写要求交还助理；手机端（/m/confirm）、375 宽与深色模式无横向溢出。
import type { Page } from '@playwright/test'
import type { MockBackend } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

const NAMES = ['张三', '李四', '王五', '赵六', '钱七', '孙八', '周九', '吴十', '郑一', '冯二', '陈三', '褚四']
const MAIN =
  '各位好，周五 15:00 的评审会改到周六上午 10:00，地点不变，请大家相互转告。会议材料我会在周五晚上之前发到群里，请提前看一下，有冲突的同事请提前和我说一声。'

interface BatchState {
  status: string
  decidedVia?: string
  items: { status: string; error?: string }[]
  decides: Record<string, unknown>[]
  retries: number
  /** approve 之后每次查看推进几项（模拟逐项执行）。 */
  step: number
}

/** installBatch 用与真实后端 batchView 相同的结构模拟一条批量确认（internal/platform/confirm_batch.go）。 */
function installBatch(backend: MockBackend, id: string): BatchState {
  const st: BatchState = {
    status: 'pending',
    items: NAMES.map(() => ({ status: 'pending' })),
    decides: [],
    retries: 0,
    step: 4,
  }
  const advance = () => {
    if (st.status !== 'approved') return
    let n = st.step
    for (const [i, it] of st.items.entries()) {
      if (n === 0) break
      if (it.status !== 'pending') continue
      if (i === 1 && st.retries === 0) Object.assign(it, { status: 'failed', error: '对方不在通讯录里' })
      else it.status = 'done'
      n--
    }
    if (st.items.every((it) => it.status !== 'pending')) {
      st.status = st.items.some((it) => it.status === 'done') ? 'executed' : 'failed'
    }
  }
  backend.on('platform.confirmation.view', (a) => {
    if (String(a.id) !== id) throw new Error('unknown')
    const view = {
      id,
      status: st.status,
      kind: 'batch',
      ...(st.decidedVia ? { decidedVia: st.decidedVia } : {}),
      capabilityId: 'platform.batch.connector_send',
      title: '通过飞书发送 12 条消息',
      app: '',
      clientId: 'agent',
      clientName: '助理',
      risk: 'medium',
      requiresReauth: false,
      reauthRequired: false,
      args: {},
      createdAt: '2026-12-16T09:00:00Z',
      expiresAt: new Date(Date.now() + 8 * 3600_000).toISOString(),
      batch: {
        action: '发送',
        total: NAMES.length,
        mainContent: MAIN,
        differCount: 1,
        identity: '以你本人的名义发送',
        note: '飞书以本人身份发出的消息不能撤回',
        ruleAvailable: true,
        ruleLabel: '飞书 · 张三等 12 人',
        items: NAMES.map((n, i) => ({
          index: i,
          target: n,
          content: i === 2 ? `王五你好，${MAIN.slice(4)}` : MAIN,
          differs: i === 2,
          ...(i === 2 ? { diff: '称呼不同' } : {}),
          ...st.items[i],
        })),
        succeeded: st.items.filter((it) => it.status === 'done').length,
        failed: st.items.filter((it) => it.status === 'failed').length,
      },
    }
    advance()
    return view
  })
  backend.on('platform.confirmation.decide', (a) => {
    st.decides.push(a)
    if (a.decision === 'approve') st.status = 'approved'
    else st.status = 'rejected'
    return { id, status: st.status }
  })
  backend.on('platform.confirmation.retry_failed', () => {
    st.retries++
    for (const it of st.items) if (it.status === 'failed') Object.assign(it, { status: 'pending', error: undefined })
    st.status = 'approved'
    return { id, status: 'approved', retried: 1 }
  })
  return st
}

async function noOverflow(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
}

test('员工在确认页一次确认 12 人的群发：名单 / 全文 / 差异可展开，进度、失败与重试 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const st = installBatch(backend, 'b-1')
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/confirm/b-1')
  const card = page.locator('[data-zk="batch-confirm"]')
  await expect(card).toHaveAttribute('data-phase', 'pending', { timeout: 15_000 })
  await expect(card).toContainText('通过飞书发送 12 条消息')
  await expect(card.locator('[data-zk="batch-names"]')).toHaveText('张三、李四、王五 等 12 人')
  await expect(card).toContainText('以你本人的名义发送')
  await expect(card).not.toContainText('platform.batch')
  await shot(page, 'b01-pending')

  await card.locator('[data-action="batch-toggle-names"]').click()
  await expect(card.locator('[data-zk="batch-name-list"] li')).toHaveCount(12)
  await card.locator('[data-action="batch-toggle-full"]').click()
  await expect(card.locator('[data-zk="batch-content"]')).toHaveText(MAIN)
  await card.locator('[data-action="batch-toggle-diff"]').click()
  await expect(card.locator('[data-zk="batch-diff"] mark')).toHaveText('王五你')
  await shot(page, 'b02-expanded', true)

  // 修改：卡内输入，取消后回到按钮
  await card.locator('[data-action="batch-modify"]').click()
  await expect(card.locator('[data-zk="batch-modify-input"]')).toBeFocused()
  await expect(card.locator('[data-action="batch-modify-submit"]')).toBeDisabled()
  await card.locator('[data-action="batch-modify-cancel"]').click()

  await card.getByText('这次对话里，再发给这些人不用问我').click()
  await card.locator('[data-action="batch-approve"]').click()
  await expect(card.locator('[data-zk="batch-progress"]')).toContainText(/已发送 \d+ \/ 12/)
  await shot(page, 'b03-progress')
  expect(st.decides[0]).toMatchObject({ id: 'b-1', decision: 'approve', rememberRule: true })

  await expect(card).toHaveAttribute('data-phase', 'done', { timeout: 15_000 })
  const result = card.locator('[data-zk="batch-result"]')
  await expect(result).toContainText('已发送 11 条，1 条没发出去')
  await expect(result.locator('[data-zk="batch-failed-list"]')).toContainText('李四：对方不在通讯录里')
  await shot(page, 'b04-failed')
  await result.locator('[data-action="batch-retry"]').click()
  await expect(card.locator('[data-zk="batch-result"]')).toContainText('12 条已发送', { timeout: 15_000 })
  expect(st.retries).toBe(1)
})

test('修改：写下要求交还助理，卡片作废 @mock', async ({ page, backend, loginAs }) => {
  const st = installBatch(backend, 'b-2')
  await loginAs('sales1')
  await page.goto('/confirm/b-2')
  const card = page.locator('[data-zk="batch-confirm"]')
  await card.locator('[data-action="batch-modify"]').click({ timeout: 15_000 })
  await card.locator('[data-zk="batch-modify-input"]').fill('去掉王五再发')
  await card.locator('[data-action="batch-modify-submit"]').click()
  await expect(card).toContainText('已让助理修改，这张卡作废')
  expect(st.decides[0]).toMatchObject({ decision: 'modify', instruction: '去掉王五再发' })
})

test('在微信里处理后平台卡片同步显示；375 宽深色模式与手机端无横向溢出 @mock', async ({ page, backend, loginAs }) => {
  const st = installBatch(backend, 'b-3')
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/confirm/b-3?desktop=1')
  const card = page.locator('[data-zk="batch-confirm"]')
  await expect(card).toHaveAttribute('data-phase', 'pending', { timeout: 15_000 })
  await noOverflow(page)
  await shot(page, 'b05-narrow-dark', true)

  // 员工在微信里回复 "同意"：平台卡片随之刷新
  st.status = 'approved'
  st.decidedVia = 'wechat'
  st.step = 12
  await expect(card).toHaveAttribute('data-phase', 'done', { timeout: 15_000 })
  await expect(card).toContainText('已在微信处理')

  // 手机端
  const st2 = installBatch(backend, 'b-4')
  await page.goto('/m/confirm/b-4')
  const m = page.locator('[data-zk="batch-confirm"]')
  await expect(m).toHaveAttribute('data-phase', 'pending', { timeout: 15_000 })
  await expect(m).toContainText('张三、李四、王五 等 12 人')
  await noOverflow(page)
  await shot(page, 'b06-mobile', true)
  await m.locator('[data-action="batch-approve"]').click()
  await expect(m).toHaveAttribute('data-phase', 'done', { timeout: 15_000 })
  await expect(m).toContainText('重试失败的')
  await noOverflow(page)
  await shot(page, 'b07-mobile-done', true)
  expect(st2.decides).toHaveLength(1)
})
