import { useQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText } from '@zeokeel/ui'
import { Alert, Button, Card, Descriptions, Skeleton, Space, Tag } from 'antd'
import { useState } from 'react'
import { useParams } from 'react-router'

/** platform.consent.get 的输出（与 internal/oauth.ConsentView 对应）。 */
interface ConsentView {
  id: string
  clientId: string
  clientName: string
  clientDomain?: string
  redirectHost: string
  localhostWarning: boolean
  resource: string
  app?: string
  scopes: string[]
}

/** platform.consent.decide 的输入：{id, decision: approve | reject}（后端 inputSchema）。 */
export function consentDecideArgs(id: string, approve: boolean): { id: string; decision: 'approve' | 'reject' } {
  return { id, decision: approve ? 'approve' : 'reject' }
}

/** /consent/:id：OAuth 授权页（第 12.4.1 节）。客户端提供的文字一律按纯文本显示。 */
export function ConsentPage() {
  const { id = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const q = useQuery({
    queryKey: ['consent', id],
    queryFn: () => client.call<ConsentView>('platform.consent.get', { id }),
    retry: false,
  })

  const decide = async (approve: boolean) => {
    setBusy(true)
    try {
      const r = await client.call<{ redirectUrl?: string }>('platform.consent.decide', consentDecideArgs(id, approve), {
        confirm: false,
      })
      // 回调地址由后端校验（已注册的 redirect_uri），这里只做协议检查
      if (r.redirectUrl && /^https?:\/\//i.test(r.redirectUrl)) window.location.assign(r.redirectUrl)
    } catch (e) {
      setError(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }

  const v = q.data
  return (
    <div style={{ maxWidth: 640, margin: '48px auto', padding: '0 16px' }}>
      <Card title={t('consent.title')}>
        {q.error && <Alert type="error" showIcon title={errorText(t, q.error)} />}
        {!v && !q.error && <Skeleton active />}
        {v && (
          <Space orientation="vertical" style={{ width: '100%' }}>
            {v.localhostWarning && <Alert type="warning" showIcon title={t('consent.localhostWarning')} />}
            <Descriptions
              column={1}
              bordered
              size="small"
              items={[
                { key: 'client', label: t('consent.client'), children: v.clientName },
                ...(v.clientDomain
                  ? [{ key: 'domain', label: t('consent.clientDomain'), children: v.clientDomain }]
                  : []),
                { key: 'redirect', label: t('consent.redirectHost'), children: v.redirectHost },
                { key: 'resource', label: t('consent.resource'), children: v.resource },
                {
                  key: 'scopes',
                  label: t('consent.scopes'),
                  children: v.scopes.map((s) => <Tag key={s}>{s}</Tag>),
                },
              ]}
            />
            {error && <Alert type="error" showIcon title={error} />}
            <Space>
              <Button type="primary" loading={busy} onClick={() => void decide(true)}>
                {t('consent.approve')}
              </Button>
              <Button disabled={busy} onClick={() => void decide(false)}>
                {t('consent.deny')}
              </Button>
            </Space>
          </Space>
        )}
      </Card>
    </div>
  )
}
