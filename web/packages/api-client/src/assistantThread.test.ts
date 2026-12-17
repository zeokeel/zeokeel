import { describe, expect, it } from 'vitest'
import {
  activeTasks,
  appendUserMessage,
  applyAgentEvent,
  attentionEntries,
  COMMAND_APPROVAL,
  type ConversationState,
  commandApprovalChoices,
  errorInfo,
  hydrateConversation,
  initialConversationState,
  parseQuestions,
  referencedTargets,
  toolTarget,
  toolTargetHref,
} from './assistantThread.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'

const ev = (taskId: string, seq: number, type: string, payload: Record<string, unknown> = {}): AgentTaskEvent => ({
  taskId,
  seq,
  at: `2026-12-15T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})

const run = (s: ConversationState, events: AgentTaskEvent[]) => events.reduce(applyAgentEvent, s)

describe('助理回复逐字显示（assistant_delta → assistant_message）', () => {
  it('同一回合的增量累积为一条，整段消息到达时替换并结束 streaming', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '整理合同')
    s = run(s, [
      ev('t1', 1, 'assistant_delta', { turnSeq: 1, delta: '我先' }),
      ev('t1', 2, 'assistant_delta', { turnSeq: 1, delta: '查一下' }),
    ])
    const a = s.entries.filter((e) => e.kind === 'assistant')
    expect(a).toHaveLength(1)
    expect(a[0]).toMatchObject({ text: '我先查一下', streaming: true })
    s = applyAgentEvent(s, ev('t1', 3, 'assistant_message', { turnSeq: 1, text: '我先查一下合同。' }))
    const b = s.entries.filter((e) => e.kind === 'assistant')
    expect(b).toHaveLength(1)
    expect(b[0]).toMatchObject({ text: '我先查一下合同。', streaming: false })
  })

  it('完成时结果与最后一段回复相同 → 不重复显示结果卡', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '整理合同')
    s = run(s, [
      ev('t1', 1, 'assistant_message', { seq: 1, text: '已整理 12 份合同。' }),
      ev('t1', 2, 'state_change', { to: 'done', result: { summary: '已整理 12 份合同。' } }),
    ])
    expect(s.entries.filter((e) => e.kind === 'result')).toHaveLength(0)
    expect(s.terminal).toBe(true)
  })
})

describe('errorInfo（任务失败 / 阻塞原因业务化）', () => {
  it('非对象返回空对象', () => {
    for (const raw of [null, undefined, 'x', 1, []]) expect(errorInfo(raw)).toEqual({})
  })

  it('取 message（去首尾空白）与 reason（映射为 TaskReasonKey）', () => {
    expect(errorInfo({ message: '  模型不可用 ', reason: 'model_unavailable' })).toEqual({
      errorMessage: '模型不可用',
      errorReasonKey: 'model_unavailable',
    })
    expect(errorInfo({ message: '超时', reason: 'timeout' })).toEqual({
      errorMessage: '超时',
      errorReasonKey: 'timeout',
    })
  })

  it('未知 reason 归为 other；空白 message 省略', () => {
    expect(errorInfo({ message: '   ', reason: 'weird' })).toEqual({ errorReasonKey: 'other' })
    expect(errorInfo({ message: '失败' })).toEqual({ errorMessage: '失败' })
    expect(errorInfo({ reason: 'budget_exhausted' })).toEqual({ errorReasonKey: 'budget_exhausted' })
    expect(errorInfo({})).toEqual({})
  })
})

describe('工具调用 → 应用里的去处', () => {
  it('对象能力推出列表/记录地址；平台能力与附件等不生成', () => {
    expect(toolTarget('crm.opportunity.query')).toEqual({ app: 'crm', object: 'opportunity' })
    expect(toolTarget('crm.opportunity.update', 'r1')).toEqual({ app: 'crm', object: 'opportunity', recordId: 'r1' })
    expect(toolTarget('crm.opportunity.query', 'r1')).toEqual({ app: 'crm', object: 'opportunity' })
    expect(toolTarget('platform.todo.list')).toBeUndefined()
    expect(toolTarget('crm.file.get')).toBeUndefined()
    expect(toolTarget('bash')).toBeUndefined()
    expect(toolTargetHref({ app: 'crm', object: 'opportunity', recordId: 'r 1' })).toBe(
      '/a/crm/objects/opportunity/r%201',
    )
  })

  it('tool_started 带能力 ID、tool_result 带 recordId 或 card → 条目带去处；"涉及的记录" 去重且记录在前', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '改商机')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'crm.opportunity.query', title: '查询商机' }),
      ev('t1', 2, 'tool_result', { callId: 'c1', ok: true }),
      ev('t1', 3, 'tool_started', { callId: 'c2', capabilityId: 'crm.opportunity.update', title: '更新商机' }),
      ev('t1', 4, 'tool_result', { callId: 'c2', ok: true, recordId: 'r9' }),
      ev('t1', 5, 'tool_started', { callId: 'c3', capabilityId: 'crm.opportunity.query', title: '再查一次' }),
      ev('t1', 6, 'tool_result', { callId: 'c3', ok: true }),
    ])
    const tools = s.entries.filter((e) => e.kind === 'tool')
    expect(tools[0]?.target).toEqual({ app: 'crm', object: 'opportunity' })
    expect(tools[1]?.target).toEqual({ app: 'crm', object: 'opportunity', recordId: 'r9' })
    expect(referencedTargets(s)).toEqual([
      { app: 'crm', object: 'opportunity', recordId: 'r9' },
      { app: 'crm', object: 'opportunity' },
    ])
  })
})

describe('外部服务未授权：步骤带 "去授权" 直达地址（ADR-236）', () => {
  it('tool_result 的 connectUrl 只接受站内 /me/connections 地址', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '查工单')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'ext.jira.get_issue', title: '查询工单' }),
      ev('t1', 2, 'tool_result', { callId: 'c1', ok: false, error: true, connectUrl: '/me/connections?connect=s1' }),
      ev('t1', 3, 'tool_started', { callId: 'c2', capabilityId: 'ext.jira.get_issue', title: '再查' }),
      ev('t1', 4, 'tool_result', { callId: 'c2', ok: false, error: true, connectUrl: 'https://evil.example/' }),
    ])
    const tools = s.entries.filter((e) => e.kind === 'tool')
    expect(tools[0]?.connectUrl).toBe('/me/connections?connect=s1')
    expect(tools[0]?.toolStatus).toBe('error')
    expect(tools[1]?.connectUrl).toBeUndefined()
  })
})

describe('自定义连接授权过期：步骤带可识别的重新授权信息（ADR-380）', () => {
  it('tool_result 的 reauth 解析为 entry.reauth，/me/mcp-connections 地址作为 connectUrl', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '查工单')
    const url = '/me/mcp-connections?reauthorize=0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a'
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'mcp__jira__get_issue', title: '工单系统 · 读取工单' }),
      ev('t1', 2, 'tool_result', {
        callId: 'c1',
        ok: false,
        error: true,
        connectUrl: url,
        reauth: { kind: 'mcp', connectionId: '0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a', connection: '工单系统', url },
      }),
      ev('t1', 3, 'tool_started', { callId: 'c2', capabilityId: 'mcp__jira__get_issue', title: '再查' }),
      ev('t1', 4, 'tool_result', {
        callId: 'c2',
        ok: false,
        error: true,
        reauth: { kind: 'mcp', connectionId: 'x', connection: '工单系统', url: 'https://evil.example/' },
      }),
    ])
    const tools = s.entries.filter((e) => e.kind === 'tool')
    expect(tools[0]?.connectUrl).toBe(url)
    expect(tools[0]?.reauth).toEqual({
      kind: 'mcp',
      connectionId: '0193a6f2-7c1e-7d3a-9b2c-3f4e5d6c7b8a',
      connection: '工单系统',
      url,
    })
    // 站外地址不接受：保留可识别的过期信息，但没有可点的地址
    expect(tools[1]?.reauth).toEqual({ kind: 'mcp', connectionId: 'x', connection: '工单系统' })
    expect(tools[1]?.connectUrl).toBeUndefined()
  })
})

describe('等待确认：带确认 ID，可在对话中处理；离开等待后收起', () => {
  it('waiting_approval(confirmation) 记录 waitingId；running 之后标记 resolved 并离开 "需要你处理"', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '删除旧商机')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'running' }),
      ev('t1', 2, 'state_change', {
        to: 'waiting_approval',
        waitingFor: { type: 'confirmation', id: 'cf-1', expiresAt: '2026-12-15T10:00:00Z' },
      }),
    ])
    const wait = s.entries.find((e) => e.noticeCode === 'waiting_approval')
    expect(wait?.notice).toMatchObject({ waitingForType: 'confirmation', waitingId: 'cf-1' })
    expect(attentionEntries(s).map((e) => e.id)).toEqual([wait?.id])
    s = applyAgentEvent(s, ev('t1', 3, 'state_change', { to: 'running' }))
    expect(s.entries.find((e) => e.noticeCode === 'waiting_approval')?.notice?.resolved).toBe(true)
    expect(attentionEntries(s)).toEqual([])
  })

  it('B6（ADR-368）：等待中被停止 → 标记 resolved 且 abandoned，不再说 "助理继续中"', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '新建客户')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'cf-1' } }),
      ev('t1', 2, 'state_change', { to: 'cancelled' }),
    ])
    expect(s.entries.find((e) => e.noticeCode === 'waiting_approval')?.notice).toMatchObject({
      resolved: true,
      abandoned: true,
    })
    s = run(appendUserMessage(initialConversationState(), 't2', '新建客户'), [
      ev('t2', 1, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'cf-2' } }),
      ev('t2', 2, 'state_change', { to: 'running' }),
    ])
    expect(s.entries.find((e) => e.noticeCode === 'waiting_approval')?.notice?.abandoned).toBeUndefined()
  })

  it('ADR-295：等待类型只看 waitingFor.type（confirmation=本人确认，approval=审批流），不再按待处理步骤推断', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '每个工作日 9 点帮我汇总待办')
    s = run(s, [
      ev('t1', 1, 'state_change', { to: 'running' }),
      ev('t1', 2, 'tool_call', { callId: 'c1', capabilityId: 'platform.agent.routine.create', sideEffect: true }),
      ev('t1', 3, 'tool_result', { callId: 'c1', ok: false, pending: 'confirmation', confirmationId: 'cf-9' }),
      ev('t1', 4, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'cf-9' } }),
    ])
    expect(s.entries.find((e) => e.noticeCode === 'waiting_approval')?.notice).toMatchObject({
      waitingForType: 'confirmation',
      waitingId: 'cf-9',
    })
    // 审批流（Confirm=approval）仍是审批；即使同一任务此前有待确认步骤，也以后端下发的类型为准
    let a = appendUserMessage(initialConversationState(), 't2', '提交报销')
    a = run(a, [
      ev('t2', 1, 'tool_result', { callId: 'c2', ok: false, pending: 'confirmation', confirmationId: 'cf-1' }),
      ev('t2', 2, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'approval', id: 'ap-1' } }),
    ])
    expect(a.entries.find((e) => e.noticeCode === 'waiting_approval')?.notice?.waitingForType).toBe('approval')
  })

  it('追问未回答、阻塞任务进入 "需要你处理"', () => {
    let s = appendUserMessage(initialConversationState(), 't1', 'a')
    s = run(s, [
      ev('t1', 1, 'tool_result', {
        callId: 'q',
        ok: true,
        status: 'waiting_user',
        questions: [{ id: 'q1', text: '哪个季度？' }],
      }),
      ev('t1', 2, 'state_change', { to: 'waiting_user' }),
    ])
    s = appendUserMessage(s, 't2', 'b')
    s = applyAgentEvent(s, ev('t2', 1, 'state_change', { to: 'blocked', error: { reason: 'incomplete_effect' } }))
    expect(attentionEntries(s).map((e) => e.kind)).toEqual(['question', 'notice'])
  })
})

describe('会话重建（刷新不丢对话）', () => {
  const detail = {
    messages: [
      { seq: 1, role: 'user', text: '整理合同', taskId: 't1', createdAt: '2026-12-15T09:00:00Z' },
      { seq: 2, role: 'assistant', text: '已整理 12 份合同。', taskId: 't1', createdAt: '2026-12-15T09:01:00Z' },
      { seq: 3, role: 'user', text: '发给法务', taskId: 't2', createdAt: '2026-12-15T09:02:00Z' },
    ],
    tasks: [
      {
        id: 't1',
        goal: '整理合同',
        state: 'done',
        origin: 'user_directive',
        createdAt: '2026-12-15T09:00:00Z',
        updatedAt: '2026-12-15T09:01:00Z',
      },
      {
        id: 't2',
        goal: '发给法务',
        state: 'waiting_approval',
        origin: 'user_directive',
        createdAt: '2026-12-15T09:02:00Z',
        updatedAt: '2026-12-15T09:02:30Z',
        waitingFor: { type: 'confirmation', id: 'cf-9' },
      },
    ],
  }

  it('无事件快照：用户消息 + 助理回复 + 当前状态；进行中的任务需要续订', () => {
    const s = hydrateConversation(detail)
    expect(s.entries.map((e) => `${e.kind}:${e.text ?? e.noticeCode ?? ''}`)).toEqual([
      'user:整理合同',
      'assistant:已整理 12 份合同。',
      'user:发给法务',
      'notice:waiting_approval',
    ])
    expect(s.entries.at(-1)?.notice?.waitingId).toBe('cf-9')
    expect(activeTasks(s)).toEqual([{ taskId: 't2', since: 0 }])
    expect(s.taskId).toBe('t2')
  })

  it('用户消息带附件（ADR-431）：重建时附到用户条目；旧消息没有附件不变', () => {
    const s = hydrateConversation({
      messages: [
        {
          seq: 1,
          role: 'user',
          text: '看看这张图',
          taskId: 't1',
          createdAt: '2026-12-15T09:00:00Z',
          attachments: [{ path: 'uploads/a.png', name: 'a.png', size: 10, mediaType: 'image/png', kind: 'image' }],
        },
        { seq: 2, role: 'user', text: '请处理 uploads/b.csv', taskId: 't2', createdAt: '2026-12-15T09:01:00Z' },
      ],
      tasks: [
        { id: 't1', goal: '看看这张图', state: 'done', origin: 'user_directive', createdAt: 'x', updatedAt: 'x' },
        { id: 't2', goal: 'b', state: 'done', origin: 'user_directive', createdAt: 'x', updatedAt: 'x' },
      ],
    })
    const users = s.entries.filter((e) => e.kind === 'user')
    expect(users[0]?.attachments?.[0]).toMatchObject({ path: 'uploads/a.png', kind: 'image' })
    expect(users[1]?.attachments).toBeUndefined()
    expect(users[1]?.text).toBe('请处理 uploads/b.csv')
  })

  it('appendUserMessage 带附件', () => {
    const s = appendUserMessage(initialConversationState(), 't9', '', false, undefined, [
      { path: 'uploads/x.pdf', name: 'x.pdf', kind: 'file' },
    ])
    expect(s.entries[0]?.attachments).toEqual([{ path: 'uploads/x.pdf', name: 'x.pdf', kind: 'file' }])
  })

  it('有事件快照：按事件重放（含步骤），since = 快照最大 seq', () => {
    const s = hydrateConversation(detail, {
      t2: [
        ev('t2', 1, 'state_change', { to: 'running' }),
        ev('t2', 2, 'tool_started', { callId: 'c1', capabilityId: 'crm.contract.query', title: '查询合同' }),
        ev('t2', 3, 'tool_result', { callId: 'c1', ok: true }),
        ev('t2', 4, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'cf-9' } }),
      ],
    })
    expect(s.entries.filter((e) => e.taskId === 't2').map((e) => e.kind)).toEqual(['user', 'tool', 'notice'])
    expect(activeTasks(s)).toEqual([{ taskId: 't2', since: 4 }])
  })
})

describe('浏览器工具（ADR-193）', () => {
  it('browser_connect → 条目带「去连接浏览器」标记与原因；browser_run_script → 条目带网站与业务说明', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '帮我看看 CRM 里的客户')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'browser_connect', title: '需要连接浏览器' }),
      ev('t1', 2, 'tool_result', {
        callId: 'c1',
        capabilityId: 'browser_connect',
        ok: true,
        browserConnect: true,
        reason: '需要读取 CRM 客户列表',
      }),
      ev('t1', 3, 'tool_started', {
        callId: 'c2',
        capabilityId: 'browser_run_script',
        title: '在浏览器中读取客户列表',
      }),
      ev('t1', 4, 'tool_result', {
        callId: 'c2',
        capabilityId: 'browser_run_script',
        ok: true,
        browser: {
          site: 'crm.example.com',
          url: 'https://crm.example.com/list',
          title: '客户列表',
          purpose: '读取客户列表',
          outcome: 'ok',
        },
      }),
    ])
    const tools = s.entries.filter((e) => e.kind === 'tool')
    expect(tools[0]?.browser).toEqual({ connect: true, reason: '需要读取 CRM 客户列表' })
    expect(tools[1]?.browser).toEqual({
      site: 'crm.example.com',
      url: 'https://crm.example.com/list',
      title: '客户列表',
      purpose: '读取客户列表',
      outcome: 'ok',
    })
    expect(tools[1]?.target).toBeUndefined()
    expect(tools.every((e) => e.browserTool)).toBe(true)
  })

  it('browser_connect 后任务无文本结束：不再紧跟「已完成」兜底卡（提示卡即本轮结论）', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '帮我在供应商门户查一下订单状态')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'browser_connect', title: '需要连接浏览器' }),
      ev('t1', 2, 'tool_result', {
        callId: 'c1',
        capabilityId: 'browser_connect',
        ok: true,
        browserConnect: true,
        reason: '需要打开供应商门户',
      }),
      ev('t1', 3, 'state_change', { to: 'done', result: { summary: '' } }),
    ])
    expect(s.entries.filter((e) => e.kind === 'result')).toEqual([])
    expect(s.terminal).toBe(true)
  })
})

describe('运行时新事件（r2-runtime）', () => {
  it('assistant_delta {seq, index, text} 按回合拼接，assistant_message 整段替换', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '你好')
    s = applyAgentEvent(s, ev('t1', 1, 'assistant_delta', { seq: 1, index: 0, text: '你' }))
    s = applyAgentEvent(s, ev('t1', 2, 'assistant_delta', { seq: 1, index: 1, text: '好' }))
    expect(s.entries.filter((e) => e.kind === 'assistant').map((e) => [e.text, e.streaming])).toEqual([['你好', true]])
    s = applyAgentEvent(s, ev('t1', 3, 'assistant_message', { seq: 1, text: '你好！' }))
    const a = s.entries.filter((e) => e.kind === 'assistant')
    expect(a.length).toBe(1)
    expect(a[0]?.text).toBe('你好！')
    expect(a[0]?.streaming).toBeFalsy()
  })

  it('origin_changed：给一条说明（同一任务只一次）', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '看看这封邮件')
    s = applyAgentEvent(s, ev('t1', 1, 'origin_changed', { to: 'autonomous' }))
    s = applyAgentEvent(s, ev('t1', 2, 'origin_changed', { to: 'autonomous' }))
    expect(s.entries.filter((e) => e.kind === 'notice' && e.noticeCode === 'origin_changed').length).toBe(1)
  })

  it('auto_rule_applied：每次按规则自动执行给一条可撤销的提示（ADR-266），重放不重复', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '按这个网页新建客户')
    const payload = { ruleId: 'r1', label: '客户关系管理 · 新建/修改客户', title: '新建客户', callId: 'c1' }
    s = applyAgentEvent(s, ev('t1', 3, 'auto_rule_applied', payload))
    s = applyAgentEvent(s, ev('t1', 3, 'auto_rule_applied', payload))
    s = applyAgentEvent(s, ev('t1', 5, 'auto_rule_applied', { ...payload, title: '修改客户', callId: 'c2' }))
    const ns = s.entries.filter((e) => e.kind === 'notice' && e.noticeCode === 'auto_rule')
    expect(ns.length).toBe(2)
    expect(ns[0]?.notice?.autoRule).toEqual({ ruleId: 'r1', label: '客户关系管理 · 新建/修改客户', title: '新建客户' })
    expect(ns[1]?.notice?.autoRule?.title).toBe('修改客户')
    // 缺少规则 ID 的事件不显示（无法撤销）
    s = applyAgentEvent(s, ev('t1', 6, 'auto_rule_applied', { label: 'x' }))
    expect(s.entries.filter((e) => e.noticeCode === 'auto_rule').length).toBe(2)
  })

  it('origin_changed：记录外部内容来源（reason），用于讲清原因', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '抓一下这个网页')
    s = applyAgentEvent(s, ev('t1', 1, 'origin_changed', { to: 'autonomous', reason: 'sandbox_output' }))
    const n = s.entries.find((e) => e.noticeCode === 'origin_changed')
    expect(n?.notice?.originReason).toBe('sandbox_output')
  })

  it('命令审批问题保留 kind、command 与 reason', () => {
    expect(
      parseQuestions([
        {
          id: 'approve_bash_ab',
          kind: 'command_approval',
          command: 'rm -rf build',
          reason: 'sandbox_output',
          text: '命令访问过网络，内容可能来自外部网站，请确认后再继续。',
          options: ['允许执行', '本次对话内都允许', '不执行'],
        },
      ]),
    ).toEqual([
      {
        id: 'approve_bash_ab',
        text: '命令访问过网络，内容可能来自外部网站，请确认后再继续。',
        options: ['允许执行', '本次对话内都允许', '不执行'],
        kind: 'command_approval',
        command: 'rm -rf build',
        reason: 'sandbox_output',
      },
    ])
  })

  it('命令审批按钮：按服务端选项映射主按钮/次按钮/会话级；旧任务只有两个选项时不给会话级', () => {
    const three = commandApprovalChoices({
      id: 'approve_bash_ab',
      text: 'x',
      kind: 'command_approval',
      options: ['允许执行', '本次对话内都允许', '不执行'],
    })
    expect(three).toEqual({ allow: '允许执行', session: '本次对话内都允许', deny: '不执行' })
    const two = commandApprovalChoices({ id: 'approve_bash_ab', text: 'x', options: ['允许执行', '不执行'] })
    expect(two).toEqual({ allow: '允许执行', deny: '不执行' })
    expect(COMMAND_APPROVAL.session).toBe('本次对话内都允许')
  })
})

describe('记忆工具（ADR-258）', () => {
  it('memory_save → 条目带「已记住」内容与记忆 ID；memory_forget → forgotten；缺字段时忽略', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '记住：我负责华东区')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'm1', capabilityId: 'memory_save', title: '记住：我负责华东区' }),
      ev('t1', 2, 'tool_result', {
        callId: 'm1',
        capabilityId: 'memory_save',
        ok: true,
        memory: { op: 'saved', id: 'mem-1', content: '我负责华东区', kind: 'fact', source: 'conversation' },
      }),
      ev('t1', 3, 'tool_started', { callId: 'm2', capabilityId: 'memory_forget', title: '忘记一条记忆' }),
      ev('t1', 4, 'tool_result', {
        callId: 'm2',
        capabilityId: 'memory_forget',
        ok: true,
        memory: { op: 'forgotten', id: 'mem-0' },
      }),
      ev('t1', 5, 'tool_started', { callId: 'm3', capabilityId: 'memory_save', title: '记住' }),
      ev('t1', 6, 'tool_result', { callId: 'm3', capabilityId: 'memory_save', ok: true, memory: { op: 'saved' } }),
    ])
    const tools = s.entries.filter((e) => e.kind === 'tool')
    expect(tools[0]?.memory).toEqual({
      op: 'saved',
      id: 'mem-1',
      content: '我负责华东区',
      kind: 'fact',
      source: 'conversation',
    })
    expect(tools[1]?.memory).toEqual({ op: 'forgotten', id: 'mem-0' })
    expect(tools[2]?.memory).toBeUndefined()
  })

  it('去重合并（ADR-344）：updated 带旧内容；existing 仍显示已记住', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '我现在负责华南区')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'u1', capabilityId: 'memory_save', title: '记住' }),
      ev('t1', 2, 'tool_result', {
        callId: 'u1',
        capabilityId: 'memory_save',
        ok: true,
        memory: { op: 'updated', id: 'mem-1', content: '我负责华南区', previous: '我负责华东区', kind: 'fact' },
      }),
    ])
    const tool = s.entries.find((e) => e.kind === 'tool')
    expect(tool?.memory).toEqual({
      op: 'updated',
      id: 'mem-1',
      content: '我负责华南区',
      previous: '我负责华东区',
      kind: 'fact',
    })
  })
})

describe('连接器（ADR-401～404）', () => {
  it('需要连接的问题保留连接器名称与标题', () => {
    expect(
      parseQuestions([
        {
          id: 'connect_dingtalk',
          kind: 'connector_connect',
          connector: 'dingtalk',
          connectorTitle: '钉钉',
          text: '助理要用你的钉钉，需要你先授权一次。',
          options: ['已连接，继续', '这次不用'],
        },
      ]),
    ).toEqual([
      {
        id: 'connect_dingtalk',
        text: '助理要用你的钉钉，需要你先授权一次。',
        options: ['已连接，继续', '这次不用'],
        kind: 'connector_connect',
        connector: 'dingtalk',
        connectorTitle: '钉钉',
      },
    ])
  })

  it('tool_result 的 connector 信息进入步骤（只接受合法名称与已知状态）', () => {
    let s = appendUserMessage(initialConversationState(), 't1', '看下钉钉待办')
    s = run(s, [
      ev('t1', 1, 'tool_started', { callId: 'c1', capabilityId: 'connector_run', title: '使用钉钉' }),
      ev('t1', 2, 'tool_result', {
        callId: 'c1',
        ok: false,
        connector: { name: 'dingtalk', title: '钉钉', status: 'not_enabled', kind: 'read' },
      }),
      ev('t1', 3, 'tool_started', { callId: 'c2', capabilityId: 'connector_run', title: '使用钉钉' }),
      ev('t1', 4, 'tool_result', { callId: 'c2', ok: false, connector: { name: '../x', title: 'x', status: 'off' } }),
    ])
    const c1 = s.entries.find((e) => e.kind === 'tool' && e.callId === 'c1')
    expect(c1?.connector).toEqual({ name: 'dingtalk', title: '钉钉', status: 'not_enabled', kind: 'read' })
    const c2 = s.entries.find((e) => e.kind === 'tool' && e.callId === 'c2')
    expect(c2?.connector).toBeUndefined()
  })
})
