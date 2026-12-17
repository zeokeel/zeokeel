import { useInfiniteQuery, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type ApprovalInstanceItem,
  type ApprovalListInstancesOutput,
  type ApprovalListTasksOutput,
  type ApprovalTaskItem,
  dueState,
  type TodoItem,
  type TodoListOutput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useSiteEnv, useUserNames } from '@zeokeel/renderer'
import { EmptyState, EnvBadge, errorText, StatusTag, useDateTimeFormat } from '@zeokeel/ui'
import { Button, InfiniteScroll, List, PullToRefresh, Tabs, Tag, Toast } from 'antd-mobile'
import { useNavigate, useParams, useSearchParams } from 'react-router'
import {
  type ApprovalTab,
  approvalListRequest,
  approvalTabs,
  emptyKey,
  type MergedRow,
  mergeRows,
  rowDescription,
  tabKey,
  todoApps,
  todoTab,
} from '../approvals/model.ts'
import { todoListArgs, todoRowTarget, usesTodoList } from '../approvals/todoModel.ts'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { approvalPath } from '../paths.ts'
import { useApps } from './AppsPage.tsx'
import { PendingSection } from './PendingSection.tsx'

type Item = ApprovalTaskItem | ApprovalInstanceItem
type Out = ApprovalListTasksOutput | ApprovalListInstancesOutput

