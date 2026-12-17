// 对话卡片（第 21.3.4 节，ADR-275～278）的对话剧本：tool_result.card（record / list / chart）与 present_form。
// - 消息含 "甲公司扩容"：查看商机（记录卡片）+ 查询谈判中的商机（列表卡片，带筛选）
// - 消息含 "统计各阶段"：按阶段统计商机金额（聚合图表卡片）+ present_chart（助理整理的饼图）
// - 消息含 "登记一个客户"：present_form 请员工填写；提交后新建客户（记录卡片，"新建"）；"不填了" 时结束
import type { CallCtx, MockBackend } from './backend.ts'

type Push<T> = (t: T, type: string, payload?: Record<string, unknown>) => void
type Finish<T> = (t: T, text: string) => void

interface CardTask {
  id: string
  goal: string
  state: string
  userId: string
}

export const CARD_FORM_ID = 'form_1_1'

const items = (r: { body: unknown }) =>
  ((r.body as { items?: Array<Record<string, unknown>> }).items ?? []) as Array<Record<string, unknown>>

export function cardsScript<T extends CardTask>(
  b: MockBackend,
  t: T,
  ctx: CallCtx,
  push: Push<T>,
  finish: Finish<T>,
): boolean {
  if (t.goal.includes('甲公司扩容')) {
    const all = items(b.invoke('crm.opportunity.query', {}, ctx))
    const rec = all.find((r) => r.name === '甲公司扩容')
    push(t, 'tool_started', { turnSeq: 1, callId: 'k1', capabilityId: 'crm.opportunity.get', title: '查看商机' })
    push(t, 'tool_result', {
      callId: 'k1',
      capabilityId: 'crm.opportunity.get',
      ok: true,
      card: { type: 'record', app: 'crm', object: 'opportunity', recordId: rec?.id, verb: 'get' },
    })
    const filter = { field: 'stage', op: 'eq', value: 'negotiating' }
    push(t, 'tool_started', { turnSeq: 1, callId: 'k2', capabilityId: 'crm.opportunity.query', title: '查询商机' })
    push(t, 'tool_result', {
      callId: 'k2',
      capabilityId: 'crm.opportunity.query',
      ok: true,
      card: {
        type: 'list',
        app: 'crm',
        object: 'opportunity',
        recordIds: all.map((r) => r.id).slice(0, 5),
        count: all.length,
        hasMore: false,
        filter,
      },
    })
    push(t, 'turn_started', { seq: 2 })
    finish(t, '甲公司扩容目前在谈判阶段，预计金额 80 万元；你名下的商机列在下面。')
    return true
  }
  if (t.goal.includes('统计各阶段')) {
    push(t, 'tool_started', { turnSeq: 1, callId: 'k3', capabilityId: 'crm.opportunity.aggregate', title: '统计商机' })
    push(t, 'tool_result', {
      callId: 'k3',
      capabilityId: 'crm.opportunity.aggregate',
      ok: true,
      card: {
        type: 'chart',
        source: 'aggregate',
        app: 'crm',
        object: 'opportunity',
        chart: 'bar',
        aggregate: {
          groupBy: ['stage'],
          metrics: [
            { fn: 'sum', field: 'expected_amount', as: 'total' },
            { fn: 'count', as: 'n' },
          ],
        },
        items: [
          { stage: 'lead', total: '51000.00', n: 2 },
          { stage: 'negotiating', total: '800000.00', n: 1 },
          { stage: 'won', total: '320000.00', n: 1 },
        ],
      },
    })
    push(t, 'tool_started', { turnSeq: 1, callId: 'k4', capabilityId: 'present_chart', title: '展示图表' })
    push(t, 'tool_result', {
      callId: 'k4',
      capabilityId: 'present_chart',
      ok: true,
      card: {
        type: 'chart',
        source: 'model',
        chart: 'pie',
        title: '各区域销售额占比',
        data: {
          categories: ['华东', '华北', '华南', '西南'],
          series: [{ name: '销售额', values: [86, 42, 31, 12] }],
        },
        unit: '万元',
        note: '按合同签订日期，含税',
      },
    })
    push(t, 'turn_started', { seq: 2 })
    finish(t, '谈判阶段的金额最高（80 万元）；各区域里华东占一半。')
    return true
  }
  if (t.goal.includes('登记一个客户')) {
    const form = {
      id: CARD_FORM_ID,
      title: '新客户的信息',
      description: '填好后我来新建，可以先只填名称。',
      capabilityTitle: '新建客户',
      submitLabel: '交给助理新建',
      schema: {
        type: 'object',
        required: ['name'],
        properties: {
          name: { type: 'string', title: '客户名称', maxLength: 200 },
          level: { type: 'string', title: '等级', enum: ['A', 'B', 'C'] },
        },
      },
      values: { level: 'B' },
    }
    push(t, 'tool_started', { turnSeq: 1, callId: 'k5', capabilityId: 'present_form', title: '请你填写' })
    push(t, 'tool_result', {
      callId: 'k5',
      capabilityId: 'present_form',
      ok: true,
      status: 'waiting_user',
      questionId: CARD_FORM_ID,
      questions: [{ id: CARD_FORM_ID, text: form.title, kind: 'form' }],
      form,
    })
    push(t, 'state_change', { to: 'waiting_user', waitingFor: { type: 'user', id: CARD_FORM_ID } })
    return true
  }
  return false
}

/** 表单回答：新建客户并给出记录卡片；"不填了" 时结束。返回 false 表示不是表单回答。 */
export function cardsAnswer<T extends CardTask>(
  b: MockBackend,
  t: T,
  answers: Record<string, unknown>,
  ctx: CallCtx,
  push: Push<T>,
  finish: Finish<T>,
): boolean {
  const v = answers[CARD_FORM_ID]
  if (!v || typeof v !== 'object') return false
  push(t, 'state_change', { to: 'running' })
  const values = v as Record<string, unknown>
  if (values.declined === true) {
    finish(t, '好的，先不登记了。')
    return true
  }
  const created = b.invoke('crm.customer.create', { name: values.name, level: values.level }, ctx).body as {
    id?: string
  }
  push(t, 'tool_started', {
    turnSeq: 2,
    callId: 'k6',
    capabilityId: 'crm.customer.create',
    title: '新建客户',
    sideEffect: true,
  })
  push(t, 'tool_result', {
    callId: 'k6',
    capabilityId: 'crm.customer.create',
    sideEffect: true,
    ok: true,
    card: { type: 'record', app: 'crm', object: 'customer', recordId: created.id, verb: 'create' },
  })
  finish(t, `已新建客户「${String(values.name ?? '')}」。`)
  return true
}
