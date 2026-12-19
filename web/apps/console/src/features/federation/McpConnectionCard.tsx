import { ApiOutlined, CodeOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, RowActions, StatusTag, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Alert, App, Button, Card, Grid, Modal, Space, Switch, Typography } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { idem } from '../../shared/useAction.ts'
import { McpAuthPanel } from './McpAuthPanel.tsx'
import { McpToolList } from './McpToolList.tsx'
import type { AuthFlow } from './mcpAuth.ts'
import { type PersonalMcpServer, serverStatus } from './myMcp.ts'
import { stdioFailKeys, stdioRunText } from './myMcpStdio.ts'
import { StdioLogsModal } from './StdioMcpParts.tsx'
import { useMcpAuthWindow } from './useMcpAuthWindow.ts'

type TFunc = ReturnType<typeof useTranslation>['t']

const STATUS_TONE = {
  adminOff: 'neutral',
  off: 'neutral',
  installing: 'processing',
  reauth: 'warning',
  error: 'error',
  empty: 'warning',
  ok: 'success',
} as const

function statusText(t: TFunc, s: PersonalMcpServer, allowed: boolean): string {
  const st = serverStatus(s, allowed)
  if (st === 'ok') return t('myMcp.status.ok', { count: s.toolCount })
  if (st === 'error' && s.stdio?.installState === 'failed') return t(stdioFailKeys(s.stdio).label)
  return t(`myMcp.status.${st}`)
}

/**
 * 重新授权（ADR-380）：在点击事件里先打开空白窗口，再向平台要授权地址，避免被浏览器拦截；
 * 授权进行中用弹窗展示进度（被拦截给链接、窗口关了还没完成可重新打开）。
 */
function useReauthorize(s: PersonalMcpServer, onDone: (c: PersonalMcpServer | undefined) => void) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [open, setOpen] = useState(false)
  const [starting, setStarting] = useState(false)
  const auth = useMcpAuthWindow((c) => {
    setOpen(false)
    auth.reset()
    void message.success(c && !c.lastError ? t('myMcp.reauth.ok', { count: c.toolCount }) : t('myMcp.reauth.okNoTools'))
    onDone(c)
  })
  const start = () => {
    const pre = auth.preopen()
    setStarting(true)
    setOpen(true)
    client
      .call<AuthFlow>('platform.federation.mine.reauthorize', { id: s.id }, idem())
      .then((flow) => auth.begin(flow, pre))
      .catch((e: unknown) => {
        try {
          pre?.close()
        } catch {
          // 忽略
        }
        setOpen(false)
        void message.error(errorText(t, e))
      })
      .finally(() => setStarting(false))
  }
  const close = () => {
    void auth.cancel()
    setOpen(false)
  }
  const modal = (
    <Modal
      open={open}
      title={t('myMcp.reauth.title', { title: s.title })}
      footer={null}
      onCancel={close}
      destroyOnHidden
      data-zk="my-mcp-reauth-modal"
    >
      {starting || auth.state.phase === 'idle' ? (
        <Typography.Text type="secondary">{t('myMcp.auth.waiting')}</Typography.Text>
      ) : (
        <McpAuthPanel state={auth.state} onReopen={auth.reopen} onRestart={start} onCancel={close} />
      )}
    </Modal>
  )
  return { start, starting, modal }
}

/**
 * 一个自定义连接卡片：名称、状态、地址、启用开关与操作；登录授权过期时显示 "需要重新授权" 与按钮（ADR-380）。
 * 供 "我的 MCP 连接" 页与连接器页的 "自定义连接" 分组复用。highlight：从助理的重新授权链接进入时滚动到此并高亮。
 */
