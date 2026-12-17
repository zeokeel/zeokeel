import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Result, Space, Spin } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { useLocation } from 'react-router'
import { idem } from '../../shared/useAction.ts'
import { authMessage, callbackParams } from './mcpAuth.ts'

const MY_CONNECTIONS = '/me/mcp-connections'

/**
 * /federation/mcp-callback：自定义连接的登录授权回调（第 23.5.6.1 节，ADR-378、ADR-379）。
 * 以 {state, code}（或对方返回的 error）调用 mine.auth.finish；在授权弹窗里时通知原页面并自动关闭，
 * 否则（被拦截后在新标签页打开的）显示结果与 "关闭这个页面"。
 */
export function McpCallbackPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const location = useLocation()
  const started = useRef(false)
  const [state, setState] = useState<{ phase: 'working' | 'done' | 'failed'; error?: string }>({ phase: 'working' })
  useEffect(() => {
    if (started.current) return
    started.current = true
    const p = callbackParams(location.search)
    const notify = (status: 'done' | 'failed') => {
      try {
        if (window.opener && !window.opener.closed) {
          window.opener.postMessage(authMessage(status), window.location.origin)
          if (status === 'done') window.setTimeout(() => window.close(), 600)
        }
      } catch {
        // 原页面已不在或跨源：留在本页显示结果
      }
    }
    if (!p) {
      setState({ phase: 'failed', error: t('myMcp.auth.expired') })
      return
    }
    client
      .call<{ status: 'done' | 'failed'; error?: string }>('platform.federation.mine.auth.finish', p, idem())
      .then((r) => {
        setState(r.status === 'done' ? { phase: 'done' } : { phase: 'failed', ...(r.error ? { error: r.error } : {}) })
        notify(r.status)
      })
      .catch((e: unknown) => {
        setState({ phase: 'failed', error: errorText(t, e) })
        notify('failed')
      })
  }, [client, location.search, t])
  const closeSelf = () => {
    window.close()
    // 不是脚本打开的窗口不能被关闭：回到我的连接
    window.setTimeout(() => window.location.assign(MY_CONNECTIONS), 300)
  }
  return (
    <Card
      title={t('myMcp.callback.title')}
      style={{ maxWidth: 520, marginBlock: tokens.space[16], marginInline: 'auto' }}
      data-zk="my-mcp-callback"
    >
      {state.phase === 'working' && (
        <Space>
          <Spin size="small" />
          {t('myMcp.callback.working')}
        </Space>
      )}
      {state.phase === 'done' && (
        <Result
          status="success"
          title={t('myMcp.callback.done')}
          subTitle={t('myMcp.callback.doneHint')}
          extra={
            <Button type="primary" data-action="my-mcp-callback-close" onClick={closeSelf}>
              {t('myMcp.callback.close')}
            </Button>
          }
        />
      )}
      {state.phase === 'failed' && (
        <Space orientation="vertical" style={{ width: '100%' }} data-zk="my-mcp-callback-failed">
          <Alert type="error" showIcon title={t('myMcp.callback.failed')} description={state.error} />
          <Space wrap>
            <Button type="primary" onClick={closeSelf}>
              {t('myMcp.callback.close')}
            </Button>
            <Button href={MY_CONNECTIONS}>{t('myMcp.callback.back')}</Button>
          </Space>
        </Space>
      )}
    </Card>
  )
}
