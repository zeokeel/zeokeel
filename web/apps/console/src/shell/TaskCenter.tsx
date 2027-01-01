import {
  CheckCircleOutlined,
  CloseCircleOutlined,
  ExclamationCircleOutlined,
  LoadingOutlined,
  PauseCircleOutlined,
  UnorderedListOutlined,
} from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import { type AgentTaskItem, type AgentTaskListOutput, listAgentTasks } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, TimeText, tokens } from '@zeokeel/ui'
import { App, Badge, Button, Popover, type PopoverProps, Skeleton, Switch } from 'antd'

import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import {
  activeTaskCount,
  DESKTOP_NOTIFY_KEY,
  type DesktopNotifyMode,
  desktopNotifyMode,
  groupTasks,
  NOTICE_SETTLE_MS,
  notifyDelivery,
  type TaskNotice,
  taskNoticeStyle,
  taskPath,
  taskStateLabelKey,
  taskTransitions,
} from './taskCenter.ts'
import './chrome.css'

type PopoverPlacement = NonNullable<PopoverProps['placement']>

/** 任务中心的查询键：在 ['platform.agent.task.list'] 前缀下，任务列表失效时一起刷新。 */
export const TASK_CENTER_KEY = ['platform.agent.task.list', 'center', 'active'] as const
const LIMIT = 30

function readEnabled(): boolean {
  try {
    return localStorage.getItem(DESKTOP_NOTIFY_KEY) === '1'
  } catch {
    return false
  }
}

const supported = () => typeof window !== 'undefined' && 'Notification' in window

/** 桌面通知开关（本浏览器）：开启时请求授权，被拒绝时说明去哪里打开。 */
function useDesktopNotify(): { mode: DesktopNotifyMode; enable: () => void; disable: () => void } {
  const [enabled, setEnabled] = useState(readEnabled)
  const [permission, setPermission] = useState<NotificationPermission>(() =>
    supported() ? Notification.permission : 'default',
  )
  const save = (v: boolean) => {
    setEnabled(v)
    try {
      localStorage.setItem(DESKTOP_NOTIFY_KEY, v ? '1' : '0')
    } catch {}
  }
  const enable = () => {
    if (!supported()) return
    save(true)
    if (Notification.permission === 'default') void Notification.requestPermission().then(setPermission)
    else setPermission(Notification.permission)
  }
  return {
    mode: desktopNotifyMode({ supported: supported(), permission, enabled }),
    enable,
    disable: () => save(false),
  }
}

/** 本人任务（新的在前）：有未结束的任务时 10 秒刷新一次，否则 60 秒。 */
function useCenterTasks() {
  const client = useApiClient()
  return useQuery<AgentTaskListOutput>({
    queryKey: TASK_CENTER_KEY,
    retry: false,
    refetchInterval: (q) => (activeTaskCount(q.state.data?.items) > 0 ? 10_000 : 60_000),
    queryFn: ({ signal }) => listAgentTasks(client, { limit: LIMIT, signal }),
  })
}

/**
 * 任务状态变化 → 提醒（ADR-353）：页面在后台时发浏览器通知（已开启且授权），在前台且不在该对话时站内提示，
 * 正在看该对话时不打扰。点通知回到对话并定位到该任务。站内通知中心由后端照常写入。
 */
function useTaskNotices(items: readonly AgentTaskItem[] | undefined, mode: DesktopNotifyMode) {
  const { t } = useTranslation()
  const { notification } = App.useApp()
  const navigate = useNavigate()
  const { pathname } = useLocation()
  const prev = useRef<Map<string, string> | undefined>(undefined)
  const mountedAt = useRef(Date.now())
  const here = useRef(pathname)
  here.current = pathname

  const deliver = useCallback(
    (n: TaskNotice) => {
      const path = taskPath(n.task)
      const title = t(`chrome.notify.${n.kind}`)
      const way = notifyDelivery(
        {
          visible: document.visibilityState === 'visible' && document.hasFocus(),
          pathname: here.current,
          desktop: mode,
        },
        n.task,
      )
      if (way === 'desktop') {
        try {
          const d = new Notification(title, { body: n.task.goal, tag: `zeokeel-task-${n.task.id}-${n.task.state}` })
          d.onclick = () => {
            window.focus()
            navigate(path)
            d.close()
          }
        } catch {}
      } else if (way === 'toast') {
        const key = `task-${n.task.id}-${n.task.state}`
        notification.open({
          key,
          placement: 'bottomRight',
          style: taskNoticeStyle(),
          title,
          description: <span className="zk-chrome-clamp">{n.task.goal}</span>,
          actions: (
            <Button
              size="small"
              onClick={() => {
                notification.destroy(key)
                navigate(path)
              }}
            >
              {t('chrome.notify.view')}
            </Button>
          ),
        })
      }
    },
    [mode, navigate, notification, t],
  )

  // 稍等再决定怎么提醒：刚发送时地址要过一会儿才从 /assistant 变成 /assistant/c/…，
  // 抢在前面判断会对正在看的对话弹 "助理在等你处理"
  const deliverRef = useRef(deliver)
  deliverRef.current = deliver
  const timers = useRef<number[]>([])
  useEffect(
    () => () => {
      for (const id of timers.current) window.clearTimeout(id)
    },
    [],
  )
  useEffect(() => {
    if (!items) return
    if (prev.current)
      for (const n of taskTransitions(prev.current, items, mountedAt.current))
        timers.current.push(window.setTimeout(() => deliverRef.current(n), NOTICE_SETTLE_MS))
    prev.current = new Map(items.map((x) => [x.id, x.state]))
  }, [items])
}

