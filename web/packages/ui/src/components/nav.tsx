import { type AnchorHTMLAttributes, createContext, type MouseEvent, type ReactNode, useContext } from 'react'

type Navigate = (to: string) => void

const NavigateContext = createContext<Navigate | null>(null)
const BasenameContext = createContext('')

/**
 * 让 @zeokeel/ui 的组件以单页导航打开站内链接（控制台 / 站点在根部用 react-router 的 navigate 提供）。
 * basename：路由挂在子路径下时（移动端 /m）给 `ZkLink` 的 href 加前缀，"新标签页打开" 也留在该子路径；导航目标不变（ADR-290）。
 */
export function ZkNavigationProvider({
  navigate,
  basename = '',
  children,
}: {
  navigate: Navigate
  basename?: string
  children: ReactNode
}) {
  return (
    <NavigateContext.Provider value={navigate}>
      <BasenameContext.Provider value={basename}>{children}</BasenameContext.Provider>
    </NavigateContext.Provider>
  )
}

export function useZkNavigate(): Navigate | null {
  return useContext(NavigateContext)
}

/** 普通左键单击（无修饰键、非新窗口）时改为单页导航；其余情况交给浏览器。 */
export function spaClick(
  navigate: Navigate | null,
  to: string,
  target?: string,
  before?: (e: MouseEvent<HTMLElement>) => void,
) {
  return (e: MouseEvent<HTMLElement>) => {
    before?.(e)
    if (!navigate || e.defaultPrevented || e.button !== 0 || target === '_blank') return
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    e.preventDefault()
    navigate(to)
  }
}

/** 站内地址在当前子路径（basename）下的 href。 */
export function useZkHref(to: string): string {
  const basename = useContext(BasenameContext)
  return basename && to.startsWith('/') && !to.startsWith('//') ? `${basename}${to}` : to
}

export interface ZkLinkProps extends Omit<AnchorHTMLAttributes<HTMLAnchorElement>, 'href'> {
  to: string
}

/** 站内链接：渲染真实 <a href>（可在新标签页打开），单击时单页导航。 */
export function ZkLink({ to, onClick, target, ...rest }: ZkLinkProps) {
  const navigate = useZkNavigate()
  const href = useZkHref(to)
  const spa = spaClick(navigate, to, target)
  return (
    <a
      href={href}
      target={target}
      {...rest}
      onClick={(e) => {
        onClick?.(e)
        spa(e)
      }}
    />
  )
}
