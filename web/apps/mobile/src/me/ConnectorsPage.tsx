// /me/connectors：手机端 "连接器"（第 23.5.7.1 节，ADR-386）：微信绑定状态、连接器状态与开关、完成授权（按钮跳转，
// 手机上不显示二维码）；自定义连接（MCP）只能查看与开关，添加在电脑上（/me/mcp）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { getWechat, WECHAT_KEY, wechatStatus } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, StatusTag, tokens } from '@zeokeel/ui'
import { Button, List, Popup, Switch, Toast } from 'antd-mobile'
import { type CSSProperties, useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'

type Status = 'available' | 'not_connected' | 'expired' | 'error' | 'not_enabled'

interface Card {
  name: string
  title: string
  abilities: string[]
  status: Status
  statusText: string
  hint: string
  action: 'detail' | 'authorize' | 'reauthorize' | 'retry' | 'none'
  enabled: boolean
  /** 随连接器提供的技能（ADR-419）。 */
  skills?: Array<{ key: string; title: string; description: string }>
  skillsActive?: boolean
  skillsHint?: string
}
export interface Mine {
  customAllowed: boolean
  items: Card[]
}
interface Prompt {
  state: string
  status: 'pending' | 'done'
  url?: string
}
interface Poll {
  status: 'pending' | 'done' | 'expired' | 'denied' | 'failed'
  message?: string
}

/** 与桌面端 "连接器" 共用缓存键（platform.connector.mine）。 */
export const MOBILE_CONNECTORS_KEY = ['platform.connector.mine'] as const

const TONE: Record<Status, 'success' | 'neutral' | 'warning' | 'error'> = {
  available: 'success',
  not_connected: 'neutral',
  expired: 'warning',
  error: 'error',
  not_enabled: 'neutral',
}
const ACTION: Partial<Record<Status, 'authorize' | 'reauthorize' | 'retry'>> = {
  not_connected: 'authorize',
  expired: 'reauthorize',
  error: 'retry',
}
const ACTION_LABEL = {
  authorize: 'mobileMe.connectorAuthorize',
  reauthorize: 'mobileMe.connectorReauthorize',
  retry: 'mobileMe.connectorRetry',
} as const

/** 授权弹层：打开授权页（新窗口）→ 每 3 秒查结果 → 完成后关闭；取消时撤销，不留半成品。 */
/** 授权弹层主体：内边距计入宽度（否则 375 宽下整宽按钮顶到屏幕右边）。 */
export const AUTH_POPUP_BODY_STYLE: CSSProperties = {
  borderTopLeftRadius: 12,
  borderTopRightRadius: 12,
  padding: tokens.space[4],
  boxSizing: 'border-box',
}

function AuthPopup({ card, onClose }: { card: Card; onClose: (done: boolean) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [prompt, setPrompt] = useState<Prompt | undefined>()
  const [status, setStatus] = useState<Poll['status']>('pending')
  const [msg, setMsg] = useState<string | undefined>()
  const doneRef = useRef(false)
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const start = async () => {
    setStatus('pending')
    setMsg(undefined)
    try {
      const p = await client.call<Prompt>('platform.connector.auth.start', { name: card.name }, idem())
      setPrompt(p)
      if (p.status === 'done') {
        doneRef.current = true
        setStatus('done')
      }
    } catch (e) {
      setStatus('failed')
      setMsg(errorText(t, e))
    }
  }
  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在打开时开始一次
  useEffect(() => {
    void start()
  }, [])
  useEffect(() => {
    if (!prompt || status !== 'pending' || prompt.status === 'done') return
    const h = setInterval(() => {
      void client
        .call<Poll>('platform.connector.auth.poll', { name: card.name, state: prompt.state })
        .then((r) => {
          if (r.status === 'pending') return
          if (r.status === 'done') doneRef.current = true
          setStatus(r.status)
          setMsg(r.message)
        })
        .catch(() => {})
    }, 3000)
    return () => clearInterval(h)
  }, [prompt, status, client, card.name])
  useEffect(() => {
    if (status !== 'done') return
    const h = setTimeout(() => closeRef.current(true), 1500)
    return () => clearTimeout(h)
  }, [status])
  const cancel = () => {
    if (prompt && !doneRef.current) {
      void client
        .call('platform.connector.auth.cancel', { name: card.name, state: prompt.state }, idem())
        .catch(() => {})
    }
    onClose(doneRef.current)
  }
  return (
    <Popup visible onMaskClick={cancel} bodyStyle={AUTH_POPUP_BODY_STYLE}>
      <div
        data-zk="m-connector-auth"
        data-status={status}
        style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}
      >
        <div style={{ fontWeight: tokens.font.weight.semibold, fontSize: tokens.font.size.md }}>
          {t('mobileMe.connectorAuthTitle', { title: card.title })}
        </div>
        {status === 'done' ? (
          <div style={{ color: 'var(--adm-color-success)' }}>{t('mobileMe.connectorAuthDone')}</div>
        ) : status === 'pending' ? (
          <>
            <div style={{ color: 'var(--adm-color-weak)' }}>{t('mobileMe.connectorAuthStep')}</div>
            {prompt?.url && (
              <Button
                color="primary"
                block
                data-action="m-connector-auth-open"
                onClick={() => {
                  window.open(prompt.url, '_blank', 'noopener')
                }}
              >
                {t('mobileMe.connectorAuthOpen')}
              </Button>
            )}
            <div style={{ color: 'var(--adm-color-weak)', fontSize: tokens.font.size.compact }}>
              {t('mobileMe.connectorAuthWaiting')}
            </div>
          </>
        ) : (
          <>
            <div style={{ color: 'var(--adm-color-warning)' }}>
              {status === 'expired' ? t('mobileMe.connectorAuthExpired') : (msg ?? t('mobileMe.connectorAuthFailed'))}
            </div>
            <Button color="primary" block data-action="m-connector-auth-retry" onClick={() => void start()}>
              {t('mobileMe.connectorAuthRetry')}
            </Button>
          </>
        )}
        <Button block data-action="m-connector-auth-cancel" onClick={cancel}>
          {t('mobileMe.connectorAuthCancel')}
        </Button>
      </div>
    </Popup>
  )
}

function WechatRow() {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: WECHAT_KEY,
    queryFn: ({ signal }) => getWechat(client, { signal }),
    staleTime: 60_000,
    retry: false,
  })
  if (!q.data) return null
  const status = wechatStatus(q.data)
  const desc =
    status === 'bound'
      ? t('states.wechat.mobileBound')
      : status === 'off'
        ? t('states.wechat.mobileOff')
        : t('states.wechat.mobileHint')
  return (
    <List header={t('mobileMe.connectorsWechat')}>
      <List.Item
        data-zk="m-connectors-wechat"
        data-status={status}
        description={desc}
        extra={
          <span className="m-wechat-status" data-status={status}>
            {status === 'bound' && <span className="m-wechat-dot" aria-hidden="true" />}
            {t(`states.wechat.${status}`)}
          </span>
        }
      >
        {t('states.wechat.label')}
      </List.Item>
    </List>
  )
}

