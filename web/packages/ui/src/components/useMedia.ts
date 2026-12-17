import { useSyncExternalStore } from 'react'

// 减少动效偏好由 @zeokeel/api-client 统一提供（零依赖，charts / renderer 也可直接引用）；这里从 ui 再导出方便组件使用。
export { prefersReducedMotion } from '@zeokeel/api-client'

/** 媒体查询是否匹配（服务端渲染与不支持 matchMedia 时返回 fallback）。 */
export function useMediaQuery(query: string, fallback = true): boolean {
  return useSyncExternalStore(
    (cb) => {
      if (typeof matchMedia !== 'function') return () => {}
      const m = matchMedia(query)
      m.addEventListener('change', cb)
      return () => m.removeEventListener('change', cb)
    },
    () => (typeof matchMedia === 'function' ? matchMedia(query).matches : fallback),
    () => fallback,
  )
}
