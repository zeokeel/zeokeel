// 本次对话使用的连接器（第 23.5.7.1 节，ADR-386；原 "本次对话使用的 MCP 连接"，ADR-341）：
// 列出可用的连接器（platform.connector.mine 的 sessionEnabled）与已启用的自定义连接，可只对当前对话关闭 / 打开。
// 第九轮（ADR-444，WorkBuddy 方式）：入口在输入框下侧的工具行、附件按钮旁边——显示本对话在用的连接器小图标
// （最多 3 个、不叠放，多出 "+N"）；有需要授权的连接器时警示色提示 "待授权"；全部关掉时连接器图标 + 小红点。
// 点开弹层按本对话开关、去授权、管理连接器；还没有对话（新对话首屏）时只看不改；什么都没有时不显示。

import { ApiOutlined, ExclamationCircleOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { isUuid } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, tokens } from '@zeokeel/ui'
import { Badge, Button, Popover, Switch, Typography } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import {
  CONNECTORS_PATH,
  type ConnectorMine,
  customConnectionPath,
  type SessionMcpItem,
  sessionMenu,
} from '../../shared/connectors.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { ConnectorIcon } from '../connectors/ConnectorViews.tsx'
import type { PersonalMcpList } from '../federation/myMcp.ts'

function Row({
  title,
  iconData,
  checked,
  busy,
  kind,
  onChange,
}: {
  title: string
  /** 连接器包内图标（data:image/…）；自定义连接为空，用首字图标。 */
  iconData: string
  checked: boolean
  busy: boolean
  kind: 'connector' | 'custom'
  onChange: (on: boolean) => void
}) {
  return (
    <div
      data-zk="mcp-session-item"
      data-kind={kind}
      style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}
    >
      <ConnectorIcon title={title} iconData={iconData} size={22} />
      <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
        {title}
      </span>
      <Switch
        size="small"
        data-action={kind === 'connector' ? 'connector-session-toggle' : 'mcp-session-toggle'}
        aria-label={title}
        checked={checked}
        disabled={busy}
        onChange={onChange}
      />
    </div>
  )
}

/** 没装好 / 没能启动的命令型连接：不给开关，显示失败状态与 "去查看"（跳到连接器页对应卡片，r7 遗留 3）。 */
function FailedRow({ s }: { s: SessionMcpItem }) {
  const { t } = useTranslation()
  return (
    <div
      data-zk="mcp-session-item"
      data-kind="custom"
      data-failed={s.failed}
      style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}
    >
      <ExclamationCircleOutlined aria-hidden="true" style={{ color: cssVar('color.error'), width: 28 }} />
      <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
        {s.title}
      </span>
      <span style={{ color: cssVar('color.error'), fontSize: tokens.font.size.xs, whiteSpace: 'nowrap' }}>
        {t(s.failed === 'install' ? 'connectors.session.installFailed' : 'connectors.session.startFailed')}
      </span>
      <Link
        to={customConnectionPath(s.id)}
        data-action="mcp-session-failed-view"
        style={{ fontSize: tokens.font.size.xs, whiteSpace: 'nowrap' }}
      >
        {t('connectors.session.view')}
      </Link>
    </div>
  )
}

type SessionMenu = ReturnType<typeof sessionMenu<SessionMcpItem>>

/** 菜单内容：已授权的连接器 + 自定义连接（失败的单独显示）+ 管理入口（ADR-502：待授权的不在这里列）。 */
export function SessionMenuContent({
  menu: m,
  busy,
  noConversation = false,
  onConnector,
  onCustom,
}: {
  menu: SessionMenu
  busy: boolean
  /** 还没有对话（新对话首屏）：只看不改。 */
  noConversation?: boolean
  onConnector: (name: string, on: boolean) => void
  onCustom: (id: string, on: boolean) => void
}) {
  const { t } = useTranslation()
  const locked = busy || noConversation
  return (
    <div data-zk="mcp-session-menu" style={{ display: 'grid', gap: tokens.space[2], width: 280, maxWidth: '100%' }}>
      {(m.connectors.length > 0 || m.custom.length > 0) && (
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {noConversation ? t('connectors.session.fresh') : t('connectors.session.hint')}
        </Typography.Text>
      )}
      {m.connectors.map((c) => (
        <Row
          key={c.name}
          kind="connector"
          title={c.title}
          iconData={c.iconData}
          checked={c.sessionEnabled !== false}
          busy={locked}
          onChange={(on) => onConnector(c.name, on)}
        />
      ))}
      {m.custom.length > 0 && (
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs, marginTop: tokens.space[1] }}>
          {t('connectors.session.custom')}
        </Typography.Text>
      )}
      {m.custom.map((s) =>
        s.failed ? (
          <FailedRow key={s.id} s={s} />
        ) : (
          <Row
            key={s.id}
            kind="custom"
            title={s.title}
            iconData=""
            checked={s.sessionEnabled !== false}
            busy={locked}
            onChange={(on) => onCustom(s.id, on)}
          />
        ),
      )}
      <Link to={CONNECTORS_PATH} style={{ fontSize: tokens.font.size.xs }}>
        {t('connectors.session.manage')}
      </Link>
    </div>
  )
}

