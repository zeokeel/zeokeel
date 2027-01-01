import { type QueryClient, useQueryClient } from '@tanstack/react-query'
import { ApiError, assistantThread, cancelAgentTask } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { prefersReducedMotion } from '@zeokeel/ui'
import { Button, Toast } from 'antd-mobile'
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { idem } from '../client.ts'
import { AnswerBubble } from './AnswerBubble.tsx'
import { MobileReplyCitations } from './MobileToolDetail.tsx'

// 手机端流式呈现（第 21.3.4.2 节，ADR-323～325，修 B5）：平滑吐字、光标、思考过程、已停止、思考态、
// 智能滚动与 "回到底部"、停止按钮。判定逻辑与桌面共用 @zeokeel/api-client 的纯函数。

type ChatEntry = assistantThread.ChatEntry
type ConversationState = assistantThread.ConversationState

const { nextRevealLength, isNearBottom, stoppableTaskIds, streamPhase } = assistantThread

const useIsoLayoutEffect = typeof window === 'undefined' ? useEffect : useLayoutEffect

/** 平滑吐字（与桌面同一速率函数）：流结束立即补齐，挂载时已有的文字直接显示。 */
function useSmoothText(text: string, streaming: boolean): string {
  const [shown, setShown] = useState(text.length)
  const shownRef = useRef(text.length)
  const textRef = useRef(text)
  textRef.current = text
  const smooth = streaming && !prefersReducedMotion()
  useEffect(() => {
    if (!smooth) return
    let raf = 0
    let last = performance.now()
    const tick = (now: number) => {
      const next = nextRevealLength(shownRef.current, textRef.current.length, now - last, textRef.current)
      last = now
      if (next !== shownRef.current) {
        shownRef.current = next
        setShown(next)
      }
      raf = requestAnimationFrame(tick)
    }
    raf = requestAnimationFrame(tick)
    return () => cancelAnimationFrame(raf)
  }, [smooth])
  if (!smooth) {
    shownRef.current = text.length
    return text
  }
  return shown > text.length ? text : text.slice(0, shown)
}

function thinkingSeconds(e: ChatEntry): number | undefined {
  if (!e.thinkingStartedAt || !e.thinkingEndedAt) return undefined
  const ms = Date.parse(e.thinkingEndedAt) - Date.parse(e.thinkingStartedAt)
  return Number.isFinite(ms) && ms >= 1000 ? Math.round(ms / 1000) : undefined
}

