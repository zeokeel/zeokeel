import { describe, expect, it } from 'vitest'
import { appendUserMessage, applyAgentEvent, type ChatEntry, initialConversationState } from './assistantThread.ts'
import {
  commandSummary,
  groupProcess,
  type ProcessGroup,
  processSummary,
  processTiming,
  thinkingElapsedMs,
} from './assistantThreadProcess.ts'
import { stepGroupSummary, stepLabel, stepState } from './assistantThreadSteps.ts'
import type { AgentTaskEvent } from './personalAssistant.ts'

const at = (s: number) => `2026-12-16T09:00:${String(s).padStart(2, '0')}Z`
const ev = (seq: number, type: string, payload: Record<string, unknown> = {}, taskId = 't1'): AgentTaskEvent => ({
  taskId,
  seq,
  at: at(seq),
  type,
  payload,
})
const run = (events: AgentTaskEvent[], goal = '统计质数') =>
  events.reduce(applyAgentEvent, appendUserMessage(initialConversationState(), 't1', goal))
const processes = (items: ReturnType<typeof groupProcess>) =>
  items.filter((i): i is ProcessGroup => i.kind === 'process')
const kinds = (items: ReturnType<typeof groupProcess>) =>
  items.map((i) => (i.kind === 'process' ? 'process' : i.entry.kind))

/** 一次典型任务：思考 → 命令 → 思考 → 写文件 → 思考 → 最终回答 → 完成。 */
const typical = () =>
  run([
    ev(1, 'state_change', { to: 'running' }),
    ev(2, 'assistant_thinking_delta', { seq: 1, text: 'Need to count primes.' }),
    ev(4, 'assistant_message', { seq: 1, text: '' }),
    ev(5, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'python3 count.py' }),
    ev(7, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: true }),
    ev(8, 'assistant_thinking_delta', { seq: 2, text: 'Write the report.' }),
    ev(9, 'assistant_message', { seq: 2, text: '' }),
    ev(10, 'tool_started', { callId: 'c2', capabilityId: 'write_file', title: '写文件' }),
    ev(11, 'tool_result', { callId: 'c2', capabilityId: 'write_file', ok: true }),
    ev(12, 'assistant_thinking_delta', { seq: 3, text: 'Now finish.' }),
    ev(13, 'assistant_delta', { seq: 3, delta: '共 25 个质数。' }),
    ev(14, 'assistant_message', { seq: 3, text: '共 25 个质数。' }),
    ev(20, 'state_change', { to: 'done' }),
  ])

