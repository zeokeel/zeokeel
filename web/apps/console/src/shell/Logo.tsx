import { brandLogos } from '@zeokeel/brand'
import { cssVar, px, tokens } from '@zeokeel/ui'
import { Link } from 'react-router'

/** 平台标识：几何标志 + 站点名称（第 12.11.1 节：顶栏左侧）。 */
export function Logo({ name, compact }: { name: string; compact?: boolean }) {
  return (
    <Link
      to="/"
      className="zk-brand"
      aria-label={name}
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: tokens.space[2] + 2,
        color: cssVar('color.text'),
        textDecoration: 'none',
        minWidth: 0,
        // 点击目标至少 32px 高（标志本身 28px）
        minHeight: tokens.control.heightSM,
      }}
    >
      {/* 品牌目录派生的透明标记（brand/logo-mark.svg，见 brand/README.md、ADR-448）；不再内联手绘图形。 */}
      <img
        src={brandLogos.mark}
        alt=""
        aria-hidden="true"
        width={28}
        height={28}
        draggable={false}
        style={{ flex: 'none', display: 'block' }}
      />
      {!compact && (
        <span
          style={{
            fontSize: tokens.font.size.md,
            lineHeight: px(tokens.font.lineHeight.md),
            fontWeight: tokens.font.weight.semibold,
            whiteSpace: 'nowrap',
            overflow: 'hidden',
            textOverflow: 'ellipsis',
          }}
        >
          {name}
        </span>
      )}
    </Link>
  )
}