export function MobileConnectorsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [busy, setBusy] = useState<string | undefined>()
  const [authFor, setAuthFor] = useState<Card | undefined>()
  const q = useQuery({
    queryKey: MOBILE_CONNECTORS_KEY,
    queryFn: ({ signal }) => client.call<Mine>('platform.connector.mine', {}, { signal }),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: MOBILE_CONNECTORS_KEY })
  const toggle = async (c: Card, on: boolean) => {
    setBusy(c.name)
    qc.setQueryData<Mine>(MOBILE_CONNECTORS_KEY, (old) =>
      old ? { ...old, items: old.items.map((x) => (x.name === c.name ? { ...x, enabled: on } : x)) } : old,
    )
    try {
      await client.call('platform.connector.set_enabled', { name: c.name, enabled: on }, idem())
      Toast.show({ icon: 'success', content: t(on ? 'mobileMe.connectorOn' : 'mobileMe.connectorOff') })
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
    } finally {
      setBusy(undefined)
      await refresh()
    }
  }
  const data = q.data
  return (
    <Page title={t('mobileMe.connectors')}>
      <div data-zk="m-connectors">
        <div className="m-pad" style={{ color: 'var(--adm-color-weak)' }}>
          {t('mobileMe.connectorsIntro')}
        </div>
        <WechatRow />
        {q.error && !data ? (
          <ErrorView error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending || !data ? (
          <Loading />
        ) : data.items.length === 0 ? (
          <EmptyState illustration="inbox" size="compact" title={t('mobileMe.connectorsEmpty')} />
        ) : (
          <List header={t('mobileMe.connectorsWork')}>
            {data.items.map((c) => {
              const act = ACTION[c.status]
              return (
                <List.Item
                  key={c.name}
                  data-zk="m-connector-row"
                  data-status={c.status}
                  description={
                    <span style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
                      <span
                        style={{ display: 'inline-flex', gap: tokens.space[2], alignItems: 'center', flexWrap: 'wrap' }}
                      >
                        <StatusTag tone={TONE[c.status]}>{c.statusText}</StatusTag>
                        {c.status !== 'not_enabled' && c.abilities.length > 0 && <span>{c.abilities.join(' · ')}</span>}
                      </span>
                      {c.hint && c.status !== 'available' && <span>{c.hint}</span>}
                      {act && (
                        <span>
                          <Button
                            size="small"
                            color="primary"
                            fill="outline"
                            data-action={`m-connector-${act}`}
                            onClick={() => setAuthFor(c)}
                          >
                            {t(ACTION_LABEL[act])}
                          </Button>
                        </span>
                      )}
                    </span>
                  }
                  extra={
                    c.status === 'available' ? (
                      <Switch
                        checked={c.enabled}
                        loading={busy === c.name}
                        data-action="m-connector-toggle"
                        aria-label={c.title}
                        onChange={(v) => void toggle(c, v)}
                      />
                    ) : undefined
                  }
                >
                  {c.title}
                </List.Item>
              )
            })}
          </List>
        )}
        {data?.customAllowed && (
          <List header={t('mobileMe.connectorsCustom')}>
            <List.Item
              arrowIcon
              data-action="m-connectors-custom"
              description={t('mobileMe.connectorsCustomHint')}
              onClick={() => navigate('/me/mcp')}
            >
              {t('mobileMe.mcp')}
            </List.Item>
          </List>
        )}
      </div>
      {authFor && (
        <AuthPopup
          card={authFor}
          onClose={(done) => {
            setAuthFor(undefined)
            if (done) Toast.show({ icon: 'success', content: t('mobileMe.connectorAuthDone') })
            void refresh()
          }}
        />
      )}
    </Page>
  )
}