describe('处理过程合并为一行（U1，ADR-367）', () => {
  it('一轮回答里交替的思考与步骤合成一个处理过程，回答在它下面', () => {
    const s = typical()
    const items = groupProcess(s.entries)
    expect(kinds(items)).toEqual(['user', 'process', 'assistant'])
    const g = processes(items)[0] as ProcessGroup
    expect(g.items.map((i) => i.kind)).toEqual(['thinking', 'step', 'thinking', 'step', 'thinking'])
    expect(g.steps).toHaveLength(2)
  })

  it('最终回答的思考归入处理过程；回答本身不再带思考', () => {
    const s = typical()
    const answer = groupProcess(s.entries).at(-1)
    expect(answer?.kind).toBe('entry')
    const e = (answer as { entry: ChatEntry }).entry
    expect(e.text).toBe('共 25 个质数。')
    expect(e.thinking).toBeUndefined()
    expect(e.thinkingStartedAt).toBeUndefined()
  })

  it('中间的说明文字（之后还有回答）归入处理过程，只把最后一段当回答', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'assistant_message', { seq: 1, text: '我先查一下客户。' }),
      ev(3, 'tool_started', { callId: 'c1', title: '查询客户' }),
      ev(4, 'tool_result', { callId: 'c1', ok: true }),
      ev(5, 'assistant_message', { seq: 2, text: '一共 3 个客户。' }),
      ev(6, 'state_change', { to: 'done' }),
    ])
    const items = groupProcess(s.entries)
    expect(kinds(items)).toEqual(['user', 'process', 'assistant'])
    expect(processes(items)[0]?.items.map((i) => i.kind)).toEqual(['text', 'step'])
    expect((items.at(-1) as { entry: ChatEntry }).entry.text).toBe('一共 3 个客户。')
  })

  it('回答之后才交付文件：处理过程仍在回答上方', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'assistant_message', { seq: 1, text: '报告写好了。' }),
      ev(3, 'tool_started', { callId: 'c1', capabilityId: 'present_files', title: '交付文件' }),
      ev(4, 'tool_result', { callId: 'c1', capabilityId: 'present_files', ok: true }),
      ev(6, 'state_change', { to: 'done' }),
    ])
    expect(kinds(groupProcess(s.entries))).toEqual(['user', 'process', 'assistant'])
  })

  it('计划卡单独显示，在处理过程上方，不把处理过程切成两段', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c0', capabilityId: 'bash', command: 'ls' }),
      ev(3, 'tool_result', { callId: 'c0', capabilityId: 'bash', ok: true }),
      ev(4, 'tool_result', {
        callId: 'p1',
        capabilityId: 'update_plan',
        ok: true,
        plan: { items: [{ title: '统计', status: 'in_progress' }] },
      }),
      ev(5, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'python3 a.py' }),
      ev(6, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: true }),
    ])
    const items = groupProcess(s.entries)
    expect(kinds(items)).toEqual(['user', 'plan', 'process'])
    expect(processes(items)[0]?.steps).toHaveLength(2)
  })

  it('需要员工处理的卡片（追问）会结束这一段；回答后的继续处理是新的一行', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'ask_user', title: '问你' }),
      ev(3, 'tool_result', {
        callId: 'c1',
        capabilityId: 'ask_user',
        ok: true,
        status: 'waiting_user',
        questions: [{ id: 'q', text: '要哪年的？' }],
      }),
      ev(4, 'state_change', { to: 'running' }),
      ev(5, 'tool_started', { callId: 'c2', capabilityId: 'bash', command: 'ls' }),
      ev(6, 'tool_result', { callId: 'c2', capabilityId: 'bash', ok: true }),
    ])
    expect(kinds(groupProcess(s.entries))).toEqual(['user', 'process', 'question', 'process'])
  })

  it('"已记住" 等轻提示不打断处理过程', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'ls' }),
      ev(3, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: true }),
      ev(4, 'tool_started', { callId: 'm1', capabilityId: 'memory_save' }),
      ev(5, 'tool_result', { callId: 'm1', capabilityId: 'memory_save', ok: true, memory: { op: 'saved', id: 'x' } }),
      ev(6, 'tool_started', { callId: 'c2', capabilityId: 'bash', command: 'pwd' }),
      ev(7, 'tool_result', { callId: 'c2', capabilityId: 'bash', ok: true }),
    ])
    const items = groupProcess(s.entries)
    expect(kinds(items)).toEqual(['user', 'process', 'tool'])
    expect(processes(items)[0]?.steps).toHaveLength(2)
  })

  it('只思考没有步骤的简单问答：处理过程只有思考', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'assistant_thinking_delta', { seq: 1, text: 'easy' }),
      ev(5, 'assistant_delta', { seq: 1, delta: '你好' }),
      ev(6, 'assistant_message', { seq: 1, text: '你好' }),
      ev(7, 'state_change', { to: 'done' }),
    ])
    const items = groupProcess(s.entries)
    expect(kinds(items)).toEqual(['user', 'process', 'assistant'])
    expect(processSummary(processes(items)[0] as ProcessGroup, 'done')).toMatchObject({ status: 'done', steps: 0 })
  })

  it('没有思考也没有步骤：不出现处理过程', () => {
    const s = run([ev(1, 'assistant_message', { seq: 1, text: '你好' }), ev(2, 'state_change', { to: 'done' })])
    expect(kinds(groupProcess(s.entries))).toEqual(['user', 'assistant'])
  })
})

describe('思考中被停止（U5）', () => {
  it('只有思考的回复被停止：思考进处理过程，回复本身仍作为一条（显示 "已停止"）留在外面', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'assistant_thinking_delta', { seq: 1, text: 'Let me think.' }),
      ev(3, 'state_change', { to: 'cancelled' }),
    ])
    const items = groupProcess(s.entries)
    const outside = items.filter((i) => i.kind === 'entry' && i.entry.kind === 'assistant')
    expect(outside).toHaveLength(1)
    const e = (outside[0] as { entry: { stopped?: boolean; thinking?: string } }).entry
    expect(e.stopped).toBe(true)
    expect(e.thinking).toBeUndefined()
    expect(processes(items)[0]?.items.map((i) => i.kind)).toEqual(['thinking'])
    // 处理过程在前
    expect(kinds(items).indexOf('process')).toBeLessThan(kinds(items).lastIndexOf('assistant'))
  })
})

