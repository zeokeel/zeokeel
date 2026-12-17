import { MenuFoldOutlined, MenuUnfoldOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { Button } from 'antd'
import type { ReactNode } from 'react'
import { Logo } from './Logo.tsx'
import './chrome.css'

/**
 * 统一外壳的侧栏部件（第 12.11.1 节，ADR-351、424）：品牌区、"展开侧栏"、侧栏顶部主操作。
 * 头像、任务、通知在侧栏底部（ShellFrame 的 SidebarDock），没有顶栏。
 */

/** 侧栏顶部品牌区：Logo（点回首页）+ 收起侧栏。收起为图标栏时只显示标志。 */
export function SidebarBrand({
  product,
  collapsed = false,
  onToggle,
  toggleAction,
  extra,
}: {
  product: string
  collapsed?: boolean
  onToggle?: () => void
  toggleAction?: string
  /** Logo 右侧的附加标识（部署环境）。 */
  extra?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <div className="zk-chrome-brand" data-zk="sidebar-brand" data-collapsed={collapsed ? 'true' : 'false'}>
      <span className="zk-chrome-brand-main">
        <Logo name={product} compact={collapsed} />
        {!collapsed && extra}
      </span>
      {!collapsed && onToggle && (
        <Button
          type="text"
          className="zk-chrome-icon-btn"
          icon={<MenuFoldOutlined />}
          aria-label={t('chrome.sidebar.collapse')}
          title={t('chrome.sidebar.collapse')}
          data-action={toggleAction}
          onClick={onToggle}
        />
      )}
    </div>
  )
}

/** 内容区页面工具条左侧的 "展开侧栏"（侧栏收起或窄屏时出现）。 */
export function ExpandSidebarButton({
  onClick,
  action,
  label,
  badge,
  controls,
  expanded,
}: {
  onClick: () => void
  action?: string
  label?: string
  badge?: (button: ReactNode) => ReactNode
  /** 打开抽屉时：抽屉的 id 与是否展开（无障碍）。 */
  controls?: string
  expanded?: boolean
}) {
  const { t } = useTranslation()
  const button = (
    <Button
      type="text"
      className="zk-chrome-icon-btn"
      icon={<MenuUnfoldOutlined />}
      aria-label={label ?? t('chrome.sidebar.expand')}
      title={t('chrome.sidebar.expand')}
      data-action={action}
      onClick={onClick}
      {...(controls ? { 'aria-controls': controls, 'aria-expanded': expanded ?? false } : {})}
    />
  )
  return <>{badge ? badge(button) : button}</>
}

/** 侧栏顶部的主操作（"新对话" / "新建应用"）：固定在品牌区下方，不随页面出现或消失。 */
export function SidebarPrimary({ collapsed = false, children }: { collapsed?: boolean; children: ReactNode }) {
  return (
    <div className="zk-chrome-primary" data-collapsed={collapsed ? 'true' : 'false'}>
      {children}
    </div>
  )
}
