import { cssVar, tint } from '../theme/index.ts'

/** 模板分类（第 14.8.1 节）。 */
export type TemplateCategory = 'sales' | 'admin' | 'finance' | 'procurement' | 'hr' | 'it' | 'project' | 'quality'

export const TEMPLATE_CATEGORIES: readonly TemplateCategory[] = [
  'sales',
  'admin',
  'finance',
  'procurement',
  'hr',
  'it',
  'project',
  'quality',
]

const HEX = /^#[0-9a-f]{6}$/i

/**
 * 分类插图：截图缺失时的 16:10 封面。一个线框化的应用窗口，主体按分类呈现该类应用最典型的界面
 * （销售看板、行政日历、财务金额表、采购清单、人事卡片、IT 工单、项目甘特、质量检查单）。
 */
export function TemplateCover({ category, color }: { category: string; color?: string | null }) {
  const c = color && HEX.test(color) ? color : cssVar('color.primary')
  const ink = { fill: tint(c, 22), stroke: 'none' }
  const inkStrong = { fill: tint(c, 55), stroke: 'none' }
  const paper = { fill: cssVar('color.bgContainer'), stroke: 'none' }
  const muted = { fill: cssVar('color.split'), stroke: 'none' }
  const body = (() => {
    switch (category) {
      case 'sales':
        return [0, 1, 2].map((col) => (
          <g key={col} transform={`translate(${62 + col * 52} 46)`}>
            <rect width="46" height="6" rx="3" style={col === 2 ? inkStrong : ink} />
            {[0, 1, 2].slice(0, 3 - (col === 2 ? 1 : 0)).map((r) => (
              <rect key={r} y={12 + r * 22} width="46" height="18" rx="3" style={paper} />
            ))}
          </g>
        ))
      case 'admin':
        return (
          <g transform="translate(62 46)">
            {Array.from({ length: 15 }, (_, i) => (
              <rect
                // biome-ignore lint/suspicious/noArrayIndexKey: 固定网格
                key={i}
                x={(i % 5) * 31}
                y={Math.floor(i / 5) * 24}
                width="27"
                height="20"
                rx="3"
                style={i === 6 || i === 12 ? ink : paper}
              />
            ))}
            <rect x="35" y="30" width="19" height="4" rx="2" style={inkStrong} />
          </g>
        )
      case 'finance':
        return (
          <g transform="translate(62 46)">
            <rect width="150" height="12" rx="3" style={ink} />
            {[0, 1, 2, 3].map((r) => (
              <g key={r} transform={`translate(0 ${18 + r * 14})`}>
                <rect width="150" height="10" rx="2" style={paper} />
                <rect x="6" y="3" width="40" height="4" rx="2" style={muted} />
                <rect x={110 - r * 6} y="3" width={34 + r * 6} height="4" rx="2" style={r === 0 ? inkStrong : ink} />
              </g>
            ))}
          </g>
        )
      case 'procurement':
        return (
          <g transform="translate(62 46)">
            {[0, 1, 2, 3].map((r) => (
              <g key={r} transform={`translate(0 ${r * 18})`}>
                <rect width="150" height="14" rx="3" style={paper} />
                <rect x="4" y="3" width="8" height="8" rx="2" style={r < 2 ? inkStrong : muted} />
                <rect x="18" y="5" width="60" height="4" rx="2" style={muted} />
                <rect x="120" y="4" width="24" height="6" rx="3" style={ink} />
              </g>
            ))}
          </g>
        )
      case 'hr':
        return [0, 1, 2].map((i) => (
          <g key={i} transform={`translate(${62 + i * 52} 46)`}>
            <rect width="46" height="66" rx="4" style={paper} />
            <circle cx="23" cy="20" r="10" style={i === 1 ? inkStrong : ink} />
            <rect x="9" y="38" width="28" height="4" rx="2" style={muted} />
            <rect x="13" y="48" width="20" height="4" rx="2" style={muted} />
          </g>
        ))
      case 'it':
        return (
          <g transform="translate(62 46)">
            {[0, 1, 2].map((r) => (
              <g key={r} transform={`translate(0 ${r * 24})`}>
                <rect width="150" height="20" rx="3" style={paper} />
                <circle cx="10" cy="10" r="4" style={r === 0 ? inkStrong : ink} />
                <rect x="20" y="5" width="70" height="4" rx="2" style={muted} />
                <rect x="20" y="12" width="40" height="3" rx="1.5" style={muted} />
                <rect x="118" y="6" width="26" height="8" rx="4" style={ink} />
              </g>
            ))}
          </g>
        )
      case 'project':
        return (
          <g transform="translate(62 46)">
            {[
              [0, 60],
              [30, 50],
              [56, 70],
              [90, 56],
            ].map(([x, w], r) => (
              <g key={x} transform={`translate(0 ${r * 17})`}>
                <rect width="150" height="12" rx="2" style={paper} />
                <rect x={x} y="2" width={w} height="8" rx="4" style={r === 2 ? inkStrong : ink} />
              </g>
            ))}
          </g>
        )
      default:
        return (
          <g transform="translate(62 46)">
            {[0, 1, 2, 3].map((r) => (
              <g key={r} transform={`translate(0 ${r * 17})`}>
                <rect width="150" height="13" rx="3" style={paper} />
                <rect x="4" y="2.5" width="8" height="8" rx="2" style={r < 3 ? inkStrong : muted} />
                <rect x="18" y="4.5" width={80 - r * 10} height="4" rx="2" style={muted} />
              </g>
            ))}
          </g>
        )
    }
  })()
  return (
    <svg viewBox="0 0 240 150" width="100%" height="100%" preserveAspectRatio="xMidYMid slice" aria-hidden="true">
      <rect width="240" height="150" style={{ fill: tint(c, 9) }} />
      <circle cx="214" cy="18" r="46" style={{ fill: tint(c, 8) }} />
      <g>
        <rect x="24" y="22" width="200" height="140" rx="8" style={{ fill: cssVar('color.bgLayout') }} />
        <rect x="24" y="22" width="200" height="16" rx="8" style={paper} />
        <rect x="24" y="30" width="200" height="8" style={paper} />
        <circle cx="34" cy="30" r="2.5" style={muted} />
        <circle cx="42" cy="30" r="2.5" style={muted} />
        <rect x="24" y="38" width="30" height="124" style={{ fill: cssVar('color.bgSider') }} />
        <rect x="30" y="46" width="18" height="4" rx="2" style={inkStrong} />
        <rect x="30" y="56" width="18" height="4" rx="2" style={muted} />
        <rect x="30" y="66" width="18" height="4" rx="2" style={muted} />
        {body}
      </g>
    </svg>
  )
}
