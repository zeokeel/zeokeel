import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, PageHeader, queryEmpty } from '@zeokeel/ui'
import { Alert, Button, Card, Space } from 'antd'
import { type ReactNode, useMemo, useState } from 'react'
import { ActionButtons, useActionRunner } from '../ActionButtons.tsx'
import { objectActions } from '../actions.ts'
import { BulkToolbar } from '../BulkToolbar.tsx'
import { useApiClient } from '../context.tsx'
import { capabilityId, type QueryResult, queryArgs } from '../data.ts'
import { buildFilter, type FilterRow } from '../filter.ts'
import { useLabeledRows } from '../hooks.ts'
import { ListMoreMenu, listMoreKeys } from '../ListMoreMenu.tsx'
import { ImportDialog, useBulkOperations, useExport } from '../ListTransfer.tsx'
import { objectSchema } from '../loaders.ts'
import type { UiManifest, ViewDef } from '../manifest.ts'
import type { Row } from '../ObjectViews.tsx'
import { PrintButton } from '../PrintDialog.tsx'
import { usePublishPageContext } from '../pageContext.ts'
import { printTemplatesFor } from '../printing.ts'
import { AssignDialog, RecentlyDeletedDrawer } from '../RecordOps.tsx'
import { recordOps } from '../recordOps.ts'
import { SavedViewsControl } from '../SavedViewsControl.tsx'
import { andFilters, defaultSavedView, fromSpec, layoutColumns, savedViewsFor, type TableState } from '../savedViews.ts'
import { fieldsOf } from '../schema.ts'
import { type SortItem, TableView } from '../TableView.tsx'
import { viewColumns } from '../viewmodel.ts'
import { ErrorBox, NotFoundBox, Scoped, useAppScope } from './common.tsx'

// ---------- 表格（对象默认列表与 View(table)） ----------

interface TableContainerProps {
  app: string
  object: string
  view?: ViewDef
  /** View 的 api_name：保存的视图的 baseView。 */
  viewName?: string
  onOpen?: (row: Row) => void
  onCreate?: () => void
  /** 记录详情地址（首列链接）。 */
  hrefFor?: (id: string) => string
  /** 行操作 "编辑"。 */
  onEdit?: (id: string) => void
  /** 来自地址 ?filter= 的筛选条件（对话里列表卡片的 "在应用中查看全部"，ADR-275）。 */
  initialFilter?: unknown
}

/** 视图页头：标题 + 主操作 "新建<对象>"（列表、看板、日历一致，第 12.10.4 节 PageHeader）。 */
function ViewHeader({
  title,
  objectTitle,
  onCreate,
  description,
  extra,
}: {
  title: string
  objectTitle: string
  onCreate?: (() => void) | undefined
  description?: ReactNode
  /** 主操作之前的次要操作（列表页的 "更多"：导入、导出、最近删除，第 12.3.6 节、ADR-140）。 */
  extra?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <PageHeader
      title={title}
      {...(description ? { description } : {})}
      {...(onCreate || extra
        ? {
            actions: (
              <Space wrap>
                {extra}
                {onCreate && (
                  <Button type="primary" data-action="create" onClick={onCreate}>
                    {t('runtime.create', { object: objectTitle })}
                  </Button>
                )}
              </Space>
            ),
          }
        : {})}
    />
  )
}

