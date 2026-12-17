import { type AgentTaskEvent, ApiError, type TaskStreamEvent } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  answerSummary,
  appendUserMessage,
  applyAgentEvent,
  applyTaskResult,
  artifactDisplayName,
  buildAnswers,
  buildTaskTimeline,
  buildTimelineFromTurns,
  type ChatEntry,
  type ConversationState,
  classifySendError,
  composePersonalChatInput,
  durationUnits,
  followTaskEvents,
  initialConversationState,
  isTerminalTaskState,
  MAX_MESSAGE_LENGTH,
  markQuestionAnswered,
  originKey,
  parseArtifacts,
  parseQuestions,
  pastedFromAfterInput,
  pastedFromFor,
  resumeErrorInfo,
  skipReasonKey,
  summaryFromDonePayload,
  taskDurationMs,
  taskReasonKey,
  taskStateKey,
  taskStateTone,
  toolStatusKey,
  toolTitleText,
  turnFailReasonKey,
  validateMessage,
} from './personalAssistant.ts'

const ev = (seq: number, type: string, payload: Record<string, unknown> = {}, taskId = 't1'): AgentTaskEvent => ({
  taskId,
  seq,
  at: `2026-12-14T09:00:${String(seq).padStart(2, '0')}Z`,
  type,
  payload,
})

const run = (
  events: AgentTaskEvent[],
  start: ConversationState = appendUserMessage(initialConversationState(), 't1', '帮我整理合同'),
) => events.reduce((s, e) => applyAgentEvent(s, e), start)

describe('消息校验', () => {
  it('validateMessage：空/纯空白 → required；按字符数 ≤4000；去首尾空白', () => {
    expect(validateMessage('   ')).toEqual({ ok: false, error: 'required' })
    expect(validateMessage(' 你好 ')).toEqual({ ok: true, message: '你好' })
    expect(validateMessage('a'.repeat(MAX_MESSAGE_LENGTH))).toEqual({ ok: true, message: 'a'.repeat(4000) })
    expect(validateMessage('a'.repeat(MAX_MESSAGE_LENGTH + 1))).toEqual({ ok: false, error: 'tooLong' })
    // 按字符（code point）计数而非 UTF-16 长度
    expect(validateMessage('😀'.repeat(4000)).ok).toBe(true)
    expect(validateMessage('😀'.repeat(4001))).toEqual({ ok: false, error: 'tooLong' })
  })

  it('classifySendError：conflict / unavailable / 其他', () => {
    expect(
      classifySendError(new ApiError(409, { code: 'conflict', message: '同时运行的任务已达 3 个', retryable: false })),
    ).toBe('conflict')
    expect(classifySendError(new ApiError(503, { code: 'unavailable', message: '暂不可用', retryable: true }))).toBe(
      'unavailable',
    )
    expect(classifySendError(new ApiError(500, { code: 'internal', message: 'x', retryable: false }))).toBe('other')
    expect(classifySendError(new Error('x'))).toBe('other')
  })
})

