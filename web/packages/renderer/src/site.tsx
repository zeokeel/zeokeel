// 应用站点前缀（第 12.12 节）：正式版 /a/<key>，测试版 /t/<key>。渲染器生成的应用内链接都以它为前缀。
import { createContext, type ReactNode, useContext, useEffect } from 'react'
import { faviconHref } from './branding.ts'
import type { SiteAppInfo } from './manifest.ts'

export type SiteEnvName = 'prod' | 'test'

/** 应用站点的地址前缀。 */
export function siteBase(app: string, env: SiteEnvName = 'prod'): string {
  return `/${env === 'test' ? 't' : 'a'}/${encodeURIComponent(app)}`
}

const SiteEnvContext = createContext<SiteEnvName>('prod')

/** SiteEnvProvider 声明子树所在的站点环境（SiteShell 提供；控制台中的预览默认正式版）。 */
export function SiteEnvProvider({ env, children }: { env: SiteEnvName; children: ReactNode }) {
  return <SiteEnvContext.Provider value={env}>{children}</SiteEnvContext.Provider>
}

export function useSiteEnv(): SiteEnvName {
  return useContext(SiteEnvContext)
}

/** 当前站点环境下应用 app 的地址前缀。 */
export function useSiteBase(app: string): string {
  return siteBase(app, useSiteEnv())
}

/** 浏览器标签名（branding.title）与 favicon 跟随应用站点；离开站点时恢复（第 12.12.1 节）。 */
export function useDocumentBranding(info: SiteAppInfo | undefined): void {
  const title = info?.branding.title
  const href = info ? faviconHref(info.branding, info.branding.title) : undefined
  useEffect(() => {
    if (!title || !href) return
    const prevTitle = document.title
    let link = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
    const created = !link
    if (!link) {
      link = document.createElement('link')
      link.rel = 'icon'
      document.head.appendChild(link)
    }
    const prevHref = link.getAttribute('href')
    document.title = title
    link.href = href
    return () => {
      document.title = prevTitle
      if (created) link.remove()
      else if (prevHref !== null) link.setAttribute('href', prevHref)
    }
  }, [title, href])
}
