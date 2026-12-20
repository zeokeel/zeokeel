// 授权弹窗（方式 B：设备码 / 扫码，第 23.5.7.3 节）：auth.start → 每 3 秒 auth.poll → 完成 2 秒后自动关闭。
// 取消或关闭时调 auth.cancel，不留下半成品；过期给"重新获取"；有多种连接方式时先选。
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { copyText, errorText, tokens, useMediaQuery } from '@zeokeel/ui'
import { App, Button, Modal, Radio, Spin } from 'antd'
import { useCallback, useEffect, useRef, useState } from 'react'
import { idem } from '../../shared/useAction.ts'
import { AuthPromptBody, OrgDisabledPanel } from './ConnectorViews.tsx'
import {
  type AuthPoll,
  type AuthPrompt,
  type AuthStatus,
  type ConnectorCard,
  type ConnectorMode,
  isAuthFinal,
  isOrgDisabledError,
} from './connectors.ts'

const P = 'connectorsPage.auth'
const POLL_MS = 3000
const CLOSE_AFTER_DONE_MS = 2000

export function ConnectorAuthModal({
  card,
  onClose,
  onConnected,
}: {
  card: ConnectorCard
  onClose: () => void
  /** 授权完成（或企业身份直接可用）：返回最新卡片。 */
  onConnected: (c: ConnectorCard | undefined) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const mobile = useMediaQuery(`(max-width: ${tokens.breakpoint.narrow - 1}px)`, false)
  const options = card.authOptions
  // undefined：需要先选连接方式；null：不指定（由服务端按默认方式）
  const [mode, setMode] = useState<ConnectorMode | null | undefined>(
    options.length > 1 ? undefined : (options[0]?.mode ?? null),
  )
  const [prompt, setPrompt] = useState<AuthPrompt | undefined>()
  const [status, setStatus] = useState<AuthStatus>('pending')
  const [msg, setMsg] = useState<string | undefined>()
  const [error, setError] = useState<string | undefined>()
  // 公司还没有开通（开始授权时或授权过程中发现）：给"通知管理员"
  const [orgDisabled, setOrgDisabled] = useState<string | undefined>()
  const [notice, setNotice] = useState<'idle' | 'busy' | 'sent' | 'before'>('idle')
  const [starting, setStarting] = useState(false)
  const [now, setNow] = useState(() => Date.now())
  const finished = useRef(false)
  const stateRef = useRef<string | undefined>(undefined)

  const finish = useCallback(
    (c: ConnectorCard | undefined) => {
      if (finished.current) return
      finished.current = true
      setStatus('done')
      onConnected(c)
    },
    [onConnected],
  )

  const start = useCallback(
    async (m: ConnectorMode | null | undefined) => {
      setStarting(true)
      setError(undefined)
      setMsg(undefined)
      try {
        const p = await client.call<AuthPrompt>(
          'platform.connector.auth.start',
          m ? { name: card.name, mode: m } : { name: card.name },
          idem(),
        )
        stateRef.current = p.state
        setPrompt(p)
        setStatus('pending')
        if (p.status === 'done') finish(p.card)
      } catch (e) {
        if (isOrgDisabledError(e)) setOrgDisabled(errorText(t, e))
        else setError(errorText(t, e))
      } finally {
        setStarting(false)
      }
    },
    [client, card.name, finish, t],
  )

  // 只有一种连接方式时直接开始
  const started = useRef(false)
  useEffect(() => {
    if (started.current || mode === undefined) return
    started.current = true
    void start(mode)
  }, [mode, start])

  // 轮询结果与倒计时
  useEffect(() => {
    if (!prompt || status !== 'pending' || prompt.status === 'done') return
    const tick = setInterval(() => setNow(Date.now()), 1000)
    const poll = setInterval(() => {
      void client
        .call<AuthPoll>('platform.connector.auth.poll', { name: card.name, state: prompt.state })
        .then((r) => {
          if (r.status === 'pending' && r.next) {
            // 分步授权进入下一步（飞书：关联应用完成 → 登录，ADR-493）：换成新的提示与 state
            stateRef.current = r.next.state
            setPrompt(r.next)
          } else if (r.status === 'done') finish(r.card)
          else if (r.status === 'org_disabled') {
            setStatus(r.status)
            setOrgDisabled(r.message ?? '')
          } else if (isAuthFinal(r.status)) {
            setStatus(r.status)
            setMsg(r.message)
          }
        })
        .catch(() => {}) // 偶发网络错误：下次再查
    }, POLL_MS)
    return () => {
      clearInterval(tick)
      clearInterval(poll)
    }
  }, [prompt, status, client, card.name, finish])

  // 完成后 2 秒自动关闭
  useEffect(() => {
    if (status !== 'done') return
    const h = setTimeout(onClose, CLOSE_AFTER_DONE_MS)
    return () => clearTimeout(h)
  }, [status, onClose])

  const cancel = () => {
    const s = stateRef.current
    if (s && !finished.current) {
      void client.call('platform.connector.auth.cancel', { name: card.name, state: s }, idem()).catch(() => {})
    }
    onClose()
  }

  const notifyAdmin = () => {
    setNotice('busy')
    client
      .call<{ sent: boolean }>('platform.connector.auth.notify_admin', { name: card.name }, idem())
      .then((r) => setNotice(r.sent ? 'sent' : 'before'))
      .catch((e) => {
        setNotice('idle')
        message.error(errorText(t, e))
      })
  }

  const copy = () => {
    if (!prompt?.url) return
    void copyText(prompt.url).then((ok) => ok && message.success(t(`${P}.copied`)))
  }

  return (
    <Modal
      open
      title={t(`${P}.title`, { title: card.title })}
      onCancel={cancel}
      destroyOnHidden
      maskClosable={false}
      width={520}
      footer={
        <Button data-action="connector-auth-cancel" onClick={cancel}>
          {status === 'done' ? t(`${P}.close`) : t(`${P}.cancel`)}
        </Button>
      }
    >
      <div data-zk="connector-auth-modal" data-name={card.name}>
        {orgDisabled !== undefined ? (
          <OrgDisabledPanel title={card.title} message={orgDisabled} notice={notice} onNotify={notifyAdmin} />
        ) : mode === undefined ? (
          <div style={{ display: 'grid', gap: tokens.space[3] }}>
            <span>{t(`${P}.chooseMode`)}</span>
            <Radio.Group
              style={{ display: 'grid', gap: tokens.space[2] }}
              options={options.map((o) => ({ value: o.mode, label: o.label }))}
              onChange={(e) => setMode(e.target.value as ConnectorMode)}
            />
          </div>
        ) : error ? (
          <div data-zk="connector-auth-error" style={{ display: 'grid', gap: tokens.space[3], justifyItems: 'start' }}>
            <span>{error}</span>
            <Button data-action="connector-auth-retry" onClick={() => void start(mode)}>
              {t(`${P}.retry`)}
            </Button>
          </div>
        ) : !prompt || starting ? (
          <div style={{ textAlign: 'center', padding: tokens.space[6] }}>
            <Spin />
          </div>
        ) : (
          <AuthPromptBody
            title={card.title}
            prompt={prompt}
            status={status}
            message={msg}
            now={now}
            mobile={mobile}
            onCopy={copy}
            onRetry={() => {
              finished.current = false
              void start(mode)
            }}
          />
        )}
      </div>
    </Modal>
  )
}
