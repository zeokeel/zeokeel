import { ExportOutlined } from '@ant-design/icons'
import { type AppItemV2, dueState, type TodoItem, todoTarget } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useUserNames } from '@zeokeel/renderer'
import { AppIcon, cssVar, EnvBadge, StatusTag, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Button, Tag } from 'antd'
import type { CSSProperties, ReactNode } from 'react'
import { Link } from 'react-router'
import { notificationPath } from '../../shared/links.ts'

/** 待办的打开方式（ADR-092）：审批与抄送进入应用站点审批页；外部待办在新窗口打开 http(s) 地址。 */
export type TodoHref = { kind: 'internal'; path: string } | { kind: 'external'; url: string } | null

export function todoHref(item: Pick<TodoItem, 'source' | 'link' | 'url' | 'env'>): TodoHref {
  const t = todoTarget(item)
  if (!t) return null
  if (t.kind === 'external') return t
  const path = notificationPath(t.link, t.env)
  return path ? { kind: 'internal', path } : null
}

/** 相对时间（"5分钟前"、"3小时后"）；一周以外显示绝对时间（统一规则见 @zeokeel/ui 的 formatRelative）。 */
export function useRelativeTime(now?: number) {
  const f = useDateTimeFormat()
  return (iso?: string | null) => {
    if (!iso || Number.isNaN(Date.parse(iso))) return ''
    return f.relative(iso, now)
  }
}

type TodoApp = Pick<AppItemV2, 'key' | 'name'> & { branding?: AppItemV2['branding'] }

export interface TodoListProps {
  items: readonly TodoItem[]
  /** 用于显示应用图标（branding）。 */
  apps: readonly TodoApp[]
  onDismiss: (id: string) => void
  /** 正在标记完成的待办。 */
  dismissing?: string | null
  /** 测试用：当前时间。 */
  now?: number
  /** 用户 ID → 显示名：委托的待办显示 "代 <原审批人> 处理"；省略时只显示 "委托"。 */
  userName?: (id: string) => string
}

const linkStyle: CSSProperties = {
  display: 'flex',
  alignItems: 'center',
  gap: tokens.space[3],
  flex: 1,
  minWidth: 0,
  color: 'inherit',
  textDecoration: 'none',
}
const small: CSSProperties = { fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }

function GenericIcon() {
  return (
    <span
      aria-hidden="true"
      style={{
        width: 28,
        height: 28,
        flex: 'none',
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        borderRadius: tokens.radius.control,
        background: cssVar('color.fillHover'),
        color: cssVar('color.textSecondary'),
      }}
    >
      <ExportOutlined />
    </span>
  )
}

/** 待办列表（工作台 "我的待办" 与待办中心共用）。 */
export function TodoList({ items, apps, onDismiss, dismissing, now, userName }: TodoListProps) {
  const { t } = useTranslation()
  const rel = useRelativeTime(now)
  const byKey = new Map(apps.map((a) => [a.key, a]))
  return (
    <div data-zk="todo-list">
      {items.map((it) => {
        const href = todoHref(it)
        const app = it.app ? byKey.get(it.app) : undefined
        const appName = it.appName || app?.name || it.app || ''
        const external = it.source === 'external'
        const sub = external
          ? [t('todo.externalSystem', { system: it.system ?? '' }), it.summary].filter(Boolean).join(' · ')
          : [appName, it.summary].filter(Boolean).join(' · ')
        const due = it.status === 'open' ? dueState(it.dueAt, now) : 'none'
        const right =
          due === 'overdue' ? (
            <span style={{ ...small, color: cssVar('color.error') }}>{t('todo.overdue')}</span>
          ) : due === 'soon' ? (
            <span style={{ ...small, color: cssVar('color.warning') }}>
              {t('todo.dueSoon', { time: rel(it.dueAt) })}
            </span>
          ) : it.status !== 'open' ? (
            <span style={small}>{t(`todo.status.${it.status}`)}</span>
          ) : (
            <span style={small}>{rel(it.createdAt)}</span>
          )
        const body: ReactNode = (
          <>
            {external ? (
              <GenericIcon />
            ) : (
              <AppIcon
                name={appName || '?'}
                icon={app?.branding?.icon}
                logo={app?.branding?.logo}
                color={app?.branding?.primaryColor}
                size={28}
              />
            )}
            <span style={{ minWidth: 0, flex: 1 }}>
              <span
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: tokens.space[1],
                  fontWeight: tokens.font.weight.medium,
                }}
              >
                <span className="zk-ellipsis">{it.title || t('todo.fallback')}</span>
                {external && href && <ExportOutlined aria-label={t('todo.openExternal')} style={small} />}
                {it.source === 'cc' && (
                  <Tag style={{ marginInlineEnd: 0 }} data-zk="todo-cc">
                    {t('todo.tag.cc')}
                  </Tag>
                )}
                {it.env === 'test' && <EnvBadge size="small" />}
                {it.delegatedFrom && (
                  <StatusTag tone="accent" data-zk="todo-delegated">
                    {userName?.(it.delegatedFrom)
                      ? t('todo.delegatedFrom', { name: userName(it.delegatedFrom) })
                      : t('todo.tag.delegated')}
                  </StatusTag>
                )}
              </span>
              {sub && (
                <span className="zk-ellipsis" style={{ ...small, display: 'block' }}>
                  {sub}
                </span>
              )}
            </span>
            <span className="zk-tabular" style={{ flex: 'none' }}>
              {right}
            </span>
          </>
        )
        return (
          <div key={it.id} className="zk-row-link" data-todo-source={it.source}>
            {href?.kind === 'internal' ? (
              <Link to={href.path} style={linkStyle}>
                {body}
              </Link>
            ) : href?.kind === 'external' ? (
              <a href={href.url} target="_blank" rel="noopener noreferrer" style={linkStyle}>
                {body}
              </a>
            ) : (
              <span style={linkStyle}>{body}</span>
            )}
            {external && it.status === 'open' && (
              <Button
                size="small"
                data-action="dismiss"
                loading={dismissing === it.id}
                onClick={() => onDismiss(it.id)}
              >
                {t('todo.dismiss')}
              </Button>
            )}
          </div>
        )
      })}
    </div>
  )
}

function WithDelegators(p: TodoListProps) {
  const name = useUserNames(p.items.map((it) => it.delegatedFrom))
  return <TodoList {...p} userName={name} />
}

/** 待办列表：有委托的待办时读取原审批人姓名（platform.org.tree / user.lookup），没有时不额外请求。 */
export function TodoListNamed(p: Omit<TodoListProps, 'userName'>) {
  return p.items.some((it) => it.delegatedFrom) ? <WithDelegators {...p} /> : <TodoList {...p} />
}