const STATE_ICON: Record<string, ReactNode> = {
  queued: <LoadingOutlined />,
  running: <LoadingOutlined />,
  waiting_external: <LoadingOutlined />,
  waiting_user: <ExclamationCircleOutlined />,
  waiting_approval: <ExclamationCircleOutlined />,
  blocked: <PauseCircleOutlined />,
  done: <CheckCircleOutlined />,
  failed: <CloseCircleOutlined />,
  cancelled: <CloseCircleOutlined />,
}

function TaskRow({ task, onOpen }: { task: AgentTaskItem; onOpen: () => void }) {
  const { t } = useTranslation()
  return (
    <Link
      to={taskPath(task)}
      onClick={onOpen}
      className="zk-chrome-task"
      data-zk="task-center-row"
      data-state={task.state}
      data-id={task.id}
    >
      <span className="zk-chrome-task-icon" data-state={task.state} aria-hidden="true">
        {STATE_ICON[task.state] ?? <LoadingOutlined />}
      </span>
      <span className="zk-chrome-task-body">
        <span className="zk-chrome-task-goal">{task.goal}</span>
        <span className="zk-chrome-task-meta">
          {t(taskStateLabelKey(task))} · <TimeText value={task.updatedAt} relative />
        </span>
      </span>
    </Link>
  )
}

function Group({ title, items, onOpen }: { title: string; items: AgentTaskItem[]; onOpen: () => void }) {
  if (items.length === 0) return null
  return (
    <section className="zk-chrome-task-group">
      <h3 className="zk-chrome-task-heading">
        {title}
        <span className="zk-chrome-task-n">{items.length}</span>
      </h3>
      {items.map((x) => (
        <TaskRow key={x.id} task={x} onOpen={onOpen} />
      ))}
    </section>
  )
}

function NotifySetting({ mode, enable, disable }: ReturnType<typeof useDesktopNotify>) {
  const { t } = useTranslation()
  if (mode === 'unsupported') return null
  return (
    <div className="zk-chrome-notify" data-zk="desktop-notify" data-mode={mode}>
      <div style={{ flex: 1, minWidth: 0 }}>
        <div style={{ color: cssVar('color.text'), fontWeight: tokens.font.weight.medium }}>
          {t('chrome.notify.label')}
        </div>
        <div className="zk-chrome-task-meta" style={{ whiteSpace: 'normal' }}>
          {t(mode === 'on' ? 'chrome.notify.on' : mode === 'denied' ? 'chrome.notify.denied' : 'chrome.notify.off')}
        </div>
      </div>
      <Switch
        size="small"
        checked={mode === 'on'}
        disabled={mode === 'denied'}
        aria-label={t('chrome.notify.label')}
        data-action="desktop-notify-toggle"
        onChange={(v) => (v ? enable() : disable())}
      />
    </div>
  )
}

/**
 * 顶栏 "任务"（第 21.3.10 节，ADR-353）：多个任务并行时一处看全进度——进行中、等你处理、最近结束，
 * 点任一条回到对应对话并定位到任务卡片；底部 "全部任务记录" 与桌面通知开关。
 * 按钮上的数量是未结束的任务数（中性色，不用红色：进行中不是告警）。两套外壳共用。
 */
export function TaskCenter({ placement = 'bottomRight' }: { placement?: PopoverPlacement } = {}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const q = useCenterTasks()
  const notify = useDesktopNotify()
  useTaskNotices(q.data?.items, notify.mode)
  const items = q.data?.items ?? []
  const count = activeTaskCount(items)
  const g = groupTasks(items, Date.now())
  const close = () => setOpen(false)
  const content = (
    <div data-zk="task-center" style={{ width: 360, maxWidth: '86vw' }}>
      <div className="zk-chrome-pop-head">
        <span style={{ fontWeight: tokens.font.weight.semibold }}>{t('chrome.tasks.title')}</span>
        <Link to="/assistant/tasks" onClick={close} className="zk-chrome-pop-link" data-action="task-center-all">
          {t('chrome.tasks.all')}
        </Link>
      </div>
      <div style={{ maxHeight: 420, overflowY: 'auto', paddingBlock: tokens.space[1] }}>
        {q.isPending ? (
          <Skeleton active paragraph={{ rows: 3 }} title={false} />
        ) : q.isError ? (
          <div className="zk-chrome-empty">{t('chrome.tasks.loadFailed')}</div>
        ) : g.running.length + g.waiting.length + g.recent.length === 0 ? (
          <div className="zk-chrome-empty" data-zk="task-center-empty">
            {t('chrome.tasks.empty')}
          </div>
        ) : (
          <>
            <Group title={t('chrome.tasks.waiting')} items={g.waiting} onOpen={close} />
            <Group title={t('chrome.tasks.running')} items={g.running} onOpen={close} />
            <Group title={t('chrome.tasks.recent')} items={g.recent} onOpen={close} />
          </>
        )}
      </div>
      <NotifySetting {...notify} />
    </div>
  )
  return (
    <Popover content={content} trigger="click" placement={placement} open={open} onOpenChange={setOpen} arrow={false}>
      <Button
        type="text"
        data-action="task-center"
        aria-label={count > 0 ? t('chrome.tasks.buttonCount', { count }) : t('chrome.tasks.button')}
        title={t('chrome.tasks.button')}
        icon={
          <Badge count={count} size="small" offset={[2, -2]} color={cssVar('color.textSecondary')}>
            <UnorderedListOutlined style={{ fontSize: tokens.font.size.md, color: cssVar('color.textSecondary') }} />
          </Badge>
        }
      />
    </Popover>
  )
}
