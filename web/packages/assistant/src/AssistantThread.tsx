import { ArrowUpOutlined, StopOutlined } from '@ant-design/icons'
import {
  type AppendMessage,
  AssistantRuntimeProvider,
  ComposerPrimitive,
  MessagePrimitive,
  ThreadPrimitive,
  useAui,
  useAuiState,
  useExternalStoreRuntime,
} from '@assistant-ui/react'
import {
  type AssistantPart,
  type AssistantQuestion,
  answersInput,
  type DraftPlanOutput,
  type DraftSaveV2Input,
  type DslProposal,
  isApiErrorCode,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { type Answers, Markdown, QuestionCard, tokens } from '@zeokeel/ui'
import { Alert, Button, Spin, Tag, Typography } from 'antd'
import { createContext, type ReactNode, useContext, useEffect, useState } from 'react'
import { useStore } from 'zustand'
import type { StoreApi } from 'zustand/vanilla'
import { acceptInput, type DraftHashes, latestOf, type ProposalView, proposalView, undoInput } from './accept.ts'
import { PROPOSAL_PART, QUESTION_PART, toThreadMessage } from './convert.ts'
import { ProposalCard } from './ProposalCard.tsx'
import type { AssistantState, MessageView } from './store.ts'
import { ToolCallCard } from './ToolCallCard.tsx'

type ToolPart = Extract<AssistantPart, { type: 'tool_call' }>

/** 消息中的操作：由宿主（console）实现，均以用户本人身份在界面通道执行。 */
export interface AssistantActions {
  /** 打开确认对话框处理助手发起的、需要人工确认的调用。 */
  onConfirmTool?: (part: ToolPart) => void
  renderPlan?: (plan: DraftPlanOutput) => ReactNode
  /** 当前草稿（无草稿时为发布版本）的哈希：提议的接受状态由它推导（第 14.3.3 节）。省略时提议只读。 */
  draft?: DraftHashes
  /** 保存草稿（逐项接受 / 撤销接受），返回草稿是否有效；之后宿主刷新 draft。 */
  saveDraft?: (input: DraftSaveV2Input) => Promise<{ valid: boolean }>
}

const ActionsContext = createContext<AssistantActions>({})

/** 为消息片段提供宿主操作。 */
export const AssistantActionsProvider = ActionsContext.Provider

/** 对话状态：最新的提议与待回答的追问（只有它们可操作），以及发送一轮消息。 */
export interface ThreadState {
  latestProposalId?: string
  latestQuestionId?: string
  send: (text: string, opts?: Parameters<AssistantState['send']>[1]) => void
  /** 最后一轮出错且未保存时："重试"（去掉出错的那一轮，以相同输入重发）。 */
  retryId?: string
  retry?: () => void
}

const ThreadContext = createContext<ThreadState>({ send: () => {} })

export const ThreadStateProvider = ThreadContext.Provider

/** 由草稿哈希异步推导提议的接受状态。 */
export function useProposalView(
  p: DslProposal,
  draft: DraftHashes | undefined,
  latest: boolean,
): ProposalView | undefined {
  const [view, setView] = useState<ProposalView>()
  useEffect(() => {
    if (!draft) {
      setView(undefined)
      return
    }
    let live = true
    void proposalView(p, draft, latest).then((v) => live && setView(v))
    return () => {
      live = false
    }
  }, [p, draft, latest])
  return view
}

const isConflict = (e: unknown) => isApiErrorCode(e, 'conflict')

/** 分批生成与自动续写的进度文字（ADR-035）。 */
function progressText(t: ReturnType<typeof useTranslation>['t'], p: NonNullable<MessageView['progress']>): string {
  if (p.kind === 'batch') return t(p.pending > 0 ? 'assistant.batchingPending' : 'assistant.batching', p)
  return t(`assistant.continuing.${p.reason}`, p)
}

/** 文本片段：按受限 Markdown 渲染（表格、标题、列表、代码块等，第 14.10 节、ADR-267）。 */
function TextPart({ text }: { text: string }) {
  return (
    <div style={{ marginBottom: 4 }}>
      <Markdown text={text} />
    </div>
  )
}

/** 工具调用片段（assistant-ui tools.Fallback）。 */
export function ToolPartView({ artifact }: { artifact?: unknown }) {
  const { onConfirmTool } = useContext(ActionsContext)
  const part = artifact as ToolPart | undefined
  if (!part) return null
  return <ToolCallCard part={part} onConfirm={onConfirmTool ? () => onConfirmTool(part) : undefined} />
}

/** 变更提议片段（assistant-ui data 片段）：最新的提议可逐项接受、撤销接受。 */
export function ProposalPartView({ data }: { data: DslProposal }) {
  const { t } = useTranslation()
  const { renderPlan, draft, saveDraft } = useContext(ActionsContext)
  const { latestProposalId, send } = useContext(ThreadContext)
  const latest = latestProposalId === data.id
  const view = useProposalView(data, draft, latest)
  const [invalid, setInvalid] = useState(false)
  const save = async (input: DraftSaveV2Input, conflictMessage: string) => {
    if (!saveDraft) return
    try {
      const r = await saveDraft(input)
      setInvalid(!r.valid)
    } catch (e) {
      throw isConflict(e) ? new Error(conflictMessage) : e
    }
  }
  return (
    <ProposalCard
      proposal={data}
      view={view}
      renderPlan={renderPlan}
      invalidDraft={invalid}
      onSend={latest ? (text) => send(text) : undefined}
      {...(saveDraft && draft && latest
        ? {
            onAccept: (ids: string[]) => save(acceptInput(data, ids, draft.contentHash), t('assistant.proposal.stale')),
            onUndo: (ids: string[]) =>
              save(undoInput(data, ids, draft.contentHash), t('assistant.proposal.undoConflict')),
          }
        : {})}
    />
  )
}

/** 追问片段（v2）：问题 + 选项芯片 + "其他（自填）"；只有最新一轮可作答。 */
export function QuestionPartView({ data }: { data: { messageId: string; questions: AssistantQuestion[] } }) {
  const { latestQuestionId, send } = useContext(ThreadContext)
  const [answered, setAnswered] = useState<Answers>()
  const open = latestQuestionId === data.messageId
  return (
    <div style={{ margin: '8px 0' }}>
      <QuestionCard
        questions={data.questions}
        disabled={!open}
        answered={answered}
        onSubmit={
          open
            ? (a) => {
                setAnswered(a)
                send('', {
                  answers: answersInput(data.questions, a),
                  display: data.questions.map((q) => `${q.text} ${(a[q.id] ?? []).join('、')}`).join('\n'),
                })
              }
            : undefined
        }
      />
    </div>
  )
}

const assistantParts = {
  Text: TextPart,
  tools: { Fallback: ToolPartView },
  data: { by_name: { [PROPOSAL_PART]: ProposalPartView, [QUESTION_PART]: QuestionPartView } },
}

function UserMessage() {
  return (
    <MessagePrimitive.Root data-role="user" style={{ display: 'flex', justifyContent: 'flex-end', margin: '8px 0' }}>
      <div style={{ maxWidth: '85%', padding: '6px 12px', borderRadius: 8, background: 'rgba(22, 119, 255, 0.08)' }}>
        <MessagePrimitive.Parts components={{ Text: TextPart }} />
      </div>
    </MessagePrimitive.Root>
  )
}

function AssistantMessage() {
  const { t } = useTranslation()
  const status = useAuiState((s) => s.message.status)
  const id = useAuiState((s) => s.message.id)
  const { retryId, retry } = useContext(ThreadContext)
  return (
    <MessagePrimitive.Root data-role="assistant" style={{ margin: '8px 0' }}>
      <MessagePrimitive.Parts components={assistantParts} />
      {status?.type === 'running' && <Spin size="small" description={t('assistant.thinking')} />}
      {status?.type === 'incomplete' && status.reason === 'cancelled' && (
        <Typography.Text type="secondary" data-zk="assistant-stopped" style={{ fontSize: tokens.font.size.xs }}>
          {t('assistant.stopped')}
        </Typography.Text>
      )}
      {status?.type === 'incomplete' && status.reason === 'error' && (
        <Alert
          type="error"
          showIcon
          title={typeof status.error === 'string' ? status.error : t('common.unknownError')}
          action={
            retry && retryId === id ? (
              <Button size="small" onClick={retry} data-action="retry">
                {t('common.retry')}
              </Button>
            ) : undefined
          }
        />
      )}
    </MessagePrimitive.Root>
  )
}

/** 把输入上下文填进输入框（必须在运行时 Provider 之内）；只填一次，重新挂载不重复填入。 */
function InputContextSync({ store }: { store: StoreApi<AssistantState> }) {
  const aui = useAui()
  const ctx = useStore(store, (s) => s.inputContext)
  useEffect(() => {
    if (!ctx || ctx.applied) return
    aui.composer.setText(ctx.text)
    store.getState().markInputApplied(ctx.nonce)
  }, [ctx, aui, store])
  return null
}

/** 输入框上方的目标资源标签（发送时写进消息），可取消。 */
function InputTargetTag({ store }: { store: StoreApi<AssistantState> }) {
  const { t } = useTranslation()
  const target = useStore(store, (s) => s.inputContext?.target)
  if (!target) return null
  return (
    <div data-zk="input-target" style={{ paddingTop: 8 }}>
      <Tag closable onClose={() => store.getState().clearInputContext()}>
        {t('assistant.target', { name: target.title ?? target.name, kind: target.kind })}
      </Tag>
    </div>
  )
}

const textOf = (m: AppendMessage) =>
  m.content
    .filter((p): p is { type: 'text'; text: string } => p.type === 'text')
    .map((p) => p.text)
    .join('\n')

export interface AssistantThreadProps {
  store: StoreApi<AssistantState>
  actions?: AssistantActions
  /** 空对话时的欢迎语（默认为构建助手的说明）。 */
  welcome?: string
  /** 输入框提示（默认为构建助手的提示）。 */
  placeholder?: string
  /** 空对话时显示的内容（替代欢迎语，例如 AI 构建页的能力说明与示例提问，ADR-134）。 */
  empty?: ReactNode
}

/** 对话区（@assistant-ui/react 外部存储运行时）：消息流、工具调用、变更提议与输入框。 */
export function AssistantThread({ store, actions = {}, welcome, placeholder, empty }: AssistantThreadProps) {
  const { t } = useTranslation()
  const messages = useStore(store, (s) => s.messages)
  const running = useStore(store, (s) => s.running)
  const send = useStore(store, (s) => s.send)
  const cancel = useStore(store, (s) => s.cancel)
  const latest = latestOf(messages)
  const fixRound = messages.at(-1)?.fixRound
  const progress = messages.at(-1)?.progress
  const last = messages.at(-1)
  const canRetry = useStore(store, (s) => s.canRetry)
  const thread: ThreadState = {
    latestProposalId: latest.proposal?.id,
    latestQuestionId: latest.question?.messageId,
    send: (text, opts) => void send(text, opts),
    ...(canRetry && last && !running ? { retryId: last.id, retry: () => void store.getState().retry() } : {}),
  }
  const runtime = useExternalStoreRuntime({
    messages,
    isRunning: running,
    convertMessage: toThreadMessage,
    onNew: (m) => send(textOf(m)),
    onCancel: async () => cancel(),
  })

  return (
    <AssistantRuntimeProvider runtime={runtime}>
      <InputContextSync store={store} />
      <ActionsContext.Provider value={actions}>
        <ThreadContext.Provider value={thread}>
          <ThreadPrimitive.Root style={{ display: 'flex', flexDirection: 'column', height: '100%', minHeight: 0 }}>
            <ThreadPrimitive.Viewport style={{ flex: 1, overflowY: 'auto', padding: '0 4px' }}>
              <ThreadPrimitive.Empty>
                {empty ?? (
                  <Typography.Paragraph type="secondary" style={{ marginTop: 16 }}>
                    {welcome ?? t('assistant.welcome')}
                  </Typography.Paragraph>
                )}
              </ThreadPrimitive.Empty>
              <ThreadPrimitive.Messages components={{ UserMessage, AssistantMessage }} />
            </ThreadPrimitive.Viewport>
            {fixRound && (
              <div role="status" data-zk="fix-round" style={{ paddingTop: 8 }}>
                <Spin size="small" />{' '}
                <Typography.Text type="secondary">
                  {t(fixRound.truncated ? 'assistant.fixingTruncated' : 'assistant.fixing', fixRound)}
                </Typography.Text>
              </div>
            )}
            {!fixRound && progress && (
              <div role="status" data-zk="assistant-progress" style={{ paddingTop: 8 }}>
                <Spin size="small" /> <Typography.Text type="secondary">{progressText(t, progress)}</Typography.Text>
              </div>
            )}
            <InputTargetTag store={store} />
            <ComposerPrimitive.Root style={{ display: 'flex', gap: 8, alignItems: 'flex-end', paddingTop: 8 }}>
              <ComposerPrimitive.Input
                rows={2}
                maxRows={8}
                submitMode="enter"
                placeholder={placeholder ?? t('assistant.placeholder')}
                aria-label={placeholder ?? t('assistant.placeholder')}
                style={{
                  flex: 1,
                  resize: 'none',
                  padding: '6px 10px',
                  borderRadius: 6,
                  border: '1px solid rgba(5, 5, 5, 0.15)',
                  font: 'inherit',
                }}
              />
              <ThreadPrimitive.If running={false}>
                <ComposerPrimitive.Send asChild>
                  <Button type="primary" icon={<ArrowUpOutlined />} aria-label={t('assistant.send')} />
                </ComposerPrimitive.Send>
              </ThreadPrimitive.If>
              <ThreadPrimitive.If running>
                <ComposerPrimitive.Cancel asChild>
                  <Button danger icon={<StopOutlined />} aria-label={t('assistant.stop')} />
                </ComposerPrimitive.Cancel>
              </ThreadPrimitive.If>
            </ComposerPrimitive.Root>
          </ThreadPrimitive.Root>
        </ThreadContext.Provider>
      </ActionsContext.Provider>
    </AssistantRuntimeProvider>
  )
}
