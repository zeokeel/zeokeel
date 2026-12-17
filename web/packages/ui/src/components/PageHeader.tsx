import { Breadcrumb } from 'antd'
import type { ReactNode } from 'react'
import { cssVar, px, tokens } from '../theme/index.ts'

export interface PageHeaderProps {
  title: ReactNode
  description?: ReactNode
  /** 右侧操作区：主操作放在最后（最右）。 */
  actions?: ReactNode
  /** 面包屑：只在三级以上页面传入。 */
  breadcrumb?: Array<{ key?: string; title: ReactNode }>
  /** 标题前的图标或应用图标块。 */
  icon?: ReactNode
  /** 标题后的标签（状态、环境徽标）。 */
  tags?: ReactNode
  /** 标题下方的附加区域（如 Tabs）。 */
  footer?: ReactNode
}

/** 页头：标题（20/28，600）+ 可选说明 + 右侧操作区（第 12.10.4 节）。 */
export function PageHeader({ title, description, actions, breadcrumb, icon, tags, footer }: PageHeaderProps) {
  const f = tokens.font
  return (
    <header data-zk="page-header" style={{ marginBottom: tokens.space[6] }}>
      {breadcrumb && breadcrumb.length > 0 && (
        <Breadcrumb
          style={{ marginBottom: tokens.space[2], fontSize: f.size.xs }}
          items={breadcrumb.map((b, i) => ({ key: b.key ?? String(i), title: b.title }))}
        />
      )}
      <div style={{ display: 'flex', alignItems: 'flex-start', gap: tokens.space[4], flexWrap: 'wrap' }}>
        <div
          style={{
            display: 'flex',
            alignItems: 'flex-start',
            gap: tokens.space[3],
            flexGrow: 1,
            flexShrink: 1,
            flexBasis: 320,
            minWidth: 0,
          }}
        >
          {icon && <div style={{ flex: 'none' }}>{icon}</div>}
          <div style={{ minWidth: 0 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
              <h1
                style={{
                  margin: 0,
                  fontSize: f.size.lg,
                  lineHeight: px(f.lineHeight.lg),
                  fontWeight: f.weight.semibold,
                  color: cssVar('color.text'),
                  overflowWrap: 'anywhere',
                }}
              >
                {title}
              </h1>
              {tags}
            </div>
            {description && (
              <div style={{ marginTop: tokens.space[1], color: cssVar('color.textSecondary'), maxWidth: 760 }}>
                {description}
              </div>
            )}
          </div>
        </div>
        {actions && (
          <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap', flex: 'none' }}>
            {actions}
          </div>
        )}
      </div>
      {footer && <div style={{ marginTop: tokens.space[4] }}>{footer}</div>}
    </header>
  )
}
