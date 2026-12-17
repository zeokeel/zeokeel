import { useInfiniteQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import {
  type HistoryRaw,
  HistoryTimeline,
  historyItems,
  type ObjectSchema,
  type StateMachineInfo,
  useApiClient,
  useHistoryLabels,
  useManifest,
  useUserNames,
} from '@zeokeel/renderer'
import { ErrorState, getTimeZone, usePickerSource } from '@zeokeel/ui'
import { Button, Skeleton } from 'antd'
import { useMemo } from 'react'

/**
 * 变更历史视图：新建汇总为一行，隐藏系统字段，流转显示 DSL 标题，
 * 人员、部门、引用值与操作人显示名称（共用渲染器的 HistoryTimeline，第 12.3.2 节）。
 */
export function HistoryView({
  items,
  schema,
  stateMachine,
  names,
  actorName,
}: {
  items: readonly HistoryRaw[]
  schema: ObjectSchema
  stateMachine?: StateMachineInfo
  names?: ReadonlyMap<string, string>
  actorName?: (id: string) => string
}) {
  const { t, i18n } = useTranslation()
  const fmt = {
    locale: i18n.language,
    timeZone: getTimeZone(),
    yes: t('common.yes'),
    no: t('common.no'),
  }
  const shown = historyItems(items, schema, stateMachine, { ownerTitle: t('runtime.history.owner') })
  return <HistoryTimeline items={shown} names={names ?? new Map()} fmt={fmt} {...(actorName ? { actorName } : {})} />
}

/** 记录变更历史（<app>.<obj>.history，第 7.9 节），分页加载。 */
export function HistorySection({
  app,
  object,
  id,
  schema,
}: {
  app: string
  object: string
  id: string
  schema: ObjectSchema
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const manifest = useManifest(app)
  const q = useInfiniteQuery({
    // 分页缓存（{pages}）与渲染器默认历史区块的单页缓存分开（ADR-219），前缀相同仍可一并失效
    queryKey: ['history', app, object, id, 'pages'],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<{ items: HistoryRaw[]; nextCursor?: string; hasMore?: boolean }>(
        `${app}.${object}.history`,
        { id, limit: 50, ...(pageParam ? { cursor: pageParam } : {}) },
        { signal },
      ),
    getNextPageParam: (last) => (last.hasMore !== false && last.nextCursor ? last.nextCursor : undefined),
  })
  const raw = useMemo(() => q.data?.pages.flatMap((p) => p.items) ?? [], [q.data])
  const sm = manifest.data?.objects[object]?.stateMachine
  const items = useMemo(() => historyItems(raw, schema, sm), [raw, schema, sm])
  const names = useHistoryLabels(usePickerSource(), items)
  const userName = useUserNames(items.flatMap((h) => (h.actorId ? [h.actorId] : [])))
  if (q.error) return <ErrorState error={q.error} size="compact" onRetry={() => void q.refetch()} />
  if (!q.data) return <Skeleton active />
  return (
    <>
      <HistoryView
        items={raw}
        schema={schema}
        {...(sm ? { stateMachine: sm } : {})}
        names={names}
        actorName={(id) => userName(id)}
      />
      {q.hasNextPage && (
        <Button size="small" loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
          {t('common.loadMore')}
        </Button>
      )}
    </>
  )
}
