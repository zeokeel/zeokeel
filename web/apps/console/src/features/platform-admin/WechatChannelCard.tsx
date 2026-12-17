// /admin/assistant「微信 ClawBot」卡片（第 21.12.5 节，ADR-306）：开启渠道、绑定人数、出网前提、高级接口地址。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { getWechatAdmin, setWechatAdmin, WECHAT_ADMIN_KEY, type WechatAdminView } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, errorText, formatCount, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Card, Collapse, Input, Skeleton, Switch } from 'antd'
import { type CSSProperties, useEffect, useState } from 'react'
import { idem } from '../../shared/useAction.ts'

const hint: CSSProperties = { fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }

export function WechatChannelCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [busy, setBusy] = useState(false)
  const q = useQuery({ queryKey: WECHAT_ADMIN_KEY, queryFn: ({ signal }) => getWechatAdmin(client, { signal }) })
  const save = async (input: { enabled?: boolean; baseUrl?: string }) => {
    setBusy(true)
    try {
      qc.setQueryData(WECHAT_ADMIN_KEY, await setWechatAdmin(client, input, idem()))
      void message.success(t('wechatChannel.saved'))
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  if (q.isPending) {
    return (
      <Card title={t('wechatChannel.title')}>
        <Skeleton active />
      </Card>
    )
  }
  if (q.isError) {
    return (
      <Card title={t('wechatChannel.title')}>
        <ErrorState error={q.error} onRetry={() => void q.refetch()} size="compact" />
      </Card>
    )
  }
  return (
    <WechatChannelView
      data={q.data}
      busy={busy}
      onToggle={(enabled) => void save({ enabled })}
      onSaveBaseUrl={(baseUrl) => void save({ baseUrl })}
    />
  )
}

export function WechatChannelView({
  data,
  busy,
  onToggle,
  onSaveBaseUrl,
}: {
  data: WechatAdminView
  busy: boolean
  onToggle: (enabled: boolean) => void
  onSaveBaseUrl: (baseUrl: string) => void
}) {
  const { t } = useTranslation()
  const [base, setBase] = useState(data.baseUrl)
  useEffect(() => setBase(data.baseUrl), [data.baseUrl])
  const stat = (labelText: string, v: number, zk: string, warn?: boolean) => (
    <div data-zk={zk} style={{ minWidth: 110 }}>
      <div style={hint}>{labelText}</div>
      <div
        style={{
          fontSize: tokens.font.size.xl,
          fontWeight: tokens.font.weight.semibold,
          color: warn && v > 0 ? cssVar('color.warning') : undefined,
        }}
      >
        {formatCount(v)}
      </div>
    </div>
  )
  return (
    <Card data-zk="wechat-channel" title={t('wechatChannel.title')}>
      <p style={{ marginTop: 0, color: cssVar('color.textSecondary') }}>{t('wechatChannel.desc')}</p>
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], marginBottom: tokens.space[2] }}>
        <Switch
          data-action="wechat-channel-toggle"
          aria-labelledby="wechat-channel-toggle-label"
          checked={data.enabled}
          loading={busy}
          onChange={onToggle}
        />
        <span id="wechat-channel-toggle-label">{t('wechatChannel.enable')}</span>
      </div>
      <p style={hint}>{data.enabled ? t('wechatChannel.disableHint') : t('wechatChannel.requirement')}</p>
      {data.enabled && data.available === false && (
        <Alert
          type="warning"
          showIcon
          title={t('wechatChannel.unavailable')}
          style={{ marginBottom: tokens.space[3] }}
        />
      )}
      <div style={{ display: 'flex', gap: tokens.space[6], flexWrap: 'wrap', marginBlock: tokens.space[3] }}>
        {stat(t('wechatChannel.statActive'), data.counts.active, 'wechat-stat-active')}
        {stat(t('wechatChannel.statPending'), data.counts.pending, 'wechat-stat-pending')}
        {stat(t('wechatChannel.statProblem'), data.counts.problem, 'wechat-stat-problem', true)}
      </div>
      {data.enabled && <p style={hint}>{t('wechatChannel.requirement')}</p>}
      <Collapse
        ghost
        size="small"
        items={[
          {
            key: 'adv',
            label: t('wechatChannel.advanced'),
            children: (
              <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
                <span style={hint}>{t('wechatChannel.baseUrlHint')}</span>
                <div style={{ display: 'flex', gap: tokens.space[2] }}>
                  <Input
                    aria-label={t('wechatChannel.baseUrl')}
                    data-zk="wechat-base-url"
                    value={base}
                    placeholder={data.defaultBaseUrl}
                    onChange={(e) => setBase(e.target.value)}
                  />
                  <Button
                    data-action="wechat-base-url-save"
                    disabled={busy || base.trim() === data.baseUrl}
                    onClick={() => onSaveBaseUrl(base.trim())}
                  >
                    {t('wechatChannel.save')}
                  </Button>
                </div>
              </div>
            ),
          },
        ]}
      />
    </Card>
  )
}
