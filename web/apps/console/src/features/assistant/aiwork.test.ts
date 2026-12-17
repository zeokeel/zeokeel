import type { AssistantConversationItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  conversationPanelVisible,
  greetingPeriod,
  groupThread,
  insertAppMention,
  mentionTrigger,
  needsComputer,
  nextAttention,
  pendingSummary,
  pendingSummaryFromMe,
  type Suggestion,
  stepTargets,
  suggestions,
} from './aiwork.ts'
import { messages } from './i18n.lazy.ts'
import type { ChatEntry } from './personalAssistant.ts'

const conv = (id: string, updatedAt: string, state?: string): AssistantConversationItem => ({
  id,
  title: id,
  createdAt: updatedAt,
  updatedAt,
  ...(state ? { lastTask: { id: `t-${id}`, state } } : {}),
})

describe('问候时段（ADR-221）', () => {
  it('5–11 点上午，12–17 点下午，其余晚上', () => {
    expect(greetingPeriod(9)).toBe('morning')
    expect(greetingPeriod(12)).toBe('afternoon')
    expect(greetingPeriod(17)).toBe('afternoon')
    expect(greetingPeriod(18)).toBe('evening')
    expect(greetingPeriod(2)).toBe('evening')
  })
})

describe('"可以让我做" 按员工可用的应用生成（ADR-221）', () => {
  const zh = (messages['zh-CN'].assistantWorkbench as { aiwork: { suggest: Record<string, string> } }).aiwork.suggest
  const text = (s: { textKey: string; params?: Record<string, string> }) =>
    (zh[s.textKey] ?? '').replace(/\{\{(\w+)\}\}/g, (_m, k: string) => s.params?.[k] ?? '')

  it('最近的应用 → 新建示例；第二个（或同一应用第二个对象）→ 查询示例；固定 "汇总待办"；可处理文件时加表格示例；最多 4 条', () => {
    const s = suggestions({
      apps: [
        { key: 'crm', name: '客户关系管理', objects: ['客户', '商机'] },
        { key: 'it', name: 'IT 资产', objects: ['资产'] },
      ],
      canUseFiles: true,
    })
    expect(s.map((x) => x.kind)).toEqual(['create', 'query', 'todo', 'file'])
    expect(s[0]?.app).toBe('crm')
    expect(text(s[0] as Suggestion)).toBe('在「客户关系管理」里新建一个客户：')
    expect(s[1]?.app).toBe('it')
    expect(text(s[1] as Suggestion)).toBe('查一下「IT 资产」里本周新增的资产')
    expect(text(s[2] as Suggestion)).toBe('汇总本周我的待办，按紧急程度排好')
    expect(text(s[3] as Suggestion)).toContain('表格')
  })

  it('只有一个应用：查询示例取它的第二个对象；助理电脑不可用时没有表格示例', () => {
    const s = suggestions({
      apps: [{ key: 'crm', name: '客户关系管理', objects: ['客户', '商机'] }],
      canUseFiles: false,
    })
    expect(s.map((x) => x.kind)).toEqual(['create', 'query', 'todo'])
    expect(text(s[1] as Suggestion)).toBe('查一下「客户关系管理」里本周新增的商机')
  })

  it('应用清单尚未加载（没有对象）时用应用名的通用说法；没有应用时只给通用示例', () => {
    const s = suggestions({ apps: [{ key: 'crm', name: '客户关系管理', objects: [] }], canUseFiles: false })
    expect(text(s[0] as Suggestion)).toBe('在「客户关系管理」里帮我新建一条记录：')
    const none = suggestions({ apps: [], canUseFiles: false })
    expect(none.map((x) => x.kind)).toEqual(['todo', 'write'])
    expect(none.every((x) => x.app === undefined)).toBe(true)
  })

  it('英文文案键齐全', () => {
    const en = (messages['en-US'].assistantWorkbench as { aiwork: { suggest: Record<string, string> } }).aiwork.suggest
    expect(Object.keys(en).sort()).toEqual(Object.keys(zh).sort())
  })
})

