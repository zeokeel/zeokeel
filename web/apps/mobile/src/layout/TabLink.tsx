import type { ReactNode } from 'react'
import { useHref } from 'react-router'

/**
 * 标签栏项的文字：真实 <a href>（长按 / 修饰键可在新标签页打开、复制链接）；
 * 普通单击阻止默认跳转，由 TabBar 的 onChange 单页导航。
 */
export function TabLink({ to, children }: { to: string; children: ReactNode }) {
  const href = useHref(to)
  return (
    <a
      href={href}
      className="m-tab-link"
      onClick={(e) => {
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) {
          e.stopPropagation()
          return
        }
        e.preventDefault()
      }}
    >
      {children}
    </a>
  )
}
