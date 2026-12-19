import type { ReactNode } from 'react'

export interface SectionTitleProps {
  children: ReactNode
  /** 标题级别，缺省 h3（页面标题为 h1、Section 为 h2）。 */
  level?: 3 | 4 | 5
  /** 与标签、按钮同行排列时不留下边距。 */
  inline?: boolean
}

/**
 * 卡片、对话框、详情内的分区小标题（第 12.10.4 节，ADR-480）：16/600、正文色，与 Section / 卡片标题同级；
 * 替代 Typography.Title level 4/5（各处字号 16–20 不一）。
 */
export function SectionTitle({ children, level = 3, inline }: SectionTitleProps) {
  const H = `h${level}` as 'h3' | 'h4' | 'h5'
  return (
    <H className="zk-subtitle" {...(inline ? { 'data-inline': 'true' } : {})}>
      {children}
    </H>
  )
}
