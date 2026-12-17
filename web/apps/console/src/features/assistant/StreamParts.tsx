import { ArrowDownOutlined, RightOutlined } from '@ant-design/icons'
import { assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, prefersReducedMotion, tokens } from '@zeokeel/ui'
import { type ReactNode, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { ChatEntry, ConversationState } from './personalAssistant.ts'
import './stream.css'

// 流式呈现（第 21.3.4.2 节，ADR-323～325）：平滑吐字、闪烁光标、思考过程、已停止、思考态与智能滚动。
// 步骤 / 工具（r6steps）与 Markdown / 操作栏（r6msg）不在这里：本文件只处理正文文本流与其周边状态。

const { nextRevealLength, isNearBottom, streamPhase } = assistantThread

const useIsoLayoutEffect = typeof window === 'undefined' ? useEffect : useLayoutEffect

/**
 * 平滑吐字：streaming 时把 text 的增长按 requestAnimationFrame 逐帧吐出（积压越多越快）；
 * 流结束（streaming=false）立即补齐；挂载时已有的文字直接显示；减少动态效果时不平滑。
 */
export function useSmoothText(text: string, streaming: boolean): string {
  // 挂载时已有的文字（第一段增量、重建对话）直接显示，之后的增长再平滑吐出
  const [shown, setShown] = useState(text.length)
  const shownRef = useRef(shown)
  const textRef = useRef(text)
  textRef.current = text
  const smooth = streaming && !prefersReducedMotion()
  useEffect(() => {
    if (!smooth) return
    let raf = 0
    let last = performance.now()
    const tick = (now: number) => {
      const target = textRef.current.length
      const next = nextRevealLength(shownRef.current, target, now - last, textRef.current)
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
    if (shownRef.current !== text.length) shownRef.current = text.length
    return text
  }
  // 整段替换（目标变短）时直接对齐
  if (shown > text.length) return text
  return text.slice(0, shown)
}

/** 输出中的光标：主色竖线，1 秒明暗闪烁。 */
export function StreamCaret() {
  return <span data-zk="chat-assistant-caret" aria-hidden="true" className="zk-stream-caret" />
}

function secondsBetween(from?: string, to?: string): number | undefined {
  if (!from || !to) return undefined
  const ms = Date.parse(to) - Date.parse(from)
  return Number.isFinite(ms) && ms >= 0 ? Math.round(ms / 1000) : undefined
}

/** 每秒刷新一次的已用秒数（active=false 时停止）。 */
function useElapsedSeconds(active: boolean, sinceMs: number | undefined): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    setNow(Date.now())
    const id = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(id)
  }, [active])
  if (sinceMs === undefined) return 0
  return Math.max(0, Math.floor((now - sinceMs) / 1000))
}

