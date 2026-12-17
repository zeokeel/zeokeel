import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import {
  objectSchema,
  type QueryResult,
  type UiManifest,
  useApiClient,
  useLabeledRowsFrom,
  type ViewDef,
} from '@zeokeel/renderer'
import { EmptyState, errorText, type PickerSource } from '@zeokeel/ui'
import { Button, Collapse } from 'antd-mobile'
import { useMemo, useState } from 'react'
import { Loading } from '../layout/Page.tsx'
import { cardSpec, type KanbanGroups, kanbanCountRequest, listRequest, recordTitle } from './model.ts'
import { RecordCard } from './RecordCard.tsx'

export interface KanbanSectionsProps {
  app: string
  m: UiManifest
  object: string
  view: ViewDef | undefined
  groups: KanbanGroups
  search?: string
  filters?: Record<string, unknown>
  /** 当前用户可调用 <obj>.aggregate 时显示各分段的记录数。 */
  canCount?: boolean
  picker?: PickerSource
  onOpen: (id: string) => void
}

const groupKey = (v: string | null) => (v === null ? '\u0000null' : v)

/**
 * 看板视图在移动端：按分组字段分段的卡片列表（第 12.6 节），每段独立分页。
 * 有计数时（ADR-145）：整板没有记录显示整体空状态；空分组默认折叠，标题只显示 "0 条"。
 */
export function KanbanSections(p: KanbanSectionsProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const count = kanbanCountRequest({
    app: p.app,
    m: p.m,
    object: p.object,
    view: p.view,
    ...(p.search ? { search: p.search } : {}),
    ...(p.filters ? { filters: p.filters } : {}),
  })
  const counts = useQuery({
    queryKey: ['aggregate', p.app, p.object, 'mobile-kanban', count.args],
    enabled: !!p.canCount,
    queryFn: ({ signal }) => client.call<QueryResult>(count.capability, count.args, { signal }),
  })
  const byValue = useMemo(() => {
    const out = new Map<string, number>()
    for (const r of counts.data?.items ?? []) {
      const v = r[p.groups.field.name]
      const n = typeof r.n === 'number' ? r.n : Number(r.n)
      if (Number.isFinite(n)) out.set(groupKey(v === null || v === undefined ? null : String(v)), n)
    }
    return out
  }, [counts.data, p.groups.field.name])
  const keys = p.groups.groups.map((g) => groupKey(g.value))
  // 用户展开 / 折叠过之后以用户的为准；之前按计数决定（计数未知时全部展开）
  const [open, setOpen] = useState<string[] | null>(null)
  const countOf = (k: string) => (counts.data ? (byValue.get(k) ?? 0) : undefined)
  // 有计数能力时等计数到达再渲染分段：初始展开状态一次确定，空分组不会先展开再收起（计数失败时全部展开）
  if (p.canCount && counts.isPending) return <Loading />
  if (counts.data && keys.every((k) => countOf(k) === 0)) {
    const filtered = !!p.search || Object.keys(p.filters ?? {}).length > 0
    return (
      <EmptyState
        illustration={filtered ? 'search' : 'list'}
        title={
          filtered
            ? t('runtime.table.emptyFiltered')
            : t('runtime.table.empty', { object: p.m.objects[p.object]?.title ?? p.object })
        }
      />
    )
  }
  const activeKey = open ?? keys.filter((k) => countOf(k) !== 0)
  return (
    <Collapse
      activeKey={activeKey}
      onChange={(v) => setOpen(Array.isArray(v) ? v : [])}
      className="m-kanban"
      data-kanban-field={p.groups.field.name}
    >
      {p.groups.groups.map((g) => {
        const k = groupKey(g.value)
        const n = countOf(k)
        return (
          <Collapse.Panel
            key={k}
            title={
              <span
                className="m-kanban-head"
                data-group={g.value ?? ''}
                {...(n !== undefined ? { 'data-empty': String(n === 0) } : {})}
              >
                <span className="m-kanban-title">{g.title ?? t('mobile.kanban.ungrouped')}</span>
                {n !== undefined && <span className="m-kanban-count">{t('mobile.kanban.count', { count: n })}</span>}
              </span>
            }
          >
            <GroupList {...p} value={g.value} />
          </Collapse.Panel>
        )
      })}
    </Collapse>
  )
}

function GroupList(p: KanbanSectionsProps & { value: string | null }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const spec = useMemo(() => cardSpec(p.m, p.object, p.view), [p.m, p.object, p.view])
  const first = listRequest({
    app: p.app,
    m: p.m,
    object: p.object,
    view: p.view,
    group: { field: p.groups.field.name, value: p.value },
    ...(p.search ? { search: p.search } : {}),
    ...(p.filters ? { filters: p.filters } : {}),
  })
  const list = useInfiniteQuery({
    queryKey: ['query', p.app, 'mobile-kanban', first.args],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<QueryResult>(first.capability, pageParam ? { ...first.args, cursor: pageParam } : first.args, {
        signal,
      }),
    getNextPageParam: (last) => (last.hasMore && last.nextCursor ? last.nextCursor : undefined),
  })
  const rows = useLabeledRowsFrom(p.picker, list.data?.pages.flatMap((x) => x.items) ?? [], objectSchema(p.m, p.object))
  const group = p.value ?? ''
  if (list.error)
    return (
      <div className="m-hint" data-group-list={group}>
        {errorText(t, list.error)}
      </div>
    )
  if (list.isPending)
    return (
      <div className="m-hint" data-group-list={group}>
        {t('common.loading')}
      </div>
    )
  if (rows.length === 0) {
    return (
      <div className="m-hint m-kanban-none" data-group-list={group}>
        {t('mobile.kanban.emptyGroup')}
      </div>
    )
  }
  return (
    <div className="m-cards m-kanban-cards" data-group-list={group}>
      {rows.map((r) => (
        <RecordCard
          key={String(r.id)}
          spec={spec}
          title={recordTitle(p.m, p.object, r)}
          row={r}
          onOpen={() => p.onOpen(String(r.id))}
        />
      ))}
      {list.hasNextPage && (
        <Button size="small" fill="outline" loading={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>
          {t('mobile.kanban.loadMore')}
        </Button>
      )}
    </div>
  )
}
