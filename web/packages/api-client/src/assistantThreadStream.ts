// 流式呈现的归约辅助（第 21.3.4.2 节，ADR-323～326）：思考过程增量、停止 / 失败时结束流式。
// 由 assistantThread.applyAgentEvent 调用；条目类型见 assistantThread.ChatEntry。

import type { ChatEntry, ConversationState } from './assistantThread.ts'
import { asNumber as num, asString as str } from './json.ts'

/** 回合的回复条目 ID（与 assistant_delta 相同，思考与正文挂在同一条目上）。 */
export function turnEntryId(taskId: string, turn: number | undefined): string {
  return `assistant:${taskId}:turn:${turn ?? 'x'}`
}

/** 归约 assistant_thinking_delta：累积到该回合的回复条目（没有时新建，正文为空）。 */
export function applyThinkingDelta(
  entries: readonly ChatEntry[],
  taskId: string,
  at: string,
  payload: Record<string, unknown>,
): ChatEntry[] | undefined {
  const text = str(payload.text) ?? ''
  const truncated = payload.truncated === true
  if (!text && !truncated) return undefined
  const id = turnEntryId(taskId, num(payload.turnSeq) ?? num(payload.seq))
  const i = entries.findIndex((e) => e.id === id)
  if (i < 0) {
    return [
      ...entries,
      {
        id,
        kind: 'assistant',
        taskId,
        text: '',
        streaming: true,
        thinking: text,
        ...(at ? { thinkingStartedAt: at } : {}),
        ...(truncated ? { thinkingTruncated: true } : {}),
      },
    ]
  }
  const prev = entries[i] as ChatEntry
  const out = entries.slice()
  out[i] = {
    ...prev,
    thinking: `${prev.thinking ?? ''}${text}`,
    ...(prev.thinkingStartedAt || !at ? {} : { thinkingStartedAt: at }),
    ...(truncated ? { thinkingTruncated: true } : {}),
  }
  return out
}

/** 正文开始或整段到达时：有思考且未结束的条目记录思考结束时间。 */
export function endThinking(entry: ChatEntry, at: string): ChatEntry {
  if (entry.thinking === undefined || entry.thinkingEndedAt || !at) return entry
  return { ...entry, thinkingEndedAt: at }
}

/**
 * 结束任务（或某一回合）的流式状态：停止（cancelled）时标记 stopped，保留已生成文字；
 * 失败时只结束流式（不再闪光标）。
 */
export function finishStreaming(
  entries: readonly ChatEntry[],
  taskId: string,
  opts: { stopped?: boolean; turnId?: string; at?: string } = {},
): ChatEntry[] {
  let changed = false
  const out = entries.map((e) => {
    if (e.kind !== 'assistant' || e.taskId !== taskId || !e.streaming) return e
    if (opts.turnId && e.id !== opts.turnId) return e
    changed = true
    const next: ChatEntry = { ...endThinking(e, opts.at ?? ''), streaming: false }
    return opts.stopped ? { ...next, stopped: true } : next
  })
  return changed ? out : (entries as ChatEntry[])
}

// ---------- 平滑吐字、滚动与思考态（界面共用的纯函数）----------

/** 基础吐字速率（字 / 秒）、追平积压的目标时间与单帧上限（ADR-323）。 */
const REVEAL_BASE_PER_SEC = 60
const REVEAL_CATCHUP_MS = 350
const REVEAL_MAX_PER_FRAME = 120

/**
 * 平滑吐字：已显示 shown 个 UTF-16 单元、目标 target 个、距上一帧 dtMs 毫秒，返回本帧应显示到的位置。
 * 每帧至少 1 字；积压越多越快（约 0.35 秒追平），一帧最多 120 字；给出 text 时不切断代理对。
 */
export function nextRevealLength(shown: number, target: number, dtMs: number, text?: string): number {
  if (shown >= target) return target
  const backlog = target - shown
  const step = Math.min(
    REVEAL_MAX_PER_FRAME,
    Math.max(1, Math.ceil((backlog * dtMs) / REVEAL_CATCHUP_MS), Math.ceil((REVEAL_BASE_PER_SEC * dtMs) / 1000)),
  )
  let next = Math.min(target, shown + step)
  if (text && next < target) {
    const c = text.charCodeAt(next)
    if (c >= 0xdc00 && c <= 0xdfff) next++ // 不停在代理对中间
  }
  return next
}

/** 距离底部阈值以内算 "在底部"（自动跟随新内容）。 */
export const STICK_THRESHOLD_PX = 80

export function isNearBottom(
  el: { scrollHeight: number; scrollTop: number; clientHeight: number },
  threshold = STICK_THRESHOLD_PX,
): boolean {
  return el.scrollHeight - el.scrollTop - el.clientHeight < threshold
}

const WORKING = new Set(['queued', 'running'])

/** 正在执行的任务：排队或执行中（等待员工处理、终态不算；Esc 停止只针对它们）。 */
export function runningTaskIds(state: ConversationState): string[] {
  return Object.entries(state.tasks ?? {})
    .filter(([, t]) => WORKING.has(t.state ?? ''))
    .map(([id]) => id)
}

const TERMINAL_STATES = new Set(['done', 'failed', 'cancelled'])

/** 可以停止（放弃）的任务：所有未结束的任务，含等你回答 / 等你确认 / 暂停中的（B6，ADR-367）。 */
export function stoppableTaskIds(state: ConversationState): string[] {
  return Object.entries(state.tasks ?? {})
    .filter(([, t]) => !!t.state && !TERMINAL_STATES.has(t.state))
    .map(([id]) => id)
}

/**
 * 对话末尾的思考态（替代 "正在输入…"）：
 * - thinking：刚发送 / 排队 / 模型还没有任何输出；
 * - composing：回答已经输出完，任务还在收尾。
 * 正文正在输出（光标即指示）、最后是步骤 / 思考 / 计划（处理过程那一行显示进度，ADR-367）、等待员工处理时返回 undefined。
 */
export function streamPhase(state: ConversationState): { phase: 'thinking' | 'composing' } | undefined {
  const last = state.entries.at(-1)
  if (!last) return undefined
  if (!WORKING.has(state.tasks?.[last.taskId]?.state ?? '')) return undefined
  if (last.kind === 'assistant' && last.streaming) return undefined
  // 步骤与思考由处理过程那一行显示进度（ADR-367），末尾不再重复
  if (last.kind === 'tool' || last.kind === 'plan') return undefined
  if (last.kind === 'assistant' && (last.text ?? '') === '' && last.thinking !== undefined) return undefined
  if ((last.kind === 'assistant' || last.kind === 'result') && (last.text ?? '').trim() !== '')
    return { phase: 'composing' }
  return { phase: 'thinking' }
}