/** 思考过程：进行中 "思考中… · 已用 N 秒"（展开最近内容），结束后折叠为 "已思考 N 秒"，点开看全文。 */
export function ThinkingBlock({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const running = entry.streaming === true && !entry.thinkingEndedAt && !entry.text
  const [open, setOpen] = useState<boolean | undefined>(undefined)
  const started = entry.thinkingStartedAt ? Date.parse(entry.thinkingStartedAt) : undefined
  const elapsed = useElapsedSeconds(running, Number.isFinite(started) ? started : undefined)
  const doneSeconds = secondsBetween(entry.thinkingStartedAt, entry.thinkingEndedAt)
  const expanded = open ?? running
  const label = running
    ? `${t('assistantStream.thinkingRunning')}${elapsed >= 1 ? ` · ${t('assistantStream.elapsed', { count: elapsed })}` : ''}`
    : doneSeconds && doneSeconds >= 1
      ? t('assistantStream.thinkingDone', { count: doneSeconds })
      : t('assistantStream.thinkingDoneShort')
  const body = entry.thinking ?? ''
  return (
    <div data-zk="chat-thinking" data-state={running ? 'running' : 'done'} className="zk-stream-thinking">
      <button
        type="button"
        className="zk-stream-thinking-toggle"
        data-action="assistant-thinking-toggle"
        aria-expanded={expanded}
        title={t('assistantStream.thinkingToggle')}
        onClick={() => setOpen(!expanded)}
      >
        {running && <span className="zk-ai-pulse" aria-hidden="true" />}
        <span>{label}</span>
        <RightOutlined aria-hidden="true" className="zk-stream-thinking-chevron" />
      </button>
      {expanded && body && (
        <div
          data-zk="chat-thinking-body"
          className="zk-stream-thinking-body"
          data-running={running}
          data-long={body.length > 160}
        >
          {/* 进行中只显示最近一段，像滚动的思考流；结束后点开看全文 */}
          {running && body.length > 600 ? `…${body.slice(-600)}` : body}
          {entry.thinkingTruncated && !running && (
            <span className="zk-stream-thinking-note">{t('assistantStream.thinkingTruncated')}</span>
          )}
        </div>
      )}
    </div>
  )
}

/**
 * 一条回复的流式外壳：思考过程（如有）+ 平滑吐字后的正文 + 光标 + "已停止"。
 * 正文本身的渲染（气泡、Markdown、操作栏）由调用方给出：render(显示的文字, 光标)。
 */
export function StreamingAnswer({
  entry,
  render,
}: {
  entry: ChatEntry
  render: (text: string, tail: ReactNode) => ReactNode
}) {
  const { t } = useTranslation()
  const text = useSmoothText(entry.text ?? '', entry.streaming === true)
  const hasThinking = entry.thinking !== undefined && (entry.thinking !== '' || entry.thinkingTruncated === true)
  const hasText = (entry.text ?? '') !== ''
  return (
    <div data-zk="chat-answer-stream" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      {hasThinking && <ThinkingBlock entry={entry} />}
      {hasText && render(text, entry.streaming ? <StreamCaret /> : null)}
      {entry.stopped && (
        <span data-zk="chat-stopped" className="zk-stream-stopped">
          {t('assistantStream.stopped')}
        </span>
      )}
    </div>
  )
}

/** 对话末尾的思考态（替代骨架方块 + "正在输入…"，修 B2）：脉动点 + 阶段文案，超过 3 秒附已用秒数。 */
export function StreamStatus({ chat }: { chat: ConversationState }) {
  const { t } = useTranslation()
  const phase = streamPhase(chat)?.phase
  const key = phase ? `${chat.entries.at(-1)?.id ?? ''}:${phase}` : ''
  const [since, setSince] = useState<{ key: string; at: number }>({ key: '', at: 0 })
  useEffect(() => {
    if (key) setSince((s) => (s.key === key ? s : { key, at: Date.now() }))
  }, [key])
  const elapsed = useElapsedSeconds(phase !== undefined, since.key === key ? since.at : undefined)
  if (!phase) return null
  return (
    <div data-zk="assistant-thinking" data-phase={phase} role="status" className="zk-stream-status">
      <span className="zk-ai-pulse" aria-hidden="true" />
      <span className="zk-stream-status-text">
        {phase === 'composing' ? t('assistantStream.composing') : t('assistantStream.thinking')}
      </span>
      {elapsed >= 3 && (
        <span style={{ color: cssVar('color.textTertiary') }}>
          · {t('assistantStream.elapsed', { count: elapsed })}
        </span>
      )}
    </div>
  )
}

export interface ChatScroll {
  /** 挂到滚动容器上。 */
  ref: (el: HTMLDivElement | null) => void
  /** 员工停在底部（自动跟随新内容）。 */
  atBottom: boolean
  /** 离开底部后又有了新内容。 */
  hasNew: boolean
  /** 平滑滚到底并恢复跟随。 */
  toBottom: () => void
}

/**
 * 智能滚动（ADR-323）：停在底部（80px 内）时跟随新内容（含平滑吐字带来的高度变化）；上翻后不再拉回，
 * 由 "回到底部" 按钮返回；员工自己发送消息（用户条目增加）时总是回到底部。
 */
export function useChatScroll(chat: ConversationState): ChatScroll {
  const [el, setEl] = useState<HTMLDivElement | null>(null)
  const stuck = useRef(true)
  const [atBottom, setAtBottom] = useState(true)
  const [hasNew, setHasNew] = useState(false)
  const follow = useCallback((target: HTMLDivElement) => {
    if (stuck.current) target.scrollTop = target.scrollHeight
  }, [])
  useEffect(() => {
    if (!el) return
    const onScroll = () => {
      const near = isNearBottom(el)
      stuck.current = near
      setAtBottom(near)
      if (near) setHasNew(false)
    }
    el.addEventListener('scroll', onScroll, { passive: true })
    // 内容高度变化（逐字输出、卡片加载）时跟随
    const mo = typeof MutationObserver === 'undefined' ? undefined : new MutationObserver(() => follow(el))
    mo?.observe(el, { childList: true, subtree: true, characterData: true })
    return () => {
      el.removeEventListener('scroll', onScroll)
      mo?.disconnect()
    }
  }, [el, follow])
  const users = chat.entries.filter((e) => e.kind === 'user').length
  const usersRef = useRef(users)
  useIsoLayoutEffect(() => {
    if (!el) return
    if (users > usersRef.current) {
      // 员工刚发送：回到底部并恢复跟随
      stuck.current = true
      setAtBottom(true)
      setHasNew(false)
    }
    usersRef.current = users
    if (stuck.current) el.scrollTop = el.scrollHeight
    else setHasNew(true)
  }, [chat, el, users])
  const toBottom = useCallback(() => {
    if (!el) return
    stuck.current = true
    setAtBottom(true)
    setHasNew(false)
    el.scrollTo?.({ top: el.scrollHeight, behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
  }, [el])
  return { ref: setEl, atBottom, hasNew, toBottom }
}

/** "回到底部 / 有新内容" 悬浮按钮：放在滚动容器内容的最后（sticky 贴底，不占位）。 */
export function JumpToBottom({ scroll }: { scroll: ChatScroll }) {
  const { t } = useTranslation()
  if (scroll.atBottom) return null
  return (
    <div className="zk-stream-jump-anchor">
      <button
        type="button"
        data-action="assistant-to-bottom"
        data-new={scroll.hasNew}
        className="zk-stream-jump"
        onClick={scroll.toBottom}
      >
        <ArrowDownOutlined aria-hidden="true" />
        {scroll.hasNew ? t('assistantStream.newContent') : t('assistantStream.toBottom')}
      </button>
    </div>
  )
}