describe('粘贴来源标记（pastedFrom，H3 外部内容按外部来源处理）', () => {
  it('pastedFromFor：剪贴板为单个 http(s) URL 时附来源 URL，否则保守记为 clipboard；不读剪贴板权限、不抛错', () => {
    const data = (m: Record<string, string>) => ({ getData: (f: string) => m[f] ?? '' })
    // text/uri-list（浏览器复制链接/地址栏常见）：跳过注释行，取首个 http(s) URL
    expect(pastedFromFor(data({ 'text/uri-list': '# comment\r\nhttps://example.com/doc\r\n' }))).toBe(
      'clipboard:https://example.com/doc',
    )
    // 纯文本恰好是单个 URL
    expect(pastedFromFor(data({ 'text/plain': '  https://example.com/x  ' }))).toBe('clipboard:https://example.com/x')
    // 普通多行文本 / 含 URL 的段落 / 非 http(s) 协议 → 只用保守标记 clipboard
    expect(pastedFromFor(data({ 'text/plain': '第一行\n第二行' }))).toBe('clipboard')
    expect(pastedFromFor(data({ 'text/plain': '见 https://example.com/a 这段' }))).toBe('clipboard')
    expect(pastedFromFor(data({ 'text/plain': 'javascript:alert(1)' }))).toBe('clipboard')
    expect(pastedFromFor(data({ 'text/html': '<a href="https://example.com">x</a>' }))).toBe('clipboard')
    // 空/缺失/抛错 → 仍保守记 clipboard
    expect(pastedFromFor(undefined)).toBe('clipboard')
    expect(pastedFromFor(null)).toBe('clipboard')
    expect(pastedFromFor({})).toBe('clipboard')
    expect(
      pastedFromFor({
        getData: () => {
          throw new Error('denied')
        },
      }),
    ).toBe('clipboard')
    // 超长 URL 截断到与后端 maxLength(2000) 一致
    const long = `https://example.com/${'a'.repeat(2500)}`
    const mark = pastedFromFor(data({ 'text/plain': long }))
    expect(mark.startsWith('clipboard:https://example.com/')).toBe(true)
    expect(mark.length).toBe(2000)
  })

  it('粘贴轮次生命周期：粘贴后编辑保留；失败重试仍带 pastedFrom；成功/清空/新对话后纯键盘不带', () => {
    // 纯键盘：无标记，不发送 pastedFrom
    expect(composePersonalChatInput({ conversationId: 'c1', message: '纯键盘输入' })).toEqual({
      conversationId: 'c1',
      message: '纯键盘输入',
    })
    expect('pastedFrom' in composePersonalChatInput({ message: '纯键盘输入' })).toBe(false)
    // 输入框引用（ADR-346）：有引用才带 refs
    const ref = { type: 'app' as const, app: 'crm', label: '客户关系管理' }
    expect(composePersonalChatInput({ message: '看看', refs: [ref] })).toEqual({ message: '看看', refs: [ref] })
    expect('refs' in composePersonalChatInput({ message: '看看', refs: [] })).toBe(false)
    const att = { path: 'uploads/a.png', name: 'a.png', kind: 'image' as const }
    expect(composePersonalChatInput({ message: '', attachments: [att] })).toEqual({ message: '', attachments: [att] })
    expect('attachments' in composePersonalChatInput({ message: '看看', attachments: [] })).toBe(false)

    // 粘贴 → 继续编辑：标记保留
    let mark: string | undefined = pastedFromFor({ getData: () => 'https://example.com/doc' })
    expect(mark).toBe('clipboard:https://example.com/doc')
    mark = pastedFromAfterInput(mark, '帮我总结这份文档并发给法务')
    expect(mark).toBe('clipboard:https://example.com/doc')
    const first = composePersonalChatInput({
      conversationId: 'c1',
      message: '帮我总结这份文档并发给法务',
      pastedFrom: mark,
    })
    expect(first).toEqual({
      conversationId: 'c1',
      message: '帮我总结这份文档并发给法务',
      pastedFrom: 'clipboard:https://example.com/doc',
    })
    // 发送失败保留输入 → 标记未清，重试仍带 pastedFrom
    const retry = composePersonalChatInput({
      conversationId: 'c1',
      message: '帮我总结这份文档并发给法务',
      pastedFrom: mark,
    })
    expect(retry).toEqual(first)

    // 发送成功 → 标记重置；下一轮纯键盘输入不带 pastedFrom
    mark = undefined
    const next = composePersonalChatInput({ conversationId: 'c1', message: '再发给法务', pastedFrom: mark })
    expect(next).toEqual({ conversationId: 'c1', message: '再发给法务' })
    expect('pastedFrom' in next).toBe(false)

    // 清空输入（含只剩空白）→ 标记清除；随后键盘输入不带
    mark = pastedFromFor({ getData: () => 'https://example.com/a' })
    mark = pastedFromAfterInput(mark, '  ')
    mark = pastedFromAfterInput(mark, '新问题')
    expect(mark).toBeUndefined()
    expect(composePersonalChatInput({ message: '新问题', pastedFrom: mark })).toEqual({ message: '新问题' })

    // 新对话（页面清空 pastedFrom）→ 不带
    expect(composePersonalChatInput({ message: '新对话里的输入', pastedFrom: undefined })).toEqual({
      message: '新对话里的输入',
    })
    // 空白 pastedFrom 不发送
    expect(composePersonalChatInput({ message: 'x', pastedFrom: '   ' })).toEqual({ message: 'x' })
  })

  it('appendUserMessage：粘贴轮次的用户条目带 pasted 标记（对话里展示轻提示）；纯键盘不带该字段', () => {
    const pasted = appendUserMessage(initialConversationState(), 't1', '粘贴的外部内容', true)
    expect(pasted.entries[0]).toMatchObject({ kind: 'user', taskId: 't1', text: '粘贴的外部内容', pasted: true })
    const keyboard = appendUserMessage(initialConversationState(), 't1', '纯键盘输入')
    const entry = keyboard.entries[0] as ChatEntry
    expect(entry.kind).toBe('user')
    expect(entry.pasted).toBeUndefined()
    expect('pasted' in entry).toBe(false)
  })
})

