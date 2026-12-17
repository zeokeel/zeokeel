import { useQueryClient } from '@tanstack/react-query'
import {
  ApiError,
  assistantThread,
  type ChatRef,
  getAgentTaskEvents,
  getAssistantConversation,
  isUuid,
  type MessageAttachment,
  personalChat,
  streamTaskEvents,
  truncateFromTask,
} from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'
import { useCallback, useEffect, useReducer, useRef, useState } from 'react'
import { idem } from '../../shared/useAction.ts'
import { commandRuleKey } from './CommandRulePanel.tsx'
import { invalidatePendingOnEvent, invalidatePendingOnResult } from './pendingInvalidation.ts'
import { type ConversationState, composePersonalChatInput, TASK_LIST_KEY } from './personalAssistant.ts'
import {
  type ComposerState,
  composerReducer,
  initialComposer,
  type SendFailure,
  type StreamState,
  sendFailureOf,
  streamReducer,
} from './workbench.ts'

const {
  activeTasks,
  appendUserMessage,
  applyAgentEvent,
  applyTaskResult,
  followTaskEvents,
  hydrateConversation,
  initialConversationState,
  isTerminalTaskState,
  markQuestionAnswered,
} = assistantThread

/** 不合法的对话地址（非 UUID）：页面显示 "这段对话不存在或已不属于你"，与 not_found 同一套界面。 */
const BAD_CONVERSATION = new ApiError(0, { code: 'not_found', message: '对话不存在', retryable: false })

export const CONVERSATION_LIST_KEY = ['platform.assistant.conversation.list'] as const
export const conversationKey = (id: string) => ['platform.assistant.conversation.get', id] as const
export const taskFilesKey = (taskId: string) => ['platform.assistant.file.list', 'task', taskId] as const
export const FILES_KEY = ['platform.assistant.file.list'] as const

/** 重建对话时完整重放事件的最近任务数（更早的任务只显示消息正文）。 */
const SNAPSHOT_TASKS = 3

export type LoadState = { status: 'ready' } | { status: 'loading' } | { status: 'error'; error: unknown }

export interface SendOptions {
  context?: Record<string, unknown> | undefined
  contextLabel?: string | undefined
  pastedFrom?: string | undefined
  /** 输入框 / @ # 引用（ADR-346）。 */
  refs?: readonly ChatRef[] | undefined
  /** 随消息发送的附件（已上传，ADR-431）。 */
  attachments?: readonly MessageAttachment[] | undefined
}

export interface AssistantThread {
  conversationId: string | undefined
  chat: ConversationState
  load: LoadState
  composer: ComposerState
  stream: StreamState
  /** 发送一条消息；成功返回 true（调用方清空输入），失败时输入区进入 failed。 */
  send: (text: string, opts?: SendOptions) => Promise<boolean>
  edit: () => void
  /** 编辑重发 / 重新生成：从该轮起替换（ADR-332）；失败时抛出（调用方提示），成功后本地截断并订阅新任务。 */
  resend: (taskId: string, text: string) => Promise<void>
  reconnect: () => void
  answered: (entryId: string | undefined, summary: string) => void
  reload: () => void
}

/**
 * 一段个人助理对话的状态（工作台与应用站点抽屉共用）：
 * - conversationId 变化时以服务端为准重建（消息 + 最近 3 个任务的事件快照），自己刚创建的会话不重复加载；
 * - 订阅所有进行中任务的事件流（断线以 since 重连），任务结束刷新对话列表与文件；
 * - 发送用 personal.chat，第一次发送时回调 onCreated(新会话 ID)。
 */
