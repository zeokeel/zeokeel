import { ProfileOutlined } from '@ant-design/icons'
import { useQueries, useQuery } from '@tanstack/react-query'
import {
  ApiError,
  type AssistantFileItem,
  assistantThread,
  conversationFileChanges,
  listAssistantFiles,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, errorText, px, tokens, useMediaQuery, ZkErrorBoundary } from '@zeokeel/ui'
import { Alert, Button, Drawer, Skeleton } from 'antd'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { useLocation, useNavigate, useParams } from 'react-router'
import { takeAsk } from '../../shell/globalSearchModel.tsx'
import { AiHome } from './AiHome.tsx'
import { AttentionBar } from './AttentionBar.tsx'
import { conversationPanelVisible, nextAttention } from './aiwork.ts'
import { useWorkApps } from './aiworkHooks.ts'
import { useCommandRule } from './CommandRulePanel.tsx'
import { Composer } from './Composer.tsx'
import { ConversationConnectors } from './McpSessionMenu.tsx'
import type { ConversationState } from './personalAssistant.ts'
import { JumpToBottom, useChatScroll } from './StreamParts.tsx'
import { TopbarSlot } from './topbarSlot.tsx'
import { type AssistantThread, taskFilesKey, useAssistantThread } from './useAssistantThread.ts'
import { useFocusTask } from './useFocusTask.ts'
import { useStopGeneration } from './useStopGeneration.ts'
import { useWorkspaceUsage, WorkspaceUsageView } from './WorkspaceUsageCard.tsx'
import { streamBanner } from './workbench.ts'
import './aiwork.css'

// 消息流与 "本对话" 抽屉只在有消息时需要：AI 首页（空对话）不下载它们（ThreadView、嵌入表单、日期选择等，首屏预算 ADR-440）
const ConversationEntries = lazy(() =>
  import('./ConversationBody.tsx').then((m) => ({ default: m.ConversationEntries })),
)
const ContextPanel = lazy(() => import('./ConversationBody.tsx').then((m) => ({ default: m.ContextPanel })))
// 输入框上方的计划栏与顶栏的子任务 / 后台命令按钮（ADR-501）
const ConversationWorkDock = lazy(() => import('./WorkDock.tsx').then((m) => ({ default: m.ConversationWorkDock })))
const ConversationWorkChip = lazy(() => import('./WorkDock.tsx').then((m) => ({ default: m.ConversationWorkChip })))

const { attentionEntries, referencedTargets } = assistantThread

/** 对话内容列最大宽度。 */
export const CONVERSATION_MAX = 760

/** 只给读屏的标题（页面本身以对话为主，不占首屏高度）。 */
const SR_ONLY = {
  position: 'absolute',
  width: 1,
  height: 1,
  overflow: 'hidden',
  clip: 'rect(0 0 0 0)',
  whiteSpace: 'nowrap',
} as const

export const WORKSPACE_PROBE_KEY = ['platform.assistant.file.list', 'probe'] as const

/** 助理电脑（工作区）是否可用：决定能否上传、能否直接下载工作区文件。 */
export function useWorkspaceAvailable(): boolean {
  const client = useApiClient()
  const q = useQuery({
    queryKey: WORKSPACE_PROBE_KEY,
    retry: false,
    staleTime: 60_000,
    queryFn: ({ signal }) => listAssistantFiles(client, { limit: 1, signal }),
  })
  return q.data?.workspace.available === true
}

/** 本对话产出的文件（已完成任务的文件合并去重）。 */
function useConversationFiles(chat: ConversationState): { items: AssistantFileItem[]; canRead: boolean } {
  const client = useApiClient()
  const done = Object.entries(chat.tasks ?? {})
    .filter(([, v]) => v.state === 'done')
    .map(([id]) => id)
  const qs = useQueries({
    queries: done.map((taskId) => ({
      queryKey: taskFilesKey(taskId),
      retry: false,
      staleTime: 30_000,
      queryFn: ({ signal }: { signal: AbortSignal }) => listAssistantFiles(client, { taskId, signal }),
    })),
  })
  const seen = new Set<string>()
  const items: AssistantFileItem[] = []
  let canRead = false
  for (const q of qs) {
    if (q.data?.workspace.available) canRead = true
    for (const f of q.data?.items ?? []) {
      if (seen.has(f.path)) continue
      seen.add(f.path)
      items.push(f)
    }
  }
  return { items, canRead }
}

/** "本对话" 抽屉的内容（ADR-425，原右侧上下文面板 ADR-220）与对话顶部提示条的待处理事项。 */
export type ContextData = ReturnType<typeof useContextData>

function useContextData(chat: ConversationState, conversationId: string | undefined) {
  const attention = attentionEntries(chat)
  const files = useConversationFiles(chat)
  const refs = referencedTargets(chat)
  const usage = useWorkspaceUsage()
  const commandRule = useCommandRule(conversationId)
  const visible = conversationPanelVisible({
    files: files.items.length,
    references: refs.length,
    usage: usage?.kind,
    commandRule,
  })
  const changes = conversationFileChanges(chat.entries, files.items)
  return { attention, files, refs, usage, visible, commandRule, conversationId, changes }
}