describe('处理过程的状态与用时（B4、B5）', () => {
  it('完成：N 步与总用时（从第一项开始到最后一项结束）', () => {
    const s = typical()
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    expect(processSummary(g, 'done')).toMatchObject({ status: 'done', steps: 2, failed: 0 })
    expect(processTiming(g)).toEqual({ startedAt: at(2), endedAt: at(13), ms: 11_000 })
  })

  it('运行中：当前步骤就是这一行的标题', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'python3 count.py' }),
    ])
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    const sum = processSummary(g, 'running')
    expect(sum.status).toBe('running')
    expect(sum.current?.callId).toBe('c1')
  })

  it('运行中正在思考：thinking', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'ls' }),
      ev(3, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: true }),
      ev(4, 'assistant_thinking_delta', { seq: 2, text: 'hmm' }),
    ])
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    expect(processSummary(g, 'running').status).toBe('thinking')
  })

  it('运行中、步骤都结束、模型在想下一步：working（只有最新的一段）', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'ls' }),
      ev(3, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: true }),
    ])
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    expect(processSummary(g, 'running').status).toBe('working')
    // 已被追问隔开的旧段不是最新段：按自身步骤算，已完成
    expect(processSummary(g, 'running', { latest: false }).status).toBe('done')
  })

  it('工具后已经开始输出最终回答：处理过程立即算完成，不显示 "正在想下一步"', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'ls' }),
      ev(3, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: true }),
      ev(4, 'assistant_delta', { seq: 1, delta: '已经开始回答' }),
    ])
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    expect(processSummary(g, 'running')).toMatchObject({ status: 'done', steps: 1 })
  })

  it('B4：任务停止后，全部成功的处理过程不显示已中断', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'memory_search' }),
      ev(3, 'tool_result', { callId: 'c1', capabilityId: 'memory_search', ok: true }),
      ev(4, 'state_change', { to: 'cancelled' }),
    ])
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    expect(processSummary(g, 'cancelled').status).toBe('done')
  })

  it('B4：任务停止时真正没跑完的步骤才算已停止', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'sleep 9' }),
      ev(4, 'state_change', { to: 'cancelled' }),
    ])
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    expect(processSummary(g, 'cancelled').status).toBe('stopped')
  })

  it('等员工确认时：waiting；有失败步骤：failed', () => {
    const w = [{ id: 'a', kind: 'tool', taskId: 't1', toolStatus: 'pending' } as ChatEntry]
    expect(
      processSummary(
        { kind: 'process', id: 'p', taskId: 't1', items: [{ kind: 'step', entry: w[0] as ChatEntry }], steps: w },
        'waiting_approval',
      ).status,
    ).toBe('waiting')
    const f = [{ id: 'b', kind: 'tool', taskId: 't1', toolStatus: 'error' } as ChatEntry]
    expect(
      processSummary(
        { kind: 'process', id: 'p', taskId: 't1', items: [{ kind: 'step', entry: f[0] as ChatEntry }], steps: f },
        'failed',
      ),
    ).toMatchObject({ status: 'failed', failed: 1 })
  })

  it('N3：任务整体成功时，中间失败的步骤只算附注（✓，不是失败）', () => {
    const f = [
      { id: 'a', kind: 'tool', taskId: 't1', toolStatus: 'error' } as ChatEntry,
      { id: 'b', kind: 'tool', taskId: 't1', toolStatus: 'ok' } as ChatEntry,
    ]
    const g: ProcessGroup = {
      kind: 'process',
      id: 'p',
      taskId: 't1',
      items: f.map((entry) => ({ kind: 'step' as const, entry })),
      steps: f,
    }
    expect(processSummary(g, 'done')).toMatchObject({ status: 'done', steps: 2, failed: 1 })
    // 已停止、任务还在跑的旧段：同样只是附注
    expect(processSummary(g, 'cancelled')).toMatchObject({ status: 'done', failed: 1 })
    expect(processSummary(g, 'running', { latest: false })).toMatchObject({ status: 'done', failed: 1 })
    // 只有任务失败才是失败
    expect(processSummary(g, 'failed')).toMatchObject({ status: 'failed', failed: 1 })
  })

  it('N3：回答正在输出时，之前失败过的步骤不让处理过程变红', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'python -c 1' }),
      ev(3, 'tool_result', { callId: 'c1', capabilityId: 'bash', ok: false }),
      ev(4, 'tool_started', { callId: 'c2', capabilityId: 'bash', command: 'python3 -c 1' }),
      ev(5, 'tool_result', { callId: 'c2', capabilityId: 'bash', ok: true }),
      ev(6, 'assistant_thinking_delta', { seq: 1, text: 'done' }),
      ev(7, 'assistant_delta', { seq: 1, delta: '好了' }),
    ])
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    expect(processSummary(g, 'running')).toMatchObject({ status: 'done', failed: 1 })
  })

  it('每段思考都有用时：缺结束时间时用下一项的开始时间', () => {
    const s = typical()
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    expect(thinkingElapsedMs(g, 0, Date.parse(at(30)))).toBe(2000)
    // 最后一段思考：正文开始（13 秒）时结束
    expect(thinkingElapsedMs(g, 4, Date.parse(at(30)))).toBe(1000)
    const noEnd: ProcessGroup = {
      kind: 'process',
      id: 'p',
      taskId: 't1',
      items: [
        {
          kind: 'thinking',
          entry: { id: 'a', kind: 'assistant', taskId: 't1', thinking: 'x', thinkingStartedAt: at(1) },
        },
        { kind: 'step', entry: { id: 'b', kind: 'tool', taskId: 't1', toolStatus: 'ok', startedAt: at(4) } },
      ],
      steps: [],
    }
    expect(thinkingElapsedMs(noEnd, 0, Date.parse(at(30)))).toBe(3000)
  })
})

