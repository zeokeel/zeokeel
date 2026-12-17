import {
  ApiError,
  type AssistantAnswer,
  type AssistantApi,
  type AssistantConversationSummary,
  type AssistantMessage,
  type AssistantMode,
  type ConfirmationOutcome,
  type ContinueReason,
  type ErrorBody,
  isApiErrorCode,
} from '@zeokeel/api-client'
import { createStore, type StoreApi } from 'zustand/vanilla'
import { applyEvent, setToolOutcome } from './reduce.ts'

/** 面板状态：not_configured 对应第 14.2 节 "助手未配置"。 */
export type PanelStatus = 'idle' | 'loading' | 'ready' | 'not_configured' | 'unavailable'

export type MessageStatus = 'running' | 'complete' | 'incomplete' | 'error'

export interface MessageView extends AssistantMessage {
  status: MessageStatus
  error?: ErrorBody
  /** 正在进行的自动修复轮次（fix_round 事件，v2）；本轮结束后清除。 */
  fixRound?: { round: number; errors: number; truncated?: boolean }
  /** 分批生成与自动续写的进度（batch / continue_round 事件，ADR-035）；与 fixRound 互相替换，本轮结束后清除。 */
  progress?:
    | { kind: 'batch'; batch: number; pending: number }
    | { kind: 'continue'; round: number; max: number; reason: ContinueReason }
}

/** send 的选项（v2）。 */
export interface SendOptions {
  /** 回答上一轮的追问。 */
  answers?: AssistantAnswer[]
  /** 回答的显示文字（用户消息中显示；省略时显示 message）。 */
  display?: string
  /** 允许助手在测试版写入示例数据（第 14.9 节）。 */
  allowTestWrites?: boolean
}

export interface AssistantState {
  app: string
  status: PanelStatus
  statusError?: ErrorBody
  conversations: AssistantConversationSummary[]
  /** 当前会话；为空表示新对话（发送第一条消息时由后端创建）。 */
  conversationId?: string
  messages: MessageView[]
  /** 正在接收助手的流式回复。 */
  running: boolean
  init(): Promise<void>
  newChat(): void
  open(conversationId: string): Promise<void>
  remove(conversationId: string): Promise<void>
  send(text: string, opts?: SendOptions): Promise<void>
  cancel(): void
  /** 用户在确认对话框中处理了助手发起的需要确认的调用（第 10.6.2 节第 1 条）。 */
  resolveToolConfirmation(toolCallId: string, outcome: ConfirmationOutcome): void
  /**
   * 输入上下文（"让 AI 修改这里"、"让 AI 帮我完成这一步"）：向导与构建工作室共用同一应用的 store，
   * 由入口显式设置；输入框挂载后填入一次（applied），发送时把目标资源写进消息并清除。
   */
  inputContext?: InputContext
  setInputContext(text: string, target?: InputTarget): void
  markInputApplied(nonce: number): void
  clearInputContext(): void
}

/** 输入上下文指向的资源。 */
export interface InputTarget {
  kind: string
  name: string
  title?: string
}

export interface InputContext {
  text: string
  target?: InputTarget
  nonce: number
  /** 已填入输入框。 */
  applied: boolean
}

/** 发送时的目标资源前缀：让模型明确要改哪个资源。 */
export function targetPrefix(t: InputTarget): string {
  return `（针对 ${t.kind}/${t.name}${t.title ? `「${t.title}」` : ''}）`
}

export interface AssistantStoreOptions {
  id?: () => string
  now?: () => string
  /** 对话模式（第 14.10 节）：data 为应用站点的数据问答，发送时带 mode，不加载会话历史。默认 build。 */
  mode?: AssistantMode
}

const toErrorBody = (e: unknown): ErrorBody =>
  e instanceof ApiError
    ? e.body
    : { code: 'internal', message: e instanceof Error ? e.message : String(e), retryable: false }

const isAbort = (e: unknown) => e instanceof DOMException && e.name === 'AbortError'

