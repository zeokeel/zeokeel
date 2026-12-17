import type { SLAItem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { slaDuration, slaTime, slaView } from '@zeokeel/renderer'
import { StatusTag } from '@zeokeel/ui'
import { List } from 'antd-mobile'

/** 移动端记录详情的服务时限卡片（ADR-091，与桌面端 SlaList 同一显示规则）：每个时限一行。 */
export function SlaCard({ items, timeZone }: { items: SLAItem[]; timeZone: string }) {
  const { t } = useTranslation()
  if (items.length === 0) return null
  const dur = (s: number) => {
    const d = slaDuration(s)
    return t(d.key, d.values)
  }
  return (
    <List header={t('sla.title')} mode="card" data-zk="sla-panel">
      {items.map((it) => {
        const v = slaView(it)
        let line = ''
        if (v.line === 'remaining') line = t('sla.remaining', { time: dur(v.seconds) })
        else if (v.line === 'overdue') line = t('sla.overdue', { time: dur(v.seconds) })
        else if (v.line === 'finishedAt' && it.stoppedAt)
          line = t('sla.finishedAt', { time: slaTime(it.stoppedAt, timeZone) })
        else if (v.line === 'breachedAt' && it.breachedAt)
          line = t('sla.breachedAt', { time: slaTime(it.breachedAt, timeZone) })
        const desc = [
          line,
          it.status === 'running' && it.dueAt ? t('sla.due', { time: slaTime(it.dueAt, timeZone) }) : '',
          it.status === 'paused' ? t('sla.pausedHint') : '',
        ]
          .filter(Boolean)
          .join(' · ')
        return (
          <List.Item
            key={it.name}
            data-sla={it.name}
            data-sla-status={it.status}
            description={desc || undefined}
            extra={
              <StatusTag tone={v.tone === 'default' ? 'neutral' : v.tone}>{t(`sla.status.${it.status}`)}</StatusTag>
            }
          >
            {it.title}
          </List.Item>
        )
      })}
      <List.Item>
        <span className="m-hint">{t('sla.workTimeHint')}</span>
      </List.Item>
    </List>
  )
}
