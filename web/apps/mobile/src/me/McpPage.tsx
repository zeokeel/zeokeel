// /me/mcp：手机端 "我的 MCP 连接"（第 10.14.10 节；U14，ADR-370）：查看本人接入的 MCP 连接并启用 / 停用。
// 添加、修改地址与令牌、测试连接在电脑上（少打字、少配置）；连接出错只给业务说明，不显示原始错误。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, StatusTag, tokens } from '@zeokeel/ui'
import { List, Switch, Toast } from 'antd-mobile'
import { useState } from 'react'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'

interface McpServer {
  id: string
  title: string
  url: string
  enabled: boolean
  toolCount: number
  lastError?: string | null
  /** 登录授权已过期（ADR-380）：手机上只提示，在电脑上重新授权。 */
  needsReauth?: boolean
}
interface McpList {
  allowed: boolean
  max: number
  servers: McpServer[]
}

/** 与桌面端 "我的 MCP 连接" 共用缓存键（platform.federation.mine.list）。 */
export const MOBILE_MCP_KEY = ['platform.federation.mine.list'] as const

function host(url: string): string {
  try {
    return new URL(url).host
  } catch {
    return url
  }
}

export function MobileMcpPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const [busy, setBusy] = useState<string | undefined>()
  const q = useQuery({
    queryKey: MOBILE_MCP_KEY,
    queryFn: ({ signal }) => client.call<McpList>('platform.federation.mine.list', {}, { signal }),
  })
  const toggle = async (s: McpServer, on: boolean) => {
    setBusy(s.id)
    qc.setQueryData<McpList>(MOBILE_MCP_KEY, (old) =>
      old ? { ...old, servers: old.servers.map((x) => (x.id === s.id ? { ...x, enabled: on } : x)) } : old,
    )
    try {
      await client.call('platform.federation.mine.update', { id: s.id, enabled: on }, idem())
      Toast.show({ icon: 'success', content: t(on ? 'mobileMe.mcpEnabled' : 'mobileMe.mcpDisabled') })
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
    } finally {
      setBusy(undefined)
      await qc.invalidateQueries({ queryKey: MOBILE_MCP_KEY })
    }
  }
  const data = q.data
  return (
    <Page title={t('mobileMe.mcp')}>
      <div data-zk="m-mcp">
        <div className="m-pad" style={{ color: 'var(--adm-color-weak)' }}>
          {t('mobileMe.mcpIntro')}
        </div>
        {data && !data.allowed && (
          <div className="m-pad" data-zk="m-mcp-not-allowed" style={{ color: 'var(--adm-color-warning)' }}>
            {t('mobileMe.mcpNotAllowed')}
          </div>
        )}
        {q.error && !data ? (
          <ErrorView error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending || !data ? (
          <Loading />
        ) : data.servers.length === 0 ? (
          <EmptyState illustration="inbox" size="compact" title={t('mobileMe.mcpEmpty')} />
        ) : (
          <List>
            {data.servers.map((s) => (
              <List.Item
                key={s.id}
                data-zk="m-mcp-row"
                description={
                  <span style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
                    <span style={{ overflowWrap: 'anywhere' }}>{host(s.url)}</span>
                    <span
                      style={{ display: 'inline-flex', gap: tokens.space[2], flexWrap: 'wrap', alignItems: 'center' }}
                    >
                      <StatusTag tone={s.enabled ? 'success' : 'neutral'}>
                        {t(s.enabled ? 'mobileMe.mcpOn' : 'mobileMe.mcpOff')}
                      </StatusTag>
                      <span>{t('mobileMe.mcpTools', { count: s.toolCount })}</span>
                    </span>
                    {s.needsReauth ? (
                      <span data-zk="m-mcp-reauth" style={{ color: 'var(--adm-color-warning)' }}>
                        {t('mobileMe.mcpReauth')}
                      </span>
                    ) : (
                      s.lastError && (
                        <span style={{ color: 'var(--adm-color-warning)' }}>{t('mobileMe.mcpBroken')}</span>
                      )
                    )}
                  </span>
                }
                extra={
                  <Switch
                    checked={s.enabled}
                    loading={busy === s.id}
                    disabled={!data.allowed && !s.enabled}
                    data-action="m-mcp-toggle"
                    aria-label={s.title}
                    onChange={(v) => void toggle(s, v)}
                  />
                }
              >
                {s.title}
              </List.Item>
            ))}
          </List>
        )}
      </div>
    </Page>
  )
}
