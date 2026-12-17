import { useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  NotificationChannel,
  NotificationKind,
  NotificationPreference,
  NotificationPreferencesOutput,
  NotificationPreferencesSetInput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, PageHeader, tokens } from '@zeokeel/ui'
import { Alert, Card, Skeleton, Switch, Table, Tag, Typography } from 'antd'
import { useState } from 'react'
import { useAction } from '../../shared/useAction.ts'

const PREFS_KEY = ['platform.notification.preferences']
const CHANNELS: readonly NotificationChannel[] = ['email', 'im']

/** 打开或关闭某类通知的一个渠道：preferences.set 只提交这一类（渠道按 email、im 排序）。 */
export function toggleChannel(
  items: readonly NotificationPreference[],
  kind: NotificationKind,
  channel: NotificationChannel,
  on: boolean,
): NotificationPreferencesSetInput {
  const cur = new Set(items.find((p) => p.kind === kind)?.channels ?? [])
  if (on) cur.add(channel)
  else cur.delete(channel)
  return { items: [{ kind, channels: CHANNELS.filter((c) => cur.has(c)) }] }
}

export interface NotificationMatrixProps {
  items: readonly NotificationPreference[]
  onToggle: (kind: NotificationKind, channel: NotificationChannel, on: boolean) => void
  /** 正在保存的单元格（<kind>/<channel>）。 */
  saving?: string | null
}

/** 通知类型 × 渠道矩阵：站内始终开启；邮件、IM 工作通知可逐项开关。 */
export function NotificationMatrix({ items, onToggle, saving }: NotificationMatrixProps) {
  const { t } = useTranslation()
  const kindName = (k: string) => t(`notification.kind.${k}`, { defaultValue: k })
  const cell = (p: NotificationPreference, c: NotificationChannel) => (
    <Switch
      size="small"
      data-channel={c}
      aria-label={`${kindName(p.kind)} · ${t(`notifySettings.${c}`)}`}
      checked={p.channels.includes(c)}
      loading={saving === `${p.kind}/${c}`}
      onChange={(on) => onToggle(p.kind, c, on)}
    />
  )
  return (
    <Table
      rowKey="kind"
      size="middle"
      pagination={false}
      dataSource={[...items]}
      columns={[
        {
          key: 'kind',
          title: t('notifySettings.kind'),
          render: (_: unknown, p: NotificationPreference) => (
            <div>
              <Typography.Text strong>{kindName(p.kind)}</Typography.Text>
              {!p.custom && (
                <Tag data-zk="pref-default" style={{ marginInlineStart: tokens.space[2] }}>
                  {t('notifySettings.default')}
                </Tag>
              )}
              <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
                {t(`notifySettings.hint.${p.kind}`, { defaultValue: '' })}
              </div>
            </div>
          ),
        },
        {
          key: 'inapp',
          title: t('notifySettings.inApp'),
          width: 120,
          render: (_: unknown, p: NotificationPreference) => (
            <Switch
              size="small"
              data-channel="inapp"
              aria-label={`${kindName(p.kind)} · ${t('notifySettings.inApp')}`}
              checked
              disabled
            />
          ),
        },
        ...CHANNELS.map((c) => ({
          key: c,
          title: t(`notifySettings.${c}`),
          width: 140,
          render: (_: unknown, p: NotificationPreference) => cell(p, c),
        })),
      ]}
    />
  )
}

/** /me/notification-settings：通知设置（platform.notification.preferences.*，ADR-093）。切换即保存。 */
export function NotificationSettingsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, message } = useAction()
  const [saving, setSaving] = useState<string | null>(null)
  const q = useQuery({
    queryKey: PREFS_KEY,
    queryFn: ({ signal }) =>
      client.call<NotificationPreferencesOutput>('platform.notification.preferences.get', {}, { signal }),
  })
  const toggle = (kind: NotificationKind, channel: NotificationChannel, on: boolean) => {
    if (!q.data) return
    setSaving(`${kind}/${channel}`)
    void run(async () => {
      const out = await client.call<NotificationPreferencesOutput>('platform.notification.preferences.set', {
        ...toggleChannel(q.data.items, kind, channel, on),
      })
      qc.setQueryData(PREFS_KEY, out)
      void message.success(t('notifySettings.saved'))
    }).finally(() => setSaving(null))
  }
  return (
    <>
      <PageHeader title={t('notifySettings.title')} description={t('notifySettings.intro')} />
      <Card>
        {q.error && <Alert type="error" showIcon title={errorText(t, q.error)} />}
        {q.isPending ? (
          <Skeleton active />
        ) : (
          q.data && <NotificationMatrix items={q.data.items} onToggle={toggle} saving={saving} />
        )}
      </Card>
    </>
  )
}
