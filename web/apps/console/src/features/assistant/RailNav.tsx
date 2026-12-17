import { InboxOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { usePermissionSet } from '@zeokeel/renderer'
import { useState } from 'react'
import { Link, useLocation } from 'react-router'
import { requiresState } from '../nav.ts'
import { PendingDrawer } from '../pending/PendingDrawer.tsx'
import { useCapabilities } from '../useNav.ts'
import { AI_RAIL_NAV, type AiRailNavItem, PENDING_SHORT, railSection, railSelected } from './aiRailNav.ts'
import { usePendingSummary } from './aiworkHooks.ts'
import './aishell.css'

/** "待办"：第一行第一个，带数量；点开右侧 "待我处理" 抽屉（ADR-246、287）。 */
function PendingTile() {
  const { t } = useTranslation()
  const total = usePendingSummary()?.total ?? 0
  const [open, setOpen] = useState(false)
  // 无障碍名称包含图标下的短标签 "待办"（WCAG 2.5.3）
  const name = total > 0 ? t('aiShell.tools.pendingNameCount', { count: total }) : t('aiShell.tools.pendingName')
  return (
    <li>
      <button
        type="button"
        className="zk-ai-tile"
        data-zk="ai-pending-pill"
        data-action="ai-pending"
        aria-haspopup="dialog"
        aria-label={name}
        title={name}
        onClick={() => setOpen(true)}
      >
        <span className="zk-ai-tile-icon" aria-hidden="true">
          <InboxOutlined aria-hidden="true" />
          {total > 0 && (
            <span data-zk="ai-pending-count" className="zk-ai-tile-badge">
              {total > 99 ? '99+' : total}
            </span>
          )}
        </span>
        <span className="zk-ai-tile-label">{t(PENDING_SHORT)}</span>
      </button>
      <PendingDrawer open={open} onClose={() => setOpen(false)} />
    </li>
  )
}

function NavTile({
  item,
  selected,
  onNavigate,
}: {
  item: AiRailNavItem
  selected: boolean
  onNavigate?: (() => void) | undefined
}) {
  const { t } = useTranslation()
  const Icon = item.icon
  const name = t(item.label)
  return (
    <li>
      <Link
        to={item.to}
        className="zk-ai-tile"
        data-nav={item.key}
        data-action={item.action}
        aria-label={name}
        title={name}
        aria-current={selected ? 'page' : undefined}
        onClick={onNavigate}
      >
        <span className="zk-ai-tile-icon" aria-hidden="true">
          <Icon aria-hidden="true" />
        </span>
        <span className="zk-ai-tile-label">{t(item.short)}</span>
      </Link>
    </li>
  )
}

/**
 * AI 工作台侧栏的功能入口（第 21.3.3 节，ADR-351；r8rail 压成两行小图标，ADR-424）：
 * 第一行 待办（带数量）、任务、定时、文件；第二行 技能、连接器、知识库、记忆。每行 4 个，图标下短标签，
 * 完整名称作无障碍名称与悬停提示；当前页的图标高亮（aria-current）。入口由 aiRailNav.ts 的数组扩展，本组件不需要改。
 */
export function RailNav({ onNavigate }: { onNavigate?: (() => void) | undefined }) {
  const { pathname } = useLocation()
  const perms = usePermissionSet()
  const caps = useCapabilities()
  const visible = (i: AiRailNavItem) =>
    requiresState(i.requires, { ...(perms ? { perms } : {}), ...(caps ? { caps } : {}) }) === 'ok'
  const work = railSection(AI_RAIL_NAV, 'work', visible)
  const personal = railSection(AI_RAIL_NAV, 'personal', visible)
  const selected = railSelected([...work, ...personal], pathname)
  return (
    <div data-zk="ai-rail-nav" className="zk-ai-rail-nav">
      <ul data-zk="ai-rail-tools" className="zk-ai-tiles">
        <PendingTile />
        {work.map((i) => (
          <NavTile key={i.key} item={i} selected={selected === i.key} onNavigate={onNavigate} />
        ))}
      </ul>
      {personal.length > 0 && (
        <ul data-zk="ai-rail-personal" className="zk-ai-tiles">
          {personal.map((i) => (
            <NavTile key={i.key} item={i} selected={selected === i.key} onNavigate={onNavigate} />
          ))}
        </ul>
      )}
    </div>
  )
}