/**
 * 输入框工具行里的连接器入口（ADR-444，WorkBuddy 方式）：在用的系统小图标（最多 3 个，4px 间距、不叠放），
 * 多出 "+N"；都关掉时为连接器图标 + 小红点。只显示已授权的连接器，不提示待授权（ADR-502）。
 * 无障碍名称列出全部在用的连接器。
 */
export function ConnectorChip({ menu: m, onClick }: { menu: SessionMenu; onClick?: () => void }) {
  const { t } = useTranslation()
  const shown = m.active.slice(0, 3)
  const more = m.active.length - shown.length
  const names = m.active.map((a) => a.title).join('、')
  const label = names ? t('connectors.session.chipLabel', { names }) : t('connectors.session.title')
  return (
    <Badge dot={m.off > 0 && m.active.length === 0} offset={[-2, 2]}>
      <Button
        type="text"
        size="small"
        data-action="mcp-session-open"
        data-state={m.active.length > 0 ? 'active' : 'off'}
        aria-label={label}
        title={label}
        onClick={onClick}
        style={{
          display: 'inline-flex',
          alignItems: 'center',
          gap: tokens.space[1] + 2,
          minHeight: tokens.control.heightSM,
          paddingInline: tokens.space[1],
          color: cssVar('color.textSecondary'),
        }}
      >
        {shown.length === 0 ? (
          <ApiOutlined aria-hidden="true" />
        ) : (
          <span
            data-zk="connector-chip-icons"
            style={{ display: 'inline-flex', alignItems: 'center', gap: tokens.space[1] + 2 }}
          >
            {shown.map((a) => (
              <span key={a.key} data-zk="connector-chip-icon" style={{ display: 'inline-flex' }}>
                <ConnectorIcon title={a.title} iconData={a.iconData} size={20} />
              </span>
            ))}
          </span>
        )}
        {more > 0 && (
          <span aria-hidden="true" style={{ fontSize: tokens.font.size.xs }}>
            {`+${more}`}
          </span>
        )}
      </Button>
    </Badge>
  )
}

/** 输入框工具行里的连接器入口（ADR-444，WorkBuddy 方式）：点开按本对话开关；授权在连接器页（ADR-502）。 */
export function ConversationConnectors({ conversationId }: { conversationId?: string | undefined }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [open, setOpen] = useState(false)
  // 非 UUID 的对话地址不查询连接器（服务端会 400）；首页（还没有对话）照常读本人连接器
  const askable = conversationId === undefined || isUuid(conversationId)
  const mcp = useQuery({
    queryKey: ['platform.federation.mine.list', conversationId ?? ''],
    enabled: askable,
    queryFn: () =>
      client.call<PersonalMcpList>('platform.federation.mine.list', conversationId ? { conversationId } : {}),
    retry: false,
  })
  const conns = useQuery({
    queryKey: ['platform.connector.mine', conversationId ?? ''],
    enabled: askable,
    queryFn: () => client.call<ConnectorMine>('platform.connector.mine', conversationId ? { conversationId } : {}),
    retry: false,
  })
  const m = sessionMenu(conns.data?.items ?? [], mcp.data)
  if (m.empty) return null
  const done = (on: boolean) => void message.success(on ? t('connectors.session.on') : t('connectors.session.off'))
  const content = (
    <SessionMenuContent
      menu={m}
      busy={busy}
      noConversation={!conversationId}
      onConnector={(name, on) =>
        void run(async () => {
          await client.call('platform.connector.session.set', { conversationId, name, enabled: on }, idem())
          done(on)
          await qc.invalidateQueries({ queryKey: ['platform.connector.mine'] })
        })
      }
      onCustom={(id, on) =>
        void run(async () => {
          await client.call('platform.federation.mine.session.set', { id, conversationId, enabled: on }, idem())
          done(on)
          await qc.invalidateQueries({ queryKey: ['platform.federation.mine.list'] })
        })
      }
    />
  )
  return (
    <Popover
      trigger="click"
      placement="topLeft"
      open={open}
      onOpenChange={setOpen}
      title={t('connectors.session.title')}
      content={content}
    >
      {/* 弹层要拿到真实 DOM 节点定位（React 19 没有 findDOMNode）：包一层原生元素 */}
      <span style={{ display: 'inline-flex' }}>
        <ConnectorChip menu={m} />
      </span>
    </Popover>
  )
}
