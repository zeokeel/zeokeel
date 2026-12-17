import { useQuery } from '@tanstack/react-query'
import { type BotMpInfo, botMpKey, getBotMp } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { CopyButton, cssVar, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Input, Skeleton } from 'antd'
import { mpStatusView, type SavedChannelState } from './logic.ts'

const label = {
  color: cssVar('color.textSecondary'),
  fontSize: tokens.font.size.xs,
  marginBottom: tokens.space[1],
} as const
const hint = { color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs } as const

export interface BotMpPanelViewProps {
  info?: BotMpInfo
  channel: SavedChannelState | undefined
  loadError?: string
}

/** 服务号（纯展示）：公网要求、连通状态与原因、服务器地址、令牌与密钥的填写说明。 */
export function BotMpPanelView({ info, channel, loadError }: BotMpPanelViewProps) {
  const { t } = useTranslation()
  if (loadError || !info) {
    return (
      <Alert
        type="warning"
        showIcon
        title={t('botEmbed.mp.loadFailed')}
        style={{ marginBottom: tokens.space[3] }}
        data-zk="bot-mp"
      />
    )
  }
  const v = mpStatusView(info.problem, channel)
  const reason =
    v.state === 'unreachable'
      ? info.problem
      : v.state === 'error'
        ? channel?.lastError || t('botEmbed.mp.errorUnknown')
        : ''
  const terms = ['token', 'aesKey', 'mode', 'ip'] as const
  return (
    <div
      data-zk="bot-mp"
      data-state={v.state}
      style={{ display: 'grid', gap: tokens.space[3], marginBottom: tokens.space[3] }}
    >
      <Alert type="info" showIcon title={t('botEmbed.mp.publicTitle')} description={t('botEmbed.mp.publicText')} />
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
        <span style={{ color: cssVar('color.textSecondary') }}>{t('botEmbed.mp.status')}</span>
        <StatusTag tone={v.tone} dot label={t(`botEmbed.mp.state.${v.state}`)} data-zk="bot-mp-state" />
      </div>
      {v.state === 'waiting' && <div style={hint}>{t('botEmbed.mp.hint.waiting')}</div>}
      {v.state === 'connected' && <div style={hint}>{t('botEmbed.mp.hint.connected')}</div>}
      {v.state === 'off' && <div style={hint}>{t('botEmbed.mp.hint.off')}</div>}
      {reason && (
        <Alert
          type={v.state === 'unreachable' ? 'warning' : 'error'}
          showIcon
          title={reason}
          data-zk="bot-mp-reason"
          description={v.state === 'unreachable' ? t('botEmbed.mp.unreachableHelp') : undefined}
        />
      )}
      <div>
        <div style={label}>{t('botEmbed.mp.url')}</div>
        <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
          <Input
            readOnly
            value={info.callbackUrl || info.callbackPath}
            style={{ fontFamily: tokens.font.familyMono, flex: '1 1 16em', minWidth: 0 }}
            aria-label={t('botEmbed.mp.url')}
            data-zk="bot-mp-url"
          />
          <CopyButton
            text={info.callbackUrl || info.callbackPath}
            label={t('botEmbed.mp.copy')}
            action="bot-mp-copy"
            variant="text"
            copiedLabel={t('botEmbed.copied')}
            failedLabel={t('botEmbed.copyFailedShort')}
            resetMs={2000}
          />
        </div>
        <div style={{ ...hint, marginTop: tokens.space[1] }}>{t('botEmbed.mp.urlHint')}</div>
      </div>
      <dl style={{ margin: 0, display: 'grid', gap: tokens.space[2] }} data-zk="bot-mp-terms">
        {terms.map((k) => (
          <div key={k}>
            <dt style={{ fontWeight: tokens.font.weight.medium }}>{t(`botEmbed.mp.terms.${k}.title`)}</dt>
            <dd style={{ ...hint, margin: 0 }}>{t(`botEmbed.mp.terms.${k}.text`)}</dd>
          </div>
        ))}
      </dl>
    </div>
  )
}

/** 服务号面板：读 platform.bot.mp.get（服务器地址与公网检查），状态取渠道保存的状态。挂在机器人「渠道」的服务号卡片里。 */
export function BotMpPanel({ botId, channel }: { botId: string; channel: SavedChannelState | undefined }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: botMpKey(botId),
    queryFn: ({ signal }) => getBotMp(client, botId, { signal }),
    // 等待微信验证时刷新渠道状态由详情页负责；这里只读一次地址与检查结果
  })
  if (q.isPending) return <Skeleton active paragraph={{ rows: 2 }} title={false} />
  return (
    <BotMpPanelView info={q.data} channel={channel} loadError={q.error ? t('botEmbed.mp.loadFailed') : undefined} />
  )
}
