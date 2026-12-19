import { useInfiniteQuery } from '@tanstack/react-query'
import type { TodoListInput, TodoListOutput, TodoSource } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, PageHeader, tokens } from '@zeokeel/ui'
import { Button, Segmented, Skeleton, Tabs } from 'antd'
import { useSearchParams } from 'react-router'
import { TODO_KEY, useDismissTodo, useTodoApps, useTodoCount } from '../../shared/todoQueries.ts'
import { PendingGroups } from '../pending/PendingGroups.tsx'
import { usePending } from '../pending/queries.ts'
import { TodoListNamed } from './TodoList.tsx'

type Status = 'open' | 'done'
type SourceFilter = 'all' | TodoSource
const SOURCES: readonly SourceFilter[] = ['all', 'approval', 'cc', 'external']

/** 地址参数 → 筛选条件（?status=done&source=cc）；非法值回到默认。 */
export function todoFilters(p: URLSearchParams): { status: Status; source: SourceFilter } {
  const status = p.get('status') === 'done' ? 'done' : 'open'
  const s = p.get('source') ?? 'all'
  return { status, source: (SOURCES as readonly string[]).includes(s) ? (s as SourceFilter) : 'all' }
}

/**
 * /todo：待我处理（ADR-246）。顶部 "助理在等你" 与 "待你确认"（有内容才出现，platform.me.pending），
 * 其下为待办中心（ADR-092）：待处理 / 已处理，按来源筛选，分页加载。
 */
export function TodoCenterPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const apps = useTodoApps()
  const [params, setParams] = useSearchParams()
  const { status, source } = todoFilters(params)
  const count = useTodoCount()
  const pending = usePending()
  const { dismiss, dismissing } = useDismissTodo()
  const q = useInfiniteQuery({
    queryKey: [TODO_KEY, 'list', 'center', status, source],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) => {
      const args: TodoListInput = { status, limit: 20 }
      if (source !== 'all') args.source = source
      if (pageParam) args.cursor = pageParam
      return client.call<TodoListOutput>('platform.todo.list', { ...args }, { signal })
    },
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const set = (k: string, v: string, def: string) =>
    setParams(
      (s) => {
        const n = new URLSearchParams(s)
        if (v === def) n.delete(k)
        else n.set(k, v)
        return n
      },
      { replace: true },
    )
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  const n = (s: SourceFilter) => (s === 'all' ? count.data?.open : count.data?.bySource[s])
  return (
    <div>
      <PageHeader title={t('todo.title')} />
      {status === 'open' &&
        pending.data &&
        pending.data.assistant.count + pending.data.confirmations.count + pending.data.browser.count > 0 && (
          <section className="zk-section" data-zk="todo-pending" style={{ marginBlockEnd: tokens.space[4] }}>
            <PendingGroups data={pending.data} />
          </section>
        )}
      <section className="zk-section" data-zk="todo-center" aria-label={t('todo.title')}>
        {/* 分类页签与列表在同一个卡片里（第 12.10.4 节 列表布局，ADR-480） */}
        <div style={{ paddingInline: tokens.layout.cardPadding }}>
          <Tabs
            activeKey={status}
            tabBarStyle={{ marginBottom: 0 }}
            onChange={(k) => set('status', k, 'open')}
            items={(['open', 'done'] as const).map((k) => ({
              key: k,
              label: k === 'open' && count.data ? `${t('todo.tabs.open')} ${count.data.open}` : t(`todo.tabs.${k}`),
            }))}
            tabBarExtraContent={
              <Segmented
                size="small"
                aria-label={t('todo.source.all')}
                value={source}
                onChange={(v) => set('source', String(v), 'all')}
                options={SOURCES.map((s) => {
                  const c = status === 'open' ? n(s) : undefined
                  return { value: s, label: c ? `${t(`todo.source.${s}`)} ${c}` : t(`todo.source.${s}`) }
                })}
              />
            }
          />
        </div>
        {q.error ? (
          <div className="zk-section-body">
            <ErrorState error={q.error} onRetry={() => void q.refetch()} size="compact" />
          </div>
        ) : q.isPending ? (
          <div className="zk-section-body">
            <Skeleton active paragraph={{ rows: 4 }} title={false} />
          </div>
        ) : items.length === 0 ? (
          <EmptyState
            size="compact"
            illustration="inbox"
            title={t(status === 'open' ? 'todo.empty.open' : 'todo.empty.done')}
            description={t(status === 'open' ? 'todo.empty.openHint' : 'todo.empty.doneHint')}
          />
        ) : (
          <TodoListNamed
            items={items}
            apps={apps}
            dismissing={dismissing}
            onDismiss={(id) => dismiss(id, t('todo.dismissed'))}
          />
        )}
        {q.hasNextPage && (
          <div style={{ textAlign: 'center', padding: tokens.space[4] }}>
            <Button onClick={() => void q.fetchNextPage()} loading={q.isFetchingNextPage}>
              {t('common.loadMore')}
            </Button>
          </div>
        )}
      </section>
    </div>
  )
}
