import { useQuery, useQueryClient } from '@tanstack/react-query'
import { NOTIFY_CHANNELS_KEY, type SettingsGetOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Form, Input, Select, Space, Typography } from 'antd'
import { useEffect, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import {
  CHANNEL_TYPES,
  type ChannelDraft,
  type ChannelError,
  channelDrafts,
  channelsValue,
  emptyChannel,
  NOTIFY_KINDS,
  supportsSecret,
  validateChannels,
} from './notifyChannels.ts'

export interface NotifyChannelsEditorProps {
  drafts: ChannelDraft[]
  errors: ChannelError[]
  onChange: (drafts: ChannelDraft[]) => void
}

/** 字段错误（放在 extra 中，服务端渲染与无动画时也可见）。 */
function FieldError({ text }: { text: string | undefined }) {
  return text ? <Typography.Text type="danger">{text}</Typography.Text> : null
}

/** 通知渠道列表的编辑（无状态）。密钥只能写入：已保存时显示 *** 占位，留空沿用（第 15.1.2 节）。 */
export function NotifyChannelsEditor({ drafts, errors, onChange }: NotifyChannelsEditorProps) {
  const { t } = useTranslation()
  const set = (i: number, patch: Partial<ChannelDraft>) =>
    onChange(drafts.map((d, j) => (j === i ? { ...d, ...patch } : d)))
  const errOf = (i: number, field: ChannelError['field']) => {
    const e = errors.find((x) => x.index === i && x.field === field)
    return e ? t(`notifyChannels.error.${e.reason}`) : undefined
  }
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {drafts.length === 0 ? (
        <EmptyState
          illustration="channel"
          title={t('notifyChannels.empty')}
          action={
            <Button data-action="add-channel" onClick={() => onChange([emptyChannel()])}>
              {t('notifyChannels.add')}
            </Button>
          }
        />
      ) : (
        <>
          {drafts.map((d, i) => {
            const keep = d.hasSecret && d.savedName === d.name.trim()
            return (
              // biome-ignore lint/suspicious/noArrayIndexKey: 渠道没有稳定 ID，名称可编辑
              <Card key={i} size="small" data-channel={i}>
                <Form layout="vertical" component="div">
                  <Space wrap align="start">
                    <Form.Item
                      label={t('notifyChannels.name')}
                      validateStatus={errOf(i, 'name') ? 'error' : undefined}
                      extra={<FieldError text={errOf(i, 'name')} />}
                    >
                      <Input
                        aria-label={t('notifyChannels.name')}
                        value={d.name}
                        maxLength={64}
                        onChange={(e) => set(i, { name: e.target.value })}
                      />
                    </Form.Item>
                    <Form.Item label={t('notifyChannels.type')}>
                      <Select
                        aria-label={t('notifyChannels.type')}
                        style={{ width: tokens.control.width.sm }}
                        value={d.type}
                        options={CHANNEL_TYPES.map((v) => ({ value: v, label: t(`notifyChannels.typeName.${v}`) }))}
                        onChange={(type) => set(i, { type })}
                      />
                    </Form.Item>
                    <Form.Item label={t('notifyChannels.kinds')}>
                      <Select
                        aria-label={t('notifyChannels.kinds')}
                        mode="multiple"
                        style={{ minWidth: 220 }}
                        placeholder={t('notifyChannels.kindsAll')}
                        value={d.kinds}
                        options={NOTIFY_KINDS.map((v) => ({ value: v, label: t(`notifyChannels.kindName.${v}`) }))}
                        onChange={(kinds) => set(i, { kinds })}
                      />
                    </Form.Item>
                  </Space>
                  <Form.Item
                    label={t('notifyChannels.url')}
                    validateStatus={errOf(i, 'url') ? 'error' : undefined}
                    extra={<FieldError text={errOf(i, 'url')} />}
                  >
                    <Input
                      aria-label={t('notifyChannels.url')}
                      value={d.url}
                      onChange={(e) => set(i, { url: e.target.value })}
                    />
                  </Form.Item>
                  {supportsSecret(d.type) && (
                    <Form.Item
                      label={t('notifyChannels.secret')}
                      extra={keep ? t('notifyChannels.secretKeep') : undefined}
                    >
                      <Input.Password
                        aria-label={t('notifyChannels.secret')}
                        data-field="secret"
                        autoComplete="new-password"
                        placeholder={keep ? '***' : undefined}
                        value={d.secret}
                        onChange={(e) => set(i, { secret: e.target.value })}
                      />
                    </Form.Item>
                  )}
                  <Button danger onClick={() => onChange(drafts.filter((_, j) => j !== i))}>
                    {t('notifyChannels.remove')}
                  </Button>
                </Form>
              </Card>
            )
          })}
          <Button data-action="add-channel" onClick={() => onChange([...drafts, emptyChannel()])}>
            {t('notifyChannels.add')}
          </Button>
        </>
      )}
    </Space>
  )
}

/** 平台设置页中的通知渠道（platform.settings.get / update 的 notify.channels）。 */
export function NotifyChannelsCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const q = useQuery({
    queryKey: ['platform.settings.get', NOTIFY_CHANNELS_KEY],
    queryFn: ({ signal }) =>
      client.call<SettingsGetOutput>('platform.settings.get', { keys: [NOTIFY_CHANNELS_KEY] }, { signal }),
  })
  const [drafts, setDrafts] = useState<ChannelDraft[]>([])
  const [errors, setErrors] = useState<ChannelError[]>([])
  useEffect(() => {
    if (q.data) setDrafts(channelDrafts(q.data.settings[NOTIFY_CHANNELS_KEY]))
  }, [q.data])
  const save = () => {
    const errs = validateChannels(drafts)
    setErrors(errs)
    if (errs.length > 0) return
    void run(async () => {
      await client.call('platform.settings.update', { key: NOTIFY_CHANNELS_KEY, value: channelsValue(drafts) }, idem())
      void message.success(t('admin.saved'))
      await qc.invalidateQueries({ queryKey: ['platform.settings.get'] })
    })
  }
  return (
    <Card
      title={t('notifyChannels.title')}
      loading={q.isPending}
      extra={
        // 没有已保存的渠道、也没有正在添加的渠道时不显示 "保存"
        (drafts.length > 0 || channelDrafts(q.data?.settings[NOTIFY_CHANNELS_KEY]).length > 0) && (
          <Button type="primary" loading={busy} onClick={save} data-action="save-channels">
            {t('common.save')}
          </Button>
        )
      }
    >
      {q.error && <Alert type="error" showIcon title={errorText(t, q.error)} />}
      <Typography.Paragraph type="secondary">{t('notifyChannels.description')}</Typography.Paragraph>
      <NotifyChannelsEditor
        drafts={drafts}
        errors={errors}
        onChange={(d) => {
          setErrors([])
          setDrafts(d)
        }}
      />
    </Card>
  )
}
