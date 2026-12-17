import { useInfiniteQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import {
  capabilityId,
  objectSchema,
  type QueryResult,
  type UiManifest,
  useLabeledRowsFrom,
  useSiteEnv,
  type ViewDef,
} from '@zeokeel/renderer'
import { EmptyState } from '@zeokeel/ui'
import { Badge, Button, InfiniteScroll, PullToRefresh, SearchBar } from 'antd-mobile'
import { useMemo, useState } from 'react'
import { useLocation, useNavigate, useParams } from 'react-router'
import { useAppScope } from '../hooks.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { FilterPanel } from '../list/FilterPanel.tsx'
import { KanbanSections } from '../list/KanbanSections.tsx'
import {
  cardSpec,
  desktopHref,
  desktopOnly,
  filterFields,
  kanbanGroups,
  listRequest,
  recordTitle,
} from '../list/model.ts'
import { RecordCard } from '../list/RecordCard.tsx'
import { TreeList } from '../list/TreeList.tsx'
import { appPath, objectPath, recordPath } from '../paths.ts'
import { DesktopOnlyView } from './DesktopOnlyView.tsx'

/** /apps/:app/objects/:object：对象默认列表（卡片式）。 */
export function ObjectListRoute() {
  const { app = '', object = '' } = useParams()
  return <ListScope app={app} object={object} />
}

/**
 * /apps/:app/views/:view：视图在移动端以卡片列表显示（第 12.6 节）：table / calendar 为普通列表，
 * kanban 按分组字段分段；tree 逐层列表；dashboard / pivot / gantt 不在移动端提供，显示 "请在电脑上查看" 并给出桌面版链接。
 */
export function ViewRoute() {
  const { app = '', view = '' } = useParams()
  return <ListScope app={app} view={view} />
}

function ListScope({ app, object, view }: { app: string; object?: string; view?: string }) {
  const { t } = useTranslation()
  const scope = useAppScope(app)
  const location = useLocation()
  const navigate = useNavigate()
  const env = useSiteEnv()
  const m = scope.manifest.data
  if (scope.manifest.error) {
    return (
      <Page>
        <ErrorView error={scope.manifest.error} onRetry={() => void scope.manifest.refetch()} />
      </Page>
    )
  }
  if (!m) {
    return (
      <Page>
        <Loading />
      </Page>
    )
  }
  const v: ViewDef | undefined = view ? m.views?.[view] : undefined
  const obj = v ? v.spec.object : object
  if (v && desktopOnly(v) && m.objects[v.spec.object]) {
    const name = v.title ?? view ?? ''
    return (
      <Page title={name}>
        <DesktopOnlyView name={name} href={desktopHref(location.pathname, location.search)} home={appPath(app, env)} />
      </Page>
    )
  }
  if (!obj || !m.objects[obj] || (view && (!v || desktopOnly(v) || v.spec.type === 'detail'))) {
    return (
      <Page>
        <EmptyState
          illustration="error"
          title={view && v ? t('view.unsupported') : t('common.notFound')}
          action={
            <Button color="primary" onClick={() => navigate(appPath(app, env))}>
              {t('mobile.desktopView.home')}
            </Button>
          }
        />
      </Page>
    )
  }
  if (v?.spec.type === 'tree' && v.spec.tree) {
    const treeObject = obj
    return (
      <Page title={v.title ?? m.objects[obj]?.title ?? obj}>
        <TreeList
          app={app}
          m={m}
          view={v}
          client={scope.client}
          picker={scope.picker}
          canCount={!!scope.caps?.has(capabilityId(app, obj, 'aggregate'))}
          onOpen={(id) => navigate(recordPath(app, treeObject, id, env))}
        />
      </Page>
    )
  }
  return <ObjectList app={app} object={obj} view={v} m={m} caps={scope.caps} />
}

function ObjectList({
  app,
  object,
  view,
  m,
  caps,
}: {
  app: string
  object: string
  view: ViewDef | undefined
  m: UiManifest
  caps: ReadonlySet<string> | undefined
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const env = useSiteEnv()
  const { client, picker } = useAppScope(app)
  const [search, setSearch] = useState('')
  const [filters, setFilters] = useState<Record<string, unknown>>({})
  const [filterOpen, setFilterOpen] = useState(false)
  const spec = useMemo(() => cardSpec(m, object, view), [m, object, view])
  // 看板视图按分组字段分段显示（每段独立查询），不再发起不分组的列表查询
  const groups = useMemo(() => kanbanGroups(m, view), [m, view])
  const fFields = useMemo(() => filterFields(m, object, view), [m, object, view])
  const list = useInfiniteQuery({
    queryKey: ['query', app, object, view ? 'view' : 'default', view?.title, search, filters, 'mobile'],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) => {
      const r = listRequest({ app, m, object, view, search, filters, ...(pageParam ? { cursor: pageParam } : {}) })
      return client.call<QueryResult>(r.capability, r.args, { signal })
    },
    getNextPageParam: (last) => (last.hasMore && last.nextCursor ? last.nextCursor : undefined),
    enabled: !groups,
  })
  // 人员、部门字段显示名称而不是 ID（与桌面端相同，第 12.3 节）
  const rows = useLabeledRowsFrom(picker, list.data?.pages.flatMap((p) => p.items) ?? [], objectSchema(m, object))
  const canCreate = caps?.has(capabilityId(app, object, 'create'))
  const active = Object.keys(filters).length
  const title = view?.title ?? m.objects[object]?.title ?? object

  return (
    <Page
      title={title}
      right={
        canCreate ? (
          <Button
            size="small"
            fill="none"
            color="primary"
            data-action="create"
            onClick={() => navigate(`${objectPath(app, object, env)}/new`)}
          >
            {t('view.newRecord')}
          </Button>
        ) : undefined
      }
    >
      <div className="m-toolbar">
        {spec.titleField && (
          <SearchBar
            className="m-toolbar-search"
            placeholder={t('mobile.search')}
            onSearch={(q) => setSearch(q)}
            onClear={() => setSearch('')}
          />
        )}
        {fFields.length > 0 && (
          <Badge content={active || null}>
            <Button size="small" onClick={() => setFilterOpen(true)}>
              {t('mobile.filter')}
            </Button>
          </Badge>
        )}
      </div>
      {groups ? (
        <KanbanSections
          app={app}
          m={m}
          object={object}
          view={view}
          groups={groups}
          search={search}
          filters={filters}
          canCount={!!caps?.has(capabilityId(app, object, 'aggregate'))}
          {...(picker ? { picker } : {})}
          onOpen={(id) => navigate(recordPath(app, object, id, env))}
        />
      ) : (
        <PullToRefresh onRefresh={async () => void (await list.refetch())}>
          {list.error && <ErrorView error={list.error} onRetry={() => void list.refetch()} />}
          {list.isPending && <Loading />}
          {!list.isPending && rows.length === 0 && !list.error && (
            <EmptyState
              size="compact"
              illustration={search || active > 0 ? 'search' : 'list'}
              title={
                search || active > 0
                  ? t('runtime.table.emptyFiltered')
                  : t('runtime.table.empty', { object: m.objects[object]?.title ?? object })
              }
              {...(!search && active === 0 && canCreate
                ? {
                    action: (
                      <Button color="primary" onClick={() => navigate(`${objectPath(app, object, env)}/new`)}>
                        {t('runtime.create', { object: m.objects[object]?.title ?? object })}
                      </Button>
                    ),
                  }
                : {})}
            />
          )}
          <div className="m-cards">
            {rows.map((r) => (
              <RecordCard
                key={String(r.id)}
                spec={spec}
                title={recordTitle(m, object, r)}
                row={r}
                onOpen={() => navigate(recordPath(app, object, String(r.id), env))}
              />
            ))}
          </div>
          {rows.length > 0 && (
            <InfiniteScroll
              hasMore={list.hasNextPage}
              loadMore={async () => {
                await list.fetchNextPage()
              }}
            >
              {list.hasNextPage ? t('common.loading') : t('mobile.noMore')}
            </InfiniteScroll>
          )}
        </PullToRefresh>
      )}
      <FilterPanel
        visible={filterOpen}
        fields={fFields}
        value={filters}
        onClose={() => setFilterOpen(false)}
        onApply={setFilters}
      />
    </Page>
  )
}
