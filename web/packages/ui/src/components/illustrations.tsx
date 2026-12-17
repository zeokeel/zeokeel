import type { CSSProperties, ReactElement } from 'react'
import { cssVar, tint } from '../theme/index.ts'

/** 内置的 7 种空状态插图（线条风格，第 12.10.4 节）。 */
export type IllustrationName = 'apps' | 'inbox' | 'list' | 'search' | 'error' | 'start' | 'channel'

export const ILLUSTRATIONS: readonly IllustrationName[] = [
  'apps',
  'inbox',
  'list',
  'search',
  'error',
  'start',
  'channel',
]

const line: CSSProperties = {
  fill: 'none',
  stroke: cssVar('color.textTertiary'),
  strokeWidth: 1.5,
  strokeLinecap: 'round',
  strokeLinejoin: 'round',
}
const faint: CSSProperties = { ...line, stroke: cssVar('color.border') }
const paper: CSSProperties = { ...line, fill: cssVar('color.bgContainer') }
const accent: CSSProperties = { ...line, stroke: cssVar('color.primary') }
const accentFill: CSSProperties = {
  fill: tint(cssVar('color.primary'), 12),
  stroke: 'none',
}
const errorStroke: CSSProperties = { ...line, stroke: cssVar('color.error') }

function Ground() {
  return <ellipse cx="80" cy="108" rx="56" ry="5" style={{ fill: cssVar('color.split'), stroke: 'none' }} />
}

const art: Record<IllustrationName, () => ReactElement> = {
  // 应用：三块应用磁贴，其中一块高亮并带加号
  apps: () => (
    <>
      <Ground />
      <rect x="30" y="26" width="44" height="34" rx="6" style={paper} />
      <rect x="86" y="26" width="44" height="34" rx="6" style={faint} />
      <rect x="30" y="66" width="44" height="34" rx="6" style={faint} />
      <rect x="86" y="66" width="44" height="34" rx="6" style={accentFill} />
      <rect x="86" y="66" width="44" height="34" rx="6" style={{ ...accent, strokeDasharray: '4 4' }} />
      <path d="M108 76v14M101 83h14" style={accent} />
      <rect x="38" y="34" width="10" height="10" rx="3" style={accentFill} />
      <path d="M38 52h26M94 36h18M94 44h26M38 76h20M38 84h28" style={faint} />
    </>
  ),
  // 待办：收件箱托盘与一张已完成的卡片
  inbox: () => (
    <>
      <Ground />
      <path d="M36 66l12-30h64l12 30v30a6 6 0 0 1-6 6H42a6 6 0 0 1-6-6z" style={paper} />
      <path d="M36 66h26l6 10h24l6-10h26" style={line} />
      <rect x="58" y="22" width="44" height="30" rx="5" style={paper} />
      <circle cx="70" cy="37" r="6" style={accentFill} />
      <path d="M67 37l2.5 2.5L74 35" style={accent} />
      <path d="M82 34h12M82 40h8" style={faint} />
    </>
  ),
  // 列表：表格骨架
  list: () => (
    <>
      <Ground />
      <rect x="28" y="20" width="104" height="80" rx="7" style={paper} />
      <path d="M28 36h104" style={line} />
      <rect x="36" y="25" width="22" height="6" rx="3" style={accentFill} />
      <path d="M38 50h30M80 50h20M112 50h10M38 66h24M80 66h28M112 66h10M38 82h34M80 82h16M112 82h10" style={faint} />
    </>
  ),
  // 搜索：文档与放大镜
  search: () => (
    <>
      <Ground />
      <rect x="34" y="18" width="62" height="80" rx="6" style={paper} />
      <path d="M44 34h40M44 44h30M44 54h36M44 64h22" style={faint} />
      <circle cx="98" cy="66" r="18" style={{ ...paper, ...accentFill }} />
      <circle cx="98" cy="66" r="18" style={accent} />
      <path d="M111 79l14 14" style={{ ...accent, strokeWidth: 3 }} />
    </>
  ),
  // 出错：断开的连接
  error: () => (
    <>
      <Ground />
      <path d="M26 62h22" style={line} />
      <rect x="48" y="50" width="22" height="24" rx="5" style={paper} />
      <path d="M70 56h6M70 68h6" style={line} />
      <rect x="90" y="50" width="22" height="24" rx="5" style={paper} />
      <path d="M84 56h6M84 68h6" style={line} />
      <path d="M112 62h22" style={line} />
      <path d="M76 38l4 6 4-6M80 82v8" style={errorStroke} />
      <circle cx="80" cy="28" r="10" style={{ fill: tint(cssVar('color.error'), 10), stroke: 'none' }} />
      <path d="M80 23v6M80 33v.5" style={errorStroke} />
    </>
  ),
  // 开始：带闪光的新建卡片与光标
  start: () => (
    <>
      <Ground />
      <rect x="34" y="28" width="92" height="64" rx="8" style={paper} />
      <path d="M34 42h92" style={line} />
      <circle cx="42" cy="35" r="2" style={faint} />
      <circle cx="49" cy="35" r="2" style={faint} />
      <rect x="44" y="52" width="48" height="10" rx="5" style={accentFill} />
      <path d="M50 57h28" style={accent} />
      <path d="M44 72h60M44 80h40" style={faint} />
      <path d="M124 18v10M119 23h10M138 36v6M135 39h6" style={accent} />
    </>
  ),
  // 通知渠道：信封与外发的信号
  channel: () => (
    <>
      <Ground />
      <rect x="30" y="38" width="80" height="56" rx="7" style={paper} />
      <path d="M32 42l38 28 38-28" style={line} />
      <path d="M32 92l28-22M108 92l-28-22" style={faint} />
      <circle cx="116" cy="34" r="12" style={accentFill} />
      <path d="M111 34h10M117 29l5 5-5 5" style={accent} />
      <path d="M132 22a20 20 0 0 1 0 24M138 16a28 28 0 0 1 0 36" style={faint} />
    </>
  ),
}

export interface IllustrationProps {
  name: IllustrationName
  /** 宽度（px），高度按 4:3。 */
  width?: number
}

/** 空状态插图（装饰性，对读屏隐藏）。 */
export function Illustration({ name, width = 160 }: IllustrationProps) {
  const Art = art[name]
  return (
    <svg
      viewBox="0 0 160 120"
      width={width}
      height={(width * 3) / 4}
      aria-hidden="true"
      focusable="false"
      data-zk="illustration"
    >
      <Art />
    </svg>
  )
}
