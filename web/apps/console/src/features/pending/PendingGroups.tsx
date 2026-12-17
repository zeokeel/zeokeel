import {
  ChromeOutlined,
  CodeOutlined,
  MessageOutlined,
  PauseCircleOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons'
import {
  type MePendingOutput,
  type PendingAssistantItem,
  type PendingConfirmationItem,
  pendingAssistantPath,
  pendingConfirmationPath,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, hairline, px, StatusTag, tokens } from '@zeokeel/ui'
import { Button } from 'antd'
import type { CSSProperties, ReactNode } from 'react'
import { useNavigate } from 'react-router'
import { useRelativeTime } from '../workbench/TodoList.tsx'

// 待我处理的分组（ADR-246）：助理在等你（回到对话卡片处理）、待你确认（到确认页看清参数再决定）、浏览器请求。
// 每条一个主按钮直达处理处；列表里不做一键批准（确认需要看到冻结参数，第 10.6.3 节）。

const small: CSSProperties = { fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }
const row: CSSProperties = {
  display: 'flex',
  alignItems: 'center',
  gap: tokens.space[3],
  padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
  borderBlockEnd: hairline(cssVar('color.split')),
}
const iconBox: CSSProperties = {
  flex: 'none',
  width: 28,
  height: 28,
  borderRadius: tokens.radius.control,
  display: 'grid',
  placeItems: 'center',
  background: cssVar('color.fillHover'),
  color: cssVar('color.textSecondary'),
}

const KIND_ICON: Record<PendingAssistantItem['kind'], ReactNode> = {
  question: <MessageOutlined />,
  command: <CodeOutlined />,
  confirm: <SafetyCertificateOutlined />,
  blocked: <PauseCircleOutlined />,
}

function GroupTitle({ title, count }: { title: string; count: number }) {
  return (
    <h3
      style={{
        margin: 0,
        padding: `${tokens.space[3]}px ${tokens.space[4]}px ${tokens.space[1]}px`,
        fontSize: tokens.font.size.base,
        fontWeight: tokens.font.weight.semibold,
        color: cssVar('color.textSecondary'),
      }}
    >
      {title}
      <span className="zk-tabular" style={{ marginInlineStart: tokens.space[2], color: cssVar('color.textTertiary') }}>
        {count}
      </span>
    </h3>
  )
}

function Row({
  icon,
  title,
  sub,
  to,
  action,
  onNavigate,
  zk,
  primary = false,
}: {
  icon: ReactNode
  title: ReactNode
  sub: ReactNode
  to: string
  action: string
  onNavigate?: () => void
  zk: string
  /** 主色实心按钮：同一屏只给主项用（一屏一个主按钮）。 */
  primary?: boolean
}) {
  const navigate = useNavigate()
  return (
    <div style={row} data-zk={zk}>
      <span aria-hidden="true" style={iconBox}>
        {icon}
      </span>
      <span style={{ minWidth: 0, flex: 1 }}>
        <span className="zk-ellipsis" style={{ display: 'block', fontWeight: tokens.font.weight.medium }}>
          {title}
        </span>
        <span className="zk-ellipsis" style={{ ...small, display: 'block' }}>
          {sub}
        </span>
      </span>
      <Button
        type={primary ? 'primary' : 'default'}
        size="small"
        data-action="pending-go"
        href={to}
        onClick={(e) => {
          e.preventDefault()
          onNavigate?.()
          void navigate(to)
        }}
      >
        {action}
      </Button>
    </div>
  )
}

export function AssistantPendingList({
  items,
  onNavigate,
}: {
  items: readonly PendingAssistantItem[]
  onNavigate?: () => void
}) {
  const { t } = useTranslation()
  const rel = useRelativeTime()
  return (
    <div data-zk="pending-assistant">
      {items.map((it, i) => (
        <Row
          key={it.taskId}
          zk="pending-assistant-item"
          primary={i === 0}
          icon={KIND_ICON[it.kind]}
          title={it.title}
          sub={[
            t(`myPending.kind.${it.kind}`),
            it.conversationTitle,
            it.expiresAt ? t('myPending.expires', { time: rel(it.expiresAt) }) : rel(it.since),
          ]
            .filter(Boolean)
            .join(' · ')}
          to={pendingAssistantPath(it)}
          action={t('myPending.handle')}
          onNavigate={onNavigate}
        />
      ))}
    </div>
  )
}

export function ConfirmationPendingList({
  items,
  onNavigate,
}: {
  items: readonly PendingConfirmationItem[]
  onNavigate?: () => void
}) {
  const { t } = useTranslation()
  const rel = useRelativeTime()
  return (
    <div data-zk="pending-confirmations">
      {items.map((c) => (
        <Row
          key={c.id}
          zk="pending-confirmation-item"
          primary
          icon={<SafetyCertificateOutlined />}
          title={
            <>
              {c.title}
              {(c.risk === 'high' || c.risk === 'critical') && (
                <StatusTag tone="error" style={{ marginInlineStart: tokens.space[2] }}>
                  {t(`myPending.risk.${c.risk}`)}
                </StatusTag>
              )}
            </>
          }
          sub={[t('myPending.from', { name: c.clientName }), t('myPending.expires', { time: rel(c.expiresAt) })].join(
            ' · ',
          )}
          to={pendingConfirmationPath(c)}
          action={t('myPending.review')}
          onNavigate={onNavigate}
        />
      ))}
    </div>
  )
}

/** 助理在等你 + 待你确认 + 浏览器请求（有内容的组才出现）；都没有时返回 null。 */
export function PendingGroups({ data, onNavigate }: { data: MePendingOutput | undefined; onNavigate?: () => void }) {
  const { t } = useTranslation()
  if (!data) return null
  const { assistant, confirmations, browser } = data
  if (assistant.count + confirmations.count + browser.count === 0) return null
  return (
    <div data-zk="pending-groups">
      {assistant.count > 0 && (
        <section aria-label={t('myPending.assistant')}>
          <GroupTitle title={t('myPending.assistant')} count={assistant.count} />
          <AssistantPendingList items={assistant.items} onNavigate={onNavigate} />
        </section>
      )}
      {confirmations.count > 0 && (
        <section aria-label={t('myPending.confirmations')}>
          <GroupTitle title={t('myPending.confirmations')} count={confirmations.count} />
          <ConfirmationPendingList items={confirmations.items} onNavigate={onNavigate} />
        </section>
      )}
      {browser.count > 0 && (
        <Row
          zk="pending-browser"
          primary
          icon={<ChromeOutlined />}
          title={t('myPending.browser', { count: browser.count })}
          sub=""
          to="/me/browser"
          action={t('myPending.browserGo')}
          onNavigate={onNavigate}
        />
      )}
    </div>
  )
}
