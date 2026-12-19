import {
  AppstoreOutlined,
  BlockOutlined,
  PlusOutlined,
  PushpinFilled,
  PushpinOutlined,
  RightOutlined,
  SearchOutlined,
} from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { usePermissionSet } from '@zeokeel/renderer'
import { AppIcon, px, tokens, useMediaQuery } from '@zeokeel/ui'
import { Button, Input, Popover, Skeleton } from 'antd'
import { useId, useState } from 'react'
import { Link } from 'react-router'
import { filterApps } from './aiRail.ts'
import { useOrderedApps } from './railHooks.ts'
import './aishell.css'

/** 侧栏直接列出的常用应用个数（其余在 "应用（N）" 弹层与 /apps）。 */
export const RAIL_QUICK_APPS = 3

/**
 * 应用弹层（九宫格，第 21.3.3 节，ADR-424）：顶部搜索；每行 3 个应用（图标、名称、待办数），固定的在前、其余按最近使用；
 * 悬停 / 聚焦出现图钉（固定 / 取消固定）；底部 新建应用、模板库（有构建权限时）与 "全部应用"（我的应用页）。全部列出、内部滚动。
 */
export function AppsPanel({ onNavigate }: { onNavigate?: (() => void) | undefined }) {
  const { t } = useTranslation()
  const { apps, pending, pinned, toggle, todoOf } = useOrderedApps()
  const perms = usePermissionSet()
  const [q, setQ] = useState('')
  const shown = filterApps(apps, q)
  return (
    <div data-zk="ai-rail-apps-panel" className="zk-ai-apps-panel">
      {apps.length > 6 && (
        <Input
          allowClear
          autoFocus
          size="small"
          prefix={<SearchOutlined aria-hidden="true" />}
          placeholder={t('aiShell.apps.search')}
          aria-label={t('aiShell.apps.search')}
          data-action="ai-rail-apps-search"
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
      )}
      {pending ? (
        <Skeleton active paragraph={{ rows: 2 }} title={false} />
      ) : apps.length === 0 ? (
        <span className="zk-ai-rail-empty">{t('aiShell.apps.empty')}</span>
      ) : shown.length === 0 ? (
        <span className="zk-ai-rail-empty">{t('aiShell.apps.noMatch', { q: q.trim() })}</span>
      ) : (
        <ul className="zk-ai-apps-grid">
          {shown.map((a) => {
            const isPinned = pinned.includes(a.key)
            const count = todoOf(a.key)
            return (
              <li key={a.key} className="zk-ai-app-tile" data-pinned={isPinned ? 'true' : 'false'}>
                <Link
                  to={`/a/${encodeURIComponent(a.key)}`}
                  className="zk-ai-app-link"
                  data-zk="ai-rail-app"
                  data-app={a.key}
                  onClick={onNavigate}
                  title={a.name}
                >
                  <span className="zk-ai-app-icon">
                    <AppIcon
                      name={a.name}
                      icon={a.branding?.icon}
                      logo={a.branding?.logo}
                      color={a.branding?.primaryColor}
                      size={32}
                    />
                    {count > 0 && (
                      <span
                        data-zk="ai-rail-app-count"
                        className="zk-ai-tile-badge"
                        title={t('aiShell.apps.todo', { count })}
                      >
                        {count > 99 ? '99+' : count}
                      </span>
                    )}
                  </span>
                  <span className="zk-ai-app-name">{a.name}</span>
                </Link>
                <Button
                  type="text"
                  size="small"
                  icon={isPinned ? <PushpinFilled /> : <PushpinOutlined />}
                  aria-pressed={isPinned}
                  aria-label={t(isPinned ? 'aiShell.apps.unpin' : 'aiShell.apps.pin', { name: a.name })}
                  title={t(isPinned ? 'aiShell.apps.unpin' : 'aiShell.apps.pin', { name: a.name })}
                  data-action="ai-rail-app-pin"
                  className={isPinned ? 'zk-ai-pin zk-ai-pin-on' : 'zk-ai-pin'}
                  onClick={() => toggle(a.key)}
                />
              </li>
            )
          })}
        </ul>
      )}
      <div className="zk-ai-apps-foot">
        {perms?.abilities.includes('app.create') && (
          <Link to="/new" className="zk-ai-apps-extra" data-action="ai-apps-new" onClick={onNavigate}>
            <PlusOutlined aria-hidden="true" />
            {t('shell.newApp')}
          </Link>
        )}
        {perms?.abilities.includes('build') && (
          <Link to="/templates" className="zk-ai-apps-extra" data-action="ai-apps-templates" onClick={onNavigate}>
            <BlockOutlined aria-hidden="true" />
            {t('shell.templates')}
          </Link>
        )}
        <Link to="/apps" className="zk-ai-apps-classic" data-action="ai-launcher-classic" onClick={onNavigate}>
          <span>{t('aiShell.apps.classic')}</span>
          <RightOutlined aria-hidden="true" />
        </Link>
      </div>
    </div>
  )
}