function TableContainer({
  app,
  object,
  view,
  viewName,
  onOpen,
  onCreate,
  hrefFor,
  onEdit,
  initialFilter,
  m,
  caps,
}: TableContainerProps & { m: UiManifest; caps?: ReadonlySet<string> }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const schema = objectSchema(m, object)
  const table = view?.spec.table
  const viewSort = (): SortItem[] => (view?.spec.sort ?? []).map((s) => ({ field: s.field, dir: s.dir ?? 'asc' }))
  // 保存的视图（第 12.9 节）：打开时应用默认视图
  const [initial] = useState(() => {
    const d = defaultSavedView(savedViewsFor(m.savedViews, object, viewName))
    return d ? fromSpec(d.spec, schema).state : undefined
  })
  const [savedFilter, setSavedFilter] = useState<unknown>(initialFilter ?? initial?.filter)
  // 助理查询条件仍在生效时给出提示与 "清除"（ADR-275）
  const fromAssistant = initialFilter !== undefined && savedFilter === initialFilter
  const [layout, setLayout] = useState(initial?.columns)
  const [pageSize, setPageSize] = useState(initial?.pageSize)
  const [sort, setSort] = useState<SortItem[]>(() => (initial && initial.sort.length > 0 ? initial.sort : viewSort()))
  const [hidden, setHidden] = useState<string[]>([])
  const [quick, setQuick] = useState<Record<string, unknown>>({})
  const [advanced, setAdvanced] = useState<FilterRow[]>([])
  const all = useMemo(() => fieldsOf(schema), [schema])
  const base = useMemo(() => viewColumns(schema, table), [schema, table])
  const { columns, widths } = useMemo(() => layoutColumns(all, base, layout), [all, base, layout])
  const userFilter = andFilters(savedFilter, buildFilter({ quick, advanced, fields: all }))
  const filter = andFilters(view?.spec.filter, userFilter)
  const visible = columns.filter((c) => !hidden.includes(c.name))
  const refs = visible.filter((f) => f.type === 'ref').map((f) => f.name)
  const limit = pageSize ?? table?.pageSize ?? 50
  const current: TableState = {
    ...(userFilter !== undefined ? { filter: userFilter } : {}),
    sort,
    columns: visible.map((c) => ({
      field: c.name,
      ...(widths[c.name] !== undefined ? { width: widths[c.name] } : {}),
    })),
    ...(pageSize !== undefined ? { pageSize } : {}),
  }
  const applySaved = (s: TableState | undefined) => {
    setSavedFilter(s?.filter)
    setLayout(s && s.columns.length > 0 ? s.columns : undefined)
    setPageSize(s?.pageSize)
    setSort(s && s.sort.length > 0 ? s.sort : viewSort())
    setHidden([])
    setQuick({})
    setAdvanced([])
  }
  const list = useInfiniteQuery({
    queryKey: ['query', app, object, view ? 'view' : 'default', filter, sort, visible.map((c) => c.name), limit],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<QueryResult>(
        capabilityId(app, object, 'query'),
        queryArgs({
          fields: visible.map((c) => c.name),
          expand: refs,
          filter,
          sort,
          limit,
          ...(pageParam ? { cursor: pageParam } : {}),
        }),
        { signal },
      ),
    getNextPageParam: (last) => (last.hasMore && last.nextCursor ? last.nextCursor : undefined),
  })
  const rows = useLabeledRows(list.data?.pages.flatMap((p) => p.items) ?? [], schema)
  // 自定义动作（ADR-050）：有可执行的动作时表格可选择行，选中后显示操作栏
  const actions = useMemo(() => objectActions(m, object, view), [m, object, view])
  const [selected, setSelected] = useState<string[]>([])
  // 问助理的页面上下文（ADR-207）：对象、视图、用户筛选、排序与选中行
  usePublishPageContext({
    app,
    object,
    ...(viewName ? { view: viewName } : {}),
    ...(userFilter !== undefined ? { filter: userFilter } : {}),
    ...(sort.length > 0 ? { sort } : {}),
    ...(selected.length > 0 ? { selected: selected.slice(0, 100) } : {}),
  })
  const titleField = m.objects[object]?.titleField
  const runner = useActionRunner({
    app,
    object,
    m,
    onDone: () => {
      setSelected([])
      void list.refetch()
    },
    labelOf: (id) => {
      const r = rows.find((x) => x.id === id)
      const v = titleField ? r?.[titleField] : undefined
      return typeof v === 'string' && v !== '' ? v : id
    },
  })
  const canCreate = caps?.has(capabilityId(app, object, 'create'))
  const canEdit = caps?.has(capabilityId(app, object, 'update'))
  const aggCap = capabilityId(app, object, 'aggregate')
  // 总数：已加载全部时即行数；还有更多时用 aggregate count（有该能力时）
  const more = list.hasNextPage
  const count = useQuery({
    queryKey: ['count', app, object, filter],
    enabled: more && !!caps?.has(aggCap),
    staleTime: 30_000,
    retry: false,
    queryFn: ({ signal }) =>
      client.call<{ items: Array<Record<string, unknown>> }>(
        aggCap,
        { ...(filter !== undefined ? { filter } : {}), metrics: [{ fn: 'count', as: 'n' }] },
        { signal },
      ),
  })
  const counted = Number(count.data?.items[0]?.n)
  const total = list.data && !more ? rows.length : Number.isFinite(counted) ? counted : undefined
  const objectTitle = m.objects[object]?.title ?? schema.title ?? object
  const filtered = userFilter !== undefined
  const create = canCreate && onCreate ? onCreate : undefined
  // 导入、导出与批量操作（第 12.3.6 节）：按能力显示
  const canImport = !!caps?.has(capabilityId(app, object, 'import')) && !!caps?.has(capabilityId(app, 'file', 'upload'))
  const [importing, setImporting] = useState(false)
  // 打印（ADR-087）：对象有可用的打印模板与 print 能力时，选中行工具栏显示 "打印"
  const printable = !!caps?.has(capabilityId(app, object, 'print')) && printTemplatesFor(m, object).length > 0
  // 更换负责人与最近删除（ADR-115、116）
  const ops = recordOps(app, object, caps)
  const [assigning, setAssigning] = useState(false)
  const [recentOpen, setRecentOpen] = useState(false)
  const exporter = useExport({
    app,
    object,
    current: () => ({ ...(filter !== undefined ? { filter } : {}), sort, fields: visible.map((c) => c.name) }),
  })
  const bulk = useBulkOperations({
    app,
    object,
    objectTitle,
    schema,
    fields: all,
    ...(caps ? { caps } : {}),
    ...(m.objects[object]?.stateMachine ? { stateMachine: m.objects[object].stateMachine } : {}),
    selected,
    labelOf: (id) => {
      const r = rows.find((x) => x.id === id)
      const v = titleField ? r?.[titleField] : undefined
      return typeof v === 'string' && v !== '' ? v : id
    },
    onDone: () => {
      setSelected([])
      void list.refetch()
    },
  })
  // 整页空状态只给说明，"新建" 只在页头出现一次（ADR-140）
  const empty = filtered ? (
    <EmptyState
      size="compact"
      illustration="search"
      title={t('runtime.table.emptyFiltered')}
      action={<Button onClick={() => applySaved(undefined)}>{t('runtime.table.clearFilter')}</Button>}
    />
  ) : (
    <EmptyState
      illustration="list"
      title={t('runtime.table.empty', { object: objectTitle })}
      description={t('runtime.table.emptyHint')}
    />
  )
  const rowActions = listRowActions(t, canEdit, onEdit)
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <ViewHeader
        title={view?.title ?? objectTitle}
        objectTitle={objectTitle}
        onCreate={create}
        extra={
          <ListMoreMenu
            keys={listMoreKeys({
              canImport,
              canExport: !!caps?.has(capabilityId(app, object, 'export')),
              canRecover: !!ops.recover,
            })}
            busy={exporter.busy}
            onSelect={(k) => {
              if (k === 'import') setImporting(true)
              else if (k === 'recently-deleted') setRecentOpen(true)
              else void exporter.run(k === 'export-csv' ? 'csv' : 'xlsx')
            }}
          />
        }
      />
      {fromAssistant && (
        <Alert
          data-zk="list-assistant-filter"
          type="info"
          showIcon
          title={t('chatCards.filter.applied')}
          action={
            <Button size="small" data-action="list-assistant-filter-clear" onClick={() => setSavedFilter(undefined)}>
              {t('chatCards.filter.clear')}
            </Button>
          }
        />
      )}
      {recentOpen && (
        <RecentlyDeletedDrawer
          app={app}
          m={m}
          object={object}
          onRestored={() => void list.refetch()}
          onClose={() => setRecentOpen(false)}
        />
      )}
      {/* 加载更多失败时（已有数据）在表格上方提示；首次加载失败由表格空位显示错误态与重试（ADR-130） */}
      {list.error instanceof Error && rows.length > 0 && <ErrorBox error={list.error} />}
      {/* 列表布局（第 12.10.4 节，ADR-480）：页头在卡片外，工具栏、批量操作与表格在同一张卡片里，与管理列表一致 */}
      <Card data-zk="list-card">
        {/* 选中行工具栏（第 12.3.6 节）：批量操作与自定义动作共用 */}
        <BulkToolbar
          count={selected.length}
          onClear={() => setSelected([])}
          actions={[
            ...bulk.actions,
            ...(ops.assign ? [{ key: 'assign', label: t('recordOps.assign'), onClick: () => setAssigning(true) }] : []),
          ]}
        >
          {actions.length > 0 && (
            <ActionButtons
              actions={actions}
              selected={selected.length}
              running={runner.running}
              onRun={(a) => runner.start(a, selected)}
            />
          )}
          {printable && (
            <PrintButton app={app} m={m} object={object} ids={selected} size="small" {...(caps ? { caps } : {})} />
          )}
        </BulkToolbar>
        {runner.element}
        {bulk.element}
        {assigning && (
          <AssignDialog
            app={app}
            object={object}
            records={rows.filter((r) => typeof r.id === 'string' && selected.includes(r.id))}
            labelOf={(id) => {
              const r = rows.find((x) => x.id === id)
              const v = titleField ? r?.[titleField] : undefined
              return typeof v === 'string' && v !== '' ? v : id
            }}
            onCancel={() => setAssigning(false)}
            onDone={() => {
              setAssigning(false)
              setSelected([])
              void list.refetch()
            }}
          />
        )}
        {importing && (
          <ImportDialog
            app={app}
            object={object}
            objectTitle={objectTitle}
            fields={all}
            onClose={() => setImporting(false)}
            onImported={() => void list.refetch()}
          />
        )}
        <TableView
          schema={schema}
          {...(actions.length > 0 || bulk.actions.length > 0 || printable || ops.assign
            ? { selection: { keys: selected, onChange: setSelected } }
            : {})}
          columns={columns}
          widths={widths}
          rows={rows}
          sort={sort}
          onSortChange={setSort}
          hidden={hidden}
          onHiddenChange={setHidden}
          toolbarStart={
            <SavedViewsControl
              app={app}
              object={object}
              {...(viewName ? { baseView: viewName } : {})}
              schema={schema}
              current={current}
              onApply={applySaved}
            />
          }
          quickFilters={table?.quickFilters ?? []}
          quick={quick}
          onQuickChange={setQuick}
          advanced={advanced}
          onAdvancedChange={setAdvanced}
          filterFields={all}
          loading={list.isPending || list.isFetchingNextPage}
          hasMore={list.hasNextPage}
          onLoadMore={() => void list.fetchNextPage()}
          {...(m.objects[object]?.stateMachine ? { stateMachine: m.objects[object].stateMachine } : {})}
          {...(total !== undefined ? { total } : {})}
          empty={queryEmpty(list, empty, 'default')}
          {...(hrefFor ? { rowHref: (r: Row) => (typeof r.id === 'string' ? hrefFor(r.id) : undefined) } : {})}
          {...(onOpen && rowActions ? { rowActions } : {})}
          {...(onOpen ? { onOpen } : {})}
        />
      </Card>
    </Space>
  )
}

