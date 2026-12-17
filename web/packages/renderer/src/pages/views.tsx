import { useQuery, useQueryClient } from '@tanstack/react-query'
import { idem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, errorText } from '@zeokeel/ui'
import { Alert, App, Skeleton } from 'antd'
import { useMemo, useState } from 'react'
import { CalendarView } from '../CalendarView.tsx'
import { type CalendarMode, queryRange, shiftAnchor } from '../calendar.ts'
import { useApiClient } from '../context.tsx'
import { DashboardView } from '../DashboardView.tsx'
import { capabilityId, type QueryResult, queryArgs } from '../data.ts'
import { buildFilter } from '../filter.ts'
import { GanttViewContainer } from '../GanttView.tsx'
import { type CelEnv, useLabeledRows } from '../hooks.ts'
import { KanbanView } from '../KanbanView.tsx'
import { kanbanQueryArgs, transitionFor } from '../kanban.ts'
import { objectSchema } from '../loaders.ts'
import type { TransitionInfo, UiManifest, ViewDef } from '../manifest.ts'
import type { Row } from '../ObjectViews.tsx'
import { PivotView } from '../PivotView.tsx'
import { fieldsOf, inferLogicalType } from '../schema.ts'
import { isPendingApproval } from '../submit.ts'
import { TreeViewContainer } from '../TreeView.tsx'
import { calendarEvents, needsDialog, transitionArgs } from '../viewmodel.ts'
import { ErrorBox, NotFoundBox, Scoped, useAppScope } from './common.tsx'
import { TableContainer, ViewHeader } from './list.tsx'
import { TransitionDialog } from './TransitionDialog.tsx'

// ---------- 看板与日历 ----------

