import { backdropModel, effectiveAppearance, glassVars, imageScope, themeTokens, useColorScheme } from '@zeokeel/ui'
import { useEffect } from 'react'
import { useSiteAppearance } from '../../shared/appearance.ts'
import { usePreferences } from '../../shared/preferences.ts'

import { useBackgroundImage } from './imageCache.ts'
import './appearance.css'

const VARS = Object.keys(glassVars({ shell: 0, sheet: 0, menu: 0, panel: 0, open: 0 }))

/**
 * 外壳背景层（第 12.10.7 节，ADR-436）：固定在页面最底层；纯色背景时不渲染。
 * 有背景时在 <html> 上标记 data-zk-bg="image"（外壳变为玻璃侧栏 + 内容层）并按背景写入各玻璃层的不透明度。
 */
export default function ShellBackdropImpl() {
  const t = themeTokens(useColorScheme())
  const prefs = usePreferences().data
  const site = useSiteAppearance()
  const a = effectiveAppearance(prefs?.appearance, site)
  const scope = imageScope(a)
  const image = useBackgroundImage(scope, a.customVersion)
  const model = backdropModel(a, t, image)
  const levels = model ? JSON.stringify(model.levels) : ''
  useEffect(() => {
    const el = document.documentElement
    if (!levels) {
      delete el.dataset.zkBg
      for (const k of VARS) el.style.removeProperty(k)
      return
    }
    el.dataset.zkBg = 'image'
    for (const [k, v] of Object.entries(glassVars(JSON.parse(levels)))) el.style.setProperty(k, v)
    return () => {
      delete el.dataset.zkBg
      for (const k of VARS) el.style.removeProperty(k)
    }
  }, [levels])
  if (!model) return null
  return (
    <div className="zk-backdrop" aria-hidden="true" data-zk="backdrop" data-bg={a.background}>
      <div
        className="zk-backdrop-img"
        style={{
          backgroundImage: model.url,
          ...(model.blur > 0 ? { filter: `blur(${model.blur}px)`, inset: -model.blur * 2 } : {}),
        }}
      />
      {model.dim > 0 && <div className="zk-backdrop-dim" style={{ opacity: model.dim / 100 }} />}
    </div>
  )
}
