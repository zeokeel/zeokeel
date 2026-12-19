import { createElement, type HTMLAttributes, type Ref, useEffect } from 'react'
import type { GlassSize, LensParams } from '../theme/glass.ts'
import { installGlassRuntime } from '../theme/glassRuntime.ts'

export interface GlassSurfaceProps extends HTMLAttributes<HTMLElement> {
  /** 渲染的元素，缺省 div。 */
  as?: 'div' | 'section' | 'aside' | 'nav' | 'header' | 'footer' | 'form'
  /** 尺寸（越大材质越厚：模糊、透镜与阴影更强），缺省 nav。 */
  size?: GlassSize
  /** 覆盖按尺寸的边缘透镜参数（只在 immersive 档位生效）。 */
  lens?: LensParams
  /** 可按压：按下时轻微缩放并被光点亮，松手弹性回弹。 */
  pressable?: boolean
  /** 进场时 "凝结"：模糊、底色与高光从 0 调到 1，配合缩放（不做整体淡入）。 */
  condense?: boolean
  /** 内部聚焦时边缘光加亮并带主题色光晕。 */
  focusGlow?: boolean
  ref?: Ref<HTMLElement>
}

/**
 * 液态玻璃面（第 12.10.7 节，ADR-478）：用于浮在内容之上的导航与控件层（不要用于卡片、表格等内容层，
 * 也不要叠在另一层玻璃上）。外观由 glassCss 的 .zk-glass 规则提供（玻璃开启时）；边缘透镜、指针光与按压由
 * glassRuntime 处理，这里只在挂载时确保运行时已安装。玻璃底色可用内联 --zk-glass-fill 覆盖。
 * 注意：不要给它或它的祖先做 opacity 动画（祖先 opacity < 1 会成为 backdrop root，玻璃暂时看不到背后的内容）。
 */
export function GlassSurface({
  as = 'div',
  size = 'nav',
  lens,
  pressable,
  condense,
  focusGlow,
  className,
  children,
  ref,
  ...rest
}: GlassSurfaceProps) {
  useEffect(() => {
    installGlassRuntime()
  }, [])
  const cls = ['zk-glass', condense && 'zk-glass-condense', className].filter(Boolean).join(' ')
  return createElement(
    as,
    {
      className: cls,
      ...rest,
      ref,
      'data-glass-size': size,
      ...(lens ? { 'data-glass-lens': `${lens.scale},${lens.bezel}` } : {}),
      ...(pressable ? { 'data-pressable': '' } : {}),
      ...(focusGlow ? { 'data-focus-glow': '' } : {}),
    },
    children,
  )
}
