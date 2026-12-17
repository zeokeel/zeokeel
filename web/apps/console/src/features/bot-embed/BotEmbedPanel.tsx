import { EyeOutlined, ReloadOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type BotEmbedInfo,
  botEmbedIframe,
  botEmbedKey,
  botEmbedLink,
  getBotEmbed,
  resetBotEmbedKey,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { CopyButton, cssVar, tokens } from '@zeokeel/ui'
import { Alert, Button, Input, Modal, Popconfirm, Segmented, Skeleton, Typography } from 'antd'
import { useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'

const label = {
  color: cssVar('color.textSecondary'),
  fontSize: tokens.font.size.xs,
  marginBottom: tokens.space[1],
} as const
const mono = { fontFamily: tokens.font.familyMono } as const
/** 预览框高度（与嵌入代码的默认高度相近）。 */
const PREVIEW_HEIGHT = 560

export interface BotEmbedPanelViewProps {
  botName: string
  info: BotEmbedInfo
  /** 当前站点地址（平台没有设置对外地址时用它补全链接）。 */
  origin: string
  resetting?: boolean
  onReset: () => void
  onPreview: () => void
}

/** 网页嵌入（纯展示）：访问链接、嵌入代码、预览、重置访问密钥。 */
export function BotEmbedPanelView({ botName, info, origin, resetting, onReset, onPreview }: BotEmbedPanelViewProps) {
  const { t } = useTranslation()
  const link = botEmbedLink(info, origin)
  if (!link) {
    return (
      <div data-zk="bot-embed" data-state="nokey" style={{ marginBottom: tokens.space[3] }}>
        <Typography.Text type="secondary">{t('botEmbed.noKey')}</Typography.Text>
      </div>
    )
  }
  const code = botEmbedIframe(link, botName)
  return (
    <div
      data-zk="bot-embed"
      data-state="ready"
      style={{ display: 'grid', gap: tokens.space[3], marginBottom: tokens.space[3] }}
    >
      {!info.enabled && <Alert type="info" showIcon title={t('botEmbed.channelOff')} />}
      {info.enabled && !info.botEnabled && <Alert type="warning" showIcon title={t('botEmbed.botOff')} />}
      <div>
        <div style={label}>{t('botEmbed.link')}</div>
        <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
          <Input
            readOnly
            value={link}
            style={{ ...mono, flex: '1 1 16em', minWidth: 0 }}
            aria-label={t('botEmbed.link')}
            data-zk="bot-embed-link"
          />
          <CopyButton
            text={link}
            label={t('botEmbed.copyLink')}
            action="bot-embed-copy-link"
            variant="text"
            copiedLabel={t('botEmbed.copied')}
            failedLabel={t('botEmbed.copyFailedShort')}
            resetMs={2000}
          />
          <Button
            size="small"
            icon={<EyeOutlined aria-hidden="true" />}
            onClick={onPreview}
            data-action="bot-embed-preview"
          >
            {t('botEmbed.preview')}
          </Button>
        </div>
      </div>
      <div>
        <div
          style={{
            ...label,
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            gap: tokens.space[2],
          }}
        >
          <span>{t('botEmbed.code')}</span>
          <CopyButton
            text={code}
            label={t('botEmbed.copyCode')}
            action="bot-embed-copy-code"
            variant="text"
            copiedLabel={t('botEmbed.copied')}
            failedLabel={t('botEmbed.copyFailedShort')}
            resetMs={2000}
          />
        </div>
        <Input.TextArea
          readOnly
          value={code}
          autoSize={{ minRows: 2, maxRows: 4 }}
          style={mono}
          aria-label={t('botEmbed.code')}
          data-zk="bot-embed-code"
        />
        <Typography.Paragraph
          type="secondary"
          style={{ fontSize: tokens.font.size.xs, margin: `${tokens.space[1]}px 0 0` }}
        >
          {t('botEmbed.codeHint')}
        </Typography.Paragraph>
      </div>
      <Typography.Paragraph type="secondary" style={{ fontSize: tokens.font.size.xs, margin: 0 }}>
        {t('botEmbed.visitorNote')}
      </Typography.Paragraph>
      <div>
        <Popconfirm
          title={t('botEmbed.resetTitle')}
          description={<div style={{ maxWidth: 280 }}>{t('botEmbed.resetConfirm')}</div>}
          okText={t('botEmbed.resetOk')}
          cancelText={t('botEmbed.cancel')}
          okButtonProps={{ danger: true }}
          onConfirm={onReset}
        >
          <Button
            size="small"
            danger
            icon={<ReloadOutlined aria-hidden="true" />}
            loading={resetting}
            data-action="bot-embed-reset"
          >
            {t('botEmbed.reset')}
          </Button>
        </Popconfirm>
      </div>
    </div>
  )
}

/** 预览：在弹窗里打开嵌入页（同源路径），可切换手机 / 电脑宽度。 */
function PreviewModal({
  path,
  open,
  onClose,
  title,
}: {
  path: string
  open: boolean
  onClose: () => void
  title: string
}) {
  const { t } = useTranslation()
  const [width, setWidth] = useState<'mobile' | 'desktop'>('mobile')
  const w = width === 'mobile' ? 375 : 720
  return (
    <Modal
      open={open}
      onCancel={onClose}
      footer={null}
      title={t('botEmbed.previewTitle', { name: title })}
      width={w + 48}
      destroyOnHidden
      data-zk="bot-embed-preview"
    >
      <div
        style={{
          display: 'flex',
          justifyContent: 'space-between',
          alignItems: 'center',
          gap: tokens.space[2],
          marginBottom: tokens.space[3],
          flexWrap: 'wrap',
        }}
      >
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {t('botEmbed.previewHint')}
        </Typography.Text>
        <Segmented
          size="small"
          value={width}
          onChange={(v) => setWidth(v as 'mobile' | 'desktop')}
          options={[
            { value: 'mobile', label: t('botEmbed.mobile') },
            { value: 'desktop', label: t('botEmbed.desktop') },
          ]}
        />
      </div>
      <iframe
        src={path}
        title={title}
        style={{
          width: '100%',
          maxWidth: w,
          height: PREVIEW_HEIGHT,
          border: `solid ${cssVar('color.border')}`,
          borderWidth: 1,
          borderRadius: tokens.radius.card,
          display: 'block',
          margin: '0 auto',
        }}
      />
    </Modal>
  )
}

/** 网页嵌入面板：读 platform.bot.embed.get，重置调用 platform.bot.embed.reset。挂在机器人「渠道」的网页卡片里。 */
export function BotEmbedPanel({
  botId,
  botName,
  channelUpdatedAt,
}: {
  botId: string
  botName: string
  channelUpdatedAt?: string
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [preview, setPreview] = useState(false)
  // 渠道保存后（updatedAt 变化）重新读取：启用网页渠道时才生成访问密钥
  const key = [...botEmbedKey(botId), channelUpdatedAt ?? ''] as const
  const q = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => getBotEmbed(client, botId, { signal }),
  })
  if (q.isPending) return <Skeleton active paragraph={{ rows: 2 }} title={false} />
  if (q.error || !q.data) {
    return <Alert type="warning" showIcon title={t('botEmbed.loadFailed')} style={{ marginBottom: tokens.space[3] }} />
  }
  const info = q.data
  const onReset = () =>
    run(async () => {
      const next = await resetBotEmbedKey(client, botId, idem())
      qc.setQueryData(key, next)
      void message.success(t('botEmbed.resetDone'))
    })
  return (
    <>
      <BotEmbedPanelView
        botName={botName}
        info={info}
        origin={window.location.origin}
        resetting={busy}
        onReset={() => void onReset()}
        onPreview={() => setPreview(true)}
      />
      {info.path && <PreviewModal path={info.path} open={preview} onClose={() => setPreview(false)} title={botName} />}
    </>
  )
}
