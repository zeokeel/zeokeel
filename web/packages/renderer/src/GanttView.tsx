// View(gantt)（规格第 12.3.2 节，ADR-088）：左侧任务表（按上级缩进），右侧时间轴（日 / 周 / 月刻度、今天线、周末底色），
// 条形显示进度，SVG 绘制依赖线。有修改权限时可拖动条形改期（整体平移，或拖右端改结束日期），键盘可用左右方向键逐日调整。
// 纯 React + CSS + SVG，不使用图表库。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { idem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, EmptyState, errorText, hairline, tint, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Segmented, Skeleton, Space, Typography } from 'antd'
import { type CSSProperties, type KeyboardEvent, type PointerEvent, useMemo, useRef, useState } from 'react'
import { useApiClient } from './context.tsx'
import { capabilityId, type QueryResult, queryArgs } from './data.ts'
import { localToday } from './date.ts'
import {
  addDays,
  barGeometry,
  DAY_WIDTH,
  daysBetween,
  dependencyPath,
  dragDays,
  GANTT_LIMIT,
  type GanttLine,
  type GanttScale,
  type GanttSpec,
  type GanttTask,
  ganttBands,
  ganttFilter,
  ganttLayout,
  ganttLines,
  ganttTicks,
  ganttWindow,
  rescheduleArgs,
  shiftGanttAnchor,
} from './gantt.ts'
import { useLabeledRows } from './hooks.ts'
import { objectSchema } from './loaders.ts'
import type { UiManifest, ViewDef } from './manifest.ts'
import { fieldAccess, type ObjectSchema } from './schema.ts'

const ROW = 36
const BAR = 20
const HEAD = 52
const LIST_WIDTH = 340

const writable = (schema: ObjectSchema, field: string) => {
  const s = schema.properties?.[field]
  return !!s && s.readOnly !== true && fieldAccess(s) === 'write'
}

export interface GanttChartProps {
  tasks: readonly GanttTask[]
  scale: GanttScale
  anchor: string
  today: string
  /** 能否拖动改期（有 update 能力且开始、结束字段可写）。 */
  editable: boolean
  /** 改期：mode = move 平移，end 改结束日期；days 为天数。 */
  onReschedule?: (task: GanttTask, mode: 'move' | 'end', days: number) => void
  onOpen?: (id: string) => void
  /** 左侧列表的列标题。 */
  titleHeader: string
  /** 显示的行（按 groupBy 分组时含组头）；省略时每个任务一行。 */
  lines?: readonly GanttLine[]
  /** 点击组头：展开或收起该组。 */
  onToggleGroup?: (key: string) => void
}

interface Drag {
  id: string
  mode: 'move' | 'end'
  x0: number
  dx: number
}

