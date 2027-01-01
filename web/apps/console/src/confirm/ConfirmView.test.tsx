import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { type ConfirmationViewData, ConfirmView } from './ConfirmView.tsx'

const base: ConfirmationViewData = {
  id: 'c1',
  status: 'pending',
  capabilityId: 'crm.opportunity.delete',
  capabilityTitle: '删除商机',
  appTitle: '客户管理',
  clientName: 'Claude <b>Desktop</b>',
  risk: 'high',
  reauthRequired: false,
  params: [
    { name: 'id', title: '记录', value: '<script>alert(1)</script>' },
    { name: 'filter', title: '条件', value: { stage: 'won' } },
  ],
  preview: '将删除 3 条记录',
  expiresAt: '2026-12-10T10:10:00Z',
}

async function render(
  data: ConfirmationViewData,
  extra: Partial<Parameters<typeof ConfirmView>[0]> = {},
): Promise<string> {
  const i18n = await createI18n('zh-CN')
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <ConfirmView
        data={data}
        now={new Date('2026-12-10T10:00:00Z')}
        onDecide={() => {}}
        onReauth={() => {}}
        {...extra}
      />
    </I18nextProvider>,
  )
}

describe('ConfirmView（第 12.4 节）', () => {
  it('参数表固定列宽、长值折行：长 JSON 不挤压参数名、不撑出弹窗（ADR-550）', async () => {
    const html = await render({
      ...base,
      params: [{ name: 'config', title: '配置', value: { issuer: `https://${'x'.repeat(200)}.example.com` } }],
    })
    expect(html).toMatch(/<table style="table-layout:fixed"/)
    expect(html).toContain('data-zk="confirm-param-value"')
    expect(html).toMatch(/overflow-wrap:anywhere/)
  })

  it('显示能力名、应用、客户端、风险、参数、预览、倒计时', async () => {
    const html = await render(base)
    expect(html).toContain('删除商机')
    expect(html).toContain('客户管理')
    expect(html).toContain('Claude &lt;b&gt;Desktop&lt;/b&gt;')
    expect(html).toContain('记录')
    expect(html).toContain('条件')
    expect(html).toContain('{&quot;stage&quot;:&quot;won&quot;}')
    expect(html).toContain('将删除 3 条记录')
    expect(html).toContain('10:00')
    expect(html).toContain('data-risk="high"')
    // 风险等级走 StatusTag 语义色（ADR-125）：高风险为失败色
    expect(html).toMatch(/data-color="red"[^>]*data-risk="high"|data-risk="high"[^>]*data-color="red"/)
  })

  it('paramRows：显示业务名称与格式化后的值，不显示原始键名（ADR-217）', async () => {
    const html = await render(
      { ...base, params: [{ name: 'expected_amount', title: 'expected_amount', value: '120000' }] },
      { paramRows: [{ name: 'expected_amount', title: '预计金额', text: '¥120,000.00' }] },
    )
    expect(html).toContain('预计金额')
    expect(html).toContain('¥120,000.00')
    expect(html).not.toContain('>expected_amount<')
  })

  it('参数中的字符串按纯文本显示', async () => {
    const html = await render(base)
    expect(html).not.toContain('<script>')
    expect(html).toContain('&lt;script&gt;alert(1)&lt;/script&gt;')
  })

  it('pending 时显示确认与拒绝按钮', async () => {
    const html = await render(base)
    expect(html).toContain('data-action="approve"')
    expect(html).toContain('data-action="reject"')
  })

  it.each(['executed', 'rejected', 'expired', 'failed', 'approved'] as const)('%s 时不显示操作按钮', async (status) => {
    const html = await render({ ...base, status })
    expect(html).not.toContain('data-action="approve"')
    expect(html).toContain(`data-status="${status}"`)
  })

  it('已过期（倒计时归零）时不显示操作按钮', async () => {
    const html = await render({ ...base, expiresAt: '2026-12-10T09:00:00Z' })
    expect(html).not.toContain('data-action="approve"')
  })

  it('需要重新认证时先显示重新认证步骤', async () => {
    const html = await render({ ...base, risk: 'critical', reauthRequired: true })
    expect(html).toContain('data-action="reauth"')
    expect(html).not.toContain('data-action="approve"')
  })

  it('摘要在前；技术详情（计划说明、内部参数）折叠，默认不展开（ADR-040）', async () => {
    const html = await render({
      ...base,
      capabilityTitle: '发布 DSL',
      params: [],
      internalParams: [{ name: 'contentHash', title: 'contentHash', value: '2ebbebe5' }],
      preview: 'x',
      summary: '本次发布：新增 1 个字段，不影响已有数据。',
      details: '迁移计划（应用 crm）\n  [switch（切换并发布），事务 1]',
    })
    expect(html).toContain('本次发布：新增 1 个字段，不影响已有数据。')
    expect(html).toContain('技术详情')
    expect(html).not.toContain('switch（切换并发布）')
    expect(html).not.toContain('2ebbebe5')
    expect(html).not.toContain('data-section="params"')
  })
  it('执行失败：平台缺陷显示统一文案与编号，不显示原始消息（ADR-041）', async () => {
    const html = await render({
      ...base,
      status: 'failed',
      error: { code: 'internal', message: 'pq: relation app_crm.x does not exist', retryable: false, traceId: 't-9' },
    })
    expect(html).toContain('平台内部错误，已记录，编号 t-9')
    expect(html).not.toContain('pq: relation')
  })
})

describe('ConfirmView 对话版式（variant="inline"，ADR-243）', () => {
  it('一行 "应用 · 操作" + 风险标签 + 发起方，按钮用传入的业务文案，不显示表格', async () => {
    const html = await render(
      { ...base, risk: 'low' },
      { variant: 'inline', labels: { approve: '允许执行', reject: '不执行' } },
    )
    expect(html).toContain('data-zk="confirm-inline-head"')
    expect(html).toContain('客户管理 · 删除商机')
    expect(html).toContain('data-risk="low"')
    expect(html).toContain('风险：低')
    expect(html).toContain('允许执行')
    expect(html).toContain('不执行')
    expect(html).toContain('发起方：Claude &lt;b&gt;Desktop&lt;/b&gt;')
    expect(html).not.toContain('ant-descriptions-bordered')
    expect(html).toContain('将删除 3 条记录')
  })
})

describe('N1（ADR-373）：内部编号进技术详情；技能步骤的一句话说明', () => {
  const uuid = '0193a5c0-0000-7000-8000-00000000e101'
  it('查不到名称的系统编号不在参数表里显示，放进技术详情', async () => {
    const html = await render(
      { ...base, preview: undefined, params: [{ name: 'taskId', title: 'taskId', value: uuid }] },
      {
        paramRows: [
          { name: 'taskId', title: '任务', text: uuid, internal: true },
          { name: 'note', title: '备注', text: '月底前' },
        ],
      },
    )
    const params = html.slice(html.indexOf('data-section="params"'))
    expect(params).toContain('备注')
    expect(params).not.toContain(uuid)
    expect(html).toContain('data-section="details"')
  })
  it('确认页：没有预览时用一句话说明作摘要；对话内嵌版式不重复', async () => {
    const intro = '技能「质数统计报告」执行到第 6 步，需要你确认后继续。'
    const page = await render({ ...base, preview: undefined }, { intro })
    expect(page).toContain('data-section="summary"')
    expect(page).toContain(intro)
    const inline = await render({ ...base, preview: undefined }, { intro, variant: 'inline' })
    expect(inline).not.toContain(intro)
  })
})