function Row({
  row,
  showApp,
  nameOf,
  delegated = false,
}: {
  row: MergedRow<Item>
  showApp: boolean
  nameOf: (id?: string | null) => string
  /** 我委托的：说明由谁代审。 */
  delegated?: boolean
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const env = useSiteEnv()
  const it = row.item
  const status =
    'taskId' in it
      ? t(`approval.taskStatus.${it.status}`, { defaultValue: it.status })
      : t(`approval.status.${it.status}`, { defaultValue: it.status })
  const df = useDateTimeFormat()
  return (
    <List.Item
      onClick={() => navigate(approvalPath(row.app.key, row.instanceId, env))}
      description={[
        rowDescription(it, nameOf, t('approval.systemInitiator'), (v) => df.relative(v)),
        delegated && 'assigneeId' in it && it.assigneeId
          ? t('approvalFlow.delegatedTo', { name: nameOf(it.assigneeId) })
          : '',
      ]
        .filter(Boolean)
        .join(' · ')}
      extra={<Tag fill="outline">{status}</Tag>}
    >
      {showApp && <Tag className="m-app-tag">{row.app.name}</Tag>}
      {it.title ?? it.approval ?? ''}
    </List.Item>
  )
}

/** 单个应用（后端不支持游标分页，只取最近一批）。 */
function AppList({ app, tab }: { app: { key: string; name: string; status: string }; tab: ApprovalTab }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const nameOf = useUserNames()
  const q = useQuery({
    queryKey: ['approval.list', app.key, tab, 'mobile'],
    queryFn: ({ signal }) => {
      const r = approvalListRequest(app.key, tab)
      return client.call<Out>(r.capability, r.args, { signal })
    },
  })
  const rows = mergeRows<Item>([{ app, items: (q.data?.items ?? []) as Item[] }])
  return (
    <PullToRefresh onRefresh={async () => void (await q.refetch())}>
      {q.error && <ErrorView error={q.error} onRetry={() => void q.refetch()} />}
      {q.isPending && <Loading />}
      {!q.isPending && !q.error && rows.length === 0 && (
        <EmptyState
          size="compact"
          illustration="inbox"
          title={t(emptyKey(tab))}
          description={t(`${emptyKey(tab)}Hint`)}
        />
      )}
      <List>
        {rows.map((r) => (
          <Row key={r.key} row={r} showApp={false} nameOf={nameOf} delegated={tab === 'delegated'} />
        ))}
      </List>
    </PullToRefresh>
  )
}

/** 全部应用：各应用第一页合并（单个应用失败不影响其他应用）。 */
function AllApps({ apps, tab }: { apps: Array<{ key: string; name: string; status: string }>; tab: ApprovalTab }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const nameOf = useUserNames()
  const results = useQueries({
    queries: apps.map((a) => ({
      queryKey: ['approval.list', a.key, tab, 'mobile-all'],
      retry: false,
      queryFn: async ({ signal }: { signal: AbortSignal }) => {
        const r = approvalListRequest(a.key, tab)
        return { app: a, items: (await client.call<Out>(r.capability, r.args, { signal })).items as Item[] }
      },
    })),
  })
  const rows = mergeRows<Item>(results.flatMap((r) => (r.data ? [r.data] : [])))
  const pending = results.some((r) => r.isPending)
  return (
    <PullToRefresh onRefresh={async () => void (await Promise.all(results.map((r) => r.refetch())))}>
      {pending && rows.length === 0 && <Loading />}
      {!pending && rows.length === 0 && (
        <EmptyState
          size="compact"
          illustration="inbox"
          title={t(emptyKey(tab))}
          description={t(`${emptyKey(tab)}Hint`)}
        />
      )}
      <List>
        {rows.map((r) => (
          <Row key={r.key} row={r} showApp nameOf={nameOf} delegated={tab === 'delegated'} />
        ))}
      </List>
    </PullToRefresh>
  )
}

const TODO_KEY = 'todo'

/** 统一待办的一行：审批与抄送进入审批详情；外部待办在新窗口打开，可标记完成。 */
function TodoRow({
  it,
  showApp,
  onDismiss,
  userName,
}: {
  it: TodoItem
  showApp: boolean
  onDismiss: (id: string) => void
  userName: (id: string | null | undefined) => string
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const target = todoRowTarget(it)
  const df = useDateTimeFormat()
  const due = dueState(it.dueAt)
  const external = it.source === 'external'
  const desc = [
    external ? t('todo.externalSystem', { system: it.system ?? '' }) : '',
    it.summary ?? '',
    df.relative(it.createdAt),
  ]
    .filter(Boolean)
    .join(' · ')
  return (
    <List.Item
      data-todo-source={it.source}
      onClick={() => {
        if (target?.kind === 'internal') navigate(target.path)
        else if (target?.kind === 'external') window.open(target.url, '_blank', 'noopener,noreferrer')
      }}
      description={desc}
      extra={
        external ? (
          <Button
            size="mini"
            data-action="dismiss"
            onClick={(e) => {
              e.stopPropagation()
              onDismiss(it.id)
            }}
          >
            {t('todo.dismiss')}
          </Button>
        ) : due === 'overdue' ? (
          <StatusTag tone="error">{t('todo.overdue')}</StatusTag>
        ) : undefined
      }
    >
      {showApp && it.appName && <Tag className="m-app-tag">{it.appName}</Tag>}
      {it.source === 'cc' && <Tag className="m-app-tag">{t('todo.tag.cc')}</Tag>}
      {it.env === 'test' && (
        <span className="m-app-tag">
          <EnvBadge size="small" />
        </span>
      )}
      {it.delegatedFrom && (
        <Tag className="m-app-tag">
          {userName(it.delegatedFrom)
            ? t('todo.delegatedFrom', { name: userName(it.delegatedFrom) })
            : t('todo.tag.delegated')}
        </Tag>
      )}
      {it.title || t('todo.fallback')}
      {external && ' ↗'}
    </List.Item>
  )
}

/** 我的待办、抄送我的：服务端汇总的统一待办（platform.todo.list，ADR-092），游标分页。 */
function TodoFeed({ tab, app }: { tab: ApprovalTab; app: string | null }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const q = useInfiniteQuery({
    queryKey: [TODO_KEY, 'mobile', tab, app],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<TodoListOutput>('platform.todo.list', todoListArgs(tab, app, pageParam), { signal }),
    getNextPageParam: (last) => last.nextCursor || undefined,
  })
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  // 委托的待办显示原审批人姓名
  const userName = useUserNames(items.map((it) => it.delegatedFrom))
  const dismiss = async (id: string) => {
    try {
      await client.call('platform.todo.dismiss', { id }, idem())
      Toast.show({ content: t('todo.dismissed') })
      await qc.invalidateQueries({ queryKey: [TODO_KEY] })
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
    }
  }
  return (
    <PullToRefresh onRefresh={async () => void (await q.refetch())}>
      {q.error && <ErrorView error={q.error} onRetry={() => void q.refetch()} />}
      {q.isPending && <Loading />}
      {!q.isPending && !q.error && items.length === 0 && (
        <EmptyState
          size="compact"
          illustration="inbox"
          title={t(emptyKey(tab))}
          description={t(`${emptyKey(tab)}Hint`)}
        />
      )}
      <List>
        {items.map((it) => (
          <TodoRow key={it.id} it={it} showApp={!app} userName={userName} onDismiss={(id) => void dismiss(id)} />
        ))}
      </List>
      {items.length > 0 && (
        <InfiniteScroll
          hasMore={q.hasNextPage}
          loadMore={async () => void (await q.fetchNextPage({ throwOnError: true }))}
        >
          {q.hasNextPage ? t('common.loading') : t('mobile.noMore')}
        </InfiniteScroll>
      )}
    </PullToRefresh>
  )
}

/** /todo[?app=&tab=]：我的待办、我发起的、我参与的（第 12.6 节）。 */
export function TodoPage() {
  const { t } = useTranslation()
  const [search, setSearch] = useSearchParams()
  const params = useParams()
  const apps = useApps()
  // 站点内的待办（/a/:app/todo）只列本应用
  const only = search.get('app') ?? params.app ?? null
  const tab = todoTab(search.get('tab'))
  const list = apps.data ? todoApps(apps.data, only) : []
  return (
    <Page title={only ? `${t('nav.myTasks')} · ${list[0]?.name ?? only}` : t('nav.myTasks')} back={!!only}>
      <Tabs
        activeKey={tab}
        onChange={(k) =>
          setSearch(
            (s) => {
              const n = new URLSearchParams(s)
              n.set('tab', k)
              return n
            },
            { replace: true },
          )
        }
      >
        {approvalTabs.map((k) => (
          <Tabs.Tab key={k} title={t(tabKey(k))} />
        ))}
      </Tabs>
      {!only && tab === 'tasks' && <PendingSection />}
      {!usesTodoList(tab) && apps.error && <ErrorView error={apps.error} onRetry={() => void apps.refetch()} />}
      {!usesTodoList(tab) && apps.isPending && <Loading />}
      {usesTodoList(tab) ? (
        <TodoFeed key={`${only ?? ''}/${tab}`} tab={tab} app={only} />
      ) : (
        apps.data &&
        (only ? (
          list[0] ? (
            <AppList key={`${only}/${tab}`} app={list[0]} tab={tab} />
          ) : (
            <EmptyState illustration="search" title={t('common.notFound')} />
          )
        ) : (
          <AllApps key={tab} apps={list} tab={tab} />
        ))
      )}
    </Page>
  )
}