/**
 * 左侧栏 "应用（N）"（第 21.3.3 节，ADR-424；取代 ADR-288 的常驻列表）：折叠成一行，点开为九宫格弹层。
 * 宽屏弹层在侧栏右侧，窄屏（侧栏为抽屉）在这一行下方。
 */
export function RailApps({ onNavigate }: { onNavigate?: (() => void) | undefined }) {
  const { t } = useTranslation()
  const { apps, todoOf } = useOrderedApps()
  // 常用应用直接列出（固定的在前、其余按最近使用，ADR-488）：以前全部收在弹层里，员工看不到自己有哪些应用
  const quick = apps.slice(0, RAIL_QUICK_APPS)
  const [open, setOpen] = useState(false)
  const id = useId()
  const wide = useMediaQuery(`(min-width: ${px(tokens.breakpoint.narrow)})`)
  const close = () => {
    setOpen(false)
    onNavigate?.()
  }
  return (
    <div data-zk="ai-rail-apps" className="zk-ai-rail-apps-row">
      <Popover
        trigger="click"
        open={open}
        onOpenChange={setOpen}
        placement={wide ? 'rightTop' : 'bottom'}
        arrow={false}
        destroyOnHidden
        content={
          <div id={id} role="dialog" aria-label={t('aiShell.apps.title')}>
            <AppsPanel onNavigate={close} />
          </div>
        }
      >
        <button
          type="button"
          className="zk-ai-rail-apps-open"
          data-action="ai-rail-apps-open"
          aria-haspopup="dialog"
          aria-expanded={open}
          aria-controls={open ? id : undefined}
        >
          <AppstoreOutlined aria-hidden="true" className="zk-ai-rail-apps-icon" />
          <span className="zk-ai-ellipsis">{t('aiShell.apps.row', { count: apps.length })}</span>
          <RightOutlined aria-hidden="true" className="zk-ai-rail-apps-chevron" />
        </button>
      </Popover>
      {quick.length > 0 && (
        <ul className="zk-ai-rail-quick" data-zk="ai-rail-quick">
          {quick.map((a) => {
            const count = todoOf(a.key)
            return (
              <li key={a.key}>
                <Link
                  to={`/a/${encodeURIComponent(a.key)}`}
                  className="zk-ai-rail-quick-link"
                  data-zk="ai-rail-quick-app"
                  data-app={a.key}
                  onClick={onNavigate}
                  title={a.name}
                >
                  <AppIcon
                    name={a.name}
                    icon={a.branding?.icon}
                    logo={a.branding?.logo}
                    color={a.branding?.primaryColor}
                    size={20}
                  />
                  <span className="zk-ai-ellipsis">{a.name}</span>
                  {count > 0 && (
                    <span className="zk-ai-rail-quick-count" title={t('aiShell.apps.todo', { count })}>
                      {count > 99 ? '99+' : count}
                    </span>
                  )}
                </Link>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