describe('任务状态/原因/工具标题业务化', () => {
  it('taskStateKey/tone/terminal：未知状态归 other；blocked/failed 等终态判定', () => {
    expect(taskStateKey('waiting_user')).toBe('waiting_user')
    expect(taskStateKey('weird')).toBe('other')
    expect(taskStateKey(undefined)).toBe('other')
    expect(taskStateTone('running')).toBe('processing')
    expect(taskStateTone('waiting_user')).toBe('warning')
    expect(taskStateTone('blocked')).toBe('error')
    expect(taskStateTone('done')).toBe('success')
    expect(taskStateTone('cancelled')).toBe('neutral')
    expect(isTerminalTaskState('done')).toBe(true)
    expect(isTerminalTaskState('failed')).toBe(true)
    expect(isTerminalTaskState('cancelled')).toBe(true)
    expect(isTerminalTaskState('blocked')).toBe(false)
    expect(isTerminalTaskState('waiting_user')).toBe(false)
    expect(originKey('autonomous')).toBe('autonomous')
    expect(originKey('weird')).toBe('other')
    expect(taskReasonKey('model_unavailable')).toBe('model_unavailable')
    expect(taskReasonKey('weird')).toBe('other')
    expect(turnFailReasonKey('truncated')).toBe('truncated')
    expect(turnFailReasonKey('x')).toBe('other')
    expect(skipReasonKey('budget_exhausted')).toBe('budget_exhausted')
    expect(skipReasonKey('x')).toBe('other')
  })

  it('toolTitleText：能力 ID 形态标题不外露；toolStatusKey 覆盖各状态', () => {
    expect(toolTitleText('执行命令')).toBe('执行命令')
    expect(toolTitleText('crm.customer.create')).toBeUndefined()
    expect(toolTitleText('  ')).toBeUndefined()
    expect(toolTitleText(undefined)).toBeUndefined()
    expect(toolStatusKey({ status: 'started' })).toBe('personalAssistant.toolStatus.started')
    expect(toolStatusKey({ status: 'ok' })).toBe('personalAssistant.toolStatus.ok')
    expect(toolStatusKey({ status: 'error' })).toBe('personalAssistant.toolStatus.error')
    expect(toolStatusKey({ status: 'waiting_user', waitingUser: true })).toBe(
      'personalAssistant.toolStatus.waitingUser',
    )
    expect(toolStatusKey({ status: 'pending', pendingType: 'confirmation' })).toBe(
      'personalAssistant.toolStatus.pendingConfirmation',
    )
    expect(toolStatusKey({ status: 'pending', pendingType: 'approval' })).toBe(
      'personalAssistant.toolStatus.pendingApproval',
    )
    expect(toolStatusKey({ status: 'pending', pendingType: 'incomplete_effect' })).toBe(
      'personalAssistant.toolStatus.pendingIncomplete',
    )
    expect(toolStatusKey({ status: 'skipped', skipReasonKey: 'budget_exhausted' })).toBe(
      'personalAssistant.toolStatus.skippedBudget',
    )
    expect(toolStatusKey({ status: 'skipped', skipReasonKey: 'max_tokens' })).toBe(
      'personalAssistant.toolStatus.skippedTruncated',
    )
    expect(toolStatusKey({ status: 'skipped', skipReasonKey: 'other' })).toBe(
      'personalAssistant.toolStatus.skippedOther',
    )
  })
})

