// 对话中的浏览器部件（ADR-193）：「去连接浏览器」卡片、浏览器动作详情、该任务的浏览器确认卡（站点授权 / 提交请求）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, tokens } from '@zeokeel/ui'
import { Button, Typography } from 'antd'
import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { PendingCard } from '../me/BrowserPage.tsx'
import {
  BROWSER_POLL_MS,
  type BrowserDecisionOutput,
  CONFIRMATIONS_QUERY_KEY,
  confirmationsQuery,
  decideConfirmation,
  sortPending,
} from '../me/browserActivity.ts'
import type { ChatEntry, ConversationState } from './personalAssistant.ts'

export const BROWSER_PAGE_PATH = '/me/browser'

/** 助理需要浏览器但员工的插件不在线：说明原因 + 去连接（不是死路）。 */
export function BrowserConnectPrompt({ entry, onNavigate }: { entry: ChatEntry; onNavigate?: () => void }) {
  const { t } = useTranslation()
  return (
    <div
      data-zk="chat-browser-connect"
      style={{
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        borderRadius: tokens.radius.card,
        padding: tokens.space[3],
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        background: cssVar('color.bgContainer'),
      }}
    >
      <Typography.Text strong>{t('assistantBrowser.connectTitle')}</Typography.Text>
      <Typography.Text type="secondary">
        {entry.browser?.reason
          ? t('assistantBrowser.connectReason', { reason: entry.browser.reason })
          : t('assistantBrowser.connectDesc')}
      </Typography.Text>
      <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center', flexWrap: 'wrap' }}>
        <Link to={BROWSER_PAGE_PATH} onClick={onNavigate} data-action="assistant-browser-connect">
          <Button type="primary" size="small">
            {t('assistantBrowser.connectAction')}
          </Button>
        </Link>
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {t('assistantBrowser.connectAfter')}
        </Typography.Text>
      </div>
    </div>
  )
}

/** 浏览器动作的业务化详情（可展开）：网站、页面、目的、结果。 */
export function BrowserToolDetail({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const b = entry.browser
  if (!b || b.connect || (!b.site && !b.url)) return null
  const outcome = b.outcome && b.outcome !== 'ok' ? t(`assistantBrowser.outcome.${outcomeKey(b.outcome)}`) : undefined
  return (
    <details data-zk="chat-browser-detail" style={{ width: '100%' }}>
      <summary style={{ cursor: 'pointer', color: cssVar('color.textTertiary') }}>
        {t('assistantBrowser.detailSummary', { site: b.site ?? '' })}
        {outcome ? ` · ${outcome}` : ''}
      </summary>
      <div
        style={{
          display: 'grid',
          gridTemplateColumns: 'auto 1fr',
          gap: `${tokens.space[1]}px ${tokens.space[3]}px`,
          marginTop: tokens.space[1],
        }}
      >
        {b.purpose && (
          <>
            <span>{t('assistantBrowser.purpose')}</span>
            <span style={{ color: cssVar('color.text') }}>{b.purpose}</span>
          </>
        )}
        {b.title && (
          <>
            <span>{t('assistantBrowser.page')}</span>
            <span style={{ color: cssVar('color.text') }}>{b.title}</span>
          </>
        )}
        {b.url && (
          <>
            <span>{t('assistantBrowser.url')}</span>
            <span style={{ wordBreak: 'break-all' }}>{b.url}</span>
          </>
        )}
      </div>
    </details>
  )
}

function outcomeKey(code: string): string {
  switch (code) {
    case 'domain_not_granted':
    case 'request_denied':
      return 'denied'
    case 'site_forbidden':
      return 'forbidden'
    case 'not_connected':
      return 'disconnected'
    default:
      return 'error'
  }
}

/** 是否需要在对话里显示浏览器确认卡：有进行中的任务用过浏览器工具。 */
export function browserTaskIds(chat: ConversationState): string[] {
  const ids = new Set<string>()
  for (const e of chat.entries) {
    if (e.kind !== 'tool' || !e.browserTool) continue
    const st = chat.tasks?.[e.taskId]?.state
    if (st === 'queued' || st === 'running' || st === undefined) ids.add(e.taskId)
  }
  return [...ids]
}

/** 对话中的浏览器确认卡：只显示本对话进行中任务的站点授权与提交请求确认，员工可直接允许/拒绝。 */
export function BrowserChatConfirmations({ chat }: { chat: ConversationState }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, message } = useAction()
  const taskIds = useMemo(() => browserTaskIds(chat), [chat])
  const [now, setNow] = useState(() => Date.now())
  const [deciding, setDeciding] = useState<{ id: string; allow: boolean } | null>(null)
  const [decided, setDecided] = useState<Record<string, BrowserDecisionOutput['status']>>({})
  const enabled = taskIds.length > 0
  const q = useQuery({ ...confirmationsQuery(client), enabled, refetchInterval: enabled ? BROWSER_POLL_MS : false })
  useEffect(() => {
    if (!enabled) return
    const id = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(id)
  }, [enabled])
  if (!enabled) return null
  const items = sortPending(
    (q.data?.items ?? []).filter((c) => c.taskId && taskIds.includes(c.taskId)),
    now,
  )
  if (items.length === 0) return null
  const onDecide = (id: string, allow: boolean) => {
    setDeciding({ id, allow })
    void run(async () => {
      try {
        const out = await decideConfirmation(client, id, allow, idem())
        setDecided((p) => ({ ...p, [id]: out.status }))
        if (out.status === 'expired') void message.warning(t('meBrowser.decidedExpired'))
      } finally {
        setDeciding(null)
        await qc.invalidateQueries({ queryKey: CONFIRMATIONS_QUERY_KEY })
      }
    })
  }
  return (
    <div
      data-zk="chat-browser-confirmations"
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}
    >
      <Typography.Text strong>{t('assistantBrowser.confirmTitle')}</Typography.Text>
      {items.map((item) => (
        <PendingCard
          key={item.id}
          item={item}
          now={now}
          deciding={deciding?.id === item.id ? (deciding.allow ? 'allow' : 'deny') : null}
          decided={decided[item.id]}
          onDecide={(allow) => onDecide(item.id, allow)}
        />
      ))}
    </div>
  )
}
