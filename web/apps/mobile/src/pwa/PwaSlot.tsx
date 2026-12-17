import { usePwa } from '@zeokeel/ui'
import { lazy, Suspense } from 'react'

const Layer = lazy(() => import('./PwaLayer.tsx'))

/** 入口挂载点：有新版本或要显示 "添加到主屏幕" 的步骤时才下载浮层（第 12.14 节）。 */
export function PwaSlot() {
  const s = usePwa()
  return s.update || s.guide ? (
    <Suspense fallback={null}>
      <Layer />
    </Suspense>
  ) : null
}
