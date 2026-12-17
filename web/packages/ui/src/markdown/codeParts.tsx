import type { CSSProperties, ReactNode } from 'react'
import { cssVar } from '../theme/cssVars.ts'
import { hairline, px } from '../theme/helpers.ts'
import { tokens } from '../theme/tokens.ts'

// 代码块 / 图块共用的头部与样式（ADR-334）；复制按钮统一用 components/CopyButton（这里重导出保持既有导入路径兼容）。
export { CopyButton } from '../components/CopyButton.tsx'

const f = tokens.font
const s = tokens.space

/** 代码块头部：语言名 + 右侧操作，与代码之间 1px 分隔线。 */
export function CodeHead({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div
      data-zk="md-code-head"
      style={{
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'space-between',
        gap: s[2],
        padding: `${px(s[1])} ${px(s[2])} ${px(s[1])} ${px(s[3])}`,
        fontSize: f.size.xs,
        lineHeight: px(f.lineHeight.xs),
        color: cssVar('color.textTertiary'),
        borderBottom: hairline(cssVar('color.split')),
      }}
    >
      <span data-zk="md-code-lang">{label}</span>
      <span style={{ display: 'inline-flex', alignItems: 'center', gap: s[1] }}>{children}</span>
    </div>
  )
}

export const codeBoxStyle: CSSProperties = {
  border: hairline(),
  borderRadius: tokens.radius.control,
  background: cssVar('color.fillHover'),
  overflow: 'hidden',
}

export const preStyle: CSSProperties = {
  margin: 0,
  padding: `${px(s[2])} ${px(s[3])}`,
  overflowX: 'auto',
  whiteSpace: 'pre',
  lineHeight: 1.6,
  color: cssVar('color.text'),
}
