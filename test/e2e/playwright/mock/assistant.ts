// 个人助理工作台（第 21.3 节，ADR-203～208）用例的模拟能力。
// 结构按后端：internal/platform/agent_personal.go（personal.chat）、agent_conversation.go（conversation.*）、
// agent_files.go（file.*）、assistantstatus.go（personal 段）、runtime_mine.go、agent_events（SSE）。
// 任务按消息关键词走固定剧本：含 "新建客户" → 等待确认（确认后继续）；含 "阻塞" → blocked；
// 含 "计算" → 本地命令直接执行（ADR-241：没有出网，不弹审批）；含 "网页" → curl 后再执行命令弹命令审批（ADR-242，
// 会话已 "本次对话内都允许" 时直接执行）；其余 → 查询商机并产出文件。
import type { BrowserContext } from '@playwright/test'
import type { AutoRuleMock } from './autoRule.ts'
import { ApiFailure, type Args, type CallCtx, type MockBackend, newId, notFound } from './backend.ts'
import { cardsAnswer, cardsScript } from './chatCards.ts'
import { connectorRunAnswer, connectorRunScript } from './connectorRun.ts'
import { connectorSendScript } from './connectorSend.ts'
import { installFilePreview } from './filePreview.ts'
import { fileScript } from './fileTools.ts'
import { applyReplaceFrom, autoTitleOnList, installFeedback, richScript } from './messageActions.ts'
import { installPersona, type PersonaMock } from './persona.ts'
import { mcpScript } from './personalMcp.ts'
import { stepsScript } from './steps.ts'
import { installStreamCancel, streamScript } from './stream.ts'
import { budgetScript } from './taskLimits.ts'
import { webScript } from './webTools.ts'

interface MockTask {
  id: string
  conversationId: string
  userId: string
  goal: string
  state: string
  createdAt: string
  updatedAt: string
  events: Array<{ taskId: string; seq: number; at: string; type: string; payload: Record<string, unknown> }>
  confirmationId?: string
  files: Array<{ path: string; name: string; bytes: number; mime: string; content: string }>
  /** 输入框引用（ADR-346）。 */
  refs?: Array<{ type: string; label?: string }>
}

interface MockConversation {
  id: string
  userId: string
  title: string
  /** 标题来源（ADR-333）：message 首句截断 / auto 自动生成 / user 员工改名。 */
  titleSource?: string
  createdAt: string
  updatedAt: string
  messages: Array<{
    seq: number
    role: string
    text: string
    taskId?: string
    createdAt: string
    /** 用户消息的附件（ADR-431）。 */
    attachments?: Array<{ path: string; name: string; size: number; mediaType: string; kind: 'image' | 'file' }>
  }>
  /** 「本次对话内都允许」的命令许可（ADR-242）。 */
  commandRule?: { allowCommands: true; grantedAt: string }
}

const TERMINAL = new Set(['done', 'failed', 'cancelled'])

/** 含常见 Markdown 语法与 XSS 样例的助理回答（ADR-267）。 */
export const MARKDOWN_ANSWER = [
  '# 本周销售周报',
  '',
  '本周新增 **2 条**商机，合计 *17.6 万元*，~~上周 3 条~~。详见 [商机列表](/a/crm/objects/opportunity)，参考 https://example.com/guide 。',
  '',
  '## 重点跟进',
  '',
  '1. 华东精密：报价已发出',
  '   - 下一步：约技术交流',
  '2. 远航物流：等待对方预算',
  '',
  '- [x] 更新商机阶段',
  '- [ ] 发送周报给经理',
  '',
  '> 提醒：远航物流的合同将在月底到期。',
  '',
  '### 明细',
  '',
  '| 客户 | 阶段 | 金额（元） |',
  '| :--- | :--- | ---: |',
  '| 华东精密 | 报价 | 120,000.00 |',
  '| 远航物流 | 需求确认 | 56,000.00 |',
  '',
  '```sql',
  "select customer, amount from opportunity where created_at >= date_trunc('week', now()) order by amount desc;",
  '```',
  '',
  '---',
  '',
  '<script>alert(1)</script> [危险链接](javascript:alert(1)) ![外部图片](https://example.com/a.png) 行内 `code`',
  '',
  '![本地图表](/agent/files/mock-chart-token)',
].join('\n')
const now = () => new Date().toISOString()

export interface AssistantMockOptions {
  /** platform.assistant.status 的 personal 段；undefined = 可用。 */
  personal?: { available: boolean; reason?: string; seesImages?: boolean }
  workspace?: { usedMB: number; limitMB: number; full: boolean }
  /** 浏览器插件（platform.browser.device.list，AI 工作台首屏的能力引导，ADR-223）；默认未连接。 */
  browser?: 'online' | 'offline'
  /** 运行环境未开启（platform.runtime.mine.enabled=false）。 */
  runtimeOff?: boolean
  /** "总是允许" 规则（mock/autoRule.ts，ADR-264）：消息含 "网页资料" 时先读网页，命中规则则新建客户直接执行。 */
  autoRule?: AutoRuleMock
  /** 人设与记忆（mock/persona.ts，ADR-256～258）；省略时自动注册默认的（助理设置与记忆页可用）。 */
  persona?: PersonaMock
  /** 预置的工作区文件（"我的文件"，ADR-299～301）。 */
  files?: Array<{
    path: string
    content: string
    mime?: string
    bytes?: number
    /** 第六轮（ADR-347～349）：预览结果覆盖、历史版本、本次对话的改动标记与所属任务。 */
    preview?: Record<string, unknown>
    versions?: Array<{ content: string; source: string; createdAt: string }>
    change?: 'created' | 'modified'
    taskId?: string
    /** 工作区整理（ADR-362）：过程文件默认不列出；legacy = 升级前留下的（一次性整理提示）。 */
    role?: 'deliverable' | 'edited' | 'process'
    legacy?: boolean
  }>
}

