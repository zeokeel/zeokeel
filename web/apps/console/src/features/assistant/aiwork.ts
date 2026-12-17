// AI 工作台（第 21.3.3 节，ADR-220～224）的纯逻辑：问候、"可以让我做"、待处理提示、
// 助理电脑提示时机、应用提及、步骤折叠、"本对话" 入口显隐与待处理定位。界面组件只做呈现。
import {
  type AssistantConversationItem,
  assistantThread,
  type MePendingOutput,
  pendingAssistantPath,
} from '@zeokeel/api-client'
import type { ChatEntry, ToolTarget } from './personalAssistant.ts'

export type GreetingPeriod = 'morning' | 'afternoon' | 'evening'

/** 按小时取问候时段：5–11 上午，12–17 下午，其余晚上。 */
export function greetingPeriod(hour: number): GreetingPeriod {
  if (hour >= 5 && hour < 12) return 'morning'
  if (hour >= 12 && hour < 18) return 'afternoon'
  return 'evening'
}

export interface SuggestionApp {
  key: string
  name: string
  /** 清单中可读对象的显示名（按 DSL 顺序；清单未加载时为空）。 */
  objects: readonly string[]
}

export interface Suggestion {
  kind: 'create' | 'query' | 'todo' | 'file' | 'write'
  /** 涉及的应用（显示应用图标）；通用示例没有。 */
  app?: string
  /** 文案键（assistantWorkbench.aiwork.suggest.*）与参数：点击后把译文填入输入框。 */
  textKey: string
  params?: Record<string, string>
}

/**
 * "可以让我做"（ADR-221）：按员工最近使用的应用生成，最多 4 条。
 * 第一个应用 → 新建示例；第二个应用（只有一个应用时取它的第二个对象）→ 查询示例；固定 "汇总待办"；
 * 助理电脑可用时加表格整理示例；没有任何应用时给通用示例。
 */
export function suggestions(input: { apps: readonly SuggestionApp[]; canUseFiles: boolean }): Suggestion[] {
  const out: Suggestion[] = []
  const [first, second] = input.apps
  if (first) {
    const obj = first.objects[0]
    out.push(
      obj
        ? { kind: 'create', app: first.key, textKey: 'create', params: { app: first.name, object: obj } }
        : { kind: 'create', app: first.key, textKey: 'createGeneric', params: { app: first.name } },
    )
    const q = second ?? (first.objects.length > 1 ? first : undefined)
    const qObj = second ? second.objects[0] : first.objects[1]
    if (q) {
      out.push(
        qObj
          ? { kind: 'query', app: q.key, textKey: 'query', params: { app: q.name, object: qObj } }
          : { kind: 'query', app: q.key, textKey: 'queryGeneric', params: { app: q.name } },
      )
    }
  }
  out.push({ kind: 'todo', textKey: 'todo' })
  if (input.canUseFiles) out.push({ kind: 'file', textKey: 'file' })
  if (!first) out.push({ kind: 'write', textKey: 'write' })
  return out.slice(0, 4)
}

const WAITING_STATES = new Set(['waiting_approval', 'waiting_user', 'blocked'])

export interface PendingSummary {
  todo: number
  waiting: number
  firstWaitingId?: string
  /** 只有一个对话在等你时直达它的任务卡片（ADR-247）。 */
  firstWaitingPath?: string
  /** 客户端发起的待确认（ADR-246）；旧后端没有时为 0。 */
  confirmations?: number
  total: number
}

/** 由 platform.me.pending 生成首屏 / 顶栏的待处理提示（ADR-246）；total 为 0 时不提示。 */
export function pendingSummaryFromMe(p: MePendingOutput | undefined): PendingSummary | undefined {
  if (!p || p.total === 0) return undefined
  const first = p.assistant.items[0]
  return {
    todo: p.todos.count,
    waiting: p.assistant.count,
    confirmations: p.confirmations.count + p.browser.count,
    ...(first ? { firstWaitingId: first.conversationId, firstWaitingPath: pendingAssistantPath(first) } : {}),
    total: p.total,
  }
}

