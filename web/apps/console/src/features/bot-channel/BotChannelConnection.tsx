import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button } from 'antd'
import { useState } from 'react'
import {
  type ChannelConnectionStatus,
  type ChannelTestResult,
  connectionView,
  type LongConnectionKind,
  pollInterval,
} from './logic.ts'

export interface BotChannelConnectionViewProps {
  kind: LongConnectionKind
  status: ChannelConnectionStatus | undefined
  testing?: boolean
  result?: ChannelTestResult
  /** 读取状态失败的原因（例如没有权限）。 */
  loadError?: string
  /** 正在读取状态。 */
  loading?: boolean
  onTest: () => void
}

/** 渠道连接状态（纯展示）：状态标签、出错原因、"测试连接"按钮与测试结果。 */
export function BotChannelConnectionView({
  kind,
  status,
  testing,
  result,
  loadError,
  loading,
  onTest,
}: BotChannelConnectionViewProps) {
  const { t } = useTranslation()
  const v = connectionView(status)
  // 有测试结果时以测试结果为准，不再重复显示上次记录的出错原因
  const reason = v.state === 'error' && !result ? status?.lastError || t('botChannel.state.errorUnknown') : ''
  if (loadError) {
    return (
      <div
        data-zk="bot-channel-connection"
        data-kind={kind}
        data-state="unknown"
        style={{ display: 'grid', gap: tokens.space[2] }}
      >
        <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center', flexWrap: 'wrap' }}>
          <span style={{ color: cssVar('color.textSecondary') }}>{t('botChannel.connection')}</span>
          <Button size="small" data-action="bot-channel-test" disabled>
            {t('botChannel.test')}
          </Button>
        </div>
        <Alert
          type="warning"
          showIcon
          title={t('botChannel.loadFailed')}
          description={loadError}
          data-zk="bot-channel-load-error"
        />
      </div>
    )
  }
  return (
    <div
      data-zk="bot-channel-connection"
      data-kind={kind}
      data-state={v.state}
      style={{ display: 'grid', gap: tokens.space[2] }}
    >
      <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center', flexWrap: 'wrap' }}>
        <span style={{ color: cssVar('color.textSecondary') }}>{t('botChannel.connection')}</span>
        <StatusTag
          tone={loading ? 'neutral' : v.tone}
          dot
          label={loading ? t('botChannel.state.loading') : t(`botChannel.state.${v.state}`)}
          data-zk="bot-channel-state"
        />
        <Button
          size="small"
          data-action="bot-channel-test"
          loading={testing}
          disabled={loading || v.state === 'off'}
          onClick={onTest}
        >
          {t('botChannel.test')}
        </Button>
      </div>
      {!loading && v.state === 'off' && <div style={hint}>{t('botChannel.hint.off')}</div>}
      {v.state === 'noWorker' && <div style={hint}>{t('botChannel.hint.noWorker')}</div>}
      {v.state === 'pending' && <div style={hint}>{t('botChannel.hint.pending')}</div>}
      {reason && <Alert type="error" showIcon title={reason} data-zk="bot-channel-error" />}
      {result && (
        <Alert
          type={result.ok ? 'success' : 'warning'}
          showIcon
          data-zk="bot-channel-test-result"
          title={result.ok ? t('botChannel.testOk') : t('botChannel.testFailed')}
          description={result.ok ? undefined : result.message}
        />
      )}
    </div>
  )
}

const hint = { color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }

export interface BotChannelConnectionProps {
  botId: string
  /** 渠道 ID；还没保存的渠道不传（显示"未启用"）。 */
  channelId?: string
  kind: LongConnectionKind
}

/**
 * 渠道连接状态（第 23.6.3.1 节）：读 platform.bot.channel.connection.status（连接中时 3 秒刷新），
 * "测试连接"调用 platform.bot.channel.connection.test（最多等 10 秒）。机器人向导的"渠道"一步与详情页引用。
 */
export function BotChannelConnection({ botId, channelId, kind }: BotChannelConnectionProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const [testing, setTesting] = useState(false)
  const [result, setResult] = useState<ChannelTestResult>()
  const key = ['platform.bot.channel.connection.status', botId] as const
  const q = useQuery({
    queryKey: key,
    queryFn: () =>
      client.call<{ channels: ChannelConnectionStatus[] }>('platform.bot.channel.connection.status', { botId }),
    refetchInterval: (query) => {
      const s = query.state.data?.channels.find((c) => c.id === channelId)
      return pollInterval(connectionView(s).state)
    },
  })
  const status = channelId ? q.data?.channels.find((c) => c.id === channelId) : undefined
  const onTest = async () => {
    if (!channelId) return
    setTesting(true)
    setResult(undefined)
    try {
      setResult(await client.call<ChannelTestResult>('platform.bot.channel.connection.test', { channelId }))
    } catch (e) {
      setResult({ ok: false, status: 'error', message: errorText(t, e) })
    } finally {
      setTesting(false)
      await qc.invalidateQueries({ queryKey: key })
    }
  }
  const loadError = q.error ? errorText(t, q.error) : undefined
  return (
    <BotChannelConnectionView
      kind={kind}
      status={status}
      testing={testing}
      result={result}
      loadError={loadError}
      loading={q.isPending && !!channelId}
      onTest={() => void onTest()}
    />
  )
}
