import { useQuery } from '@tanstack/react-query'
import type { SLAGetOutput, SLAItem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { StatusTag } from '@zeokeel/ui'
import { Card, Flex, Typography } from 'antd'
import { useApiClient } from './context.tsx'
import { capabilityId } from './data.ts'
import type { FormatOptions } from './format.ts'
import { slaDuration, slaTime, slaView } from './sla.ts'
import { useFormatOptions } from './useFormat.ts'

/** 服务时限列表（纯展示）：状态标签、剩余或超出的工作时间、截止时间。 */
export function SlaList({ items, fmt }: { items: SLAItem[]; fmt: FormatOptions }) {
  const { t } = useTranslation()
  const dur = (s: number) => {
    const d = slaDuration(s)
    return t(d.key, d.values)
  }
  return (
    <Flex vertical gap={8}>
      {items.map((it) => {
        const v = slaView(it)
        let line = ''
        if (v.line === 'remaining') line = t('sla.remaining', { time: dur(v.seconds) })
        else if (v.line === 'overdue') line = t('sla.overdue', { time: dur(v.seconds) })
        else if (v.line === 'finishedAt' && it.stoppedAt)
          line = t('sla.finishedAt', { time: slaTime(it.stoppedAt, fmt.timeZone) })
        else if (v.line === 'breachedAt' && it.breachedAt)
          line = t('sla.breachedAt', { time: slaTime(it.breachedAt, fmt.timeZone) })
        return (
          <Flex key={it.name} data-sla={it.name} data-sla-status={it.status} align="center" gap={12} wrap>
            <Typography.Text strong style={{ minWidth: 96 }}>
              {it.title}
            </Typography.Text>
            <StatusTag tone={v.tone === 'default' ? 'neutral' : v.tone}>{t(`sla.status.${it.status}`)}</StatusTag>
            {line && (
              <Typography.Text type={v.tone === 'error' ? 'danger' : v.tone === 'warning' ? 'warning' : undefined}>
                {line}
              </Typography.Text>
            )}
            {it.status === 'running' && it.dueAt && (
              <Typography.Text type="secondary">
                {t('sla.due', { time: slaTime(it.dueAt, fmt.timeZone) })}
              </Typography.Text>
            )}
            {it.status === 'paused' && <Typography.Text type="secondary">{t('sla.pausedHint')}</Typography.Text>}
          </Flex>
        )
      })}
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {t('sla.workTimeHint')}
      </Typography.Text>
    </Flex>
  )
}

/** 记录详情的服务时限区块（ADR-091）：调用 <app>.sla.get；记录版本变化或每分钟刷新。 */
export function SlaSection({
  app,
  object,
  id,
  version,
}: {
  app: string
  object: string
  id: string
  version?: unknown
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const fmt = useFormatOptions()
  const q = useQuery({
    queryKey: ['sla', app, object, id, version],
    queryFn: ({ signal }) => client.call<SLAGetOutput>(capabilityId(app, 'sla', 'get'), { object, id }, { signal }),
    refetchInterval: 60_000,
  })
  if (!q.data?.items.length) return null
  return (
    <Card size="small" title={t('sla.title')} data-zk="sla-panel">
      <SlaList items={q.data.items} fmt={fmt} />
    </Card>
  )
}
