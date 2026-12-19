import { GlassSurface } from '@zeokeel/ui'
import type { CSSProperties, ReactNode } from 'react'
import type { AuthState } from './AuthScene.tsx'
import { AUTH_SCENE } from './authScene.ts'

/** 玻璃面的模糊取场景参数（--zk-auth-blur 由 AuthScene 按明暗给出）。 */
const CARD_STYLE = { '--zk-glass-blur-self': 'var(--zk-auth-blur)' } as CSSProperties

/**
 * 液态玻璃卡片（ADR-478）：背后两块品牌色块 + GlassSurface 玻璃面（轻模糊、边缘透镜、沿边高光、指针光、凝结进场）
 * + 文字区很薄的 vibrancy 填充 + 提交进度条。指针光、透镜与按压由 @zeokeel/ui 的玻璃运行时处理。
 * state / shake 交给样式表做提交中、成功离场与失败抖动（shake 在 1 / 2 之间切换以重放动画，0 为不抖）。
 * 卡片与它的祖先都不做 opacity 动画（祖先 opacity < 1 会成为 backdrop root，玻璃暂时看不到背后的光斑）。
 */
export function GlassCard({
  labelledBy,
  state = 'idle',
  shake = 0,
  width,
  children,
}: {
  /** 卡片标题的 id（section 以它命名）。 */
  labelledBy: string
  state?: AuthState
  shake?: number
  /** 卡片最大宽度（px），缺省 420。 */
  width?: number
  children: ReactNode
}) {
  const wrapStyle = width ? ({ '--zk-auth-card-width': `${width}px` } as CSSProperties) : undefined
  return (
    <div className="zk-auth-card-wrap" style={wrapStyle}>
      <span className="zk-auth-blob zk-auth-blob-3" aria-hidden="true" />
      <span className="zk-auth-blob zk-auth-blob-4" aria-hidden="true" />
      <GlassSurface
        as="section"
        size="overlay"
        lens={AUTH_SCENE.light.lens}
        condense
        className="zk-auth-card"
        aria-labelledby={labelledBy}
        aria-busy={state === 'busy' || undefined}
        data-state={state}
        data-shake={shake || undefined}
        style={CARD_STYLE}
      >
        <span className="zk-auth-fill" aria-hidden="true" />
        <span className="zk-auth-progress" aria-hidden="true" />
        <div className="zk-auth-card-body">{children}</div>
      </GlassSurface>
    </div>
  )
}

/** 进场序号（.zk-auth-seq 依次出现）。 */
export function seq(i: number): CSSProperties {
  return { '--zk-auth-i': i } as CSSProperties
}