describe('待处理轻提示（ADR-221）', () => {
  it('待办数 + 最后任务在等你（待确认 / 待回答 / 阻塞）的对话；都为 0 时不提示', () => {
    const items = [conv('a', '2026-12-15T01:00:00Z', 'waiting_approval'), conv('b', '2026-12-15T00:00:00Z', 'done')]
    expect(pendingSummary({ todoOpen: 3, conversations: items })).toEqual({
      todo: 3,
      waiting: 1,
      firstWaitingId: 'a',
      total: 4,
    })
    expect(pendingSummary({ todoOpen: 0, conversations: [conv('b', 'x', 'done')] })).toBeUndefined()
    expect(pendingSummary({ todoOpen: undefined, conversations: [conv('c', 'x', 'blocked')] })?.waiting).toBe(1)
  })
})

describe('待我处理汇总（platform.me.pending，ADR-246）', () => {
  const empty = {
    total: 0,
    assistant: { count: 0, items: [] },
    confirmations: { count: 0, items: [] },
    todos: { count: 0, approvals: 0, items: [] },
    browser: { count: 0 },
  }
  it('全为 0 时不提示；只有一个对话在等你时直达其任务卡片', () => {
    expect(pendingSummaryFromMe(empty)).toBeUndefined()
    expect(pendingSummaryFromMe(undefined)).toBeUndefined()
    const p = {
      ...empty,
      total: 4,
      assistant: {
        count: 1,
        items: [
          {
            conversationId: 'c1',
            taskId: 't1',
            conversationTitle: 'x',
            kind: 'confirm' as const,
            title: 't',
            since: 'x',
          },
        ],
      },
      confirmations: { count: 1, items: [] },
      todos: { count: 1, approvals: 1, items: [] },
      browser: { count: 1 },
    }
    expect(pendingSummaryFromMe(p)).toEqual({
      todo: 1,
      waiting: 1,
      confirmations: 2,
      firstWaitingId: 'c1',
      firstWaitingPath: '/assistant/c/c1?task=t1',
      total: 4,
    })
  })
})

describe('助理电脑只在相关时刻提示（ADR-223）', () => {
  it('涉及文件、表格、命令、脚本时为真；普通查询为假', () => {
    expect(needsComputer('把这份 Excel 整理一下')).toBe(true)
    expect(needsComputer('帮我写个脚本统计')).toBe(true)
    expect(needsComputer('处理我上传的文件 uploads/a.csv')).toBe(true)
    expect(needsComputer('运行 python 命令')).toBe(true)
    expect(needsComputer('帮我看看本周的商机')).toBe(false)
    expect(needsComputer('')).toBe(false)
  })
})

describe('输入框里插入应用（ADR-222）', () => {
  it('在光标处插入「应用名」', () => {
    expect(insertAppMention('帮我在里新建客户', 3, '客户关系管理')).toEqual({
      text: '帮我在「客户关系管理」里新建客户',
      caret: 11,
    })
  })
  it('由 @ 触发时替换掉那个 @', () => {
    expect(insertAppMention('在@', 2, '客户关系管理', 1)).toEqual({ text: '在「客户关系管理」', caret: 9 })
  })
  it('光标前紧挨着的 @（行首或空白、中文之后）触发应用选择；邮箱里的 @ 不触发', () => {
    expect(mentionTrigger('@', 1)).toBe(0)
    expect(mentionTrigger('在 @', 3)).toBe(2)
    expect(mentionTrigger('在@', 2)).toBe(1)
    expect(mentionTrigger('mail a@b', 7)).toBeUndefined()
    expect(mentionTrigger('无', 1)).toBeUndefined()
  })
})

const tool = (
  id: string,
  taskId: string,
  status: ChatEntry['toolStatus'],
  extra: Partial<ChatEntry> = {},
): ChatEntry => ({
  id,
  kind: 'tool',
  taskId,
  title: `步骤${id}`,
  toolStatus: status,
  ...extra,
})

