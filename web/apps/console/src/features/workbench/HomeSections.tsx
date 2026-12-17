// AI 首页的区块（ADR-441）：待办大数字条、下一步建议、最近，以及助理不可用的说明（ADR-440）。
// 只被按需加载的 AI 首页（assistant/AiHome.tsx）引用，不进入首屏入口。

import { CheckCircleOutlined, RightOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import {
  type AppItemV2,
  type FederationConnectionsOutput,
  getAssistantStatus,
  type IdpListOutput,
  type RecentEntry,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EnvBadge, tokens } from '@zeokeel/ui'
import { Alert } from 'antd'
import { Link } from 'react-router'
import { recentHref } from '../../shared/recent.ts'
import { useTodoCount } from '../../shared/todoQueries.ts'
import { appAccessOf, recentLabel, recentSubline } from '../../shared/workbenchLogic.ts'
import { useConsoleContext } from '../../shell/useConsole.ts'
import {
  useBrowserLink,
  useBrowserLinkPending,
  useConversationList,
  usePendingSummary,
} from '../assistant/aiworkHooks.ts'
import { connectionState } from '../federation/logic.ts'
import { useCapabilities } from '../useNav.ts'
import { nextSteps, type StepId, stepsSettled, type TodoTile, todoTiles } from './homeLogic.ts'
import { useRelativeTime } from './TodoList.tsx'
import './home.css'

export const ASSISTANT_STATUS_KEY = ['platform.assistant.status'] as const

export type AssistantNotice = 'disabled' | 'not_configured' | 'unavailable'

const noticeOf = (r: string | undefined): AssistantNotice =>
  r === 'not_configured' || r === 'disabled' ? r : 'unavailable'

/** platform.assistant.status：AI 是否已配置、个人助理是否可用（原因）。 */
export function useAssistantStatus() {
  const client = useApiClient()
  const ctx = useConsoleContext()
  const q = useQuery({
    queryKey: ASSISTANT_STATUS_KEY,
    retry: false,
    staleTime: 60_000,
    queryFn: ({ signal }) => getAssistantStatus(client, { signal }),
  })
  // 没有个人助理能力即不可用；旧后端没有 personal 段按可用处理；读取失败按暂时不可用
  const notice: AssistantNotice | undefined = !ctx.hasAssistant
    ? ctx.ready
      ? 'disabled'
      : undefined
    : q.isError
      ? 'unavailable'
      : q.data?.personal && !q.data.personal.available
        ? noticeOf(q.data.personal.reason)
        : undefined
  return {
    pending: !ctx.ready || (ctx.hasAssistant && q.isPending),
    configured: q.data ? q.data.configured : q.isError ? false : undefined,
    notice,
  }
}

/** 助理不可用时在输入框位置说明原因（ADR-440）。 */
export function HomeNotice({ reason }: { reason: AssistantNotice }) {
  const { t } = useTranslation()
  return (
    <Alert
      type="info"
      showIcon
      data-zk="home-assistant-notice"
      data-reason={reason}
      title={t(`assistantWorkbench.home.${reason}`)}
    />
  )
}

function SectionHead({ id, title, more }: { id: string; title: string; more?: { to: string; label: string } }) {
  return (
    <div className="zk-home-head">
      <h2 id={id} className="zk-home-title">
        {title}
      </h2>
      {more && (
        <Link to={more.to} className="zk-home-more">
          {more.label}
          <RightOutlined aria-hidden="true" style={{ fontSize: tokens.font.size.xs }} />
        </Link>
      )}
    </div>
  )
}

/** 待办大数字条（展示）：四项分别直达；全为 0 时一行轻提示；数据未到时同高占位。 */
export function TodoStripView({ tiles }: { tiles: TodoTile[] | undefined }) {
  const { t } = useTranslation()
  const clear = tiles?.every((x) => x.count === 0)
  return (
    <section
      data-zk="home-todo"
      data-state={tiles ? (clear ? 'clear' : 'open') : 'loading'}
      aria-labelledby="home-todo-title"
      className="zk-home-section"
    >
      <SectionHead
        id="home-todo-title"
        title={t('aiHome.todo.title')}
        more={{ to: '/todo', label: t('aiHome.todo.viewAll') }}
      />
      {!tiles ? (
        <div className="zk-home-busy" aria-busy="true" style={{ height: 92 }} />
      ) : clear ? (
        <div className="zk-home-clear" role="status" style={{ height: 92 }}>
          <CheckCircleOutlined aria-hidden="true" />
          {t('aiHome.todo.clear')}
        </div>
      ) : (
        <div className="zk-home-tiles">
          {tiles.map((x) => {
            const label = t(`aiHome.todo.${x.key}`)
            return (
              <Link
                key={x.key}
                to={x.href}
                className="zk-home-tile"
                data-zk="home-todo-tile"
                data-key={x.key}
                data-zero={x.count === 0}
                aria-label={t('aiHome.todo.aria', { label, count: x.count })}
              >
                <span className="zk-home-num">{x.count}</span>
                <span className="zk-home-label">{label}</span>
              </Link>
            )
          })}
        </div>
      )}
    </section>
  )
}

/**
 * 待办大数字条：platform.todo.count + 待处理汇总（platform.me.pending；旧后端没有时退回 "最后任务在等你的对话"，
 * 与左侧栏 "待办" 角标同一来源）。
 */
/** 待办大数字条的数据；undefined 表示还没读到。 */
export function useTodoTiles(): TodoTile[] | undefined {
  const count = useTodoCount()
  const s = usePendingSummary()
  const p = { assistant: { count: s?.waiting ?? 0 }, confirmations: { count: s?.confirmations ?? 0 } }
  return count.isError ? todoTiles({ open: 0, bySource: {}, byApp: {} }, p) : todoTiles(count.data, p)
}

const STEP_LINK: Partial<Record<StepId, string>> = {
  configureAi: '/admin/models',
  enterpriseApps: '/admin/login-methods',
  connectors: '/me/connections',
  browser: '/me/browser',
}

/** 下一步建议（展示）：链接直达；构建第一个应用、试试助理由首页处理（切换模式 / 填入示例）。 */
export function NextStepsView({ steps, onAction }: { steps: StepId[]; onAction: (s: StepId) => void }) {
  const { t } = useTranslation()
  if (steps.length === 0) return null
  return (
    <section data-zk="home-next" aria-labelledby="home-next-title" className="zk-home-section">
      <SectionHead id="home-next-title" title={t('aiHome.next.title')} />
      <div className="zk-home-steps">
        {steps.map((s) => {
          const to = STEP_LINK[s]
          const action = (
            <>
              {t(`aiHome.next.${s}.action`)}
              <RightOutlined aria-hidden="true" style={{ fontSize: 10 }} />
            </>
          )
          return (
            <div key={s} className="zk-home-step" data-step={s}>
              <span className="zk-home-step-title">{t(`aiHome.next.${s}.title`)}</span>
              <span className="zk-home-step-desc">{t(`aiHome.next.${s}.desc`)}</span>
              {to ? (
                <Link to={to} className="zk-home-step-action" data-action={`home-next-${s}`}>
                  {action}
                </Link>
              ) : (
                <button
                  type="button"
                  className="zk-home-step-action"
                  data-action={`home-next-${s}`}
                  onClick={() => onAction(s)}
                >
                  {action}
                </button>
              )}
            </div>
          )
        })}
      </div>
    </section>
  )
}

const IM_KINDS = new Set(['wecom', 'dingtalk', 'feishu'])

/** 查询正在首次读取（不可读取而未启用的查询不算）。 */
const loading = (q: { isPending: boolean; fetchStatus: string }) => q.isPending && q.fetchStatus === 'fetching'

/** 下一步建议：按身份与状态（ADR-441）；各项状态只在有权读取时查询。settled：各项都已读到，可以一次出齐。 */
export function useNextSteps({
  aiConfigured,
  statusPending,
  assistant,
}: {
  aiConfigured: boolean | undefined
  statusPending: boolean
  assistant: boolean
}): { steps: StepId[]; settled: boolean } {
  const client = useApiClient()
  const ctx = useConsoleContext()
  const caps = useCapabilities()
  const admin = ctx.overview
  const idp = useQuery({
    queryKey: ['platform.idp.list'],
    enabled: admin && (caps?.has('platform.idp.list') ?? false),
    retry: false,
    staleTime: 60_000,
    queryFn: () => client.call<IdpListOutput>('platform.idp.list'),
  })
  const canConnect = (caps?.has('platform.federation.connections') ?? false) && ctx.abilities.includes('me.connections')
  const conns = useQuery({
    queryKey: ['platform.federation.connections'],
    enabled: canConnect,
    retry: false,
    staleTime: 60_000,
    queryFn: () => client.call<FederationConnectionsOutput>('platform.federation.connections'),
  })
  const list = useConversationList()
  const link = useBrowserLink() // 与左侧栏共用同一查询
  const linkPending = useBrowserLinkPending()
  const steps = nextSteps({
    admin,
    canBuild: ctx.canBuild,
    assistant,
    aiConfigured,
    imConfigured: idp.data ? idp.data.items.some((x) => x.enabled && IM_KINDS.has(x.kind)) : undefined,
    builtApps: ctx.ready ? ctx.apps.filter((a) => appAccessOf(a, ctx.perms).develop).length : undefined,
    conversations: assistant && list.data ? list.data.items.length : undefined,
    connectorsPending: conns.data
      ? conns.data.servers.filter((s) => {
          const st = connectionState(s)
          return st === 'disconnected' || st === 'expired'
        }).length
      : undefined,
    browser: assistant ? link.kind : 'hidden',
  })
  const settled = stepsSettled({
    ready: ctx.ready && caps !== undefined,
    statusPending,
    queriesPending: [loading(idp), loading(conns), assistant && loading(list), assistant && linkPending],
  })
  return { steps, settled }
}

/** 最近（展示）：紧凑两列文字列表，不显示图标；没有记录时不出现。 */
export function RecentView({
  items,
  apps,
}: {
  items: readonly RecentEntry[]
  apps: ReadonlyArray<Pick<AppItemV2, 'key' | 'name'>>
}) {
  const { t } = useTranslation()
  const rel = useRelativeTime()
  if (items.length === 0) return null
  return (
    <section data-zk="home-recent" aria-labelledby="home-recent-title" className="zk-home-section">
      <SectionHead id="home-recent-title" title={t('aiHome.recent.title')} />
      <ul className="zk-home-recent">
        {items.slice(0, 6).map((e) => {
          const a = apps.find((x) => x.key === e.app)
          const sub = recentSubline(e, a)
          return (
            <li key={`${e.app}/${e.env}/${e.object ?? ''}/${e.id ?? ''}`}>
              <Link to={recentHref(e)}>
                <span className="zk-home-recent-title">{recentLabel(e, a)}</span>
                <span className="zk-home-recent-sub">{sub}</span>
                {e.env === 'test' && <EnvBadge size="small" />}
                <span className="zk-home-recent-time">{rel(e.at)}</span>
              </Link>
            </li>
          )
        })}
      </ul>
    </section>
  )
}

/** 最近：个人偏好 recent 的前 6 条。 */