describe('旧口径步骤组也按组内结果计算（B4、B5）', () => {
  const ok = (id: string): ChatEntry => ({ id, kind: 'tool', taskId: 't1', toolStatus: 'ok' })
  it('任务运行中，已结束的组显示已完成而不是正在处理', () => {
    expect(stepGroupSummary([ok('a'), ok('b')], 'running').status).toBe('done')
  })
  it('任务停止后，全部成功的组不显示已中断', () => {
    expect(stepGroupSummary([ok('a'), ok('b')], 'cancelled').status).toBe('done')
    expect(stepGroupSummary([ok('a'), { ...ok('b'), toolStatus: 'started' }], 'cancelled').status).toBe('stopped')
  })
})

describe('命令步骤的业务标题（U3，ADR-368）', () => {
  it('模型给了 description：直接用它，不显示命令原文', () => {
    const l = stepLabel({
      id: 'a',
      kind: 'tool',
      taskId: 't1',
      capabilityId: 'bash',
      command: 'cd "$WORK" && python3 x.py',
      commandDescription: '统计 1 到 100 的质数',
    })
    expect(l).toEqual({ text: '统计 1 到 100 的质数' })
  })
  it('没有 description：从命令里提取主程序做概括', () => {
    const l = stepLabel({
      id: 'a',
      kind: 'tool',
      taskId: 't1',
      capabilityId: 'bash',
      command: `cd "$WORK" && cat > count_primes.py <<'EOF'\nprint(1)\nEOF\npython3 count_primes.py`,
    })
    expect(l).toEqual({ key: 'assistantProcess.cmd.pythonScript', params: { name: 'count_primes.py' } })
  })
  it('description 来自 tool_started 事件', () => {
    const s = run([
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'bash', command: 'ls', description: '查看草稿区里的文件' }),
    ])
    expect(s.entries.find((e) => e.kind === 'tool')?.commandDescription).toBe('查看草稿区里的文件')
  })

  const cases: Array<[string, string, Record<string, string>?]> = [
    ['python3 count_primes.py', 'pythonScript', { name: 'count_primes.py' }],
    ['cd /tmp && python /mnt/workspace/a/b.py --n 3', 'pythonScript', { name: 'b.py' }],
    ['python3 -c "import docx"', 'pythonCode'],
    ['python3 - <<EOF\nprint(1)\nEOF', 'pythonCode'],
    ['pip install python-docx', 'pipInstall'],
    ['python3 -m pip install -q openpyxl', 'pipInstall'],
    ['node build.js', 'nodeScript', { name: 'build.js' }],
    ['npm install', 'npmInstall'],
    ['bash ./run.sh', 'shellScript', { name: 'run.sh' }],
    ['FOO=1 sudo apt-get install -y jq', 'aptInstall'],
    ['curl -sSL https://example.com/a.json | jq .', 'network'],
    ['wget https://x.org/f.zip', 'network'],
    ['pandoc a.md -o a.docx', 'convert'],
    ['soffice --headless --convert-to pdf a.docx', 'convert'],
    ['unzip a.zip -d out', 'archive'],
    ['git status', 'git'],
    ['sqlite3 a.db "select 1"', 'database'],
    ['free -m; nproc; df -h /mnt/workspace', 'system'],
    ['ls -la outputs', 'listFiles'],
    ['cat report.md | head -20', 'readFile', { name: 'report.md' }],
    ['grep -rn TODO .', 'searchText'],
    ['wc -l data.csv', 'count'],
    ['mkdir -p out && cp a.txt out/', 'copyMove'],
    ['rm -f tmp.txt', 'remove'],
    [`cat > notes.txt <<'EOF'\nhi\nEOF`, 'writeFile', { name: 'notes.txt' }],
    ['echo hi > a.txt', 'writeFile', { name: 'a.txt' }],
    ['jq .a data.json', 'program', { name: 'jq' }],
  ]
  for (const [cmd, key, params] of cases) {
    it(`概括：${cmd.split('\n')[0]}`, () => {
      expect(commandSummary(cmd)).toEqual({ key: `assistantProcess.cmd.${key}`, ...(params ? { params } : {}) })
    })
  }
  it('空命令或只有 cd：没有概括', () => {
    expect(commandSummary('')).toBeUndefined()
    expect(commandSummary('cd /tmp')).toBeUndefined()
  })
})