/** 注册个人助理相关能力，并接管 platform.agent.task.events 的 SSE（follow=true）请求。 */
export async function installAssistant(
  b: MockBackend,
  context: BrowserContext,
  opts: AssistantMockOptions = {},
): Promise<{ tasks: Map<string, MockTask>; conversations: Map<string, MockConversation> }> {
  const persona = opts.persona ?? installPersona(b)
  const tasks = new Map<string, MockTask>()
  const conversations = new Map<string, MockConversation>()
  const workspace: Array<{
    path: string
    name: string
    bytes: number
    mime: string
    content: string
    modifiedAt: string
    taskId?: string
    preview?: Record<string, unknown>
    versions?: Array<{ content: string; source: string; createdAt: string }>
    change?: 'created' | 'modified'
    role?: 'deliverable' | 'edited' | 'process'
    legacy?: boolean
  }> = (opts.files ?? []).map((f) => ({
    path: f.path,
    name: f.path.split('/').pop() ?? f.path,
    bytes: f.bytes ?? Buffer.byteLength(f.content),
    mime: f.mime ?? 'text/plain',
    content: f.content,
    modifiedAt: '2026-12-15T01:30:00Z',
    ...(f.preview ? { preview: f.preview } : {}),
    ...(f.versions ? { versions: f.versions } : {}),
    ...(f.change ? { change: f.change } : {}),
    ...(f.taskId ? { taskId: f.taskId } : {}),
    ...(f.role ? { role: f.role } : {}),
    ...(f.legacy ? { legacy: true } : {}),
  }))

  const push = (t: MockTask, type: string, payload: Record<string, unknown> = {}) => {
    t.events.push({ taskId: t.id, seq: t.events.length + 1, at: now(), type, payload })
    if (type === 'state_change' && typeof payload.to === 'string') t.state = payload.to
    t.updatedAt = now()
  }
  const finish = (t: MockTask, text: string) => {
    push(t, 'assistant_message', { seq: 2, text })
    push(t, 'state_change', { to: 'done', result: { summary: text } })
    const c = conversations.get(t.conversationId)
    c?.messages.push({ seq: c.messages.length + 1, role: 'assistant', text, taskId: t.id, createdAt: now() })
  }

  // 等待类型（U12）：按最近一次进入等待的 waitingFor 区分（命令审批 approve_bash_* / 网站 approve_browser_* / 表单 form_*）
  const mockWaitKind = (t: MockTask): string => {
    const last = [...t.events].reverse().find((e) => e.type === 'state_change' && e.payload.waitingFor)
    const w = (last?.payload.waitingFor ?? {}) as { type?: string; id?: string }
    if (w.type === 'confirmation') return 'confirm'
    const id = String(w.id ?? '')
    if (id.startsWith('approve_bash_')) return 'command'
    if (id.startsWith('approve_browser_')) return 'browser'
    if (id.startsWith('form_')) return 'form'
    return t.state === 'waiting_approval' ? 'confirm' : 'question'
  }
  const script = (t: MockTask, ctx: CallCtx) => {
    push(t, 'turn_started', { seq: 1 })
    // 联网搜索与读取网页（ADR-271～273）：消息含 "差旅住宿标准"（mock/webTools.ts）
    if (webScript(t, push, finish)) return
    // 我的 MCP 连接（ADR-341）：消息含 "工单 A-1" / "工单 B-2"（mock/personalMcp.ts）
    if (mcpScript(t, push, finish)) return
    // 助理调用连接器（ADR-401～404）：消息含 "演示待办" / "企业连接器"（mock/connectorRun.ts）
    if (connectorRunScript(t, push, finish)) return
    // 对外发送闸门（ADR-405～408）：消息含 "评审改期" / "再提醒张三"（mock/connectorSend.ts）
    if (connectorSendScript(b, t, push, finish)) return
    // 文件工具（ADR-311～314）：消息含 "固定资产源码.yaml"（mock/fileTools.ts）
    if (fileScript(t, push, finish)) return
    // 单个任务上限与优雅收尾（ADR-307～310）：消息含 "步骤较多"（mock/taskLimits.ts）
    if (budgetScript(t, push, finish)) return
    // 流式呈现（ADR-323～326）：消息含 "长报告" / "想一想"（mock/stream.ts）
    if (streamScript(t, push, finish)) return
    // 富渲染（ADR-334）：消息含 "流程图与公式"（mock/messageActions.ts）
    if (richScript(t, finish)) return
    // 步骤时间线与计划清单（ADR-327～330）：消息含 "巡检内存" / "持续巡检" / "命令出错"（mock/steps.ts）
    if (stepsScript(t, push, finish)) return
    // 对话卡片（ADR-275～278，mock/chatCards.ts）
    if (cardsScript(b, t, ctx, push, finish)) return
    // 记忆（ADR-258）："记住：…" → memory_save 并在对话里显示 "已记住"；"哪个区" → 按本人记忆回答
    const remember = /^(?:请)?记住[：:，,\s]*(.+)$/.exec(t.goal.trim())
    if (remember?.[1]) {
      const content = remember[1].trim()
      push(t, 'tool_started', { turnSeq: 1, callId: 'm1', capabilityId: 'memory_save', title: `记住：${content}` })
      const prev = persona.similar(t.userId, content)
      const mem = persona.save(t.userId, content, 'fact', t.goal)
      push(t, 'tool_result', {
        callId: 'm1',
        capabilityId: 'memory_save',
        ok: !!mem,
        ...(mem
          ? {
              memory: prev
                ? {
                    op: 'updated',
                    id: mem.id,
                    content: mem.content,
                    previous: prev.content,
                    kind: mem.kind,
                    source: mem.source,
                  }
                : { op: 'saved', id: mem.id, content: mem.content, kind: mem.kind, source: mem.source },
            }
          : {}),
      })
      finish(t, mem ? `好的，我记住了：${content}。` : '记忆功能已关闭，这次没有记下来。')
      return
    }
    // 输入框引用（ADR-346）：回答里复述收到的引用
    if (t.refs && t.refs.length > 0) {
      finish(t, `我看了你引用的：${t.refs.map((r) => r.label ?? r.type).join('、')}。`)
      return
    }
    if (t.goal.includes('哪个区')) {
      const hit = persona.search(t.userId, t.goal)[0]
      finish(t, hit ? `根据我记得的：${hit.content}。` : '我还不知道你负责哪个区，可以告诉我，我会记住。')
      return
    }
    if (t.goal.includes('网页资料')) {
      // 读过网页（外部内容）后的写操作按 autonomous 判定；有 "总是允许" 规则时直接执行并提示（ADR-266）
      push(t, 'origin_changed', { from: 'user_directive', to: 'autonomous', reason: 'browser_page' })
      const rule = opts.autoRule?.match(t.userId, 'crm.customer.create')
      if (rule) {
        push(t, 'tool_started', {
          turnSeq: 1,
          callId: 'c1',
          capabilityId: 'crm.customer.create',
          title: '新建客户',
          sideEffect: true,
        })
        push(t, 'tool_result', { callId: 'c1', capabilityId: 'crm.customer.create', ok: true, recordId: 'r-new' })
        push(t, 'auto_rule_applied', {
          ruleId: rule.id,
          label: rule.label,
          capabilityId: 'crm.customer.create',
          title: '新建客户',
          callId: 'c1',
        })
        opts.autoRule?.hit(rule, '新建客户', t.conversationId, t.id)
        finish(t, '已按网页资料新建客户「华东精密」。')
        return
      }
    }
    // r6 fix6（ADR-373）：含 "重试一步" → 第一条命令失败、换个写法成功、给出回答（任务整体成功）；
    // 含 "质数报告技能" → 走个人技能，执行到第 6 步 "交付报告" 时调用 platform.skill.step.confirm 等员工确认
    if (t.goal.includes('重试一步')) {
      const cmd = (callId: string, command: string, description: string, ok: boolean) => {
        push(t, 'tool_started', { turnSeq: 1, callId, capabilityId: 'bash', title: '执行命令', command, description })
        push(t, 'tool_result', {
          callId,
          capabilityId: 'bash',
          ok,
          ...(ok ? {} : { error: 'python: command not found' }),
        })
      }
      cmd('c1', 'python -c "import docx"', '检查 python-docx 是否可用', false)
      cmd('c2', 'python3 -c "import docx"', '改用 python3 检查 python-docx', true)
      finish(t, 'python-docx 可以用，可以开始写文档了。')
      return
    }
    if (t.goal.includes('质数报告技能')) {
      const def = {
        title: '确认技能中的关键步骤',
        risk: 'medium' as const,
        handler: (a: Args) => ({ confirmed: true, skill: a.skill, step: a.step, summary: a.summary }),
        inputSchema: {
          type: 'object',
          properties: {
            skill: { type: 'string', description: '技能标识' },
            step: { type: 'integer', description: '第几步' },
            summary: { type: 'string', description: '用业务语言说明将要做什么（员工在确认卡上看到）' },
          },
        },
      }
      if (!b.caps.has('platform.skill.step.confirm')) b.on('platform.skill.step.confirm', def)
      push(t, 'tool_started', {
        turnSeq: 1,
        callId: 'c1',
        capabilityId: 'platform.skill.step.confirm',
        title: '确认技能中的关键步骤',
        sideEffect: true,
      })
      const conf = b.createConfirmation(
        'platform.skill.step.confirm',
        {
          skill: 'personal-24b52a5238fe',
          step: 6,
          summary:
            '把《1到100万质数统计报告.md》从 outputs 交付给你，并概括关键结论。只在本对话里给你看文件，不对外发送。',
        },
        { ...ctx, clientName: '助理' },
        def,
      )
      t.confirmationId = conf.id
      push(t, 'tool_result', {
        callId: 'c1',
        capabilityId: 'platform.skill.step.confirm',
        ok: false,
        pending: 'confirmation',
      })
      push(t, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: conf.id } })
      return
    }
    if (t.goal.includes('新建客户')) {
      push(t, 'tool_started', {
        turnSeq: 1,
        callId: 'c1',
        capabilityId: 'crm.customer.create',
        title: '新建客户',
        sideEffect: true,
      })
      const def = {
        title: '新建客户',
        risk: 'medium' as const,
        handler: () => ({ id: newId() }),
        inputSchema: { type: 'object', properties: { name: { type: 'string', title: '客户名称' } } },
      }
      if (!b.caps.has('crm.customer.create')) b.on('crm.customer.create', def)
      // 与真实后端一致：个人助理任务（ChannelAgent）发起的确认，发起方显示 "助理"（ADR-217）
      const conf = b.createConfirmation(
        'crm.customer.create',
        { name: '华东精密' },
        { ...ctx, clientName: '助理' },
        def,
      )
      t.confirmationId = conf.id
      push(t, 'tool_result', { callId: 'c1', capabilityId: 'crm.customer.create', ok: false, pending: 'confirmation' })
      push(t, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: conf.id } })
      return
    }
    if (t.goal.includes('新建商机')) {
      push(t, 'tool_started', {
        turnSeq: 1,
        callId: 'c1',
        capabilityId: 'crm.opportunity.create',
        title: '新建商机',
        sideEffect: true,
      })
      // 输入 Schema 只有标题与 JSON 类型（真实后端去掉 x-zeokeel-*）；选项标签、金额币种由界面从应用清单补齐
      const def = {
        title: '新建商机',
        risk: 'medium' as const,
        handler: () => ({ id: newId() }),
        inputSchema: {
          type: 'object',
          properties: {
            name: { type: 'string', title: '商机名称' },
            stage: { type: 'string', title: '阶段', enum: ['lead', 'negotiating', 'won', 'lost'] },
            expected_amount: { type: 'string', title: '预计金额', pattern: '^-?\\d+(\\.\\d+)?$' },
            won_date: { type: 'string', format: 'date', title: '赢单日期' },
          },
        },
      }
      const args = { name: '华东精密扩容', stage: 'lead', expected_amount: '120000', won_date: '2026-12-31' }
      const conf = b.createConfirmation('crm.opportunity.create', args, { ...ctx, clientName: '助理' }, def)
      t.confirmationId = conf.id
      push(t, 'tool_result', {
        callId: 'c1',
        capabilityId: 'crm.opportunity.create',
        ok: false,
        pending: 'confirmation',
      })
      push(t, 'state_change', { to: 'waiting_approval', waitingFor: { type: 'confirmation', id: conf.id } })
      return
    }
    const bash = (callId: string, command: string) => {
      push(t, 'tool_started', {
        turnSeq: 1,
        callId,
        capabilityId: 'bash',
        title: '执行命令',
        sideEffect: true,
        command,
      })
      push(t, 'tool_result', { callId, capabilityId: 'bash', ok: true })
    }
    if (t.goal.includes('计算')) {
      bash('c1', 'cd /mnt/workspace && python3 -c "print(sum(range(1, 101)))" > sum.txt')
      bash('c2', 'cd /mnt/workspace && ls -l sum.txt && cat sum.txt')
      bash('c3', 'node --version')
      finish(t, '1 到 100 的和是 5050，已写入 sum.txt；node 版本是 v22.12.0。')
      return
    }
    if (t.goal.includes('网页')) {
      bash('c1', 'curl -s https://example.com -o page.html')
      push(t, 'origin_changed', { from: 'user_directive', to: 'autonomous', reason: 'sandbox_output' })
      const command = 'grep -o "<title>.*</title>" page.html'
      const conv = conversations.get(t.conversationId)
      if (conv?.commandRule) {
        bash('c2', command)
        finish(t, '网页标题是 Example Domain。')
        return
      }
      push(t, 'tool_started', { turnSeq: 1, callId: 'c2', capabilityId: 'bash', title: '执行命令', sideEffect: true })
      const qid = 'approve_bash_5e1f'
      push(t, 'tool_result', {
        callId: 'c2',
        capabilityId: 'bash',
        ok: true,
        status: 'waiting_user',
        questionId: qid,
        questions: [
          {
            id: qid,
            kind: 'command_approval',
            reason: 'sandbox_output',
            text: '命令访问过网络，内容可能来自外部网站，请确认后再继续。',
            command,
            options: ['允许执行', '本次对话内都允许', '不执行'],
          },
        ],
      })
      push(t, 'state_change', { to: 'waiting_user', waitingFor: { type: 'user', id: qid } })
      return
    }
    if (t.goal.includes('格式化周报')) {
      // 受限 Markdown 渲染（ADR-267，tests/mock/95-markdown-answer.spec.ts）
      finish(t, MARKDOWN_ANSWER)
      return
    }
    if (t.goal.includes('阻塞')) {
      push(t, 'state_change', {
        to: 'blocked',
        error: { reason: 'timeout', message: '生成报表的命令执行到一半被中断了' },
      })
      return
    }
    // 工作区整理（ADR-359～362）：消息含 "整理客户名单"——命令在草稿区跑、完整输出存进归档区、
    // present_files 把成品交到 outputs/；草稿区的中间文件算过程文件，对话里折叠成一行。
    if (t.goal.includes('整理客户名单')) {
      const runLog = `.zeokeel/runs/${t.id}/e1.log`
      const longOut = Array.from({ length: 400 }, (_, i) => `第 ${i + 1} 行：清洗客户 C${1000 + i}`).join('\n')
      push(t, 'tool_started', { turnSeq: 1, callId: 'b1', capabilityId: 'bash', title: '执行命令', sideEffect: true })
      push(t, 'tool_result', {
        callId: 'b1',
        capabilityId: 'bash',
        ok: true,
        output: {
          stdout: longOut.slice(0, 2000),
          exitCode: 0,
          durationMs: 1800,
          truncated: true,
          fullOutput: `/mnt/workspace/${runLog}`,
        },
      })
      const out = '客户,城市\n华东精密,上海\n远航物流,宁波\n'
      const add = (path: string, content: string, mime: string, role: 'deliverable' | 'process') =>
        workspace.unshift({
          path,
          name: path.split('/').pop() ?? path,
          bytes: Buffer.byteLength(content),
          mime,
          content,
          modifiedAt: now(),
          taskId: t.id,
          change: 'created' as const,
          role,
        })
      add(runLog, longOut, 'text/plain', 'process')
      add(`.zeokeel/work/${t.conversationId}/clean_step1.csv`, '客户\n华东精密\n', 'text/csv', 'process')
      add(`.zeokeel/work/${t.conversationId}/dedupe.py`, 'print("去重")\n', 'text/x-python', 'process')
      add('outputs/客户名单（整理后）.csv', out, 'text/csv', 'deliverable')
      push(t, 'tool_started', {
        turnSeq: 2,
        callId: 'p1',
        capabilityId: 'present_files',
        title: '交给你：客户名单（整理后）.csv',
        sideEffect: true,
      })
      push(t, 'tool_result', {
        callId: 'p1',
        capabilityId: 'present_files',
        ok: true,
        file: {
          op: 'present',
          name: '客户名单（整理后）.csv',
          files: [{ path: 'outputs/客户名单（整理后）.csv' }],
        },
      })
      push(t, 'files_presented', {
        files: [{ path: 'outputs/客户名单（整理后）.csv', name: '客户名单（整理后）.csv' }],
      })
      finish(t, '客户名单已整理好：去掉了重复与空行，成品是 outputs/客户名单（整理后）.csv。')
      return
    }
    push(t, 'assistant_delta', { seq: 1, index: 0, text: '我先查一下' })
    push(t, 'assistant_delta', { seq: 1, index: 1, text: '本周的商机。' })
    push(t, 'assistant_message', { seq: 1, text: '我先查一下本周的商机。' })
    push(t, 'tool_started', {
      turnSeq: 1,
      callId: 'c1',
      capabilityId: 'crm.opportunity.list',
      title: '查询商机',
      sideEffect: false,
    })
    push(t, 'tool_result', { callId: 'c1', capabilityId: 'crm.opportunity.list', ok: true })
    const content = '客户,金额\n华东精密,120000\n远航物流,56000\n'
    const f = {
      path: 'reports/本周商机.csv',
      name: '本周商机.csv',
      bytes: new TextEncoder().encode(content).length,
      mime: 'text/csv',
      content,
    }
    t.files.push(f)
    workspace.unshift({ ...f, modifiedAt: now(), taskId: t.id, change: 'created' as const })
    push(t, 'turn_started', { seq: 2 })
    finish(t, '本周新增 2 条商机，合计 17.6 万元，明细已整理成表格：reports/本周商机.csv。')
  }

  /** 确认决定后推进任务（SSE 重连时调用）。 */
  const advance = (t: MockTask) => {
    if (t.state !== 'waiting_approval' || !t.confirmationId) return
    const c = b.confirmations.get(t.confirmationId)
    if (!c || c.status === 'pending') return
    push(t, 'state_change', { to: 'running' })
    if (c.status === 'executed') {
      push(t, 'tool_result', { callId: 'c1', capabilityId: 'crm.customer.create', ok: true, recordId: 'r-new' })
      finish(t, '已新建客户「华东精密」。')
    } else {
      finish(t, '好的，没有新建客户。')
    }
  }

  const mine = (ctx: CallCtx) => [...conversations.values()].filter((c) => c.userId === ctx.user.id)
  const lastTask = (c: MockConversation) =>
    [...tasks.values()].filter((t) => t.conversationId === c.id).sort((x, y) => (x.createdAt < y.createdAt ? 1 : -1))[0]

  b.on('platform.assistant.status', () => ({ configured: true, personal: opts.personal ?? { available: true } }))
  b.on('platform.runtime.mine', () =>
    opts.runtimeOff
      ? { enabled: false, reason: '管理员尚未开启助理运行环境', runtimes: [] }
      : { enabled: true, workspace: opts.workspace ?? { usedMB: 12, limitMB: 1024, full: false }, runtimes: [] },
  )
  b.on('platform.browser.device.list', () => ({
    enabled: true,
    available: true,
    devices:
      opts.browser === 'online'
        ? [{ id: 'dev-1', name: 'Windows', browser: 'chrome', online: true, createdAt: now(), connectedAt: now() }]
        : [],
    extension: { version: '0.2.0', downloadUrl: '/browser/extension.zip' },
  }))
  b.on('platform.assistant.personal.chat', (a: Args, ctx) => {
    let conv = a.conversationId ? conversations.get(String(a.conversationId)) : undefined
    if (a.conversationId && (!conv || conv.userId !== ctx.user.id)) throw notFound('会话不存在')
    // 附件（ADR-431）：按工作区文件补全名称、大小与类型；有附件时正文可为空
    const attachments = (
      Array.isArray(a.attachments) ? (a.attachments as Array<{ path: string; name?: string }>) : []
    ).map((x) => {
      const f = workspace.find((w) => w.path === x.path)
      if (!f) throw notFound('附件不存在或已删除')
      const image = /\.(png|jpe?g|gif|webp)$/i.test(f.name)
      return {
        path: f.path,
        name: f.name,
        size: f.bytes,
        mediaType: f.mime,
        kind: image ? ('image' as const) : ('file' as const),
      }
    })
    const message =
      String(a.message ?? '') ||
      (attachments.length > 0 ? `请查看附件：${attachments.map((x) => x.name).join('、')}` : '')
    if (!conv) {
      conv = {
        id: newId(),
        userId: ctx.user.id,
        title: message.slice(0, 20),
        titleSource: 'message',
        createdAt: now(),
        updatedAt: now(),
        messages: [],
      }
      conversations.set(conv.id, conv)
    }
    // 编辑重发 / 重新生成（ADR-332，mock/messageActions.ts）
    applyReplaceFrom(conv, tasks, a.replaceFrom)
    const t: MockTask = {
      id: newId(),
      conversationId: conv.id,
      userId: ctx.user.id,
      goal: message,
      state: 'running',
      createdAt: now(),
      updatedAt: now(),
      events: [],
      files: [],
      ...(Array.isArray(a.refs) ? { refs: a.refs as Array<{ type: string; label?: string }> } : {}),
    }
    tasks.set(t.id, t)
    conv.messages.push({
      seq: conv.messages.length + 1,
      role: 'user',
      text: String(a.message ?? ''),
      taskId: t.id,
      createdAt: now(),
      ...(attachments.length > 0 ? { attachments } : {}),
    })
    conv.updatedAt = now()
    script(t, ctx)
    return { conversationId: conv.id, taskId: t.id, stream: true }
  })
  b.on('platform.assistant.conversation.list', (a, ctx) => ({
    items: mine(ctx)
      // q：按标题包含匹配、不区分大小写（与后端 ILIKE 一致，ADR-424）
      .filter((c) => {
        const q = String((a as { q?: string }).q ?? '')
          .trim()
          .toLowerCase()
        return q === '' || (c.title ?? '').toLowerCase().includes(q)
      })
      .sort((x, y) => (x.updatedAt < y.updatedAt ? 1 : -1))
      .map((c) => {
        const t = lastTask(c)
        autoTitleOnList(c, t)
        return {
          id: c.id,
          title: c.title,
          titleSource: c.titleSource ?? 'auto',
          createdAt: c.createdAt,
          updatedAt: c.updatedAt,
          ...(t ? { lastTask: { id: t.id, state: t.state, goal: t.goal, updatedAt: t.updatedAt } } : {}),
        }
      }),
  }))
  b.on('platform.assistant.conversation.get', (a: Args, ctx) => {
    const c = conversations.get(String(a.conversationId))
    if (!c || c.userId !== ctx.user.id) throw notFound('会话不存在')
    return {
      id: c.id,
      title: c.title,
      createdAt: c.createdAt,
      updatedAt: c.updatedAt,
      messages: c.messages,
      ...(c.commandRule ? { commandRule: c.commandRule } : {}),
      tasks: [...tasks.values()]
        .filter((t) => t.conversationId === c.id)
        .map((t) => ({
          id: t.id,
          goal: t.goal,
          state: t.state,
          origin: 'user_directive',
          createdAt: t.createdAt,
          updatedAt: t.updatedAt,
        })),
    }
  })
  b.on('platform.assistant.conversation.rename', (a: Args) => {
    const c = conversations.get(String(a.conversationId))
    if (!c) throw notFound('会话不存在')
    c.title = String(a.title)
    c.titleSource = 'user'
    return { id: c.id, title: c.title }
  })
  // 停止生成（ADR-324，mock/stream.ts）
  installStreamCancel(b, tasks, push, TERMINAL)
  // 回答评价（ADR-331，mock/messageActions.ts）
  installFeedback(b, tasks)
  b.on('platform.agent.task.events', (a: Args) => {
    const t = tasks.get(String(a.taskId))
    if (!t) throw notFound('任务不存在')
    advance(t)
    return { taskId: t.id, state: t.state, lastSeq: t.events.length, events: t.events }
  })
  b.on('platform.agent.task.get', (a: Args) => {
    const t = tasks.get(String(a.taskId))
    if (!t) throw notFound('任务不存在')
    return {
      id: t.id,
      conversationId: t.conversationId,
      goal: t.goal,
      state: t.state,
      origin: 'user_directive',
      createdAt: t.createdAt,
      updatedAt: t.updatedAt,
      error: null,
      turns: [],
      artifacts: t.files.map((f) => ({ kind: 'file', name: f.name, bytes: f.bytes, workspacePath: f.path })),
      egress: [],
      ...((t as { subtasks?: unknown }).subtasks ? { subtasks: (t as { subtasks?: unknown }).subtasks } : {}),
      ...(t.state === 'blocked'
        ? {
            pendingEffects: [
              {
                turnSeq: 1,
                callId: 'c9',
                kind: 'command',
                command: 'python make_report.py --week',
                output: { exitCode: 137, stdoutTail: '已处理 120/300 行', timedOut: false },
              },
            ],
          }
        : {}),
    }
  })
  b.on('platform.agent.task.list', (_a, ctx) => ({
    items: [...tasks.values()]
      .filter((t) => t.userId === ctx.user.id)
      .map((t) => ({
        id: t.id,
        conversationId: t.conversationId,
        goal: t.goal,
        state: t.state,
        origin: 'user_directive',
        createdAt: t.createdAt,
        updatedAt: t.updatedAt,
        error: null,
        ...(t.state.startsWith('waiting_') ? { waitKind: mockWaitKind(t) } : {}),
      })),
  }))
  // 回答追问 / 命令审批（ADR-242）：选 "本次对话内都允许" 写入会话许可；"不执行" 时不执行命令。
  b.on('platform.agent.task.answer', (a: Args, ctx) => {
    const t = tasks.get(String(a.taskId))
    if (!t || t.userId !== ctx.user.id) throw notFound('任务不存在')
    if (t.state !== 'waiting_user') throw new ApiFailure(409, 'conflict', '任务当前不在等待用户回答')
    const answers = (a.answers ?? {}) as Record<string, unknown>
    if (cardsAnswer(b, t, answers, ctx, push, finish)) return { taskId: t.id, state: 'running' }
    if (connectorRunAnswer(t, answers, push, finish)) return { taskId: t.id, state: 'running' }
    const value = String(Object.values(answers)[0] ?? '')
    const conv = conversations.get(t.conversationId)
    if (value === '本次对话内都允许' && conv) conv.commandRule = { allowCommands: true, grantedAt: now() }
    push(t, 'state_change', { to: 'running' })
    if (value === '不执行') {
      finish(t, '好的，没有执行这条命令。')
    } else {
      push(t, 'tool_started', { turnSeq: 2, callId: 'c3', capabilityId: 'bash', title: '执行命令', sideEffect: true })
      push(t, 'tool_result', { callId: 'c3', capabilityId: 'bash', ok: true })
      finish(t, '网页标题是 Example Domain。')
    }
    return { taskId: t.id, state: 'running' }
  })
  b.on('platform.assistant.command_rule.revoke', (a: Args, ctx) => {
    const c = conversations.get(String(a.conversationId))
    if (!c || c.userId !== ctx.user.id) throw notFound('会话不存在')
    c.commandRule = undefined
    return { conversationId: c.id, revoked: true }
  })
  b.on('platform.agent.task.resolve_effect', (a: Args) => {
    const t = tasks.get(String(a.taskId))
    if (!t) throw notFound('任务不存在')
    push(t, 'state_change', { to: 'running' })
    finish(t, a.action === 'skip' ? '已跳过中断的那一步，报表已生成。' : '已重新执行，报表已生成。')
    return { taskId: t.id, state: 'running' }
  })
  const item = (f: (typeof workspace)[number]) => ({
    path: f.path,
    name: f.name,
    bytes: f.bytes,
    mime: f.mime,
    modifiedAt: f.modifiedAt,
    previewable: f.mime.startsWith('text/'),
    source: 'workspace',
    ...(f.taskId ? { taskId: f.taskId } : {}),
    ...(f.change ? { change: f.change } : {}),
    ...(f.role ? { role: f.role } : {}),
  })
  b.on('platform.assistant.file.list', (a: Args) => {
    const scope = workspace.filter((f) => !a.taskId || f.taskId === a.taskId)
    const hidden = a.all === true ? [] : scope.filter((f) => f.role === 'process')
    return {
      workspace: { available: !opts.runtimeOff },
      items: scope.filter((f) => !hidden.includes(f)).map(item),
      truncated: false,
      ...(hidden.length > 0 ? { hiddenCount: hidden.length } : {}),
      ...(hidden.some((f) => f.legacy) ? { legacyHiddenCount: hidden.filter((f) => f.legacy).length } : {}),
    }
  })
  b.on('platform.assistant.file.get', (a: Args) => {
    const f = workspace.find((x) => x.path === a.path)
    if (!f) throw notFound('文件不存在')
    return { ...item(f), contentBase64: Buffer.from(f.content, 'utf8').toString('base64') }
  })
  b.on('platform.assistant.file.upload', (a: Args) => {
    const name = String(a.name)
    const content = Buffer.from(String(a.contentBase64), 'base64').toString('utf8')
    const image = /\.(png|jpe?g|gif|webp)$/i.exec(name)?.[1]?.toLowerCase()
    const f = {
      path: `uploads/${name}`,
      name,
      bytes: Buffer.from(String(a.contentBase64), 'base64').length,
      mime: image ? `image/${image === 'jpg' ? 'jpeg' : image}` : 'text/plain',
      content,
      modifiedAt: now(),
    }
    workspace.unshift(f)
    return item(f)
  })
  b.on('platform.assistant.file.delete', (a: Args) => {
    const i = workspace.findIndex((x) => x.path === a.path)
    if (i < 0) throw notFound('文件不存在')
    workspace.splice(i, 1)
    return { path: a.path, deleted: true }
  })
  // 流式下载与打包下载（ADR-299、300，agent_files_download.go）：签发短期令牌，GET /agent/files/<令牌> 取内容
  const downloads = new Map<string, { name: string; body: Buffer; mime: string }>()
  b.on('platform.assistant.file.download', (a: Args) => {
    const pick = (p: string) => {
      const f = workspace.find((x) => x.path === p)
      if (!f) throw notFound('文件不存在')
      return f
    }
    let files: Array<(typeof workspace)[number]>
    let name: string
    let zip = true
    if (typeof a.path === 'string') {
      files = [pick(a.path)]
      name = files[0]?.name ?? 'file'
      zip = false
    } else if (Array.isArray(a.paths)) {
      files = a.paths.map((p) => pick(String(p)))
      name =
        files.length === 1 ? `${(files[0]?.name ?? 'file').replace(/\.[^.]+$/, '')}.zip` : '我的文件-20261215-0930.zip'
    } else {
      const dir = String(a.dir)
      files = workspace.filter((x) => x.path.startsWith(`${dir}/`))
      if (files.length === 0) throw notFound('文件夹不存在')
      name = `${dir}.zip`
    }
    const tok = newId()
    const body = zip
      ? Buffer.from(files.map((f) => `${f.path}\n${f.content}`).join('\n'), 'utf8')
      : Buffer.from(files[0]?.content ?? '', 'utf8')
    downloads.set(tok, { name, body, mime: zip ? 'application/zip' : (files[0]?.mime ?? 'application/octet-stream') })
    return {
      url: `/agent/files/${tok}`,
      name,
      bytes: files.reduce((s, f) => s + f.bytes, 0),
      files: files.length,
      zip,
      expiresAt: new Date(Date.now() + 600_000).toISOString(),
    }
  })
  await context.route(/\/agent\/files\/[^/?#]+$/, (route) => {
    const tok = new URL(route.request().url()).pathname.split('/').pop() ?? ''
    const d = downloads.get(tok)
    if (!d) return route.fulfill({ status: 404, contentType: 'text/plain; charset=utf-8', body: '下载链接已失效' })
    return route.fulfill({
      status: 200,
      contentType: d.mime,
      headers: { 'content-disposition': `attachment; filename*=UTF-8''${encodeURIComponent(d.name)}` },
      body: d.body,
    })
  })
  installFilePreview(b, workspace, downloads)
  // 保存为记录附件（ADR-301，agent_files_attach.go）：mock 只校验文件存在并回显目标
  b.on('platform.assistant.file.attach', (a: Args) => {
    if (!workspace.some((x) => x.path === a.path)) throw notFound('文件不存在')
    return {
      path: a.path,
      app: a.app,
      object: a.object,
      recordId: a.recordId,
      field: a.field,
      fileId: newId(),
    }
  })

  // SSE（follow=true）：返回 since 之后的事件；任务终态时以 result 结束。等待确认时挂起直到确认被处理（最多 30 秒）。
  await context.route(/\/api\/call\/platform\.agent\.task\.events$/, async (route) => {
    const body = JSON.parse(route.request().postData() ?? '{}') as { taskId?: string; since?: number; follow?: boolean }
    if (!body.follow) return route.fallback()
    const t = tasks.get(String(body.taskId))
    if (!t)
      return route.fulfill({
        status: 404,
        contentType: 'application/json',
        body: JSON.stringify({ code: 'not_found', message: '任务不存在', retryable: false }),
      })
    const since = body.since ?? 0
    for (let i = 0; i < 150 && t.events.length <= since && !TERMINAL.has(t.state); i++) {
      advance(t)
      if (t.events.length > since) break
      await new Promise((r) => setTimeout(r, 200))
    }
    const lines: string[] = []
    for (const e of t.events.filter((x) => x.seq > since))
      lines.push(`event: task_event\ndata: ${JSON.stringify(e)}\n\n`)
    if (TERMINAL.has(t.state)) {
      lines.push(
        `event: result\ndata: ${JSON.stringify({ taskId: t.id, state: t.state, lastSeq: t.events.length })}\n\n`,
      )
    }
    return route.fulfill({ status: 200, contentType: 'text/event-stream', body: lines.join('') })
  })
  return { tasks, conversations }
}
