import type { FederationConnectOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText } from '@zeokeel/ui'
import { Alert, Button, Card, Space, Spin } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router'
import { useAction } from '../../shared/useAction.ts'
import { CONNECT_ID_KEY, callbackParams, RETURN_KEY, returnAfterConnect, safeReturn } from './logic.ts'

const stored = (k: string) => (typeof sessionStorage === 'undefined' ? null : sessionStorage.getItem(k))

/**
 * /federation/callback：外部 OAuth 授权回调（第 10.14.4 节）。以 {state, code} 调用 platform.federation.connect_finish，
 * 成功后回到发起授权的页面并带上 connected=<服务>（显示 "已授权"）；失败时显示原因与 "重新授权"（第 12.11.5 节）。
 */
export function FederationCallbackPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const location = useLocation()
  const navigate = useNavigate()
  const { busy, run } = useAction()
  // 错误对象在渲染时经 errorText 归类显示（ADR-041）；外部授权服务器返回的 error 为字符串
  const [error, setError] = useState<unknown>()
  const started = useRef(false)
  const back = safeReturn(stored(RETURN_KEY))
  const serverId = stored(CONNECT_ID_KEY)
  useEffect(() => {
    if (started.current) return
    started.current = true
    const p = callbackParams(location.search)
    if (!p.ok) {
      setError(p.error)
      return
    }
    client
      .call(
        'platform.federation.connect_finish',
        { state: p.state, code: p.code },
        { idempotencyKey: crypto.randomUUID() },
      )
      .then(() => {
        sessionStorage.removeItem(RETURN_KEY)
        sessionStorage.removeItem(CONNECT_ID_KEY)
        navigate(returnAfterConnect(back, serverId), { replace: true })
      })
      .catch((e: unknown) => setError(e))
  }, [client, location.search, navigate, back, serverId])
  const reason =
    error === 'access_denied'
      ? t('connections.callbackDenied')
      : typeof error === 'string'
        ? error
        : errorText(t, error)
  const retry = () =>
    void run(async () => {
      if (!serverId) return
      const r = await client.call<FederationConnectOutput>(
        'platform.federation.connect',
        { id: serverId },
        { idempotencyKey: crypto.randomUUID() },
      )
      window.location.assign(r.authorizeUrl)
    })
  return (
    <Card title={t('connections.callbackTitle')} style={{ maxWidth: 520, margin: '80px auto' }}>
      {error !== undefined ? (
        <Space orientation="vertical" style={{ width: '100%' }} data-zk="federation-callback-failed">
          <Alert
            type="error"
            showIcon
            title={t('connections.callbackFailed', { error: reason })}
            description={t('connections.callbackFailedHint')}
          />
          <Space>
            {serverId && (
              <Button type="primary" loading={busy} onClick={retry} data-action="connection-retry">
                {t('connections.reconnect')}
              </Button>
            )}
            <Button onClick={() => navigate(back, { replace: true })}>{t('connections.back')}</Button>
          </Space>
        </Space>
      ) : (
        <Spin />
      )}
    </Card>
  )
}