/**
 * 站点列表的行内操作（第 12.10.4 节 DataTable，ADR-480）：首列为记录标题、可点击打开，行内不再重复 "打开"；
 * 只有能编辑时才有操作列（"编辑"）。
 */
export function listRowActions(
  t: (key: string) => string,
  canEdit: boolean | undefined,
  onEdit: ((id: string) => void) | undefined,
): ((row: Row) => Array<{ key: string; label: string; onClick: () => void }>) | undefined {
  if (!canEdit || !onEdit) return undefined
  return (r) =>
    typeof r.id === 'string' ? [{ key: 'edit', label: t('view.edit'), onClick: () => onEdit(r.id as string) }] : []
}

/** /apps/:app/objects/:object：对象默认列表（无 View 时自动生成，第 5.11 节）。 */
export function ObjectListPage(p: {
  app: string
  object: string
  /** 地址 ?filter= 的筛选条件（ADR-275）。 */
  initialFilter?: unknown
  onOpen?: (row: Row) => void
  onCreate?: () => void
  hrefFor?: (id: string) => string
  onEdit?: (id: string) => void
}) {
  const scope = useAppScope(p.app)
  return (
    <Scoped scope={scope} resetKey={p.object}>
      {(m) =>
        m.objects[p.object] ? (
          <TableContainer {...p} m={m} caps={scope.caps} />
        ) : (
          <NotFoundBox app={p.app} kind="object" />
        )
      }
    </Scoped>
  )
}

export { TableContainer, ViewHeader }
