import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Alert, Button, Space, Spin, Typography } from 'antd'
import type { ReactNode } from 'react'
import { McpToolList } from './McpToolList.tsx'
import type { AuthState } from './mcpAuth.ts'

/**
 * 登录授权进行中的展示（ADR-379）：等待、被拦截（给链接）、窗口关了还没完成（可重新打开）、失败、超时、完成。
 * 添加向导与卡片上的 "重新授权" 共用。
 */
export function McpAuthPanel({
  state,
  onReopen,
  onRestart,
  onCancel,
  doneTitle,
  doneActions,
}: {
  state: AuthState
  onReopen: () => void
  onRestart: () => void
  onCancel: () => void
  doneTitle?: string
  doneActions?: ReactNode
}) {
  const { t } = useTranslation()
  const { phase } = state
  // 链接用浏览器默认行为在新标签页打开（不受弹窗拦截），轮询照常进行
  const link = state.authorizeUrl ? (
    <Typography.Link href={state.authorizeUrl} target="_blank" data-action="my-mcp-auth-link">
      {phase === 'blocked' ? t('myMcp.auth.openLink') : t('myMcp.auth.openAgain')}
    </Typography.Link>
  ) : null
  const cancel = (
    <Button data-action="my-mcp-auth-cancel" onClick={onCancel}>
      {t('myMcp.auth.cancel')}
    </Button>
  )
  return (
    <div data-zk="my-mcp-auth" data-phase={phase} style={{ display: 'grid', gap: tokens.space[3] }}>
      {phase === 'waiting' && (
        <>
          <Space align="start">
            <Spin size="small" />
            <div>
              <Typography.Text strong>{t('myMcp.auth.waiting')}</Typography.Text>
              <div>
                <Typography.Text type="secondary">{t('myMcp.auth.waitingHint')}</Typography.Text>
              </div>
            </div>
          </Space>
          <div>{link}</div>
          <div>{cancel}</div>
        </>
      )}
      {phase === 'blocked' && (
        <>
          <Alert type="warning" showIcon title={t('myMcp.auth.blocked')} description={t('myMcp.auth.blockedHint')} />
          <Space wrap>
            {link}
            <Spin size="small" />
          </Space>
          <div>{cancel}</div>
        </>
      )}
      {phase === 'notDone' && (
        <>
          <Alert type="info" showIcon title={t('myMcp.auth.notDone')} description={t('myMcp.auth.notDoneHint')} />
          <Space wrap>
            <Button type="primary" data-action="my-mcp-auth-reopen" onClick={onReopen}>
              {t('myMcp.auth.reopen')}
            </Button>
            {cancel}
          </Space>
        </>
      )}
      {(phase === 'failed' || phase === 'expired') && (
        <>
          <Alert
            type="error"
            showIcon
            title={phase === 'failed' ? t('myMcp.auth.failed') : t('myMcp.auth.expired')}
            description={phase === 'failed' ? state.error : undefined}
          />
          <Space wrap>
            <Button type="primary" data-action="my-mcp-auth-restart" onClick={onRestart}>
              {t('myMcp.auth.restart')}
            </Button>
            {cancel}
          </Space>
        </>
      )}
      {phase === 'done' && (
        <>
          {state.connection?.lastError ? (
            <Alert
              type="warning"
              showIcon
              title={t('myMcp.auth.doneNoTools')}
              description={state.connection.lastError}
            />
          ) : (
            <Alert
              type="success"
              showIcon
              title={doneTitle ?? t('myMcp.auth.done', { count: state.connection?.toolCount ?? 0 })}
              description={state.connection ? <McpToolList tools={state.connection.tools} /> : undefined}
            />
          )}
          {doneActions}
        </>
      )}
    </div>
  )
}