/** 一个应用的助手面板状态（一次对话绑定一个应用，第 14.1 节）。 */
export function createAssistantStore(
  api: AssistantApi,
  app: string,
  opts: AssistantStoreOptions = {},
): StoreApi<AssistantState> {
  const newId = opts.id ?? (() => `local-${crypto.randomUUID()}`)
  const now = opts.now ?? (() => new Date().toISOString())
  let abort: AbortController | undefined
  // 切换会话后丢弃过期的加载结果
  let generation = 0
  const dataMode = opts.mode === 'data'

  return createStore<AssistantState>()((set, get) => {
    const patchMessage = (id: string, f: (m: MessageView) => MessageView) =>
      set((s) => ({ messages: s.messages.map((m) => (m.id === id ? f(m) : m)) }))

    const stop = () => {
      abort?.abort()
      abort = undefined
    }

    const refreshList = async () => {
      if (dataMode) return // 数据问答面板不列历史会话
      try {
        set({ conversations: await api.list(app) })
      } catch {
        // 历史列表刷新失败不影响对话
      }
    }

    let contexts = 0
    return {
      app,
      status: 'idle',
      conversations: [],
      messages: [],
      setInputContext: (text, target) =>
        set({ inputContext: { text, ...(target ? { target } : {}), nonce: ++contexts, applied: false } }),
      markInputApplied: (nonce) =>
        set((s) => (s.inputContext?.nonce === nonce ? { inputContext: { ...s.inputContext, applied: true } } : {})),
      clearInputContext: () => set({ inputContext: undefined }),
      running: false,

      async init() {
        set({ status: 'loading', statusError: undefined })
        try {
          const st = await api.status(app)
          if (!st.configured) {
            set({ status: 'not_configured' })
            return
          }
        } catch (e) {
          // 模型参数不完整时 <app>.assistant.chat 返回 unavailable（第 14.2 节）
          // 模块未启用时 <app>.assistant.* 能力不生成（第 14.2 节），status 返回 not_found：同样按未配置显示
          if (isApiErrorCode(e, 'unavailable', 'not_found')) set({ status: 'not_configured' })
          else set({ status: 'unavailable', statusError: toErrorBody(e) })
          return
        }
        set({ status: 'ready' })
        await refreshList()
      },

      newChat() {
        stop()
        generation++
        set({ conversationId: undefined, messages: [], running: false })
      },

      async open(conversationId) {
        stop()
        const g = ++generation
        set({ conversationId, messages: [], running: false })
        const c = await api.get(app, conversationId)
        if (g !== generation) return
        set({ messages: c.messages.map((m) => ({ ...m, status: 'complete' })) })
      },

      async remove(conversationId) {
        await api.remove(app, conversationId)
        set((s) => ({ conversations: s.conversations.filter((c) => c.id !== conversationId) }))
        if (get().conversationId === conversationId) get().newChat()
      },

      async send(text, so = {}) {
        const typed = text.trim()
        const answers = so.answers ?? []
        if ((typed === '' && answers.length === 0) || get().running) return
        const target = typed === '' ? undefined : get().inputContext?.target
        const message = target ? `${targetPrefix(target)}${typed}` : typed
        if (get().inputContext) set({ inputContext: undefined })
        const ctrl = new AbortController()
        abort = ctrl
        const g = generation
        const user: MessageView = {
          id: newId(),
          role: 'user',
          createdAt: now(),
          parts: [{ type: 'text', text: so.display ?? message }],
          status: 'complete',
        }
        // 助手消息的 ID 在 done 事件后换成服务端 ID，这里记录当前 ID
        let botId = newId()
        const bot: MessageView = { id: botId, role: 'assistant', createdAt: now(), parts: [], status: 'running' }
        set((s) => ({ messages: [...s.messages, user, bot], running: true }))
        const conversationId = get().conversationId
        const input = {
          ...(conversationId === undefined ? {} : { conversationId }),
          message,
          ...(answers.length > 0 ? { answers } : {}),
          ...(so.allowTestWrites ? { allowTestWrites: true } : {}),
          ...(dataMode ? { mode: 'data' as const } : {}),
        }
        let isNew = false
        try {
          for await (const e of api.send(app, input, ctrl.signal)) {
            if (g !== generation) return
            if (e.type === 'conversation') {
              isNew = get().conversationId === undefined
              if (isNew) {
                const item = { id: e.conversationId, title: e.title ?? so.display ?? message, updatedAt: now() }
                set((s) => ({
                  conversationId: item.id,
                  conversations: [item, ...s.conversations.filter((c) => c.id !== item.id)],
                }))
              } else set({ conversationId: e.conversationId })
            } else if (e.type === 'fix_round') {
              const fixRound = { round: e.round, errors: e.errors, ...(e.truncated ? { truncated: true } : {}) }
              patchMessage(botId, ({ progress: _p, ...m }) => ({ ...m, fixRound }))
            } else if (e.type === 'batch') {
              const progress = { kind: 'batch' as const, batch: e.batch, pending: e.pending }
              patchMessage(botId, ({ fixRound: _f, ...m }) => ({ ...m, progress }))
            } else if (e.type === 'continue_round') {
              const progress = { kind: 'continue' as const, round: e.round, max: e.max, reason: e.reason }
              patchMessage(botId, ({ fixRound: _f, ...m }) => ({ ...m, progress }))
            } else if (e.type === 'error') {
              patchMessage(botId, (m) => ({ ...m, status: 'error', error: e.error }))
            } else {
              const prev = botId
              if (e.type === 'done' && e.messageId) botId = e.messageId
              patchMessage(prev, (m) => applyEvent(m, e) as MessageView)
            }
          }
          patchMessage(botId, ({ fixRound: _f, progress: _p, ...m }) =>
            m.status === 'running' ? { ...m, status: 'complete' } : m,
          )
        } catch (e) {
          if (g !== generation) return
          if (isAbort(e) || ctrl.signal.aborted) patchMessage(botId, (m) => ({ ...m, status: 'incomplete' }))
          else patchMessage(botId, (m) => ({ ...m, status: 'error', error: toErrorBody(e) }))
        } finally {
          if (abort === ctrl) abort = undefined
          if (g === generation) set({ running: false })
        }
        if (isNew && g === generation) await refreshList()
      },

      cancel() {
        stop()
      },

      resolveToolConfirmation(toolCallId, outcome) {
        set((s) => ({ messages: s.messages.map((m) => setToolOutcome(m, toolCallId, outcome) as MessageView) }))
      },
    }
  })
}
