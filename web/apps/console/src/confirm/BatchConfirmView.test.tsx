import type { BatchConfirmData, ConfirmationViewData } from '@zeokeel/api-client'
import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { BatchConfirmView } from './BatchConfirmView.tsx'

const names = ['张三', '李四', '王五', '赵六', '钱七', '孙八', '周九', '吴十', '郑一', '冯二', '陈三', '褚四']
const main =
  '各位好，周五 15:00 的评审会改到周六上午 10:00，地点不变，请大家相互转告，有冲突的同事请提前和我说一声，谢谢大家的配合。会议材料我会在周五晚上之前发到群里，请大家提前看一下，周六见。'

function batch(over: Partial<BatchConfirmData> = {}): BatchConfirmData {
  return {
    action: '发送',
    total: names.length,
    mainContent: main,
    differCount: 1,
    identity: '以你本人的名义发送',
    note: '钉钉以本人身份发出的消息不能撤回',
    ruleAvailable: true,
    succeeded: 0,
    failed: 0,
    items: names.map((n, i) => ({
      index: i,
      target: n,
      content: i === 2 ? `王五你好，${main.slice(4)}` : main,
      differs: i === 2,
      status: 'pending' as const,
    })),
    ...over,
  }
}

const base: ConfirmationViewData = {
  id: 'b1',
  status: 'pending',
  capabilityId: 'platform.batch.connector_send',
  capabilityTitle: '通过飞书发送 12 条消息',
  clientName: '助理',
  risk: 'medium',
  reauthRequired: false,
  params: [],
  expiresAt: '2026-12-16T18:00:00Z',
  kind: 'batch',
  batch: batch(),
}

async function render(data: ConfirmationViewData, extra: Partial<Parameters<typeof BatchConfirmView>[0]> = {}) {
  const i18n = await createI18n('zh-CN')
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <BatchConfirmView data={data} now={new Date('2026-12-16T10:00:00Z')} onDecide={() => {}} {...extra} />
    </I18nextProvider>,
  )
}

describe('BatchConfirmView（第 23.5.7.4 节，ADR-388）', () => {
  it('待决定：标题、名单前 3 人与总数、正文折叠与全文、差异、身份、会话规则、三个按钮、底部提示', async () => {
    const html = await render(base)
    expect(html).toContain('通过飞书发送 12 条消息')
    expect(html).toContain('发给')
    expect(html).toContain('张三、李四、王五 等 12 人')
    expect(html).not.toContain('赵六')
    expect(html).toContain('展开名单')
    expect(html).toContain('全文')
    expect(html).toContain('其中 1 人的内容不同')
    expect(html).toContain('查看差异')
    expect(html).toContain('以你本人的名义发送')
    expect(html).toContain('这次对话里，再发给这些人不用问我')
    expect(html).toContain('全部发送')
    expect(html).toContain('不发送')
    expect(html).toContain('修改')
    expect(html).toContain('钉钉以本人身份发出的消息不能撤回')
    // 不出现内部表示
    expect(html).not.toContain('platform.batch')
    expect(html).not.toContain('connector_send')
  })

  it('没有规则键时不提供会话内免确认；人数不超过 3 时不显示 "等 N 人" 与展开', async () => {
    const short = batch({ ruleAvailable: false, total: 2, differCount: 0 })
    short.items = short.items.slice(0, 2).map((it) => ({ ...it, differs: false }))
    const html = await render({ ...base, batch: short })
    expect(html).not.toContain('不用问我')
    expect(html).toContain('张三、李四')
    expect(html).not.toContain('等 2 人')
    expect(html).not.toContain('展开名单')
    expect(html).not.toContain('查看差异')
  })

  it('执行中：显示进度，不再显示按钮', async () => {
    const b = batch()
    b.items = b.items.map((it, i) => ({ ...it, status: i < 7 ? ('done' as const) : ('pending' as const) }))
    const html = await render({ ...base, status: 'approved', batch: b })
    expect(html).toContain('已发送 7 / 12')
    expect(html).not.toContain('全部发送')
  })

  it('完成且有失败：逐条列出原因与 "重试失败的"', async () => {
    const b = batch()
    b.items = b.items.map((it, i) => ({
      ...it,
      status: i === 1 ? ('failed' as const) : ('done' as const),
      ...(i === 1 ? { error: '对方不在通讯录里' } : {}),
    }))
    const html = await render({ ...base, status: 'executed', batch: b }, { onRetry: () => {} })
    expect(html).toContain('已发送 11 条，1 条没发出去')
    expect(html).toContain('李四')
    expect(html).toContain('对方不在通讯录里')
    expect(html).toContain('重试失败的')
  })

  it('全部成功；来自微信的决定显示 "已在微信处理"', async () => {
    const b = batch()
    b.items = b.items.map((it) => ({ ...it, status: 'done' as const }))
    const html = await render({ ...base, status: 'executed', decidedVia: 'wechat', batch: b })
    expect(html).toContain('12 条已发送')
    expect(html).toContain('已在微信处理')
    expect(html).not.toContain('重试失败的')
  })

  it('已取消 / 已修改 / 已过期', async () => {
    expect(await render({ ...base, status: 'rejected' })).toContain('已取消，没有发送')
    expect(await render({ ...base, status: 'rejected' }, { modified: true })).toContain('已让助理修改')
    expect(await render({ ...base, expiresAt: '2026-12-16T09:00:00Z' })).toContain('已过期，没有发送')
  })
})