describe('ask_user 问题解析与回答构造', () => {
  const questions = parseQuestions([
    { id: 'q1', text: '选哪个季度？', options: ['Q3', 'Q4'] },
    { id: 'q2', text: '发给谁？', options: ['法务', '财务'], multiple: true },
    { id: 'q3', text: '补充说明', options: [] },
    { id: '', text: '无效' },
    'raw',
  ])

  it('parseQuestions：保留 id/text/options/multiple，过滤无效项', () => {
    expect(questions).toEqual([
      { id: 'q1', text: '选哪个季度？', options: ['Q3', 'Q4'] },
      { id: 'q2', text: '发给谁？', options: ['法务', '财务'], multiple: true },
      { id: 'q3', text: '补充说明' },
    ])
  })

  it('buildAnswers：单选取选项或自填；多选合并为数组；缺答返回 missing；answerSummary 折叠', () => {
    const built = buildAnswers(questions, {
      q1: { selected: ['Q4'], other: '' },
      q2: { selected: ['法务'], other: '总经理' },
      q3: { selected: [], other: ' 尽快 ' },
    })
    expect(built).toEqual({
      ok: true,
      answers: { q1: 'Q4', q2: ['法务', '总经理'], q3: '尽快' },
    })
    if (built.ok) expect(answerSummary(questions, built.answers)).toBe('Q4；法务、总经理；尽快')
    // 单选自填优先
    expect(buildAnswers([{ id: 'q', text: 'x', options: ['A'] }], { q: { selected: ['A'], other: 'B' } })).toEqual({
      ok: true,
      answers: { q: 'B' },
    })
    expect(buildAnswers(questions, { q1: { selected: [], other: '' } })).toEqual({
      ok: false,
      missing: ['q1', 'q2', 'q3'],
    })
  })
})

