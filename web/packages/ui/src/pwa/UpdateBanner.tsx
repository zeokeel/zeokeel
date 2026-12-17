import type { CSSProperties } from 'react'
import { cssVar } from '../theme/cssVars.ts'
import { hairline, px } from '../theme/helpers.ts'
import { tokens } from '../theme/tokens.ts'

export interface UpdateBannerProps {
  /** 文案由调用方给出（pwa.update.*；共享组件不直接引用功能文案，避免进入桌面端首屏的文案检查） */
  text: { title: string; hint: string; reload: string; later: string }
  /** 桌面端在右下角（bottom，缺省）；移动端在顶部（top，底部是标签栏），让出刘海区域。 */
  placement?: 'top' | 'bottom'
  onReload: () => void
  onLater: () => void
}

const sp = tokens.space

const button: CSSProperties = {
  height: tokens.control.heightSM,
  paddingInline: sp[3],
  borderRadius: tokens.radius.control,
  border: 'none',
  font: 'inherit',
  fontWeight: tokens.font.weight.medium,
  cursor: 'pointer',
  flex: 'none',
}

/**
 * 新版本提示（第 12.14 节，ADR-433）：平台发布新版本后，打开着的旧页面浮出一张小卡片 "有新版本 · 刷新"。
 * 不自动刷新（可能正在填写表单）；"稍后" 关闭本次提示。桌面端与移动端共用，只用设计 token，不依赖组件库。
 */
export function UpdateBanner({ text, placement = 'bottom', onReload, onLater }: UpdateBannerProps) {
  const pos: CSSProperties =
    placement === 'top'
      ? { top: `calc(env(safe-area-inset-top) + ${px(sp[2])})`, left: sp[3], right: sp[3] }
      : { bottom: sp[6], right: sp[6], maxWidth: 400 }
  return (
    <div
      role="status"
      data-zk="pwa-update"
      style={{
        position: 'fixed',
        zIndex: 1100,
        ...pos,
        display: 'flex',
        alignItems: 'center',
        gap: sp[3],
        padding: `${px(sp[3])} ${px(sp[3])} ${px(sp[3])} ${px(sp[4])}`,
        background: cssVar('color.bgElevated'),
        color: cssVar('color.text'),
        border: hairline(),
        borderRadius: tokens.radius.panel,
        boxShadow: tokens.shadow.md,
        fontSize: tokens.font.size.base,
        lineHeight: px(tokens.font.lineHeight.base),
      }}
    >
      <div style={{ flex: 1, minWidth: 0 }}>
        <div style={{ fontWeight: tokens.font.weight.semibold }}>{text.title}</div>
        <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>{text.hint}</div>
      </div>
      <button
        type="button"
        data-action="pwa-later"
        onClick={onLater}
        style={{ ...button, background: 'transparent', color: cssVar('color.textSecondary') }}
      >
        {text.later}
      </button>
      <button
        type="button"
        data-action="pwa-reload"
        onClick={onReload}
        style={{ ...button, background: cssVar('color.primary'), color: cssVar('color.textOnPrimary') }}
      >
        {text.reload}
      </button>
    </div>
  )
}