describe('等员工授权连接器的步骤不算出错（r7 遗留 2）', () => {
  const conn = (id: string, status: string, toolStatus: ChatEntry['toolStatus']): ChatEntry =>
    ({
      id,
      kind: 'tool',
      taskId: 't1',
      toolStatus,
      connector: { name: 'dingtalk', title: '钉钉', status },
    }) as ChatEntry
  const group = (f: ChatEntry[]): ProcessGroup => ({
    kind: 'process',
    id: 'p',
    taskId: 't1',
    items: f.map((entry) => ({ kind: 'step' as const, entry })),
    steps: f,
  })
  const ok: ChatEntry = { id: 'o', kind: 'tool', taskId: 't1', toolStatus: 'ok' }

  it('未连接 / 授权过期的连接器步骤（含微信里返回失败的）不计入 "其中 N 步出错"', () => {
    const g = group([ok, conn('a', 'not_connected', 'error'), conn('b', 'expired', 'error')])
    expect(processSummary(g, 'done')).toMatchObject({ status: 'done', steps: 3, failed: 0 })
    expect(stepGroupSummary(g.steps, 'done')).toMatchObject({ status: 'done', failed: 0 })
  })

  it('控制台里等授权、员工选了 "这次不用" 后任务完成：仍不算出错', () => {
    const s = run([
      ev(1, 'state_change', { to: 'running' }),
      ev(2, 'tool_started', { callId: 'c1', capabilityId: 'connector_run' }),
      ev(3, 'tool_result', {
        callId: 'c1',
        capabilityId: 'connector_run',
        ok: true,
        status: 'waiting_user',
        questionId: 'connect_dingtalk',
        questions: [{ id: 'connect_dingtalk', text: '需要授权', kind: 'connector_connect' }],
        connector: { name: 'dingtalk', title: '钉钉', status: 'not_connected' },
      }),
      ev(4, 'state_change', { to: 'waiting_user' }),
      ev(5, 'state_change', { to: 'running' }),
      ev(6, 'assistant_message', { seq: 2, text: '这次做不了' }),
      ev(7, 'state_change', { to: 'done' }),
    ])
    const step = s.entries.find((e) => e.kind === 'tool') as ChatEntry
    expect(stepState(step, 'done')).toBe('auth')
    const g = processes(groupProcess(s.entries))[0] as ProcessGroup
    expect(processSummary(g, 'done').failed).toBe(0)
  })

  it('需要授权的步骤是中性的 "auth" 状态；真正出错的连接器步骤仍是 error', () => {
    expect(stepState(conn('a', 'not_connected', 'error'), 'done')).toBe('auth')
    expect(stepState(conn('a', 'expired', 'waiting_user'), 'running')).toBe('auth')
    expect(stepState(conn('a', 'error', 'error'), 'done')).toBe('error')
    expect(stepState(conn('a', 'available', 'error'), 'done')).toBe('error')
    const g = group([conn('x', 'available', 'error')])
    expect(processSummary(g, 'done').failed).toBe(1)
  })

  it('等授权期间（任务未结束）处理过程仍是 "等你处理"', () => {
    const g = group([conn('a', 'not_connected', 'waiting_user')])
    expect(processSummary(g, 'waiting_user').status).toBe('waiting')
  })
})