describe('对话状态归约（SSE 事件 → 对话条目）', () => {
  it('用户消息 → assistant 文本 → 工具调用/结果 → done（复用最后 assistant 文本，不重复）', () => {
    const s = run([
      ev(1, 'turn_started', { seq: 1 }),
      ev(2, 'assistant_message', { seq: 1, text: '我先查一下合同。' }),
      ev(3, 'tool_started', { callId: 'c1', capabilityId: 'crm.contract.list', title: '查询合同', sideEffect: false }),
      ev(4, 'tool_result', { callId: 'c1', ok: true }),
      ev(5, 'assistant_message', { seq: 2, text: '已整理好上季度合同。' }),
      ev(6, 'turn_completed', { seq: 2, stopReason: 'end_turn' }),
      ev(7, 'state_change', { from: 'running', to: 'done' }),
    ])
    expect(s.taskState).toBe('done')
    expect(s.lastSeq).toBe(7)
    expect(s.terminal).toBe(true)
    expect(s.lastAssistantText).toBe('已整理好上季度合同。')
    expect(s.entries.map((e) => e.kind)).toEqual(['user', 'assistant', 'tool', 'assistant'])
    expect(s.entries[0]).toMatchObject({ kind: 'user', text: '帮我整理合同' })
    expect(s.entries[2]).toMatchObject({ kind: 'tool', callId: 'c1', title: '查询合同', toolStatus: 'ok' })
    // 无 result.summary 时 done 不重复追加 assistant 文本
    expect(s.entries.some((e) => e.kind === 'result')).toBe(false)
  })

  it('done 事件带 result.summary 且与 assistant 文本不同 → 追加结果卡；没有 assistant 文本 → 追加兜底结果卡', () => {
    const withSummary = run([
      ev(1, 'assistant_message', { text: '过程说明' }),
      ev(2, 'state_change', { to: 'done', result: { summary: '最终结果摘要' } }),
    ])
    expect(withSummary.entries.at(-1)).toMatchObject({ kind: 'result', text: '最终结果摘要' })
    const noText = run(
      [ev(1, 'state_change', { to: 'done' })],
      appendUserMessage(initialConversationState(), 't1', 'hi'),
    )
    expect(noText.entries.at(-1)).toMatchObject({ kind: 'result', text: '' })
    expect(summaryFromDonePayload({ summary: ' 直接摘要 ' })).toBe('直接摘要')
    expect(summaryFromDonePayload({ result: { summary: 'r' } })).toBe('r')
    expect(summaryFromDonePayload({})).toBeUndefined()
  })

  it('waiting_user：tool_result.questions 生成问题卡；回答后折叠为摘要', () => {
    const questions = [{ id: 'q1', text: '选哪个季度？', options: ['Q3', 'Q4'] }]
    const s = run([
      ev(1, 'tool_started', { callId: 'c1', title: '向用户提问', sideEffect: false }),
      ev(2, 'tool_result', { callId: 'c1', ok: true, status: 'waiting_user', questions }),
      ev(3, 'state_change', { from: 'running', to: 'waiting_user' }),
    ])
    expect(s.taskState).toBe('waiting_user')
    expect(s.terminal).toBe(false)
    const q = s.entries.find((e) => e.kind === 'question')
    expect(q).toBeDefined()
    expect(q?.questions).toEqual(questions)
    expect(q?.answered).toBeUndefined()
    const tool = s.entries.find((e) => e.kind === 'tool')
    expect(tool?.toolStatus).toBe('waiting_user')
    expect(toolStatusKey({ status: 'waiting_user', waitingUser: true })).toContain('waitingUser')
    const answered = markQuestionAnswered(s, q?.id ?? '', 'Q4')
    expect(answered.entries.find((e) => e.id === q?.id)).toMatchObject({ answered: true, answerSummary: 'Q4' })
  })

  it('waiting_approval：提示等待确认/审批（含 waitingFor 类型）；重复状态不堆叠', () => {
    const s = run([
      ev(1, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'approval', id: 'ap-1' } }),
      ev(2, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: 'c-1' } }),
    ])
    const notices = s.entries.filter((e) => e.kind === 'notice')
    expect(notices).toHaveLength(1)
    expect(notices[0]).toMatchObject({ noticeCode: 'waiting_approval', notice: { waitingForType: 'confirmation' } })
  })

  it('turn_failed：retryable 警告/不可重试错误；连续重试提示合并', () => {
    const retry = run([
      ev(1, 'turn_failed', { seq: 1, reason: 'model_error', retryable: true, failures: 1 }),
      ev(2, 'turn_failed', { seq: 1, reason: 'model_error', retryable: true, failures: 2 }),
    ])
    expect(retry.entries.filter((e) => e.kind === 'notice')).toHaveLength(1)
    expect(retry.entries.at(-1)).toMatchObject({
      noticeCode: 'turn_failed',
      notice: { turnReasonKey: 'model_error', retryable: true },
    })
    const failed = run([ev(1, 'turn_failed', { seq: 1, reason: 'truncated', retryable: false })])
    expect(failed.entries.at(-1)).toMatchObject({ noticeCode: 'turn_failed', notice: { turnReasonKey: 'truncated' } })
  })

  it('failed / blocked / cancelled：业务提示（优先后端 message，其次 reason 键）与终态标记', () => {
    const failed = run([
      ev(1, 'state_change', {
        to: 'failed',
        error: { reason: 'budget_exhausted', message: '任务预算已用尽：模型 token 用量超过上限' },
      }),
    ])
    expect(failed.terminal).toBe(true)
    expect(failed.entries.at(-1)).toMatchObject({
      noticeCode: 'failed',
      notice: { errorMessage: '任务预算已用尽：模型 token 用量超过上限', errorReasonKey: 'budget_exhausted' },
    })
    const blocked = run([
      ev(1, 'state_change', { to: 'blocked', error: { reason: 'incomplete_effect', message: '存在未记录的副作用' } }),
    ])
    expect(blocked.terminal).toBe(false)
    expect(blocked.taskState).toBe('blocked')
    expect(blocked.entries.at(-1)).toMatchObject({ noticeCode: 'blocked' })
    const cancelled = run([ev(1, 'state_change', { to: 'cancelled' })])
    expect(cancelled.terminal).toBe(true)
    expect(cancelled.entries.at(-1)).toMatchObject({ noticeCode: 'cancelled' })
  })

  it('工具结果异常形态：pending 确认/审批/未决副作用、skipped 原因、error、未知 callId；不暴露原始能力 ID 标题', () => {
    const s = run([
      ev(1, 'tool_started', { callId: 'c1', title: 'crm.customer.create', sideEffect: true }),
      ev(2, 'tool_result', { callId: 'c1', ok: false, pending: 'confirmation' }),
      ev(3, 'tool_started', { callId: 'c2', title: '执行命令', sideEffect: true }),
      ev(4, 'tool_result', { callId: 'c2', ok: false, skipped: true, reason: 'budget_exhausted' }),
      ev(5, 'tool_result', { callId: 'c3', ok: false, error: true }),
    ])
    const tools = s.entries.filter((e) => e.kind === 'tool')
    expect(tools.find((t) => t.callId === 'c1')).toMatchObject({
      sideEffect: true,
      toolStatus: 'pending',
      pendingType: 'confirmation',
    })
    expect(tools.find((t) => t.callId === 'c1')?.title).toBeUndefined()
    expect(tools.find((t) => t.callId === 'c2')).toMatchObject({
      title: '执行命令',
      toolStatus: 'skipped',
      skipReasonKey: 'budget_exhausted',
    })
    expect(tools.find((t) => t.callId === 'c3')).toMatchObject({ toolStatus: 'error' })
    // 条目 ID 不泄露能力 ID 字符串
    expect(tools.find((t) => t.callId === 'c1')?.id).toBe('tool:t1:c1')
  })

  it('applyTaskResult：补终态事件（result 先到/重连只拿 result）并标记 streamDone', () => {
    const s0 = appendUserMessage(initialConversationState(), 't1', 'hi')
    const s1 = applyAgentEvent(s0, ev(1, 'assistant_message', { text: '完成了' }))
    const r = applyTaskResult(s1, { taskId: 't1', state: 'done', lastSeq: 5 })
    expect(r.taskState).toBe('done')
    expect(r.terminal).toBe(true)
    expect(r.streamDone).toBe(true)
    expect(r.lastSeq).toBe(5)
    expect(r.entries.map((e) => e.kind)).toEqual(['user', 'assistant'])
    // 未知终态（failed）补提示
    const f = applyTaskResult(s1, { taskId: 't1', state: 'failed', lastSeq: 6 })
    expect(f.entries.at(-1)).toMatchObject({ kind: 'notice', noticeCode: 'failed' })
  })
})

