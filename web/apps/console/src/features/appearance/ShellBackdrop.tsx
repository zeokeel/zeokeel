import { effectiveAppearance } from '@zeokeel/ui'
import { lazy, Suspense } from 'react'
import { useSiteAppearance } from '../../shared/appearance.ts'
import { usePreferences } from '../../shared/preferences.ts'

const Impl = lazy(() => import('./ShellBackdropImpl.tsx'))

/**
 * 外壳背景层入口（第 12.10.7 节）：纯色背景（默认）时什么都不加载；选了背景才按需加载背景层、
 * 玻璃层级计算与有背景时的外壳样式（不进 AI 首页的首屏脚本，ADR-440 的预算）。
 */
export function ShellBackdrop() {
  const a = effectiveAppearance(usePreferences().data?.appearance, useSiteAppearance())
  if (a.background === 'plain') return null
  return (
    <Suspense fallback={null}>
      <Impl />
    </Suspense>
  )
}
