// 表单错误导航：错误汇总点击跳到字段、提交失败后聚焦第一个错误字段（第 12.3.4 节）。
// 只依赖少量 DOM 方法，桌面端（antd / JSON Forms）与移动端（antd-mobile）共用。
import { prefersReducedMotion } from '@zeokeel/api-client'
import { REVEAL_FIELD_EVENT } from '@zeokeel/jsonforms-antd'
import type { ErrorObject } from 'ajv'

/** 字段外壳的标记：data-field = 字段路径（JSON Forms 的点分 path；移动端为字段名）。 */
const FIELD = '[data-field]'

/** 字段内可聚焦的元素（按 DOM 顺序取第一个）。 */
const FOCUSABLE =
  'input:not([type="hidden"]):not([disabled]),textarea:not([disabled]),select:not([disabled]),button:not([disabled]),[contenteditable="true"],[tabindex]:not([tabindex="-1"])'

/** errorField：错误对应的字段路径；对象级错误返回 undefined。 */
export function errorField(e: ErrorObject): string | undefined {
  const segs = e.instancePath.split('/').filter(Boolean)
  const missing = e.keyword === 'required' ? (e.params as { missingProperty?: unknown }).missingProperty : undefined
  if (typeof missing === 'string' && missing !== '' && !segs.includes(missing)) segs.push(missing)
  return segs.length > 0 ? segs.join('.') : undefined
}

/** findField：root 内 data-field 等于 path 的字段外壳。 */
export function findField(root: ParentNode, path: string): Element | null {
  for (const el of root.querySelectorAll(FIELD)) if (el.getAttribute('data-field') === path) return el
  return null
}

/** firstFieldIn：按 DOM 顺序（即表单中自上而下）取第一个 path 在 paths 中的字段外壳。 */
export function firstFieldIn(root: ParentNode, paths: ReadonlySet<string>): Element | null {
  for (const el of root.querySelectorAll(FIELD)) if (paths.has(el.getAttribute('data-field') ?? '')) return el
  return null
}

/**
 * focusField：先让字段所在页签可见，再把字段滚到视口中部（不会被顶部固定栏或底部操作栏遮住），再聚焦其中第一个可输入元素；
 * 没有可输入元素（只读、自定义控件）时让字段本身可聚焦，保证读屏器与键盘用户能落在该字段上。
 */
export function focusField(field: Element): void {
  // 字段在未激活的页签里时，页签监听该事件并切换过去（见 @zeokeel/jsonforms-antd 的 Categorization）。
  // 在 React 的 effect 中派发时页签的状态更新不能同步提交，此时字段仍不可见，等下一帧再滚动和聚焦。
  field.dispatchEvent(new CustomEvent(REVEAL_FIELD_EVENT, { bubbles: true }))
  const go = (tries: number) => {
    if (tries > 0 && !shown(field) && typeof requestAnimationFrame === 'function') {
      requestAnimationFrame(() => go(tries - 1))
      return
    }
    field.scrollIntoView({ block: 'center', behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
    let target = field.querySelector<HTMLElement>(FOCUSABLE)
    if (!target) {
      if (!field.hasAttribute('tabindex')) field.setAttribute('tabindex', '-1')
      target = field as HTMLElement
    }
    target.focus({ preventScroll: true })
  }
  go(5)
}

/** 元素是否已渲染可见（display:none 或在隐藏容器中时没有布局框）。 */
function shown(el: Element): boolean {
  return typeof el.getClientRects !== 'function' || el.getClientRects().length > 0
}
