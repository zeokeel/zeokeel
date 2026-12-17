import { useQuery } from '@tanstack/react-query'
import type { ApiClient } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  capabilityId,
  childCountArgs,
  childCounts,
  levelQuery,
  objectSchema,
  type QueryResult,
  queryArgs,
  type TreeSpec,
  type UiManifest,
  useLabeledRowsFrom,
  type ViewDef,
} from '@zeokeel/renderer'
import { EmptyState, type PickerSource } from '@zeokeel/ui'
import { Button, List } from 'antd-mobile'
import { useState } from 'react'
import { ErrorView, Loading } from '../layout/Page.tsx'
import { recordTitle } from './model.ts'

export interface TreeListProps {
  app: string
  m: UiManifest
  view: ViewDef
  client: ApiClient
  picker: PickerSource | undefined
  canCount: boolean
  onOpen: (id: string) => void
}

/**
 * 树形视图在移动端（第 12.6 节、ADR-088）：逐层列表。点有下级的行进入下一层，"详情" 打开记录；
 * 顶部面包屑返回上级。
 */
export function TreeList({ app, m, view, client, picker, canCount, onOpen }: TreeListProps) {
  const { t } = useTranslation()
  const object = view.spec.object
  const spec = view.spec.tree as TreeSpec
  const schema = objectSchema(m, object)
  const titleField = spec.titleField ?? m.objects[object]?.titleField ?? 'id'
  const [path, setPath] = useState<{ id: string; title: string }[]>([])
  const parent = path[path.length - 1]?.id
  const q = useQuery({
    queryKey: ['query', app, object, 'mobile-tree', parent ?? null, canCount],
    queryFn: async ({ signal }) => {
      const lq = levelQuery({ ...spec, titleField }, parent, view.spec.filter, titleField === 'id' ? [] : [titleField])
      const r = await client.call<QueryResult>(
        capabilityId(app, object, 'query'),
        queryArgs({
          fields: lq.fields,
          filter: lq.filter,
          sort: lq.sort,
          limit: lq.limit,
          ...(schema.properties?.[titleField]?.['x-zeokeel-ref'] ? { expand: [titleField] } : {}),
        }),
        { signal },
      )
      const ids = r.items.map((x) => String(x.id))
      let counts = new Map<string, number>()
      if (canCount && ids.length > 0) {
        const agg = await client.call<{ items: Record<string, unknown>[] }>(
          capabilityId(app, object, 'aggregate'),
          childCountArgs(spec.parentField, ids),
          { signal },
        )
        counts = childCounts(agg.items, spec.parentField)
      }
      return { items: r.items, counts, hasMore: r.hasMore }
    },
  })
  const rows = useLabeledRowsFrom(picker, q.data?.items ?? [], schema)
  return (
    <div className="m-tree" data-tree-level={path.length}>
      <nav className="m-tree-crumbs" aria-label={view.title ?? object}>
        <Button size="mini" fill="none" color={path.length ? 'primary' : 'default'} onClick={() => setPath([])}>
          {t('tree.root')}
        </Button>
        {path.map((p, i) => (
          <span key={p.id} className="m-tree-crumb">
            <span aria-hidden>/</span>
            <Button
              size="mini"
              fill="none"
              color={i < path.length - 1 ? 'primary' : 'default'}
              onClick={() => setPath(path.slice(0, i + 1))}
            >
              {p.title}
            </Button>
          </span>
        ))}
      </nav>
      {q.error && <ErrorView error={q.error} onRetry={() => void q.refetch()} />}
      {q.isPending && <Loading />}
      {q.data && rows.length === 0 && <EmptyState size="compact" illustration="list" title={t('tree.empty')} />}
      {rows.length > 0 && (
        <List>
          {rows.map((r) => {
            const id = String(r.id)
            const title = recordTitle(m, object, r)
            const n = q.data?.counts.get(id) ?? 0
            return (
              <List.Item
                key={id}
                data-tree-node={id}
                onClick={() => (n > 0 ? setPath([...path, { id, title }]) : onOpen(id))}
                description={n > 0 ? t('tree.children', { count: n }) : undefined}
                arrowIcon={n > 0}
                extra={
                  n > 0 ? (
                    <Button
                      size="mini"
                      fill="none"
                      color="primary"
                      data-action="open"
                      onClick={(e) => {
                        e.stopPropagation()
                        onOpen(id)
                      }}
                    >
                      {t('view.open')}
                    </Button>
                  ) : undefined
                }
              >
                {title}
              </List.Item>
            )
          })}
        </List>
      )}
      {path.length > 0 && (
        <div className="m-tree-up">
          <Button size="small" onClick={() => setPath(path.slice(0, -1))}>
            {t('tree.up')}
          </Button>
        </div>
      )}
    </div>
  )
}
