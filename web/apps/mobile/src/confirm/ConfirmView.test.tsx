import type { ConfirmationViewData } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { ConfirmView } from './ConfirmView.tsx'

const base: ConfirmationViewData = {
  id: 'c1',
  status: 'pending',
  capabilityId: 'crm.deal.delete',
  capabilityTitle: '删除商机',
  appTitle: '客户管理',
  clientName: 'Claude <b>Desktop</b>',
  risk: 'high',
  reauthRequired: false,
  params: [{ name: 'id', title: '记录', value: '<script>alert(1)</script>' }],
  preview: { count: 3 },
  expiresAt: '2026-12-10T10:10:00Z',
}
const now = new Date('2026-12-10T10:00:00Z')
const render = (d: ConfirmationViewData) =>
  renderHtml(<ConfirmView data={d} now={now} onDecide={() => {}} onReauth={() => {}} />)

describe('ConfirmView（移动端）', () => {
  it('显示能力、应用、客户端、风险、参数、预览、倒计时；文字按纯文本', async () => {
    const html = await render(base)
    for (const s of ['删除商机', '客户管理', '记录', '剩余 10:00', '高']) expect(html).toContain(s)
    expect(html).toContain('Claude &lt;b&gt;Desktop&lt;/b&gt;')
    expect(html).toContain('&lt;script&gt;')
    expect(html).not.toContain('<script>')
    expect(html).toContain('{&quot;count&quot;:3}')
    expect(html).toContain('data-action="approve"')
    expect(html).toContain('data-action="reject"')
    // 风险等级与桌面端同一 StatusTag（ADR-125）
    expect(html).toMatch(/data-color="red"[^>]*data-risk="high"|data-risk="high"[^>]*data-color="red"/)
  })
  it('需要重新认证时只显示重新验证按钮', async () => {
    const html = await render({ ...base, risk: 'critical', reauthRequired: true })
    expect(html).toContain('data-action="reauth"')
    expect(html).not.toContain('data-action="approve"')
  })
  it('已过期或已处理时不显示操作按钮', async () => {
    const expired = await render({ ...base, expiresAt: '2026-12-10T09:00:00Z' })
    expect(expired).toContain('data-status="expired"')
    expect(expired).not.toContain('data-action=')
    const done = await render({ ...base, status: 'executed' })
    expect(done).toContain('已执行')
    expect(done).not.toContain('data-action=')
  })
  it('摘要在前；技术详情（计划说明、内部参数）折叠，默认不展开（ADR-040）', async () => {
    const html = await render({
      ...base,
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
    expect(html).not.toContain('参数')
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
  it('通用参数按业务名称显示（ADR-263）：平台角色、主体类型、布尔；传入的业务化行优先', async () => {
    const html = await render({
      ...base,
      capabilityId: 'platform.role.bind',
      params: [
        { name: 'role', title: 'role', value: 'auditor' },
        { name: 'subjectType', title: 'subjectType', value: 'user' },
        { name: 'includeSubDepartments', title: 'includeSubDepartments', value: true },
      ],
    })
    for (const s of ['角色', '审计员', '授予对象类型', '用户', '含下级部门', '是']) expect(html).toContain(s)
    expect(html).not.toContain('>role<')
    const withRows = await renderHtml(
      <ConfirmView
        data={base}
        rows={[{ name: 'subjectId', title: '授予对象', text: '张三' }]}
        now={now}
        onDecide={() => {}}
        onReauth={() => {}}
      />,
    )
    expect(withRows).toContain('张三')
  })
})

describe('N1（ADR-373）：技能步骤确认在手机上业务化', () => {
  const step: ConfirmationViewData = {
    ...base,
    capabilityId: 'platform.skill.step.confirm',
    capabilityTitle: '确认技能中的关键步骤',
    appTitle: undefined,
    risk: 'medium',
    preview: undefined,
    params: [
      { name: 'skill', title: 'skill', value: 'personal-24b52a5238fe' },
      { name: 'step', title: 'step', value: 6 },
      { name: 'summary', title: 'summary', value: '把报告交付给你' },
    ],
  }
  it('默认参数行：中文标题，不露出技能内部标识；没有预览时用一句话说明作摘要', async () => {
    const html = await render(step)
    for (const s of ['技能', '第 6 步', '说明', '把报告交付给你', '你的个人技能']) expect(html).toContain(s)
    expect(html).not.toContain('personal-24b52a5238fe')
    expect(html).not.toMatch(/>skill<|>step<|>summary</)
    expect(html).toContain('技能「你的个人技能」执行到第 6 步，需要你确认后继续。')
  })
  it('查不到名称的系统编号不在参数里显示', async () => {
    const uuid = '0193a5c0-0000-7000-8000-00000000e101'
    const html = await renderHtml(
      <ConfirmView
        data={{ ...base, preview: undefined, params: [{ name: 'taskId', title: 'taskId', value: uuid }] }}
        now={now}
        onDecide={() => {}}
        onReauth={() => {}}
        rows={[{ name: 'taskId', title: '任务', text: uuid, internal: true }]}
      />,
    )
    expect(html).not.toContain(uuid)
    expect(html).not.toContain('data-param="taskId"')
  })
})