/** 事件流异常横幅（只在断线时出现，不显示事件序号）。 */
export function StreamBanner({ thread }: { thread: AssistantThread }) {
  const { t } = useTranslation()
  const b = streamBanner(thread.stream)
  // 短暂的重连（正常的流切换、网络抖动）不打扰：持续 3 秒以上才显示 "正在重新连接"
  const [late, setLate] = useState(false)
  const reconnecting = b?.key === 'reconnecting'
  useEffect(() => {
    setLate(false)
    if (!reconnecting) return
    const timer = setTimeout(() => setLate(true), 3000)
    return () => clearTimeout(timer)
  }, [reconnecting])
  if (!b || (reconnecting && !late)) return null
  const text =
    b.key === 'reconnecting'
      ? t('assistantWorkbench.stream.reconnecting')
      : b.key === 'lost'
        ? t('assistantWorkbench.stream.lost')
        : t('assistantWorkbench.stream.fatal', {
            text: thread.stream.status === 'lost' ? errorText(t, thread.stream.error) : '',
          })
  return (
    <Alert
      type={b.key === 'reconnecting' ? 'info' : 'warning'}
      showIcon
      data-zk="assistant-stream-status"
      data-status={b.key}
      title={text}
      {...(b.action
        ? {
            action: (
              <Button size="small" data-action="assistant-reconnect" onClick={thread.reconnect}>
                {t('assistantWorkbench.stream.reconnect')}
              </Button>
            ),
          }
        : {})}
    />
  )
}

/**
 * /assistant、/assistant/c/:conversationId：AI 工作台的对话（第 21.3.3 节，ADR-220～224；外壳见 AiShell）。
 * 新对话为首屏（问候 + 居中输入 + "可以让我做" + 能力引导）；有消息时为消息流 + 底部输入区。
 * r8rail（ADR-425、426）：不再有常驻右栏。本对话有事等你处理时，对话顶部一行提示条 "有 N 件事等你处理 · 定位"；
 * 文件、记录等收进顶栏 "本对话" 按钮打开的抽屉（有内容时才出现）；顶栏同时显示本对话在用的连接器小图标。
 * 会话以服务端为准（刷新不丢）。
 */
