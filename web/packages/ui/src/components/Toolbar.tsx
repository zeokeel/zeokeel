import type { ReactNode } from 'react'
import { tokens } from '../theme/index.ts'

export interface ToolbarProps {
  /** 左侧：搜索框、筛选下拉、视图切换。 */
  children?: ReactNode
  /** 右侧：针对整张列表的操作（导出、批量操作）；主操作放在最后（最右）。 */
  actions?: ReactNode
}

/**
 * 列表上方的筛选与操作栏（第 12.10.4 节）：筛选在左、操作在右，窄屏各自换行；
 * 与下方表格的间距为卡片间距。管理列表不再各自用 Space + marginBottom 拼。
 */
export function Toolbar({ children, actions }: ToolbarProps) {
  const gap = tokens.space[2]
  return (
    <div
      data-zk="toolbar"
      style={{
        display: 'flex',
        alignItems: 'center',
        flexWrap: 'wrap',
        gap,
        marginBottom: tokens.layout.cardGap,
      }}
    >
      {children !== undefined && children !== null && children !== false && (
        <div
          data-zk="toolbar-filters"
          style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap, minWidth: 0 }}
        >
          {children}
        </div>
      )}
      {actions && (
        <div
          data-zk="toolbar-actions"
          style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap, marginInlineStart: 'auto' }}
        >
          {actions}
        </div>
      )}
    </div>
  )
}