describe('步骤折叠（ADR-224）', () => {
  it('同一任务连续的步骤合为一组；用户消息、回复与需要处理的 "去连接浏览器" 不并入', () => {
    const entries: ChatEntry[] = [
      { id: 'u', kind: 'user', taskId: 't1', text: '查商机' },
      tool('1', 't1', 'ok'),
      tool('2', 't1', 'ok'),
      tool('b', 't1', 'error', { browser: { connect: true } }),
      tool('3', 't1', 'ok'),
      { id: 'a', kind: 'assistant', taskId: 't1', text: '好了' },
      tool('4', 't2', 'ok'),
    ]
    const g = groupThread(entries)
    expect(g.map((x) => (x.kind === 'steps' ? `steps:${x.entries.map((e) => e.id).join(',')}` : x.entry.id))).toEqual([
      'u',
      'steps:1,2',
      'b',
      'steps:3',
      'a',
      'steps:4',
    ])
  })

  it('「已记住」不并入步骤组（员工要能看到并撤销，ADR-258）', () => {
    const g = groupThread([
      tool('1', 't1', 'ok'),
      tool('m', 't1', 'ok', { memory: { op: 'saved', id: 'mem-1', content: '我负责华东区' } }),
      tool('2', 't1', 'ok'),
    ])
    expect(g.map((x) => (x.kind === 'steps' ? `steps:${x.entries.map((e) => e.id).join(',')}` : x.entry.id))).toEqual([
      'steps:1',
      'm',
      'steps:2',
    ])
  })

  it('「已更新记忆」同样不并入步骤组（ADR-344）', () => {
    const g = groupThread([
      tool('1', 't1', 'ok'),
      tool('u', 't1', 'ok', {
        memory: { op: 'updated', id: 'mem-1', content: '我负责华南区', previous: '我负责华东区' },
      }),
    ])
    expect(g.map((x) => (x.kind === 'steps' ? 'steps' : x.entry.id))).toEqual(['steps', 'u'])
  })

  // 摘要口径（以任务状态为准，ADR-327）见 @zeokeel/api-client assistantThreadSteps.test.ts

  it('应用去处：成功步骤的卡片或目标，去重', () => {
    const t = { app: 'crm', object: 'opportunity' }
    const got = stepTargets([
      tool('1', 't', 'ok', { target: t }),
      tool('2', 't', 'ok', { target: { ...t } }),
      tool('3', 't', 'error', { target: { app: 'crm', object: 'customer' } }),
      tool('4', 't', 'ok', { card: { type: 'record', app: 'crm', object: 'customer', recordId: 'r1' } }),
    ])
    expect(got).toEqual([t, { app: 'crm', object: 'customer', recordId: 'r1' }])
  })
})

describe('"本对话" 抽屉入口按需出现（ADR-425，取代常驻右栏 ADR-220）', () => {
  it('有文件、记录、命令许可或空间将满 / 已满时出现；待处理事项改由对话顶部提示条承担，不再单独让入口出现', () => {
    const none = { files: 0, references: 0, usage: undefined }
    expect(conversationPanelVisible(none)).toBe(false)
    expect(conversationPanelVisible({ ...none, usage: 'ok' })).toBe(false)
    expect(conversationPanelVisible({ ...none, usage: 'disabled' })).toBe(false)
    expect(conversationPanelVisible({ ...none, usage: 'near' })).toBe(true)
    expect(conversationPanelVisible({ ...none, files: 2 })).toBe(true)
    // 有「本次对话内都允许」的命令许可时出现，供查看与撤销（ADR-242）
    expect(conversationPanelVisible({ ...none, commandRule: true })).toBe(true)
    expect(conversationPanelVisible({ ...none, commandRule: false })).toBe(false)
    expect(conversationPanelVisible({ ...none, references: 1 })).toBe(true)
  })
})

describe('对话顶部 "等你处理" 提示条的 "定位"（ADR-425）', () => {
  it('依次定位每一件，末尾回到第一件；上次定位的已处理掉时从第一件开始', () => {
    expect(nextAttention(['a', 'b', 'c'], undefined)).toBe('a')
    expect(nextAttention(['a', 'b', 'c'], 'a')).toBe('b')
    expect(nextAttention(['a', 'b', 'c'], 'c')).toBe('a')
    expect(nextAttention(['b', 'c'], 'x')).toBe('b')
    expect(nextAttention([], 'a')).toBeUndefined()
  })
})