/** 一条回复：思考过程（原生折叠）+ 平滑吐字的正文 + 光标 + "已停止"。 */
export function MobileAssistantAnswer({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const text = useSmoothText(entry.text ?? '', entry.streaming === true)
  const thinkingRunning = entry.streaming === true && !entry.thinkingEndedAt && !entry.text
  const secs = thinkingSeconds(entry)
  const hasThinking = (entry.thinking ?? '') !== '' || entry.thinkingTruncated === true
  return (
    <div className="m-stream-answer">
      {hasThinking && (
        <details data-zk="m-chat-thinking" className="m-stream-thinking" open={thinkingRunning}>
          <summary>
            {thinkingRunning
              ? t('assistantStream.thinkingRunning')
              : secs
                ? t('assistantStream.thinkingDone', { count: secs })
                : t('assistantStream.thinkingDoneShort')}
          </summary>
          <div className="m-stream-thinking-body">
            {thinkingRunning && (entry.thinking ?? '').length > 400
              ? `…${(entry.thinking ?? '').slice(-400)}`
              : entry.thinking}
            {entry.thinkingTruncated && !thinkingRunning && <div>{t('assistantStream.thinkingTruncated')}</div>}
          </div>
        </details>
      )}
      <MobileReplyCitations entry={entry} />
      {(entry.text ?? '') !== '' && (
        <AnswerBubble
          text={text}
          tail={entry.streaming ? <span className="m-stream-caret" aria-hidden="true" /> : undefined}
        />
      )}
      {entry.stopped && (
        <span data-zk="m-chat-stopped" className="m-assistant-note">
          {t('assistantStream.stopped')}
        </span>
      )}
    </div>
  )
}

/** 对话末尾的思考态（替代 "正在处理…"）。 */
export function MobileStreamStatus({ chat }: { chat: ConversationState }) {
  const { t } = useTranslation()
  const p = streamPhase(chat)?.phase
  if (!p) return null
  return (
    <div className="m-assistant-note m-stream-status" data-zk="m-assistant-thinking" role="status">
      <span className="m-stream-dot" aria-hidden="true" />
      {p === 'composing' ? t('assistantStream.composing') : t('assistantStream.thinking')}
    </div>
  )
}

type Caller = Parameters<typeof cancelAgentTask>[0]

/** 停止后要立即刷新的查询：待我处理、待办计数、任务列表、会话列表（N7，ADR-374）。 */
const AFTER_STOP_KEYS = [
  ['me-pending'],
  ['todo'],
  ['platform.agent.task.list'],
  ['platform.assistant.conversation.list'],
]

/** 取消这些任务（恰好已结束的 conflict 视为成功），成功后让待办与任务相关查询失效；失败时抛出，不刷新。 */
export async function stopTasks(client: Caller, qc: QueryClient, ids: readonly string[]): Promise<void> {
  await Promise.all(
    ids.map((id) =>
      cancelAgentTask(client, id, idem()).catch((e: unknown) => {
        if (e instanceof ApiError && e.code === 'conflict') return // 恰好已结束
        throw e
      }),
    ),
  )
  for (const queryKey of AFTER_STOP_KEYS) void qc.invalidateQueries({ queryKey })
}

/** 停止生成：取消本对话未结束的任务（ADR-324），含等你回答 / 确认的（放弃这件事，B6，ADR-367）。没有时不显示。 */
export function MobileStopButton({ chat }: { chat: ConversationState }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const ids = stoppableTaskIds(chat)
  const key = ids.join(',')
  const [stopping, setStopping] = useState<string | undefined>()
  if (ids.length === 0) return null
  const stop = () => {
    if (stopping === key) return
    setStopping(key)
    void stopTasks(client, qc, ids).catch(() => {
      setStopping(undefined)
      Toast.show({ content: t('assistantStream.stopFailed') })
    })
  }
  return (
    <Button
      size="small"
      data-action="m-assistant-stop"
      className="m-stream-stop"
      loading={stopping === key}
      onClick={stop}
    >
      <span className="m-stream-stop-square" aria-hidden="true" />
      {t('assistantStream.stop')}
    </Button>
  )
}

export interface MobileStick {
  atBottom: boolean
  hasNew: boolean
  toBottom: () => void
}

function scroller(): HTMLElement | undefined {
  return typeof document === 'undefined' ? undefined : ((document.scrollingElement as HTMLElement | null) ?? undefined)
}

/**
 * 手机端智能滚动（修 B5）：整页滚动；停在底部（80px 内）时跟随新内容，上翻后不拉回并给 "回到底部"；
 * 员工发送消息时回到底部。paused=true（深链定位任务卡片）时不自动滚动。
 */
export function useMobileStick(chat: ConversationState, paused: boolean): MobileStick {
  const stuck = useRef(!paused)
  const [atBottom, setAtBottom] = useState(true)
  const [hasNew, setHasNew] = useState(false)
  useEffect(() => {
    const onScroll = () => {
      const el = scroller()
      if (!el) return
      const near = isNearBottom(el)
      stuck.current = near
      setAtBottom(near)
      if (near) setHasNew(false)
    }
    window.addEventListener('scroll', onScroll, { passive: true })
    // 逐字输出带来的高度变化也跟随
    const mo =
      typeof MutationObserver === 'undefined'
        ? undefined
        : new MutationObserver(() => {
            const el = scroller()
            // 新对话没有消息条目时不要被空态 / 加载占位的高度变化推到页面底部（ADR-553）
            if (el && stuck.current && document.querySelector('.m-assistant-entries [data-zk="m-chat-entry"]')) {
              el.scrollTop = el.scrollHeight
            }
          })
    const root = document.querySelector('.m-assistant-entries')
    if (root) mo?.observe(root, { childList: true, subtree: true, characterData: true })
    return () => {
      window.removeEventListener('scroll', onScroll)
      mo?.disconnect()
    }
  }, [])
  const users = chat.entries.filter((e) => e.kind === 'user').length
  const usersRef = useRef(users)
  useIsoLayoutEffect(() => {
    const el = scroller()
    if (!el) return
    const grew = users > usersRef.current
    if (grew) {
      stuck.current = true
      setAtBottom(true)
      setHasNew(false)
    }
    usersRef.current = users
    // 新对话空态不自动滚到底部：没有条目时保持页面在顶部，空态与输入框都在首屏可见
    if (chat.entries.length === 0) return
    if (stuck.current) el.scrollTop = el.scrollHeight
    else setHasNew(true)
  }, [chat, users])
  const toBottom = useCallback(() => {
    const el = scroller()
    stuck.current = true
    setAtBottom(true)
    setHasNew(false)
    el?.scrollTo?.({ top: el.scrollHeight, behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
  }, [])
  return { atBottom, hasNew, toBottom }
}

/** "回到底部 / 有新内容"：贴在输入区上方居中。 */
export function MobileJumpToBottom({ stick }: { stick: MobileStick }) {
  const { t } = useTranslation()
  if (stick.atBottom) return null
  return (
    <div className="m-stream-jump-anchor">
      <button
        type="button"
        data-action="m-assistant-to-bottom"
        data-new={stick.hasNew}
        className="m-stream-jump"
        onClick={stick.toBottom}
      >
        ↓ {stick.hasNew ? t('assistantStream.newContent') : t('assistantStream.toBottom')}
      </button>
    </div>
  )
}

/** 该任务的回复已标注 "已停止"（取消提示不再单独显示一行）。 */
export function stoppedAnswerShown(chat: ConversationState, taskId: string): boolean {
  return chat.entries.some((e) => e.kind === 'assistant' && e.taskId === taskId && e.stopped === true)
}