describe('SSE 断线重连（since）', () => {
  const terminal: TaskStreamEvent = {
    type: 'result',
    result: { taskId: 't1', state: 'done', lastSeq: 3 },
  }

  it('首次流在事件 2 后断线 → 以 since=2 重连；收到 3 与 result 后结束；状态序列清晰', async () => {
    const calls: number[] = []
    const statuses: Array<[string, number]> = []
    const events: AgentTaskEvent[] = []
    let results = 0
    const open = (_taskId: string, since: number): AsyncIterable<TaskStreamEvent> => {
      calls.push(since)
      return (async function* () {
        if (calls.length === 1) {
          yield { type: 'task_event', event: ev(1, 'turn_started') }
          yield { type: 'task_event', event: ev(2, 'assistant_message', { text: '处理中' }) }
          throw new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true })
        }
        yield { type: 'task_event', event: ev(3, 'state_change', { to: 'done' }) }
        yield terminal
      })()
    }
    await followTaskEvents({
      taskId: 't1',
      open,
      onEvent: (e) => events.push(e),
      onResult: () => {
        results++
      },
      onStatus: (s, since) => statuses.push([s, since]),
      retryDelayMs: 0,
      delay: async () => {},
    })
    expect(calls).toEqual([0, 2])
    expect(events.map((e) => e.seq)).toEqual([1, 2, 3])
    expect(results).toBe(1)
    expect(statuses).toEqual([
      ['connecting', 0],
      ['open', 0],
      ['reconnecting', 2],
      ['reconnecting', 2],
      ['open', 2],
      ['closed', 3],
    ])
  })

  it('流在 result 前意外结束（无异常）→ 以 since 重连补齐；终态 result 结束', async () => {
    const calls: number[] = []
    const open = (_taskId: string, since: number): AsyncIterable<TaskStreamEvent> => {
      calls.push(since)
      return (async function* () {
        if (calls.length === 1) {
          yield { type: 'task_event', event: ev(1, 'turn_started') }
          return
        }
        yield { type: 'task_event', event: ev(2, 'state_change', { to: 'done' }) }
        yield { type: 'result', result: { taskId: 't1', state: 'done', lastSeq: 2 } }
      })()
    }
    const out: AgentTaskEvent[] = []
    await followTaskEvents({
      taskId: 't1',
      open,
      onEvent: (e) => out.push(e),
      onResult: () => {},
      retryDelayMs: 0,
      delay: async () => {},
    })
    expect(calls).toEqual([0, 1])
    expect(out.map((e) => e.seq)).toEqual([1, 2])
  })

  it('不可重试错误（not_found）直接抛出、不重连；重试超限抛最后错误', async () => {
    let n = 0
    await expect(
      followTaskEvents({
        taskId: 't1',
        open: () =>
          (async function* () {
            n++
            if (n < 0) yield { type: 'result', result: { taskId: 't1', state: 'done', lastSeq: 0 } }
            throw new ApiError(404, { code: 'not_found', message: '任务不存在', retryable: false })
          })(),
        onEvent: () => {},
        onResult: () => {},
        retryDelayMs: 0,
        delay: async () => {},
      }),
    ).rejects.toMatchObject({ code: 'not_found' })
    expect(n).toBe(1)

    let attempts = 0
    await expect(
      followTaskEvents({
        taskId: 't1',
        maxRetries: 2,
        open: () =>
          (async function* () {
            attempts++
            if (attempts < 0) yield { type: 'result', result: { taskId: 't1', state: 'done', lastSeq: 0 } }
            throw new ApiError(0, { code: 'unavailable', message: '网络错误', retryable: true })
          })(),
        onEvent: () => {},
        onResult: () => {},
        retryDelayMs: 0,
        delay: async () => {},
      }),
    ).rejects.toMatchObject({ code: 'unavailable' })
    expect(attempts).toBe(3)
  })

  it('abort 后停止（不再重连，不抛错）', async () => {
    const ac = new AbortController()
    let calls = 0
    await followTaskEvents({
      taskId: 't1',
      signal: ac.signal,
      open: (_t, _s, signal) => {
        calls++
        return (async function* () {
          yield { type: 'task_event', event: ev(1, 'turn_started') }
          ac.abort()
          signal?.throwIfAborted()
        })()
      },
      onEvent: () => {},
      onResult: () => {},
      retryDelayMs: 0,
      delay: async () => {},
    })
    expect(calls).toBe(1)
  })
})

