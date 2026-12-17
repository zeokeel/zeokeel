import { useTranslation } from '@zeokeel/i18n'
import { cssVar, tokens } from '@zeokeel/ui'
import { Typography } from 'antd'
import { CHANNEL_GUIDES, type LongConnectionKind } from './logic.ts'

export interface BotChannelGuideProps {
  kind: LongConnectionKind
  /** 可选：替换默认步骤（例如后端渠道定义里的 steps）。 */
  steps?: readonly string[]
}

/** 在钉钉 / 飞书 / 企业微信后台要做的事与需要的权限点（第 23.6.3.1 节）。 */
export function BotChannelGuide({ kind, steps }: BotChannelGuideProps) {
  const { t } = useTranslation()
  const g = CHANNEL_GUIDES[kind]
  const items = steps?.length ? steps : g.steps.map((s) => t(`botChannel.guide.${kind}.${s}`))
  return (
    <div data-zk="bot-channel-guide" data-kind={kind} style={{ display: 'grid', gap: tokens.space[2] }}>
      <Typography.Text strong>{t('botChannel.guide.title', { name: t(`botChannel.kind.${kind}`) })}</Typography.Text>
      <ol style={{ margin: 0, paddingInlineStart: tokens.space[5] }}>
        {items.map((s) => (
          <li key={s} style={{ marginBottom: tokens.space[1] }}>
            {s}
          </li>
        ))}
      </ol>
      <div>
        <Typography.Text type="secondary">{t('botChannel.guide.needs')}</Typography.Text>
        <div style={{ display: 'flex', gap: tokens.space[1], flexWrap: 'wrap', marginTop: tokens.space[1] }}>
          {g.needs.map((n) => (
            <Typography.Text key={n} code style={{ wordBreak: 'break-all' }}>
              {n}
            </Typography.Text>
          ))}
        </div>
      </div>
      <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
        {t(`botChannel.guide.${kind}.note`)}
      </div>
    </div>
  )
}
