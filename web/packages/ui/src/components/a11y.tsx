import { useTranslation } from '@zeokeel/i18n'
import type { MouseEvent } from 'react'

/**
 * "跳到主要内容"：页面第一个可聚焦元素，平时移出视口，键盘聚焦时出现（WCAG 2.4.1）。
 * 目标元素需带 id 与 tabIndex={-1}（外壳的内容区 #main）。
 */
export function SkipLink({ target = 'main' }: { target?: string }) {
  const { t } = useTranslation()
  const onClick = (e: MouseEvent<HTMLAnchorElement>) => {
    const el = document.getElementById(target)
    if (!el) return
    // 不改地址栏的 hash（前端路由），直接把焦点移到内容区
    e.preventDefault()
    el.focus()
    el.scrollIntoView({ block: 'start' })
  }
  return (
    <a className="zk-skip-link" href={`#${target}`} onClick={onClick}>
      {t('common.skipToMain')}
    </a>
  )
}

/**
 * 对话框内的 Tab 循环：返回应聚焦的元素；undefined 表示交给浏览器的默认行为。
 * 焦点在最后一个元素按 Tab 回到第一个，在第一个按 Shift+Tab 到最后一个；焦点不在列表中时进入列表两端。
 */
export function trapTarget<T>(focusables: readonly T[], current: T | null, shift: boolean): T | undefined {
  if (focusables.length === 0) return undefined
  const first = focusables[0]
  const last = focusables[focusables.length - 1]
  const i = current === null ? -1 : focusables.indexOf(current)
  if (i < 0) return shift ? last : first
  if (!shift && i === focusables.length - 1) return first
  if (shift && i === 0) return last
  return undefined
}

const FOCUSABLE =
  'a[href],button:not([disabled]),input:not([disabled]):not([type="hidden"]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"]),[contenteditable="true"]'

/** root 内可见、可通过 Tab 到达的元素（按文档顺序）。 */
export function tabbablesIn(root: HTMLElement): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((el) => {
    if (el.closest('[inert],[aria-hidden="true"]')) return false
    const r = el.getBoundingClientRect()
    return r.width > 0 || r.height > 0
  })
}

/**
 * 模态对话框的焦点陷阱（callback ref）：把 Tab / Shift+Tab 限制在该元素内。
 * 用法：<div ref={focusTrapRef}>…</div>，包住对话框的全部内容（含关闭按钮）。
 */
export function focusTrapRef(root: HTMLElement | null): (() => void) | undefined {
  if (!root) return undefined
  const onKey = (e: globalThis.KeyboardEvent) => {
    if (e.key !== 'Tab' || e.defaultPrevented) return
    const active = document.activeElement instanceof HTMLElement ? document.activeElement : null
    const next = trapTarget(tabbablesIn(root), active, e.shiftKey)
    if (!next) return
    e.preventDefault()
    next.focus()
  }
  root.addEventListener('keydown', onKey)
  return () => root.removeEventListener('keydown', onKey)
}