export function McpConnectionCard({
  s,
  allowed,
  busy,
  highlight = false,
  onToggle,
  onEdit,
  onRefresh,
  onDelete,
  onReauthorized,
  onReinstall,
  onRestart,
}: {
  s: PersonalMcpServer
  allowed: boolean
  busy: boolean
  highlight?: boolean
  onToggle: (on: boolean) => void
  onEdit: () => void
  onRefresh: () => void
  onDelete: () => void
  onReauthorized: (c: PersonalMcpServer | undefined) => void
  /** 在电脑环境里运行的连接：重新安装（ADR-413）。 */
  onReinstall?: () => void
  /** 在电脑环境里运行的连接：没能启动时重新启动（不重新安装）。 */
  onRestart?: () => void
}) {
  const { t } = useTranslation()
  const df = useDateTimeFormat()
  const screens = Grid.useBreakpoint()
  const [open, setOpen] = useState(false)
  const [logs, setLogs] = useState(false)
  const stdio = s.transport === 'stdio' ? s.stdio : null
  const run = stdio ? stdioRunText(stdio) : null
  const st = serverStatus(s, allowed)
  const reauth = useReauthorize(s, onReauthorized)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (highlight) ref.current?.scrollIntoView?.({ block: 'center', behavior: 'smooth' })
  }, [highlight])
  return (
    <div ref={ref} style={{ minWidth: 0 }}>
      <Card
        size="small"
        data-zk="my-mcp-server"
        data-id={s.id}
        data-status={st}
        style={highlight ? { borderColor: cssVar('color.warning') } : undefined}
      >
        <div style={{ display: 'flex', gap: tokens.space[3], alignItems: 'flex-start', flexWrap: 'wrap' }}>
          {stdio ? (
            <CodeOutlined
              style={{
                fontSize: tokens.font.size.md,
                color: cssVar('color.textSecondary'),
                marginTop: tokens.space[1],
              }}
              aria-hidden="true"
            />
          ) : (
            <ApiOutlined
              style={{ fontSize: 18, color: cssVar('color.textSecondary'), marginTop: tokens.space[1] }}
              aria-hidden="true"
            />
          )}
          <div style={{ flex: 1, minWidth: 0 }}>
            <Space wrap size={tokens.space[2]}>
              <Typography.Text strong>{s.title}</Typography.Text>
              <StatusTag tone={STATUS_TONE[st]} data-zk="my-mcp-status">
                {statusText(t, s, allowed)}
              </StatusTag>
            </Space>
            <div
              style={{
                color: cssVar('color.textSecondary'),
                fontSize: tokens.font.size.xs,
                wordBreak: 'break-all',
                marginTop: tokens.space[1],
              }}
            >
              {stdio ? (
                <div style={{ display: 'flex', gap: tokens.space[1], minWidth: 0, wordBreak: 'normal' }}>
                  <span
                    data-zk="my-mcp-command"
                    title={stdio.commandLine}
                    style={{
                      fontFamily: tokens.font.familyMono,
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                      minWidth: 0,
                    }}
                  >
                    {stdio.commandLine}
                  </span>
                  {screens.md && <span style={{ flexShrink: 0 }}>{`· ${t('myMcp.stdio.runs')}`}</span>}
                </div>
              ) : (
                <>
                  {s.url}
                  {s.transport === 'sse' ? ` · ${t('myMcp.transport.sseShort')}` : ''}
                  {s.authKind === 'oauth' ? ` · ${t('myMcp.signedIn')}` : s.authSet ? ` · ${t('myMcp.tokenSet')}` : ''}
                </>
              )}
            </div>
            {stdio && run && stdio.installState === 'ready' && (
              <div
                data-zk="my-mcp-run"
                data-running={stdio.running ? 'true' : 'false'}
                style={{
                  color: cssVar('color.textTertiary'),
                  fontSize: tokens.font.size.xs,
                  marginTop: tokens.space[1],
                }}
              >
                {t(run.key, { at: run.at ? (stdio.running ? df.dateTime(run.at) : df.relative(run.at)) : '' })}
                {run.exit ? ` · ${run.exit}` : ''}
              </div>
            )}
          </div>
          <Space size={tokens.space[2]} wrap>
            <Switch
              data-action="my-mcp-toggle"
              aria-label={t('myMcp.enabled')}
              checked={s.enabled}
              disabled={busy || (!allowed && !s.enabled)}
              onChange={onToggle}
            />
            <RowActions
              inline={1}
              actions={[
                { key: 'edit', label: t('myMcp.edit'), action: 'my-mcp-edit', onClick: onEdit, disabled: busy },
                ...(stdio
                  ? [
                      {
                        key: 'reinstall',
                        label: t('myMcp.stdio.reinstall'),
                        action: 'my-mcp-reinstall',
                        onClick: () => onReinstall?.(),
                        disabled: busy || stdio.installState === 'installing',
                        ...(allowed ? {} : { disabledReason: t('myMcp.adminOffShort') }),
                        confirm: {
                          title: t('myMcp.stdio.reinstallConfirm', { title: s.title }),
                          description: t('myMcp.stdio.reinstallDesc'),
                        },
                      },
                      {
                        key: 'logs',
                        label: t('myMcp.stdio.viewLog'),
                        action: 'my-mcp-logs',
                        onClick: () => setLogs(true),
                      },
                    ]
                  : [
                      {
                        key: 'refresh',
                        label: t('myMcp.refresh'),
                        action: 'my-mcp-refresh',
                        onClick: onRefresh,
                        disabled: busy,
                        ...(allowed ? {} : { disabledReason: t('myMcp.adminOffShort') }),
                      },
                    ]),
                {
                  key: 'delete',
                  label: t('myMcp.delete'),
                  action: 'my-mcp-delete',
                  danger: true,
                  disabled: busy,
                  confirm: { title: t('myMcp.deleteConfirm', { title: s.title }), description: t('myMcp.deleteDesc') },
                  onClick: onDelete,
                },
              ]}
            />
          </Space>
        </div>
        {st === 'reauth' && (
          <Alert
            data-zk="my-mcp-reauth"
            type="warning"
            showIcon
            style={{ marginTop: tokens.space[2] }}
            title={highlight ? t('myMcp.reauth.highlight') : t('myMcp.status.reauth')}
            description={t('myMcp.reauth.hint')}
            action={
              <Button
                size="small"
                type="primary"
                data-action="my-mcp-reauthorize"
                loading={reauth.starting}
                onClick={reauth.start}
              >
                {t('myMcp.reauth.button')}
              </Button>
            }
          />
        )}
        {st === 'error' && s.lastError && (
          <Alert
            data-zk="my-mcp-error"
            type="error"
            showIcon
            style={{ marginTop: tokens.space[2] }}
            title={stdio ? t(stdioFailKeys(stdio).title) : s.lastError}
            {...(stdio ? { description: s.lastError } : {})}
            action={
              <Space direction="vertical" size={tokens.space[1]}>
                {/* 主操作：只是没能启动 → 重新启动；没装好 → 重新安装 */}
                {stdio?.installState === 'failed' &&
                  (stdio.needsInstall ? (
                    <Button
                      size="small"
                      type="primary"
                      data-action="my-mcp-error-reinstall"
                      disabled={busy || !allowed}
                      onClick={() => onReinstall?.()}
                    >
                      {t('myMcp.stdio.reinstall')}
                    </Button>
                  ) : (
                    <Button
                      size="small"
                      type="primary"
                      data-action="my-mcp-restart"
                      disabled={busy || !allowed}
                      onClick={() => onRestart?.()}
                    >
                      {t('myMcp.stdio.restart')}
                    </Button>
                  ))}
                <Button size="small" onClick={onEdit}>
                  {t('myMcp.fix')}
                </Button>
                {stdio && (
                  <Button size="small" type="link" data-action="my-mcp-error-logs" onClick={() => setLogs(true)}>
                    {t('myMcp.stdio.viewLog')}
                  </Button>
                )}
              </Space>
            }
          />
        )}
        {s.toolCount > 0 && (
          <div style={{ marginTop: tokens.space[2] }}>
            <Button
              type="link"
              size="small"
              style={{ padding: 0 }}
              data-action="my-mcp-tools"
              onClick={() => setOpen((v) => !v)}
            >
              {open ? t('myMcp.hideTools') : t('myMcp.showTools', { count: s.toolCount })}
            </Button>
            {open && (
              <div style={{ marginTop: tokens.space[2] }}>
                <McpToolList tools={s.tools} />
              </div>
            )}
          </div>
        )}
      </Card>
      {reauth.modal}
      {stdio && <StdioLogsModal server={s} open={logs} onClose={() => setLogs(false)} />}
    </div>
  )
}
