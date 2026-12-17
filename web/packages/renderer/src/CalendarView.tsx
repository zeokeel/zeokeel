import { useTranslation } from '@zeokeel/i18n'
import { cssVar, hairline, px, tokens, ZkLeftIcon, ZkRightIcon } from '@zeokeel/ui'
import { Button, Segmented, Space, Typography } from 'antd'
import { type CalendarEvent, type CalendarMode, eventsOn, monthGrid, weekDays } from './calendar.ts'
import { localToday } from './date.ts'

export interface CalendarViewProps {
  mode: CalendarMode
  /** 当前日期 YYYY-MM-DD。 */
  anchor: string
  events: readonly CalendarEvent[]
  onModeChange: (m: CalendarMode) => void
  /** -1 上一页、1 下一页、0 今天。 */
  onNavigate: (n: -1 | 0 | 1) => void
  onOpen?: (id: string) => void
  /** 今天 YYYY-MM-DD（高亮）；缺省取本地日期。 */
  today?: string
}

const utcDate = (day: string) => new Date(`${day}T00:00:00Z`)

/** 星期名（周一开头，按 locale）。 */
export function weekdayNames(locale: string): string[] {
  const f = new Intl.DateTimeFormat(locale, { weekday: 'short', timeZone: 'UTC' })
  // 2024-01-01 是周一
  return Array.from({ length: 7 }, (_, i) => f.format(new Date(Date.UTC(2024, 0, 1 + i))))
}

/** 期间标题：月视图 "2026年12月"，周 / 日视图 "2026年12月10日"。 */
export function periodTitle(mode: CalendarMode, anchor: string, locale: string): string {
  const opts: Intl.DateTimeFormatOptions =
    mode === 'month'
      ? { year: 'numeric', month: 'long', timeZone: 'UTC' }
      : { year: 'numeric', month: 'long', day: 'numeric', timeZone: 'UTC' }
  return new Intl.DateTimeFormat(locale, opts).format(utcDate(anchor))
}

function Day({
  day,
  events,
  dim,
  today,
  tall,
  onOpen,
}: {
  day: string
  events: CalendarEvent[]
  dim?: boolean
  today?: boolean
  tall?: boolean
  onOpen?: (id: string) => void
}) {
  return (
    <div
      data-day={day}
      data-today={today ? 'true' : undefined}
      style={{
        minHeight: tall ? 320 : 104,
        padding: tokens.space[1],
        borderRight: hairline(cssVar('color.split')),
        borderBottom: hairline(cssVar('color.split')),
        background: dim ? cssVar('color.bgSider') : cssVar('color.bgContainer'),
        minWidth: 0,
      }}
    >
      <span
        aria-current={today ? 'date' : undefined}
        style={{
          display: 'inline-flex',
          alignItems: 'center',
          justifyContent: 'center',
          minWidth: 24,
          height: 24,
          borderRadius: tokens.radius.panel,
          fontSize: tokens.font.size.xs,
          lineHeight: px(tokens.font.lineHeight.xs),
          fontVariantNumeric: 'tabular-nums',
          fontWeight: today ? tokens.font.weight.semibold : tokens.font.weight.regular,
          color: today
            ? cssVar('color.textOnPrimary')
            : dim
              ? cssVar('color.textTertiary')
              : cssVar('color.textSecondary'),
          background: today ? cssVar('color.primary') : undefined,
        }}
      >
        {Number(day.slice(8))}
      </span>
      {events.map((e) => (
        <div key={e.id} style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
          <Button
            type="link"
            size="small"
            style={{ padding: 0, height: 'auto', maxWidth: '100%' }}
            title={e.title}
            onClick={() => onOpen?.(e.id)}
          >
            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>{e.title}</span>
          </Button>
        </div>
      ))}
    </div>
  )
}

/** View(calendar)：月 / 周 / 日视图（第 12.3.2 节）；星期表头、今天高亮。 */
export function CalendarView({ mode, anchor, events, onModeChange, onNavigate, onOpen, today }: CalendarViewProps) {
  const { t, i18n } = useTranslation()
  const days = mode === 'month' ? monthGrid(anchor) : mode === 'week' ? weekDays(anchor) : [anchor]
  const month = anchor.slice(0, 7)
  const now = today ?? localToday()
  const cols = Math.min(days.length, 7)
  const names = weekdayNames(i18n.language)
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Space wrap>
        <Button
          aria-label={t('view.prev')}
          title={t('view.prev')}
          icon={<ZkLeftIcon />}
          onClick={() => onNavigate(-1)}
        />
        <Button onClick={() => onNavigate(0)}>{t('view.today')}</Button>
        <Button
          aria-label={t('view.next')}
          title={t('view.next')}
          icon={<ZkRightIcon />}
          onClick={() => onNavigate(1)}
        />
        <Typography.Text strong data-calendar-title>
          {periodTitle(mode, anchor, i18n.language)}
        </Typography.Text>
        <Segmented<CalendarMode>
          value={mode}
          onChange={onModeChange}
          options={[
            { value: 'month', label: t('view.month') },
            { value: 'week', label: t('view.week') },
            { value: 'day', label: t('view.day') },
          ]}
        />
      </Space>
      <div
        style={{
          display: 'grid',
          gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))`,
          borderTop: hairline(cssVar('color.split')),
          borderLeft: hairline(cssVar('color.split')),
          borderRadius: tokens.radius.card,
          overflow: 'hidden',
        }}
      >
        {mode !== 'day' &&
          names.map((n) => (
            <div
              key={n}
              data-weekday
              style={{
                padding: tokens.space[2],
                fontSize: tokens.font.size.xs,
                fontWeight: tokens.font.weight.medium,
                color: cssVar('color.textSecondary'),
                background: cssVar('color.bgSider'),
                borderRight: hairline(cssVar('color.split')),
                borderBottom: hairline(cssVar('color.split')),
              }}
            >
              {n}
            </div>
          ))}
        {days.map((d) => (
          <Day
            key={d}
            day={d}
            events={eventsOn(events, d)}
            dim={mode === 'month' && !d.startsWith(month)}
            today={d === now}
            tall={mode !== 'month'}
            onOpen={onOpen}
          />
        ))}
      </div>
    </Space>
  )
}
