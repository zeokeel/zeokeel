import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, StatusTag } from '@zeokeel/ui'
import { Button, Space, Tag, Timeline, Typography } from 'antd'
import { useState } from 'react'
import { type FormatOptions, formatAt, formatValue } from './format.ts'
import { type HistoryChangeLine, type HistoryItem, labelHistoryValue } from './history.ts'

export interface HistoryTimelineProps {
  items: readonly HistoryItem[]
  /** ID → 显示名（操作人、人员、部门、引用记录，useHistoryLabels）。 */
  names: ReadonlyMap<string, string>
  fmt: FormatOptions
  /** 操作人显示名的兜底（如组织树）；缺省时显示 names 中的名称。 */
  actorName?: (id: string) => string
}

function valueText(c: HistoryChangeLine, v: unknown, names: ReadonlyMap<string, string>, fmt: FormatOptions): string {
  if (v === null || v === undefined || v === '') return '—'
  const lv = labelHistoryValue(c, v, names)
  if (c.meta) return formatValue(c.meta, lv, fmt) || '—'
  return typeof lv === 'object' ? JSON.stringify(lv) : String(lv)
}

function Changes({
  changes,
  names,
  fmt,
  create,
}: {
  changes: readonly HistoryChangeLine[]
  names: ReadonlyMap<string, string>
  fmt: FormatOptions
  create?: boolean
}) {
  return (
    <>
      {changes.map((c) => (
        <Typography.Text key={c.field} data-history-change={c.field}>
          {c.title}：
          {create ? (
            valueText(c, c.new, names, fmt)
          ) : (
            <>
              {valueText(c, c.old, names, fmt)} → {valueText(c, c.new, names, fmt)}
            </>
          )}
        </Typography.Text>
      ))}
    </>
  )
}

function Entry({ h, names, fmt, actorName }: { h: HistoryItem } & Omit<HistoryTimelineProps, 'items'>) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const actor = h.actorId ? (names.get(h.actorId) ?? actorName?.(h.actorId) ?? h.actorId.slice(0, 8)) : undefined
  return (
    <Space orientation="vertical" size={2} data-history-entry={h.kind}>
      <Space size="small" wrap>
        <Typography.Text type="secondary">{formatAt(h.at, fmt)}</Typography.Text>
        {actor && <Typography.Text strong>{actor}</Typography.Text>}
        {h.kind === 'create' ? (
          <Typography.Text>{t('runtime.history.created')}</Typography.Text>
        ) : h.transitionTitle ? (
          <StatusTag tone="processing">{h.transitionTitle}</StatusTag>
        ) : (
          <Tag>{t(`runtime.history.actions.${h.action}`, { defaultValue: h.action })}</Tag>
        )}
      </Space>
      {h.kind === 'create' ? (
        h.changes.length > 0 && (
          <>
            <Button
              type="link"
              size="small"
              style={{ paddingInline: 0 }}
              aria-expanded={open}
              data-action="history-details"
              onClick={() => setOpen((x) => !x)}
            >
              {open ? t('runtime.history.hideDetails') : t('runtime.history.showDetails', { count: h.changes.length })}
            </Button>
            {open && <Changes changes={h.changes} names={names} fmt={fmt} create />}
          </>
        )
      ) : (
        <Changes changes={h.changes} names={names} fmt={fmt} />
      )}
    </Space>
  )
}

/** 记录变更历史时间线（第 12.3.2 节）：新建汇总为一行，可展开字段明细。 */
export function HistoryTimeline({ items, names, fmt, actorName }: HistoryTimelineProps) {
  const { t } = useTranslation()
  if (items.length === 0) return <EmptyState size="compact" illustration="list" title={t('runtime.history.empty')} />
  return (
    <Timeline
      items={items.map((h) => ({
        key: h.id,
        content: <Entry h={h} names={names} fmt={fmt} {...(actorName ? { actorName } : {})} />,
      }))}
    />
  )
}