export function PersonalAssistantPage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { conversationId } = useParams()
  const narrow = useMediaQuery(`(max-width: ${px(tokens.breakpoint.narrow - 1)})`, false)
  const [drawer, setDrawer] = useState(false)
  const lastJump = useRef<string | undefined>(undefined)
  const [preset, setPreset] = useState<{ text: string; nonce: number } | undefined>()
  const canUpload = useWorkspaceAvailable()
  const usage = useWorkspaceUsage()
  const { apps } = useWorkApps()
  const thread = useAssistantThread(conversationId, {
    onCreated: (id) => navigate(`/assistant/c/${encodeURIComponent(id)}`, { replace: !conversationId }),
    onStale: () => navigate('/assistant', { replace: true }),
  })
  // 智能滚动与 "回到底部"、停止生成（ADR-323、324）
  const scroll = useChatScroll(thread.chat)
  const stop = useStopGeneration(thread.chat)
  // 通知与待我处理的深链 ?task= 定位到该任务的卡片（ADR-247）
  useFocusTask(thread.load.status !== 'loading' && thread.chat.entries.length > 0)
  const ctx = useContextData(thread.chat, conversationId)
  const pick = (text: string) => setPreset((p) => ({ text, nonce: (p?.nonce ?? 0) + 1 }))
  // 顶栏搜索 "问助理"（P2-7）：/assistant?ask=… 预填输入框（不直接发送），读后去掉参数
  const location = useLocation()
  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在查询串变化时读取
  useEffect(() => {
    const a = conversationId ? undefined : takeAsk(location.search)
    if (!a) return
    pick(a.text)
    navigate({ search: a.rest }, { replace: true })
  }, [location.search])
  const notFound =
    thread.load.status === 'error' && thread.load.error instanceof ApiError && thread.load.error.code === 'not_found'
  const empty = thread.load.status !== 'loading' && thread.load.status !== 'error' && thread.chat.entries.length === 0
  const computerOff = usage?.kind === 'disabled'

  const composer = (variant: 'hero' | 'dock') => (
    <Composer
      composer={thread.composer}
      onSend={thread.send}
      onEdit={thread.edit}
      preset={preset}
      canUpload={canUpload}
      computerOff={computerOff}
      apps={apps}
      variant={variant}
      stop={stop}
      tools={<ConversationConnectors conversationId={conversationId} />}
    />
  )
  // 提示条 "定位"：依次滚到每一件等你处理的事（ADR-425）
  const locate = () => {
    const id = nextAttention(
      ctx.attention.map((e) => e.id),
      lastJump.current,
    )
    if (!id) return
    lastJump.current = id
    document.getElementById(`entry-${id}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }

  const column = { width: '100%', maxWidth: CONVERSATION_MAX, marginInline: 'auto' } as const

  return (
    <div data-zk="assistant-page" style={{ flex: 1, minHeight: 0, display: 'flex' }}>
      <h1 style={SR_ONLY}>{t('personalAssistant.title')}</h1>
      <TopbarSlot>
        {!empty && thread.load.status !== 'loading' && thread.load.status !== 'error' && (
          <Suspense fallback={null}>
            <ConversationWorkChip entries={thread.chat.entries} narrow={narrow} />
          </Suspense>
        )}
        {/* 连接器不在对话里放入口/开关（工作台方式，ADR-444）：全局在侧栏「连接器」管理，需要授权时对话里出 "需要连接" 卡片 */}
        {ctx.visible && (
          <Button
            type="text"
            size="small"
            icon={<ProfileOutlined />}
            data-action="assistant-open-right"
            aria-haspopup="dialog"
            aria-label={t('assistantWorkbench.aiwork.panel.open')}
            title={t('assistantWorkbench.aiwork.panel.open')}
            onClick={() => setDrawer(true)}
            style={{ color: cssVar('color.textSecondary') }}
          >
            {narrow ? null : t('assistantWorkbench.aiwork.panel.open')}
          </Button>
        )}
      </TopbarSlot>
      <section
        data-zk="assistant-conversation"
        aria-label={t('assistantWorkbench.conversations')}
        style={{ flex: 1, minWidth: 0, minHeight: 0, display: 'flex', flexDirection: 'column' }}
      >
        {empty ? (
          <div
            style={{ flex: 1, minHeight: 0, overflowY: 'auto', display: 'flex', padding: `0 ${px(tokens.space[4])}` }}
          >
            {/* AI 首页顶部对齐（ADR-441）：后到的待办、建议只在下方展开，不推动输入框 */}
            <div
              style={{
                ...column,
                paddingTop: `clamp(${px(tokens.space[6])}, 8vh, ${px(tokens.space[16])})`,
                paddingBottom: tokens.space[8],
              }}
            >
              <StreamBanner thread={thread} />
              <AiHome composer={composer('hero')} onPick={pick} />
            </div>
          </div>
        ) : (
          <>
            {ctx.attention.length > 0 && (
              <div style={{ flex: 'none', padding: `${px(tokens.space[2])} ${px(tokens.space[4])} 0` }}>
                <div style={column}>
                  <AttentionBar count={ctx.attention.length} onLocate={locate} />
                </div>
              </div>
            )}
            <div
              ref={scroll.ref}
              data-zk="assistant-scroll"
              aria-live="polite"
              style={{
                flex: 1,
                minHeight: 0,
                overflowY: 'auto',
                padding: `${px(tokens.space[4])} ${px(tokens.space[4])} 0`,
              }}
            >
              <div
                className="zk-ai-thread"
                style={{
                  ...column,
                  display: 'flex',
                  flexDirection: 'column',
                  gap: tokens.space[3],
                  paddingBottom: tokens.space[6],
                }}
              >
                <StreamBanner thread={thread} />
                {thread.load.status === 'loading' ? (
                  <Skeleton active paragraph={{ rows: 6 }} />
                ) : thread.load.status === 'error' ? (
                  notFound ? (
                    <EmptyState
                      illustration="search"
                      title={t('assistantWorkbench.load.notFound')}
                      action={
                        <Button onClick={() => navigate('/assistant')}>{t('assistantWorkbench.load.startNew')}</Button>
                      }
                    />
                  ) : (
                    <ErrorState error={thread.load.error} onRetry={thread.reload} />
                  )
                ) : (
                  // 对话消息流的区块级错误边界（ADR-260）：一条消息渲染异常不影响输入框与右侧面板
                  <ZkErrorBoundary resetKey={conversationId}>
                    <Suspense fallback={<Skeleton active paragraph={{ rows: 6 }} />}>
                      <ConversationEntries conversationId={conversationId} thread={thread} />
                    </Suspense>
                  </ZkErrorBoundary>
                )}
              </div>
              <JumpToBottom scroll={scroll} />
            </div>
            <div style={{ padding: `0 ${px(tokens.space[4])} ${px(tokens.space[4])}` }}>
              <div style={{ ...column, display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
                {/* 空间已满：在输入框上方提示（右侧面板收起时也能看到） */}
                {usage?.kind === 'full' && <WorkspaceUsageView usage={usage} />}
                {thread.load.status !== 'loading' && thread.load.status !== 'error' && (
                  <Suspense fallback={null}>
                    <ConversationWorkDock entries={thread.chat.entries} tasks={thread.chat.tasks} />
                  </Suspense>
                )}
                {composer('dock')}
              </div>
            </div>
          </>
        )}
      </section>
      <Drawer
        open={ctx.visible && drawer}
        placement="right"
        title={t('assistantWorkbench.aiwork.panel.title')}
        onClose={() => setDrawer(false)}
        size={narrow ? '100%' : 360}
      >
        <Suspense fallback={<Skeleton active paragraph={{ rows: 4 }} />}>
          <ContextPanel data={ctx} onNavigate={() => setDrawer(false)} />
        </Suspense>
      </Drawer>
    </div>
  )
}