describe('继续任务失败归类（resumeErrorInfo）', () => {
  it('conflict：保留后端业务 message（原样展示）', () => {
    const e = new ApiError(409, {
      code: 'conflict',
      message: '第 1 回合有副作用但结果未记录，不能确认继续；请先确认执行结果或取消任务',
      retryable: false,
    })
    expect(resumeErrorInfo(e)).toEqual({
      kind: 'conflict',
      backendMessage: '第 1 回合有副作用但结果未记录，不能确认继续；请先确认执行结果或取消任务',
    })
    expect(
      resumeErrorInfo(
        new ApiError(409, {
          code: 'conflict',
          message: '同时运行的任务已达 3 个，请先完成或取消其他任务',
          retryable: false,
        }),
      ),
    ).toMatchObject({
      kind: 'conflict',
      backendMessage: '同时运行的任务已达 3 个，请先完成或取消其他任务',
    })
  })

  it('其他错误（not_found/forbidden/网络/非 ApiError）归 other，交由 errorText 归类', () => {
    const notFound = new ApiError(404, { code: 'not_found', message: '任务不存在', retryable: false })
    expect(resumeErrorInfo(notFound)).toEqual({ kind: 'other', error: notFound })
    const net = new ApiError(0, { code: 'unavailable', message: '无法连接服务器', retryable: true })
    expect(resumeErrorInfo(net)).toMatchObject({ kind: 'other', error: net })
    const plain = new Error('boom')
    expect(resumeErrorInfo(plain)).toEqual({ kind: 'other', error: plain })
  })
})