export function useAssistantThread(
  conversationId: string | undefined,
  opts: { onCreated?: (id: string) => void; onStale?: () => void } = {},
): AssistantThread {
  const client = useApiClient()
  const qc = useQueryClient()
  const [chat, setChat] = useState<ConversationState>(() => initialConversationState())
  const [load, setLoad] = useState<LoadState>(() => (conversationId ? { status: 'loading' } : { status: 'ready' }))
  const [composer, dispatch] = useReducer(composerReducer, initialComposer)
  const [stream, dispatchStream] = useReducer(streamReducer, { status: 'idle' } as StreamState)
  const [reloadNonce, setReloadNonce] = useState(0)
  const [followNonce, setFollowNonce] = useState(0)
  /** 本 hook 已持有其内容的会话（刚创建或已重建），避免重复加载覆盖正在进行的对话。 */
  const ownRef = useRef<string | undefined>(undefined)
  const composerRef = useRef(composer)
  composerRef.current = composer
  const optsRef = useRef(opts)
  optsRef.current = opts

  // 会话切换：以服务端为准重建
  // biome-ignore lint/correctness/useExhaustiveDependencies: reloadNonce 触发重新加载
  useEffect(() => {
    if (!conversationId) {
      ownRef.current = undefined
      setChat(initialConversationState())
      setLoad({ status: 'ready' })
      dispatchStream({ type: 'reset' })
      return
    }
    if (ownRef.current === conversationId) return
    if (!isUuid(conversationId)) {
      // 非 UUID 的对话地址不请求服务端：直接按 "不存在" 显示（第八轮审计：避免 400 与参数校验文案；不读到旧对话）
      ownRef.current = undefined
      setChat(initialConversationState())
      setLoad({ status: 'error', error: BAD_CONVERSATION })
      dispatchStream({ type: 'reset' })
      return
    }
    const ac = new AbortController()
    setLoad({ status: 'loading' })
    setChat(initialConversationState())
    void (async () => {
      try {
        const detail = await getAssistantConversation(client, conversationId, { signal: ac.signal })
        const recent = detail.tasks.slice(-SNAPSHOT_TASKS)
        const snaps = await Promise.all(
          recent.map(async (t) => {
            try {
              const s = await getAgentTaskEvents(client, t.id, { signal: ac.signal })
              return [t.id, s.events ?? []] as const
            } catch {
              return [t.id, []] as const // 事件读取失败：该任务只显示消息正文
            }
          }),
        )
        if (ac.signal.aborted) return
        ownRef.current = conversationId
        setChat(hydrateConversation(detail, Object.fromEntries(snaps)))
        setLoad({ status: 'ready' })
      } catch (e) {
        if (ac.signal.aborted) return
        setLoad({ status: 'error', error: e })
      }
    })()
    return () => ac.abort()
  }, [conversationId, client, reloadNonce])

  // 订阅进行中任务的事件流（按任务 ID 集合变化重启）
  const active = activeTasks(chat)
  const activeKey = active
    .map((a) => a.taskId)
    .sort()
    .join(',')
  const activeRef = useRef(active)
  activeRef.current = active
  // biome-ignore lint/correctness/useExhaustiveDependencies: 以任务集合与重连次数为准
  useEffect(() => {
    if (activeKey === '') return
    const ac = new AbortController()
    const statuses = new Map<string, string>()
    const report = () => {
      const all = [...statuses.values()]
      if (all.includes('reconnecting')) dispatchStream({ type: 'status', status: 'reconnecting' })
      else if (all.includes('connecting')) dispatchStream({ type: 'status', status: 'connecting' })
      else if (all.includes('open')) dispatchStream({ type: 'status', status: 'open' })
      else dispatchStream({ type: 'status', status: 'closed' })
    }
    for (const { taskId, since } of activeRef.current) {
      void followTaskEvents({
        taskId,
        since,
        signal: ac.signal,
        open: (id, s, signal) => streamTaskEvents(id, { since: s, ...(signal ? { signal } : {}) }),
        onEvent: (event) => {
          setChat((prev) => applyAgentEvent(prev, event))
          if (event.type === 'state_change') void qc.invalidateQueries({ queryKey: CONVERSATION_LIST_KEY })
          // 进入 / 离开等你确认、回答：侧栏"待我处理"角标立即更新（fix8 X2）
          invalidatePendingOnEvent(qc, event)
          // 产物登记后刷新该任务的文件卡片
          if (event.type === 'artifacts_registered') void qc.invalidateQueries({ queryKey: taskFilesKey(event.taskId) })
          // 助理交付了文件（present_files，ADR-361）：刷新该任务的文件卡片与我的文件
          if (event.type === 'files_presented') {
            void qc.invalidateQueries({ queryKey: taskFilesKey(event.taskId) })
            void qc.invalidateQueries({ queryKey: FILES_KEY })
          }
        },
        onResult: (result) => {
          setChat((prev) => applyTaskResult(prev, result))
          void qc.invalidateQueries({ queryKey: CONVERSATION_LIST_KEY })
          void qc.invalidateQueries({ queryKey: TASK_LIST_KEY })
          invalidatePendingOnResult(qc, result)
          if (isTerminalTaskState(result.state)) {
            void qc.invalidateQueries({ queryKey: taskFilesKey(result.taskId) })
            void qc.invalidateQueries({ queryKey: FILES_KEY })
          }
        },
        onStatus: (status) => {
          statuses.set(taskId, status)
          report()
        },
      }).catch((e: unknown) => {
        if (!ac.signal.aborted) dispatchStream({ type: 'lost', error: e })
      })
    }
    return () => ac.abort()
  }, [activeKey, followNonce, qc])

  const send = useCallback(
    async (text: string, o: SendOptions = {}): Promise<boolean> => {
      const allowEmpty = (o.attachments?.length ?? 0) > 0
      const next = composerReducer(composerRef.current, { type: 'submit', text, allowEmpty })
      dispatch({ type: 'submit', text, allowEmpty })
      if (next.status !== 'sending') return false
      try {
        const out = await personalChat(
          client,
          composePersonalChatInput({
            conversationId,
            message: next.message,
            pastedFrom: o.pastedFrom,
            context: o.context,
            refs: o.refs,
            attachments: o.attachments,
          }),
          idem(),
        )
        ownRef.current = out.conversationId
        setChat((prev) =>
          appendUserMessage(prev, out.taskId, next.message, o.pastedFrom !== undefined, o.contextLabel, o.attachments),
        )
        dispatch({ type: 'succeeded' })
        void qc.invalidateQueries({ queryKey: CONVERSATION_LIST_KEY })
        void qc.invalidateQueries({ queryKey: TASK_LIST_KEY })
        if (out.conversationId !== conversationId) optsRef.current.onCreated?.(out.conversationId)
        return true
      } catch (e) {
        const failure: SendFailure = sendFailureOf(e, conversationId !== undefined)
        dispatch({ type: 'failed', failure })
        if (failure.kind === 'stale') optsRef.current.onStale?.()
        return false
      }
    },
    [client, conversationId, qc],
  )

  return {
    conversationId,
    chat,
    load,
    composer,
    stream,
    send,
    edit: () => dispatch({ type: 'edit' }),
    resend: async (taskId, text) => {
      if (!conversationId) return
      const out = await personalChat(client, { conversationId, message: text, replaceFrom: taskId }, idem())
      setChat((prev) => appendUserMessage(truncateFromTask(prev, taskId), out.taskId, text))
      void qc.invalidateQueries({ queryKey: CONVERSATION_LIST_KEY })
      void qc.invalidateQueries({ queryKey: TASK_LIST_KEY })
    },
    reconnect: () => setFollowNonce((n) => n + 1),
    answered: (entryId, summary) => {
      if (entryId) setChat((prev) => markQuestionAnswered(prev, entryId, summary))
      // 选了「本次对话内都允许」：刷新右侧的命令许可（ADR-242）
      if (summary === assistantThread.COMMAND_APPROVAL.session && conversationId)
        void qc.invalidateQueries({ queryKey: commandRuleKey(conversationId) })
      void qc.invalidateQueries({ queryKey: TASK_LIST_KEY })
    },
    reload: () => {
      ownRef.current = undefined
      setReloadNonce((n) => n + 1)
    },
  }
}
