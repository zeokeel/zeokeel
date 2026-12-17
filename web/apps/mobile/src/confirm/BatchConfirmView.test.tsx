import type { BatchConfirmData, ConfirmationViewData } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { BatchConfirmView } from './BatchConfirmView.tsx'

const names = ['张三', '李四', '王五', '赵六', '钱七']
const main = '各位好，周五的评审会改到周六上午十点，地点不变，请相互转告。'

function batch(): BatchConfirmData {
  return {
    action: '发送',
    total: names.length,
    mainContent: main,
    differCount: 1,
    identity: '以你本人的名义发送',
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
  }
}

const base: ConfirmationViewData = {
  id: 'b1',
  status: 'pending',
  capabilityId: 'platform.batch.connector_send',
  capabilityTitle: '通过飞书发送 5 条消息',
  clientName: '助理',
  risk: 'medium',
  reauthRequired: false,
  params: [],
  expiresAt: '2026-12-16T18:00:00Z',
  kind: 'batch',
  batch: batch(),
}
const now = new Date('2026-12-16T10:00:00Z')
const render = (d: ConfirmationViewData) =>
  renderHtml(<BatchConfirmView data={d} now={now} onDecide={() => {}} onRetry={() => {}} />)

describe('BatchConfirmView（手机端，第 23.5.7.4 节）', () => {
  it('待决定：名单、正文、差异、会话规则、三个按钮', async () => {
    const html = await render(base)
    for (const s of [
      '通过飞书发送 5 条消息',
      '张三、李四、王五 等 5 人',
      '展开名单',
      '其中 1 人的内容不同',
      '以你本人的名义发送',
      '这次对话里，再发给这些人不用问我',
      '全部发送',
      '不发送',
      '修改',
    ])
      expect(html).toContain(s)
    expect(html).not.toContain('platform.batch')
  })

  it('执行中显示进度；结束后列出失败与重试', async () => {
    const b = batch()
    b.items = b.items.map((it, i) => ({ ...it, status: i < 3 ? ('done' as const) : ('pending' as const) }))
    expect(await render({ ...base, status: 'approved', batch: b })).toContain('已发送 3 / 5')
    const d = batch()
    d.items = d.items.map((it, i) => ({
      ...it,
      status: i === 4 ? ('failed' as const) : ('done' as const),
      ...(i === 4 ? { error: '对方不在通讯录里' } : {}),
    }))
    const html = await render({ ...base, status: 'executed', decidedVia: 'wechat', batch: d })
    for (const s of ['已发送 4 条，1 条没发出去', '钱七', '对方不在通讯录里', '重试失败的', '已在微信处理'])
      expect(html).toContain(s)
    expect(html).not.toContain('全部发送')
  })
})