function KanbanContainer({
  app,
  view,
  m,
  caps,
  onOpen,
}: {
  app: string
  view: ViewDef
  m: UiManifest
  caps?: ReadonlySet<string>
  onOpen?: (row: Row) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const object = view.spec.object
  const schema = objectSchema(m, object)
  const o = m.objects[object]
  const kb = view.spec.kanban
  const groupBy = kb?.groupBy ?? o?.stateMachine?.field ?? ''
  const card = kb?.card ?? [o?.titleField ?? 'id']
  const [dialog, setDialog] = useState<{ row: Row; t: TransitionInfo } | null>(null)
  const filter = buildFilter({ base: view.spec.filter, fields: fieldsOf(schema) })
  const key = ['query', app, object, 'kanban', filter]
  const q = useQuery({
    queryKey: key,
    queryFn: ({ signal }) =>
      client.call<QueryResult>(capabilityId(app, object, 'query'), kanbanQueryArgs(schema, card, groupBy, filter), {
        signal,
      }),
  })
  const available = useMemo(
    () =>
      new Set(
        (o?.stateMachine?.transitions ?? []).map((x) => x.name).filter((n) => caps?.has(capabilityId(app, object, n))),
      ),
    [o, caps, app, object],
  )
  const sm = o?.stateMachine
  const canMove = (row: Row, to?: string) => {
    if (!sm || groupBy !== sm.field) return false
    const from = String(row[groupBy])
    if (to !== undefined) return transitionFor(sm, from, to, available) !== undefined
    return sm.transitions.some(
      (x) => available.has(x.name) && (x.from.includes(from) || x.from.includes('*')) && x.to !== from,
    )
  }
  const run = async (row: Row, tr: TransitionInfo, values: Record<string, unknown> = {}) => {
    try {
      const r = await client.call(capabilityId(app, object, tr.name), transitionArgs(row, values), idem())
      if (isPendingApproval(r)) void message.info('已提交审批')
      await qc.invalidateQueries({ queryKey: key })
    } catch (e) {
      void message.error(errorText(t, e))
    }
  }
  const cards = useLabeledRows(q.data?.items ?? [], schema)
  if (q.error) return <ErrorBox error={q.error} />
  if (!q.data) return <Skeleton active />
  // 整板为空：整页空状态（不重复页头的 "新建" 主按钮，ADR-140）；部分分组为空时由 KanbanView 显示简洁占位
  if (cards.length === 0) {
    const objectTitle = o?.title ?? object
    const groupTitle = fieldsOf(schema).find((f) => f.name === groupBy)?.title ?? groupBy
    return (
      <EmptyState
        illustration="list"
        title={t('runtime.kanban.empty', { object: objectTitle })}
        description={t('runtime.kanban.emptyHint', { field: groupTitle })}
      />
    )
  }
  return (
    <>
      <KanbanView
        schema={schema}
        groupBy={groupBy}
        card={card}
        rows={cards}
        canMove={canMove}
        onMove={(row, to) => {
          const tr = sm ? transitionFor(sm, String(row[groupBy]), to, available) : undefined
          if (!tr) return
          if (needsDialog(tr)) setDialog({ row, t: tr })
          else void run(row, tr)
        }}
        {...(onOpen ? { onOpen } : {})}
      />
      {dialog && (
        <TransitionDialog
          schema={schema}
          object={object}
          transition={dialog.t}
          onCancel={() => setDialog(null)}
          onSubmit={async (values) => {
            await run(dialog.row, dialog.t, values)
            setDialog(null)
          }}
        />
      )}
    </>
  )
}

const today = () => new Date().toISOString().slice(0, 10)

function CalendarContainer({
  app,
  view,
  m,
  env,
  onOpen,
}: {
  app: string
  view: ViewDef
  m: UiManifest
  env: CelEnv
  onOpen?: (id: string) => void
}) {
  const client = useApiClient()
  const object = view.spec.object
  const schema = objectSchema(m, object)
  const spec = view.spec.calendar ?? { startField: '' }
  const titleField = spec.titleField ?? m.objects[object]?.titleField ?? 'id'
  const [mode, setMode] = useState<CalendarMode>('month')
  const [anchor, setAnchor] = useState(today)
  const startProp = schema.properties?.[spec.startField]
  const [from, to] = queryRange(
    mode,
    anchor,
    startProp ? inferLogicalType(startProp) === 'datetime' : false,
    env.timeZone,
  )
  const filter = buildFilter({
    base: view.spec.filter,
    advanced: [{ field: spec.startField, op: 'between', value: [from, to] }],
    fields: fieldsOf(schema),
  })
  const q = useQuery({
    queryKey: ['query', app, object, 'calendar', filter],
    queryFn: ({ signal }) =>
      client.call<QueryResult>(
        capabilityId(app, object, 'query'),
        queryArgs({
          fields: [...new Set([spec.startField, spec.endField ?? spec.startField, titleField])],
          // 标题字段是引用时展开，日历上显示被引用记录的标题
          ...(schema.properties?.[titleField]?.['x-zeokeel-ref'] ? { expand: [titleField] } : {}),
          filter,
          limit: 200,
        }),
        { signal },
      ),
  })
  if (q.error) return <ErrorBox error={q.error} />
  return (
    <CalendarView
      mode={mode}
      anchor={anchor}
      events={calendarEvents(q.data?.items ?? [], { ...spec, titleField }, env.timeZone, schema)}
      onModeChange={setMode}
      onNavigate={(n) => setAnchor(n === 0 ? today() : shiftAnchor(mode, anchor, n))}
      {...(onOpen ? { onOpen } : {})}
    />
  )
}

/** /apps/:app/views/:view：按 View.type 渲染。 */
export function ViewPage({
  app,
  view,
  onOpen,
  onCreate,
  hrefFor,
  onEdit,
}: {
  app: string
  view: string
  onOpen?: (object: string, id: string) => void
  onCreate?: (object: string) => void
  /** 记录详情地址（表格首列链接）。 */
  hrefFor?: (object: string, id: string) => string
  onEdit?: (object: string, id: string) => void
}) {
  const { t } = useTranslation()
  const scope = useAppScope(app)
  return (
    <Scoped scope={scope} resetKey={view}>
      {(m) => {
        const v = m.views?.[view]
        if (!v || !m.objects[v.spec.object]) return <NotFoundBox app={app} kind="view" />
        const obj = v.spec.object
        const open = (row: Row) => typeof row.id === 'string' && onOpen?.(obj, row.id)
        const create = onCreate && scope.caps?.has(capabilityId(app, obj, 'create')) ? () => onCreate(obj) : undefined
        const objectTitle = m.objects[obj]?.title ?? obj
        const header = <ViewHeader title={v.title ?? objectTitle} objectTitle={objectTitle} onCreate={create} />
        switch (v.spec.type) {
          case 'table':
            return (
              <TableContainer
                app={app}
                object={obj}
                view={v}
                viewName={view}
                m={m}
                caps={scope.caps}
                onOpen={open}
                {...(onCreate ? { onCreate: () => onCreate(obj) } : {})}
                {...(hrefFor ? { hrefFor: (id: string) => hrefFor(obj, id) } : {})}
                {...(onEdit ? { onEdit: (id: string) => onEdit(obj, id) } : {})}
              />
            )
          case 'kanban':
            return (
              <>
                {header}
                <KanbanContainer app={app} view={v} m={m} caps={scope.caps} onOpen={open} />
              </>
            )
          case 'calendar':
            return (
              <>
                {header}
                <CalendarContainer app={app} view={v} m={m} env={scope.env} onOpen={(id) => onOpen?.(obj, id)} />
              </>
            )
          case 'dashboard':
            return <DashboardView app={app} view={v} m={m} />
          case 'pivot':
            return <PivotView app={app} view={v} m={m} />
          case 'gantt':
            return (
              <>
                {header}
                <GanttViewContainer
                  app={app}
                  view={v}
                  m={m}
                  caps={scope.caps}
                  timeZone={scope.env.timeZone}
                  onOpen={(id) => onOpen?.(obj, id)}
                />
              </>
            )
          case 'tree':
            return (
              <>
                {header}
                <TreeViewContainer app={app} view={v} m={m} caps={scope.caps} onOpen={(id) => onOpen?.(obj, id)} />
              </>
            )
          default:
            return <Alert type="info" showIcon title={t('view.unsupported')} />
        }
      }}
    </Scoped>
  )
}
