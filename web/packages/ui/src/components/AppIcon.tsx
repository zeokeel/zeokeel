import { cssVar, hairline, onPrimaryText, px, tokens } from '../theme/index.ts'
import { appColor } from './appColor.ts'
import { APP_ICONS } from './appIcons.tsx'

export interface AppIconProps {
  /** 应用名（无图标时取首字；也用作 Logo 的替代文字）。 */
  name: string
  icon?: string | null
  /** data: URI（branding.logo）；只以 <img> 显示。 */
  logo?: string | null
  /** 图标块底色（branding.primaryColor / 模板 color）；缺省按名称稳定取色（ADR-289）。 */
  color?: string | null
  size?: number
}

const HEX = /^#[0-9a-f]{6}$/i

/** 应用图标块：Logo，或 icon / 首字 + 主色底（第 12.10.4 节 AppTile）。 */
export function AppIcon({ name, icon, logo, color, size = 40 }: AppIconProps) {
  const radius = size >= 40 ? tokens.radius.card + 2 : tokens.radius.control
  if (logo?.startsWith('data:image/')) {
    // 上传的 Logo（常为透明底的线稿）放在带底色与描边的图标块里，和首字图标一样是一个方块
    const pad = Math.round(size * 0.14)
    return (
      <span
        data-zk="app-icon"
        style={{
          width: size,
          height: size,
          flex: 'none',
          display: 'inline-flex',
          alignItems: 'center',
          justifyContent: 'center',
          boxSizing: 'border-box',
          padding: pad,
          borderRadius: radius,
          background: cssVar('color.primaryBgSubtle'),
          border: hairline(cssVar('color.split')),
        }}
      >
        <img
          src={logo}
          alt={name}
          width={size - pad * 2}
          height={size - pad * 2}
          style={{ objectFit: 'contain', display: 'block' }}
        />
      </span>
    )
  }
  const bg = color && HEX.test(color) ? color : appColor(name)
  const fg = onPrimaryText(tokens, bg)
  const Glyph = icon ? APP_ICONS[icon] : undefined
  const initial = [...name.trim()][0]?.toUpperCase() ?? '?'
  return (
    <span
      aria-hidden="true"
      data-zk="app-icon"
      style={{
        width: size,
        height: size,
        flex: 'none',
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        borderRadius: radius,
        background: bg,
        color: fg,
        fontSize: Math.round(size * 0.46),
        lineHeight: px(size),
        fontWeight: tokens.font.weight.semibold,
        backgroundImage: 'linear-gradient(180deg, rgba(255,255,255,0.14), rgba(255,255,255,0))',
      }}
    >
      {Glyph ? <Glyph /> : initial}
    </span>
  )
}