/** 首屏 / 顶栏的待处理轻提示：待办数 + 最后任务在等员工的对话数；都为 0 时不提示。 */
export function pendingSummary(input: {
  todoOpen: number | undefined
  conversations: readonly AssistantConversationItem[]
}): PendingSummary | undefined {
  const todo = input.todoOpen ?? 0
  const waitingItems = input.conversations.filter((c) => c.lastTask && WAITING_STATES.has(c.lastTask.state))
  const total = todo + waitingItems.length
  if (total === 0) return undefined
  return {
    todo,
    waiting: waitingItems.length,
    ...(waitingItems[0] ? { firstWaitingId: waitingItems[0].id } : {}),
    total,
  }
}

const COMPUTER_WORDS =
  /文件|表格|附件|上传|下载|excel|xlsx|csv|pdf|word|docx|ppt|图片|截图|压缩|命令|脚本|代码|python|bash|shell|终端/i

/** 这句话是否需要助理电脑（运行环境）：只在此时提示 "助理电脑未开启"（ADR-223）。 */
export function needsComputer(text: string): boolean {
  return COMPUTER_WORDS.test(text)
}

/**
 * 在输入框插入「应用名」（ADR-222）。replaceAt 为触发的 @ 所在位置（由 mentionTrigger 给出）时替换掉它。
 * 返回新文本与插入后的光标位置。
 */
export function insertAppMention(
  text: string,
  caret: number,
  name: string,
  replaceAt?: number,
): { text: string; caret: number } {
  const token = `「${name}」`
  const from = replaceAt ?? caret
  const to = replaceAt === undefined ? caret : Math.max(caret, replaceAt + 1)
  const next = text.slice(0, from) + token + text.slice(to)
  return { text: next, caret: from + token.length }
}

/** 光标前紧挨着的 @ 是否是应用提及：位于开头、空白或非 ASCII 字母数字之后（排除邮箱）。返回 @ 的位置。 */
export function mentionTrigger(text: string, caret: number): number | undefined {
  const at = caret - 1
  if (at < 0 || text[at] !== '@') return undefined
  const prev = at > 0 ? text[at - 1] : undefined
  if (prev === undefined || /\s/.test(prev) || !/[A-Za-z0-9._-]/.test(prev)) return at
  return undefined
}

// 步骤分组与摘要下沉到 @zeokeel/api-client assistantThreadSteps（桌面、手机、任务详情同一口径，ADR-327、330）。
export type ThreadItem = assistantThread.ThreadItem
export const groupThread = assistantThread.groupThread

/** 一组步骤给出的应用去处（成功步骤的卡片或由能力推出的目标），去重。 */
export function stepTargets(steps: readonly ChatEntry[]): ToolTarget[] {
  const out: ToolTarget[] = []
  const seen = new Set<string>()
  for (const s of steps) {
    if (s.toolStatus !== 'ok') continue
    const c = s.card
    const target: ToolTarget | undefined =
      c && c.type !== 'file' && c.app && c.object
        ? { app: c.app, object: c.object, ...(c.recordId ? { recordId: c.recordId } : {}) }
        : s.target
    if (!target) continue
    const k = `${target.app}/${target.object}/${target.recordId ?? ''}`
    if (seen.has(k)) continue
    seen.add(k)
    out.push(target)
  }
  return out
}

/**
 * "本对话" 抽屉入口（顶栏）只在有内容时出现（ADR-425，取代常驻右栏 ADR-220）：产出的文件、涉及的记录、
 * 「本次对话内都允许」的命令许可（ADR-242）、助理电脑空间将满 / 已满。需要你处理的事项由对话顶部提示条承担。
 */
export function conversationPanelVisible(input: {
  files: number
  references: number
  usage: 'ok' | 'near' | 'full' | 'disabled' | undefined
  commandRule?: boolean
}): boolean {
  return (
    input.files > 0 ||
    input.references > 0 ||
    input.usage === 'near' ||
    input.usage === 'full' ||
    input.commandRule === true
  )
}

/** 提示条 "定位" 依次定位每一件等你处理的事，末尾回到第一件；上次定位的已不在列表时从第一件开始。 */
export function nextAttention(ids: readonly string[], last: string | undefined): string | undefined {
  if (ids.length === 0) return undefined
  const i = last === undefined ? -1 : ids.indexOf(last)
  return ids[(i + 1) % ids.length]
}
