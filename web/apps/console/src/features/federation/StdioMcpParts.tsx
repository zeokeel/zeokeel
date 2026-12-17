import { useQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, hairline, tokens } from '@zeokeel/ui'
import { Alert, Button, Grid, Modal, Skeleton, Spin, Tabs, Typography } from 'antd'
import { useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { McpToolList } from './McpToolList.tsx'
import type { PersonalMcpList, PersonalMcpServer } from './myMcp.ts'
import {
  emptyStdioDraft,
  type StdioDraft,
  type StdioLogs,
  stdioAddArgs,
  stdioErrors,
  stdioFailKeys,
} from './myMcpStdio.ts'
import { StdioMcpForm } from './StdioMcpForm.tsx'

function LogBlock({ text, empty }: { text: string; empty: string }) {
  if (!text.trim()) return <Typography.Text type="secondary">{empty}</Typography.Text>
  return (
    <pre
      data-zk="my-mcp-log-text"
      style={{
        margin: 0,
        maxHeight: '55vh',
        overflow: 'auto',
        whiteSpace: 'pre-wrap',
        wordBreak: 'break-all',
        fontFamily: tokens.font.familyMono,
        fontSize: tokens.font.size.xs,
        lineHeight: 1.6,
        padding: tokens.space[3],
        borderRadius: tokens.radius.control,
        background: cssVar('color.bgLayout'),
        color: cssVar('color.text'),
        border: hairline(cssVar('color.split')),
      }}
    >
      {text}
    </pre>
  )
}

/** 最近日志（安装日志 / 运行日志），只有本人能看（ADR-416）。 */
export function StdioLogsModal({
  server,
  open,
  onClose,
  initialTab,
}: {
  server: Pick<PersonalMcpServer, 'id' | 'title'>
  open: boolean
  onClose: () => void
  initialTab?: 'install' | 'run'
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const screens = Grid.useBreakpoint()
  const q = useQuery({
    queryKey: ['platform.federation.mine.stdio.logs', server.id],
    queryFn: () => client.call<StdioLogs>('platform.federation.mine.stdio.logs', { id: server.id }),
    enabled: open,
    refetchOnWindowFocus: false,
  })
  const tab = initialTab ?? (q.data && !q.data.runLog.trim() ? 'install' : 'run')
  return (
    <Modal
      open={open}
      onCancel={onClose}
      title={t('myMcp.stdio.logsTitle', { title: server.title })}
      width={screens.md ? 760 : '100%'}
      footer={
        <Button onClick={() => void q.refetch()} loading={q.isFetching}>
          {t('myMcp.stdio.reload')}
        </Button>
      }
      destroyOnHidden
      data-zk="my-mcp-logs"
    >
      <Typography.Paragraph type="secondary" style={{ fontSize: tokens.font.size.xs }}>
        {t('myMcp.stdio.logsOwnerOnly')}
      </Typography.Paragraph>
      {q.isLoading ? (
        <Skeleton active />
      ) : q.error ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <Tabs
          key={tab}
          defaultActiveKey={tab}
          items={[
            {
              key: 'run',
              label: t('myMcp.stdio.runLog'),
              children: <LogBlock text={q.data?.runLog ?? ''} empty={t('myMcp.stdio.logsEmpty')} />,
            },
            {
              key: 'install',
              label: t('myMcp.stdio.installLog'),
              children: <LogBlock text={q.data?.installLog ?? ''} empty={t('myMcp.stdio.logsEmpty')} />,
            },
          ]}
        />
      )}
    </Modal>
  )
}

export type StdioWizardPhase = 'form' | 'installing' | 'ready' | 'failed'

/**
 * 添加向导的"在我的电脑环境里运行"分支（ADR-413）：填命令 → [安装并连接] → 后台安装（轮询）→ 看到工具 / 失败原因与日志。
 * 返回正文与底部按钮，由 AddMcpWizard 放进抽屉。
 */
export function useStdioWizard({
  allowed,
  onAdded,
  onClose,
  onRemote,
}: {
  allowed: boolean
  onAdded: (s: PersonalMcpServer | undefined) => void
  onClose: () => void
  onRemote: (url: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run } = useAction()
  const [d, setD] = useState<StdioDraft>(emptyStdioDraft)
  const [touched, setTouched] = useState(false)
  const [added, setAdded] = useState<PersonalMcpServer | null>(null)
  const [logs, setLogs] = useState(false)
  const poll = useQuery({
    queryKey: ['platform.federation.mine.list', 'stdio-install', added?.id],
    queryFn: async () => {
      const l = await client.call<PersonalMcpList>('platform.federation.mine.list', {})
      return l.servers.find((x) => x.id === added?.id) ?? null
    },
    enabled: added !== null,
    refetchInterval: (q) =>
      q.state.data?.stdio?.installState === 'ready' || q.state.data?.stdio?.installState === 'failed' ? false : 1500,
  })
  const cur = poll.data ?? added
  const state = cur?.stdio?.installState
  const phase: StdioWizardPhase = !cur
    ? 'form'
    : state === 'ready'
      ? 'ready'
      : state === 'failed'
        ? 'failed'
        : 'installing'
  const set = (patch: Partial<StdioDraft>) => setD((x) => ({ ...x, ...patch }))

  const install = () => {
    setTouched(true)
    if (Object.keys(stdioErrors(d)).length > 0) return
    void run(async () => {
      const s = await client.call<PersonalMcpServer>('platform.federation.mine.stdio.add', stdioAddArgs(d), idem())
      setAdded(s)
    })
  }
  const reinstall = () =>
    void run(async () => {
      if (!cur) return
      const s = await client.call<PersonalMcpServer>('platform.federation.mine.stdio.reinstall', { id: cur.id }, idem())
      setAdded(s)
      await poll.refetch()
    })

  const body = (
    <div style={{ display: 'grid', gap: tokens.space[3] }}>
      {phase === 'form' && <Typography.Text type="secondary">{t('myMcp.stdio.intro')}</Typography.Text>}
      {phase === 'form' ? (
        <StdioMcpForm d={d} set={set} touched={touched} disabled={busy} onRemote={onRemote} />
      ) : (
        cur && (
          <div data-zk="my-mcp-stdio-summary">
            <Typography.Text strong>{cur.title}</Typography.Text>
            <div
              style={{
                fontFamily: tokens.font.familyMono,
                fontSize: tokens.font.size.xs,
                color: cssVar('color.textSecondary'),
                wordBreak: 'break-all',
              }}
            >
              {cur.stdio?.commandLine}
            </div>
          </div>
        )
      )}
      {phase === 'installing' && (
        <Alert
          data-zk="my-mcp-stdio-installing"
          type="info"
          showIcon
          icon={<Spin size="small" />}
          title={t('myMcp.stdio.installing')}
          description={t('myMcp.stdio.installingDesc')}
        />
      )}
      {phase === 'ready' && cur && (
        <Alert
          data-zk="my-mcp-ready"
          type="success"
          showIcon
          title={t('myMcp.stdio.readyTitle', { count: cur.toolCount })}
          description={<McpToolList tools={cur.tools} />}
        />
      )}
      {phase === 'failed' && cur && (
        <Alert
          data-zk="my-mcp-stdio-failed"
          type="error"
          showIcon
          title={t(cur.stdio ? stdioFailKeys(cur.stdio).title : 'myMcp.stdio.failedTitle')}
          description={cur.lastError ?? ''}
          action={
            <Button size="small" data-action="my-mcp-logs" onClick={() => setLogs(true)}>
              {t('myMcp.stdio.viewLog')}
            </Button>
          }
        />
      )}
      {cur && <StdioLogsModal server={cur} open={logs} onClose={() => setLogs(false)} initialTab="install" />}
    </div>
  )

  const footer =
    phase === 'form' ? (
      <>
        <Button onClick={onClose}>{t('myMcp.cancel')}</Button>
        <Button type="primary" data-action="my-mcp-stdio-install" loading={busy} disabled={!allowed} onClick={install}>
          {t('myMcp.stdio.install')}
        </Button>
      </>
    ) : phase === 'failed' ? (
      <>
        <Button onClick={() => onAdded(cur ?? undefined)}>{t('myMcp.close')}</Button>
        <Button type="primary" data-action="my-mcp-reinstall" loading={busy} onClick={reinstall}>
          {t('myMcp.stdio.reinstall')}
        </Button>
      </>
    ) : (
      <Button
        type={phase === 'ready' ? 'primary' : 'default'}
        data-action="my-mcp-finish"
        onClick={() => onAdded(cur ?? undefined)}
      >
        {phase === 'ready' ? t('myMcp.wizard.done') : t('myMcp.close')}
      </Button>
    )

  return { phase, body, footer }
}