/** GanttChart：纯展示与交互（数据与保存由容器负责）。 */
export function GanttChart({
  tasks,
  scale,
  anchor,
  today,
  editable,
  onReschedule,
  onOpen,
  titleHeader,
  lines: shown,
  onToggleGroup,
}: GanttChartProps) {
  const { t, i18n } = useTranslation()
  const w = ganttWindow(scale, anchor)
  const px = DAY_WIDTH[scale]
  const width = w.days * px
  const ticks = useMemo(() => ganttTicks(scale, w, i18n.language), [scale, w, i18n.language])
  const bands = useMemo(() => ganttBands(scale, w, i18n.language), [scale, w, i18n.language])
  const [drag, setDrag] = useState<Drag | null>(null)
  const moved = useRef(false)
  const short = new Intl.DateTimeFormat(i18n.language, { month: 'numeric', day: 'numeric', timeZone: 'UTC' })
  const fmtDay = (d: string) => short.format(new Date(`${d}T00:00:00Z`))
  const pct = new Intl.NumberFormat(i18n.language, { style: 'percent', maximumFractionDigits: 0 })
  const rowsShown: readonly GanttLine[] = shown ?? tasks.map((task) => ({ kind: 'task', task }))
  const visible = rowsShown.flatMap((l) => (l.kind === 'task' ? [l.task] : []))
  const geo = new Map(
    rowsShown.flatMap((l, row) =>
      l.kind === 'task' ? [[l.task.id, { ...barGeometry(l.task, w, scale), row }] as const] : [],
    ),
  )
  const preview = (task: GanttTask) => {
    const g = geo.get(task.id) ?? { x: 0, width: px, row: 0 }
    if (!drag || drag.id !== task.id) return g
    const d = dragDays(drag.dx, scale) * px
    return drag.mode === 'move' ? { ...g, x: g.x + d } : { ...g, width: Math.max(px, g.width + d) }
  }
  const lines = visible.flatMap((task) =>
    task.dependsOn
      .map((dep) => {
        const from = visible.find((x) => x.id === dep)
        if (!from) return undefined
        return { key: `${dep}>${task.id}`, points: dependencyPath(preview(from), preview(task), ROW) }
      })
      .filter((x): x is { key: string; points: [number, number][] } => !!x),
  )
  const todayX = today >= w.start && today <= w.end ? daysBetween(w.start, today) * px + px / 2 : undefined
  const start = (e: PointerEvent<HTMLElement>, task: GanttTask, mode: 'move' | 'end') => {
    if (!editable || e.button !== 0) return
    e.stopPropagation()
    e.currentTarget.setPointerCapture?.(e.pointerId)
    moved.current = false
    setDrag({ id: task.id, mode, x0: e.clientX, dx: 0 })
  }
  const move = (e: PointerEvent<HTMLElement>) => {
    if (!drag) return
    const dx = e.clientX - drag.x0
    if (Math.abs(dx) > 3) moved.current = true
    setDrag({ ...drag, dx })
  }
  const end = (task: GanttTask) => {
    if (!drag) return
    const days = dragDays(drag.dx, scale)
    const mode = drag.mode
    setDrag(null)
    if (days !== 0) onReschedule?.(task, mode, days)
  }
  const keyDown = (e: KeyboardEvent<HTMLElement>, task: GanttTask) => {
    if (e.key === 'Enter') {
      onOpen?.(task.id)
      return
    }
    if (!editable || (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight')) return
    e.preventDefault()
    onReschedule?.(task, e.shiftKey ? 'end' : 'move', e.key === 'ArrowLeft' ? -1 : 1)
  }
  const cell: CSSProperties = {
    height: ROW,
    display: 'flex',
    alignItems: 'center',
    borderBottom: hairline(cssVar('color.split')),
    fontSize: tokens.font.size.base,
    whiteSpace: 'nowrap',
    overflow: 'hidden',
    textOverflow: 'ellipsis',
  }
  const head: CSSProperties = {
    height: HEAD,
    display: 'flex',
    alignItems: 'flex-end',
    padding: `0 ${tokens.space[3]}px ${tokens.space[2]}px`,
    borderBottom: hairline(cssVar('color.border')),
    background: cssVar('color.bgSider'),
    color: cssVar('color.textSecondary'),
    fontSize: tokens.font.size.xs,
    fontWeight: tokens.font.weight.medium,
    position: 'sticky',
    top: 0,
    zIndex: 3,
  }
  return (
    <div
      data-gantt
      data-scale={scale}
      style={{
        display: 'grid',
        gridTemplateColumns: `${LIST_WIDTH}px max-content`,
        border: hairline(cssVar('color.border')),
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
        maxHeight: '72vh',
        overflow: 'auto',
      }}
    >
      {/* 左侧任务表 */}
      <div
        style={{
          position: 'sticky',
          left: 0,
          zIndex: 4,
          background: cssVar('color.bgContainer'),
          borderRight: hairline(cssVar('color.border')),
        }}
      >
        <div style={{ ...head, display: 'grid', gridTemplateColumns: '1fr 64px 64px', columnGap: tokens.space[2] }}>
          <span>{titleHeader}</span>
          <span style={{ textAlign: 'right' }}>{t('gantt.start')}</span>
          <span style={{ textAlign: 'right' }}>{t('gantt.end')}</span>
        </div>
        {rowsShown.map((line) => {
          if (line.kind === 'group') {
            return (
              <div
                key={`g:${line.key}`}
                data-gantt-group={line.key}
                style={{ ...cell, padding: `0 ${tokens.space[2]}px`, background: cssVar('color.bgSider') }}
              >
                <Button
                  type="text"
                  size="small"
                  aria-expanded={!line.collapsed}
                  aria-label={t('gantt.toggleGroup', { name: line.label })}
                  onClick={() => onToggleGroup?.(line.key)}
                  style={{ fontWeight: tokens.font.weight.semibold, minWidth: 0 }}
                >
                  <span aria-hidden style={{ display: 'inline-block', width: 12 }}>
                    {line.collapsed ? '▸' : '▾'}
                  </span>
                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>{line.label}</span>
                </Button>
                <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                  {t('gantt.groupCount', { count: line.count })}
                </Typography.Text>
              </div>
            )
          }
          const task = line.task
          return (
            <div
              key={task.id}
              data-task-row={task.id}
              style={{
                ...cell,
                display: 'grid',
                gridTemplateColumns: '1fr 64px 64px',
                columnGap: tokens.space[2],
                padding: `0 ${tokens.space[3]}px`,
              }}
            >
              <Button
                type="link"
                size="small"
                onClick={() => onOpen?.(task.id)}
                title={task.title}
                style={{
                  justifyContent: 'flex-start',
                  padding: 0,
                  paddingLeft: task.depth * tokens.space[4],
                  height: 'auto',
                  minWidth: 0,
                  color: cssVar('color.text'),
                  fontWeight: task.hasChildren ? tokens.font.weight.semibold : tokens.font.weight.regular,
                }}
              >
                <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>{task.title}</span>
              </Button>
              <span
                style={{ textAlign: 'right', fontVariantNumeric: 'tabular-nums', color: cssVar('color.textSecondary') }}
              >
                {fmtDay(task.start)}
              </span>
              <span
                style={{ textAlign: 'right', fontVariantNumeric: 'tabular-nums', color: cssVar('color.textSecondary') }}
              >
                {fmtDay(task.end)}
              </span>
            </div>
          )
        })}
      </div>
      {/* 右侧时间轴 */}
      <div style={{ position: 'relative', width, minWidth: width }}>
        <div style={{ ...head, padding: 0, display: 'block', position: 'sticky', top: 0 }} aria-hidden>
          {bands.map((b) => (
            <div
              key={b.x}
              style={{
                position: 'absolute',
                left: b.x,
                width: b.width,
                top: 0,
                height: HEAD / 2,
                paddingLeft: tokens.space[2],
                lineHeight: `${HEAD / 2}px`,
                borderLeft: hairline(cssVar('color.border')),
                color: cssVar('color.text'),
                overflow: 'hidden',
                whiteSpace: 'nowrap',
              }}
            >
              {b.width >= 72 ? b.label : ''}
            </div>
          ))}
          {ticks.map((k) => (
            <div
              key={k.day}
              data-tick={k.day}
              style={{
                position: 'absolute',
                left: k.x,
                width: k.width,
                top: HEAD / 2,
                height: HEAD / 2,
                lineHeight: `${HEAD / 2}px`,
                textAlign: 'center',
                borderLeft: hairline(cssVar('color.split')),
                color: k.day === today ? cssVar('color.primary') : cssVar('color.textSecondary'),
                fontWeight: k.day === today ? tokens.font.weight.semibold : tokens.font.weight.regular,
                fontVariantNumeric: 'tabular-nums',
                overflow: 'hidden',
              }}
            >
              {k.label}
            </div>
          ))}
        </div>
        <div style={{ position: 'relative', height: rowsShown.length * ROW }}>
          {/* 周末底色与刻度线 */}
          {ticks.map((k) => (
            <div
              key={k.day}
              aria-hidden
              style={{
                position: 'absolute',
                left: k.x,
                width: k.width,
                top: 0,
                bottom: 0,
                borderLeft: hairline(k.major ? cssVar('color.border') : cssVar('color.split')),
                background: k.weekend ? cssVar('color.bgSider') : undefined,
              }}
            />
          ))}
          {rowsShown.map((line, i) => (
            <div
              key={line.kind === 'task' ? line.task.id : `g:${line.key}`}
              aria-hidden
              style={{
                position: 'absolute',
                left: 0,
                right: 0,
                top: line.kind === 'group' ? i * ROW : (i + 1) * ROW - 1,
                ...(line.kind === 'group'
                  ? { height: ROW, background: cssVar('color.bgSider'), opacity: 0.7 }
                  : { borderTop: hairline(cssVar('color.split')) }),
              }}
            />
          ))}
          {todayX !== undefined && (
            <div
              data-today-line
              aria-hidden
              style={{
                position: 'absolute',
                left: todayX,
                top: 0,
                bottom: 0,
                width: 2,
                marginLeft: -1,
                background: cssVar('color.error'),
                opacity: 0.6,
                zIndex: 1,
              }}
            />
          )}
          <svg
            aria-hidden
            width={width}
            height={rowsShown.length * ROW}
            style={{ position: 'absolute', left: 0, top: 0, pointerEvents: 'none', zIndex: 2 }}
          >
            <defs>
              <marker
                id="zk-gantt-arrow"
                viewBox="0 0 8 8"
                refX="7"
                refY="4"
                markerWidth="7"
                markerHeight="7"
                orient="auto"
              >
                <path d="M0,0 L8,4 L0,8 z" fill={cssVar('color.textTertiary')} />
              </marker>
            </defs>
            {lines.map((l) => (
              <polyline
                key={l.key}
                data-dependency={l.key}
                points={l.points.map((p) => p.join(',')).join(' ')}
                fill="none"
                stroke={cssVar('color.textTertiary')}
                strokeWidth={1.25}
                markerEnd="url(#zk-gantt-arrow)"
              />
            ))}
          </svg>
          {visible.map((task) => {
            const g = preview(task)
            const i = g.row
            if (g.x + g.width < 0 || g.x > width) return null
            const dragging = drag?.id === task.id
            const summary = task.hasChildren
            const days = daysBetween(task.start, task.end) + 1
            const label =
              task.progress !== undefined
                ? t('gantt.barLabelProgress', {
                    title: task.title,
                    start: fmtDay(task.start),
                    end: fmtDay(task.end),
                    progress: pct.format(task.progress),
                  })
                : t('gantt.barLabel', { title: task.title, start: fmtDay(task.start), end: fmtDay(task.end) })
            const inside = g.width > 96
            const preDays = dragging ? dragDays(drag.dx, scale) : 0
            return (
              <button
                type="button"
                key={task.id}
                data-bar={task.id}
                aria-label={label}
                title={label}
                onPointerDown={(e) => start(e, task, 'move')}
                onPointerMove={move}
                onPointerUp={() => end(task)}
                onPointerCancel={() => setDrag(null)}
                onClick={() => {
                  if (!moved.current) onOpen?.(task.id)
                  moved.current = false
                }}
                onKeyDown={(e) => keyDown(e, task)}
                style={{
                  display: 'block',
                  border: 0,
                  padding: 0,
                  font: 'inherit',
                  textAlign: 'left',
                  position: 'absolute',
                  left: g.x,
                  width: g.width,
                  top: i * ROW + (ROW - (summary ? BAR - 8 : BAR)) / 2,
                  height: summary ? BAR - 8 : BAR,
                  borderRadius: summary ? 2 : tokens.radius.tag,
                  background: summary ? cssVar('color.textSecondary') : tint(cssVar('color.primary'), 16),
                  boxShadow: dragging ? tokens.shadow.md : `inset 0 0 0 1px ${tint(cssVar('color.primary'), 45)}`,
                  cursor: editable ? (dragging ? 'grabbing' : 'grab') : 'pointer',
                  zIndex: dragging ? 5 : 3,
                  touchAction: 'none',
                  userSelect: 'none',
                  transition: dragging ? undefined : `left ${tokens.motion.fast}ms, width ${tokens.motion.fast}ms`,
                }}
              >
                {task.progress !== undefined && !summary && (
                  <span
                    data-progress={task.progress}
                    style={{
                      display: 'block',
                      position: 'absolute',
                      left: 0,
                      top: 0,
                      bottom: 0,
                      width: `${task.progress * 100}%`,
                      background: tint(cssVar('color.primary'), 40),
                      borderBottom: `3px solid ${cssVar('color.primary')}`,
                      borderRadius: tokens.radius.tag,
                    }}
                  />
                )}
                {!summary && (
                  <span
                    style={{
                      position: 'absolute',
                      left: inside ? tokens.space[2] : g.width + tokens.space[2],
                      top: 0,
                      lineHeight: `${BAR}px`,
                      fontSize: tokens.font.size.xs,
                      whiteSpace: 'nowrap',
                      color: inside ? cssVar('color.text') : cssVar('color.textSecondary'),
                      maxWidth: inside ? g.width - tokens.space[4] : undefined,
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      pointerEvents: 'none',
                      mixBlendMode: inside ? 'normal' : undefined,
                    }}
                  >
                    {dragging && preDays !== 0
                      ? `${fmtDay(drag.mode === 'move' ? addDays(task.start, preDays) : task.start)} – ${fmtDay(addDays(task.end, preDays))}`
                      : task.title}
                    {!dragging && task.progress !== undefined ? ` · ${pct.format(task.progress)}` : ''}
                    {!dragging && !inside ? ` · ${t('gantt.days', { count: days })}` : ''}
                  </span>
                )}
                {editable && !summary && (
                  <span
                    data-bar-end
                    aria-hidden
                    onPointerDown={(e) => start(e, task, 'end')}
                    style={{ position: 'absolute', right: 0, top: 0, bottom: 0, width: 8, cursor: 'ew-resize' }}
                  />
                )}
              </button>
            )
          })}
        </div>
      </div>
    </div>
  )
}

/** GanttViewContainer：按可视时间窗查询（≤ 500 条），保存拖动改期。 */
export function GanttViewContainer({
  app,
  view,
  m,
  caps,
  timeZone,
  onOpen,
}: {
  app: string
  view: ViewDef
  m: UiManifest
  caps?: ReadonlySet<string> | undefined
  timeZone: string
  onOpen?: ((id: string) => void) | undefined
}) {
  const { t, i18n } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const object = view.spec.object
  const schema = objectSchema(m, object)
  const spec = view.spec.gantt as GanttSpec
  const titleField = spec.titleField ?? m.objects[object]?.titleField ?? 'id'
  const [scale, setScale] = useState<GanttScale>(spec.scale ?? 'week')
  const [anchor, setAnchor] = useState(localToday)
  const w = ganttWindow(scale, anchor)
  const filter = ganttFilter(spec, w, schema, timeZone, view.spec.filter)
  const fields = [
    ...new Set(
      [
        spec.startField,
        spec.endField,
        titleField,
        spec.progressField,
        spec.dependsOnField,
        spec.parentField,
        spec.groupBy,
      ].filter((f): f is string => !!f && f !== 'id'),
    ),
  ]
  // 关联字段取 {id, title}：标题字段与分组字段
  const expand = [titleField, spec.groupBy].filter(
    (f): f is string => !!f && !!schema.properties?.[f]?.['x-zeokeel-ref'],
  )
  const key = ['query', app, object, 'gantt', filter, fields]
  const q = useQuery({
    queryKey: key,
    queryFn: async ({ signal }) => {
      const items: Record<string, unknown>[] = []
      let cursor: string | undefined
      let more = true
      while (more && items.length < GANTT_LIMIT) {
        const r = await client.call<QueryResult>(
          capabilityId(app, object, 'query'),
          queryArgs({
            fields,
            ...(expand.length > 0 ? { expand } : {}),
            filter,
            sort: [{ field: spec.startField, dir: 'asc' }],
            limit: 200,
            ...(cursor ? { cursor } : {}),
          }),
          { signal },
        )
        items.push(...r.items)
        more = r.hasMore && !!r.nextCursor
        cursor = r.nextCursor ?? undefined
      }
      return { items: items.slice(0, GANTT_LIMIT), capped: more }
    },
  })
  const rows = useLabeledRows(q.data?.items ?? [], schema)
  const tasks = useMemo(
    () => ganttLayout(rows, { ...spec, titleField }, schema, timeZone),
    [rows, spec, titleField, schema, timeZone],
  )
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set())
  const lines = useMemo(
    () => ganttLines(tasks, spec.groupBy, schema, collapsed, t('gantt.noGroup'), i18n.language),
    [tasks, spec.groupBy, schema, collapsed, t, i18n.language],
  )
  const toggleGroup = (k: string) =>
    setCollapsed((prev) => {
      const next = new Set(prev)
      if (next.has(k)) next.delete(k)
      else next.add(k)
      return next
    })
  const editable =
    !!caps?.has(capabilityId(app, object, 'update')) &&
    writable(schema, spec.startField) &&
    writable(schema, spec.endField)
  const [saving, setSaving] = useState(false)
  const reschedule = async (task: GanttTask, mode: 'move' | 'end', days: number) => {
    const args = rescheduleArgs(task.row, spec, schema, mode, days)
    if (!args) return
    setSaving(true)
    // 先在本地移动，保存失败时回滚
    const prev = qc.getQueryData(key)
    qc.setQueryData(key, (old: { items: Record<string, unknown>[]; capped: boolean } | undefined) =>
      old
        ? {
            ...old,
            items: old.items.map((r) => (r.id === task.id ? { ...r, ...args, row_version: r.row_version } : r)),
          }
        : old,
    )
    try {
      await client.call(capabilityId(app, object, 'update'), args, idem())
      const s = mode === 'move' ? addDays(task.start, days) : task.start
      const e = addDays(task.end, days)
      void message.success(t('gantt.saved', { start: s, end: e.localeCompare(s) < 0 ? s : e }))
    } catch (err) {
      qc.setQueryData(key, prev)
      void message.error(errorText(t, err))
    } finally {
      setSaving(false)
      await qc.invalidateQueries({ queryKey: key })
    }
  }
  const range = new Intl.DateTimeFormat(i18n.language, {
    year: 'numeric',
    month: 'long',
    day: 'numeric',
    timeZone: 'UTC',
  })
  const titleHeader = schema.properties?.[titleField]?.title ?? t('gantt.task')
  return (
    <Space orientation="vertical" style={{ width: '100%' }} size="middle">
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[3] }}>
        <Space.Compact>
          <Button data-action="gantt-prev" onClick={() => setAnchor(shiftGanttAnchor(scale, anchor, -1))}>
            {t('gantt.prev')}
          </Button>
          <Button data-action="gantt-today" onClick={() => setAnchor(localToday())}>
            {t('gantt.today')}
          </Button>
          <Button data-action="gantt-next" onClick={() => setAnchor(shiftGanttAnchor(scale, anchor, 1))}>
            {t('gantt.next')}
          </Button>
        </Space.Compact>
        <Typography.Text strong style={{ fontVariantNumeric: 'tabular-nums' }} data-gantt-range>
          {range.format(new Date(`${w.start}T00:00:00Z`))} – {range.format(new Date(`${w.end}T00:00:00Z`))}
        </Typography.Text>
        <span style={{ flex: 1 }} />
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {saving ? t('gantt.saving') : editable ? t('gantt.dragHint') : t('gantt.readonlyHint')}
        </Typography.Text>
        <Segmented<GanttScale>
          value={scale}
          onChange={setScale}
          options={(['day', 'week', 'month'] as const).map((s) => ({ value: s, label: t(`gantt.scale.${s}`) }))}
        />
      </div>
      {q.error ? (
        <Alert type="error" showIcon title={errorText(t, q.error)} />
      ) : !q.data ? (
        <Skeleton active paragraph={{ rows: 6 }} />
      ) : tasks.length === 0 ? (
        <EmptyState illustration="list" title={t('gantt.empty')} description={t('gantt.emptyHint')} />
      ) : (
        <>
          {q.data.capped && <Alert type="info" showIcon title={t('gantt.capped', { limit: GANTT_LIMIT })} />}
          <GanttChart
            tasks={tasks}
            scale={scale}
            anchor={anchor}
            today={localToday()}
            editable={editable && !saving}
            onReschedule={(task, mode, days) => void reschedule(task, mode, days)}
            {...(onOpen ? { onOpen } : {})}
            titleHeader={titleHeader}
            lines={lines}
            onToggleGroup={toggleGroup}
          />
        </>
      )}
    </Space>
  )
}