describe('任务详情：时间线、产出物、耗时', () => {
  it('buildTaskTimeline：业务动作（开始处理/工具/回复/等待/完成/失败/Skill/来源）并把 tool_result 合并到对应工具行', () => {
    const items = buildTaskTimeline([
      ev(1, 'turn_started', { seq: 1 }),
      ev(2, 'assistant_message', { text: '先查一下。' }),
      ev(3, 'tool_started', { callId: 'c1', title: '查询合同', sideEffect: false }),
      ev(4, 'tool_result', { callId: 'c1', ok: true }),
      ev(5, 'tool_started', { callId: 'c2', title: 'crm.customer.create', sideEffect: true }),
      ev(6, 'tool_result', { callId: 'c2', ok: false, pending: 'approval' }),
      ev(7, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'approval', id: 'ap-1' } }),
      ev(8, 'skill_loaded', { name: '合同助手', version: 1 }),
      ev(9, 'origin_changed', { from: 'user_directive', to: 'autonomous' }),
      ev(10, 'state_change', { to: 'done' }),
    ])
    expect(items.map((i) => [i.labelKey, i.tone])).toEqual([
      ['personalAssistant.timeline.turnStarted', 'processing'],
      ['personalAssistant.timeline.assistant', 'success'],
      ['personalAssistant.timeline.tool', 'success'],
      ['personalAssistant.timeline.toolGeneric', 'warning'],
      ['personalAssistant.timeline.state.waiting_approval', 'warning'],
      ['personalAssistant.timeline.skillLoaded', 'processing'],
      ['personalAssistant.timeline.originChanged', 'warning'],
      ['personalAssistant.timeline.state.done', 'success'],
    ])
    expect(items[2]).toMatchObject({ params: { title: '查询合同' }, detailKey: 'personalAssistant.toolStatus.ok' })
    expect(items[3]).toMatchObject({ detailKey: 'personalAssistant.toolStatus.pendingApproval' })
    expect(items[4]).toMatchObject({ detailKey: 'personalAssistant.timeline.awaitApproval' })
    expect(items[5]?.params).toEqual({ name: '合同助手' })
    // 工具行不把能力 ID 当标题展示
    expect(JSON.stringify(items)).not.toContain('crm.customer.create')
  })

  it('buildTaskTimeline：失败/阻塞带业务错误消息；重试中的 turn_failed 为警告；无事件时 turns 兜底', () => {
    const failed = buildTaskTimeline([
      ev(1, 'turn_failed', { seq: 1, reason: 'model_error', retryable: true }),
      ev(2, 'state_change', { to: 'failed', error: { reason: 'model_unavailable', message: '模型未配置' } }),
    ])
    expect(failed[0]).toMatchObject({ labelKey: 'personalAssistant.timeline.turnRetry', tone: 'warning' })
    expect(failed[1]).toMatchObject({
      labelKey: 'personalAssistant.timeline.state.failed',
      tone: 'error',
      detail: '模型未配置',
    })
    const noMsg = buildTaskTimeline([ev(1, 'state_change', { to: 'blocked', error: { reason: 'incomplete_effect' } })])
    expect(noMsg[0]).toMatchObject({ detailKey: 'personalAssistant.taskReason.incomplete_effect' })
    const fallback = buildTimelineFromTurns([
      { seq: 1, state: 'done', startedAt: '2026-12-14T09:00:00Z' },
      { seq: 2, state: 'failed', startedAt: '2026-12-14T09:01:00Z' },
    ])
    // 步骤兜底不外露回合序号
    expect(fallback.map((i) => [i.labelKey, i.tone, i.params])).toEqual([
      ['personalAssistant.timeline.stepDone', 'success', undefined],
      ['personalAssistant.timeline.stepFailed', 'error', undefined],
    ])
  })

  it('parseArtifacts：安全解析产出物、过滤无效项、显示名回退 workspace 文件名', () => {
    const items = parseArtifacts([
      { kind: 'file', name: 'contracts.xlsx', bytes: 2048, sha256: 'abc', appKey: 'crm', fileId: 'f1' },
      { kind: 'file', workspacePath: 'artifacts/report.pdf', bytes: 1024 },
      null,
      'raw',
      { sha256: 'x' },
    ])
    expect(items).toHaveLength(3)
    expect(items[0]).toMatchObject({
      kind: 'file',
      name: 'contracts.xlsx',
      bytes: 2048,
      sha256: 'abc',
      appKey: 'crm',
      fileId: 'f1',
    })
    expect(artifactDisplayName(items[1] as (typeof items)[number])).toBe('report.pdf')
    expect(artifactDisplayName(items[0] as (typeof items)[number])).toBe('contracts.xlsx')
    expect(artifactDisplayName(items[2] as (typeof items)[number])).toBeUndefined()
    expect(parseArtifacts(null)).toEqual([])
    expect(parseArtifacts({})).toEqual([])
  })

  it('durationUnits / taskDurationMs：秒/分/小时拆分与非法时间处理', () => {
    expect(durationUnits(45_000)).toEqual({ value: '45', unit: 'seconds' })
    expect(durationUnits(90_000)).toEqual({ value: '1.5', unit: 'minutes' })
    expect(durationUnits(7_200_000)).toEqual({ value: '2', unit: 'hours' })
    expect(durationUnits(-5)).toEqual({ value: '0', unit: 'seconds' })
    expect(durationUnits(Number.NaN)).toEqual({ value: '0', unit: 'seconds' })
    expect(taskDurationMs({ createdAt: '2026-12-14T09:00:00Z', updatedAt: '2026-12-14T09:01:30Z' })).toBe(90_000)
    expect(taskDurationMs({ createdAt: 'bad', updatedAt: 'bad' })).toBe(0)
  })
})
