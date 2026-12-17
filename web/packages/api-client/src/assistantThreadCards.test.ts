import { describe, expect, it } from 'vitest'
import {
  appendUserMessage,
  applyAgentEvent,
  type ConversationState,
  initialConversationState,
} from './assistantThread.ts'
import { formAnswerSummary, formDeclined, parseThreadChart, parseThreadForm } from './assistantThreadCards.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'

// 对话卡片（ADR-275～278）：tool_result.card（record / list / chart）与 tool_result.form 的解析与归约。

const ev = (taskId: string, seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId,
  seq,
  at: '2026-12-15T09:00:00Z',
  type,
  payload,
})

const run = (s: ConversationState, events: AgentTaskEvent[]) => events.reduce(applyAgentEvent, s)

describe('记录 / 列表卡片', () => {
  it('record 卡片带 verb；list 卡片带前 5 条 ID、条数与筛选', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '查客户')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'crm.customer.update', title: '更新客户' }),
      ev('t1', 2, 'tool_result', {
        callId: 'c1',
        ok: true,
        card: { type: 'record', app: 'crm', object: 'customer', recordId: 'r1', verb: 'update' },
      }),
      ev('t1', 3, 'tool_started', { callId: 'c2', capabilityId: 'crm.customer.query', title: '查询客户' }),
      ev('t1', 4, 'tool_result', {
        callId: 'c2',
        ok: true,
        card: {
          type: 'list',
          app: 'crm',
          object: 'customer',
          recordIds: ['r1', 'r2', 7, ''],
          count: 12,
          hasMore: true,
          filter: { field: 'level', op: 'eq', value: 'a' },
          search: '华东',
        },
      }),
    ])
    const tools = s.entries.filter((e) => e.kind === 'tool')
    expect(tools[0]?.card).toEqual({ type: 'record', app: 'crm', object: 'customer', recordId: 'r1', verb: 'update' })
    expect(tools[0]?.target).toEqual({ app: 'crm', object: 'customer', recordId: 'r1' })
    expect(tools[1]?.card).toEqual({
      type: 'list',
      app: 'crm',
      object: 'customer',
      recordIds: ['r1', 'r2'],
      count: 12,
      hasMore: true,
      filter: { field: 'level', op: 'eq', value: 'a' },
      search: '华东',
    })
  })

  it('确认后补发的 tool_result（resumed）把步骤从等你确认改为完成并带卡片', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '改客户')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'crm.customer.update', title: '更新客户' }),
      ev('t1', 2, 'tool_result', { callId: 'c1', ok: false, pending: 'confirmation', confirmationId: 'cf' }),
      ev('t1', 3, 'tool_result', {
        callId: 'c1',
        ok: true,
        resumed: true,
        capabilityId: 'crm.customer.update',
        card: { type: 'record', app: 'crm', object: 'customer', recordId: 'r1', verb: 'update' },
      }),
    ])
    const tool = s.entries.find((e) => e.kind === 'tool')
    expect(tool?.toolStatus).toBe('ok')
    expect(tool?.card?.recordId).toBe('r1')
    expect(tool?.title).toBe('更新客户')
  })
})

describe('图表卡片', () => {
  it('aggregate 卡片：分组、指标与聚合行；非法类型丢弃', () => {
    expect(
      parseThreadChart({
        type: 'chart',
        source: 'aggregate',
        chart: 'bar',
        aggregate: { groupBy: ['region'], metrics: [{ fn: 'sum', field: 'amount', as: 'total' }] },
        items: [{ region: 'east', total: '12' }, 'x'],
        truncated: true,
      }),
    ).toEqual({
      source: 'aggregate',
      kind: 'bar',
      aggregate: { groupBy: ['region'], metrics: [{ fn: 'sum', field: 'amount', as: 'total' }] },
      items: [{ region: 'east', total: '12' }],
      truncated: true,
    })
    expect(parseThreadChart({ type: 'chart', source: 'aggregate', chart: 'radar', aggregate: {} })).toBeUndefined()
    expect(parseThreadChart({ type: 'chart', source: 'aggregate', chart: 'bar', aggregate: { metrics: [] } })).toBe(
      undefined,
    )
  })

  it('present_chart 卡片：标题、类目、系列（值只保留数字或 null）、单位与口径', () => {
    expect(
      parseThreadChart({
        type: 'chart',
        source: 'model',
        chart: 'pie',
        title: '销售占比',
        data: { categories: ['华东', '华北'], series: [{ name: '销售额', values: [60, 'x'] }] },
        unit: '元',
        note: '含税',
      }),
    ).toEqual({
      source: 'model',
      kind: 'pie',
      title: '销售占比',
      data: { categories: ['华东', '华北'], series: [{ name: '销售额', values: [60, null] }] },
      unit: '元',
      note: '含税',
    })
  })

  it('tool_result 的 chart 卡片进入条目', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '画图')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'present_chart', title: '展示图表' }),
      ev('t1', 2, 'tool_result', {
        callId: 'c1',
        ok: true,
        card: {
          type: 'chart',
          source: 'model',
          chart: 'bar',
          title: '各区域',
          data: { categories: ['a'], series: [{ name: 's', values: [1] }] },
        },
      }),
    ])
    const tool = s.entries.find((e) => e.kind === 'tool')
    expect(tool?.card?.type).toBe('chart')
    expect(tool?.card?.chart?.title).toBe('各区域')
  })
})

describe('嵌入表单', () => {
  const form = {
    id: 'form_1_1',
    title: '补充客户信息',
    description: '填好后我来新建',
    schema: { type: 'object', properties: { name: { type: 'string', title: '名称' } }, required: ['name'] },
    values: { name: '华东' },
    submitLabel: '交给助理',
    capabilityTitle: '新建客户',
  }

  it('parseThreadForm 校验 id / title / schema', () => {
    expect(parseThreadForm(form)).toEqual(form)
    expect(parseThreadForm({ ...form, schema: 'x' })).toBeUndefined()
    expect(parseThreadForm({ ...form, id: '' })).toBeUndefined()
  })

  it('tool_result.form → 一条带表单的追问条目（不再显示为普通问题）', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '新建客户')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'present_form', title: '请你填写' }),
      ev('t1', 2, 'tool_result', {
        callId: 'c1',
        ok: true,
        status: 'waiting_user',
        questionId: 'form_1_1',
        questions: [{ id: 'form_1_1', text: '补充客户信息', kind: 'form' }],
        form,
      }),
    ])
    const q = s.entries.filter((e) => e.kind === 'question')
    expect(q).toHaveLength(1)
    expect(q[0]?.form?.id).toBe('form_1_1')
    expect(q[0]?.questions).toEqual([{ id: 'form_1_1', text: '补充客户信息', kind: 'form' }])
  })

  it('formDeclined 识别 "不填了"', () => {
    expect(formDeclined({ declined: true })).toBe(true)
    expect(formDeclined({ name: 'x' })).toBe(false)
  })

  it('formAnswerSummary 按表单字段顺序列出已填字段的标题', () => {
    const form = {
      id: 'f',
      title: 't',
      schema: {
        type: 'object',
        properties: {
          name: { type: 'string', title: '客户名称' },
          level: { type: 'string', title: '等级' },
          memo: { type: 'string', title: '备注' },
          tags: { type: 'array', title: '标签' },
        },
      },
    }
    expect(formAnswerSummary(form, { level: 'b', name: '丙公司', memo: '', tags: [] })).toBe('客户名称 · 等级')
  })
})
