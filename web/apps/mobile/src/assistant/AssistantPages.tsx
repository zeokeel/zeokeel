import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type AssistantFileItem,
  answerAgentTask,
  assistantThread,
  CHAT_REFS_MAX,
  type ChatRef,
  conversationDayGroups,
  getAgentTaskEvents,
  getAssistantConversation,
  listAssistantConversations,
  listAssistantFiles,
  type MessageAttachment,
  personalChat,
  refTrigger,
  streamTaskEvents,
  textAfterSend,
  titlePollInterval,
  truncateFromTask,
  withRef,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, StatusTag, tokens, useDateTimeFormat, ZkErrorBoundary } from '@zeokeel/ui'
import { Button, Input, List, NoticeBar, Selector, TextArea, Toast } from 'antd-mobile'
import { useEffect, useReducer, useRef, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { AnswerBubble } from './AnswerBubble.tsx'
import { askFromSearch } from './ask.ts'
import { BlockedCard } from './BlockedCard.tsx'
import { MobileFormCard, MobileStepCard } from './ChatCards.tsx'
import { CommandRuleBar, commandRuleKey } from './CommandRuleBar.tsx'
import { MobileFileDetail, MobileFileStepTitle } from './FileStep.tsx'
import { useFocusTask } from './focusTask.ts'
import { MobileConnectorConnect, mobileConnectQuestion } from './MobileConnectorConnect.tsx'
import { filePreviewHref } from './MobileFilePreview.tsx'
import { downloadAssistantItem, MobileSaveToRecord } from './MobileFilesPage.tsx'
import { MobileAnswerActions } from './MobileMessageActions.tsx'
import { MobileProcessGroup } from './MobileProcess.tsx'
import { MobileRefButtons, MobileRefChips, type MobileRefKind, MobileRefPicker } from './MobileRefs.tsx'
import { MobilePlanCard } from './MobileSteps.tsx'
import {
  MobileAssistantAnswer,
  MobileJumpToBottom,
  MobileStopButton,
  MobileStreamStatus,
  stoppedAnswerShown,
  useMobileStick,
} from './MobileStream.tsx'
import { MobileAttachmentCards, MobileSentAttachments, MobileUpload, useMobileAttachments } from './MobileUpload.tsx'
import { MobileProcessFold } from './MobileWorkspaceTidy.tsx'
import { invalidatePendingOnEvent, invalidatePendingOnResult } from './mobilePendingInvalidation.ts'
import { entryAction, sendReducer } from './model.ts'

export { useHasAssistant } from './hasAssistant.ts'

const {
  activeTasks,
  answerSummary,
  appendUserMessage,
  applyAgentEvent,
  applyTaskResult,
  buildAnswers,
  followTaskEvents,
  groupProcess,
  hydrateConversation,
  initialConversationState,
  isTerminalTaskState,
  markQuestionAnswered,
  toolStatusKey,
  toolTargetHref,
} = assistantThread

type ConversationState = assistantThread.ConversationState
type ChatEntry = assistantThread.ChatEntry
type AssistantQuestion = assistantThread.AssistantQuestion

const LIST_KEY = ['platform.assistant.conversation.list'] as const

/** /assistant（底部标签）：最近对话 + 新对话。 */
export function MobileAssistantPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const fmt = useDateTimeFormat()
  const q = useQuery({
    queryKey: LIST_KEY,
    queryFn: ({ signal }) => listAssistantConversations(client, { limit: 30, signal }),
    // 首轮完成后标题在后台生成：短时间内轮询直到标题就绪（ADR-333）
    refetchInterval: (query) => titlePollInterval(query.state.data?.items ?? []),
  })
  const items = q.data?.items ?? []
  const examples = t('mobile.assistant.examples', { returnObjects: true }) as unknown
  return (
    <Page
      title={t('mobile.assistant.title')}
      back={false}
      right={
        <Button
          size="small"
          color="primary"
          fill="none"
          data-action="m-assistant-new"
          onClick={() => navigate('/assistant/new')}
        >
          {t('mobile.assistant.newChat')}
        </Button>
      }
    >
      <div data-zk="m-assistant">
        {/* AI 工作台首页（ADR-224）：助理为主，输入入口与示例在最上方 */}
        <div className="m-pad m-assistant-hero" data-zk="m-assistant-hero">
          <h2 className="m-assistant-hero-title">{t('mobile.assistant.heroTitle')}</h2>
          <button
            type="button"
            className="m-assistant-hero-input"
            data-action="m-assistant-start"
            onClick={() => navigate('/assistant/new')}
          >
            {t('mobile.assistant.heroPlaceholder')}
          </button>
          <fieldset className="m-assistant-hero-examples">
            <legend className="m-sr-only">{t('mobile.assistant.examplesTitle')}</legend>
            {(Array.isArray(examples) ? (examples as string[]) : []).map((text) => (
              <button
                key={text}
                type="button"
                className="m-assistant-hero-example"
                data-action="m-assistant-example"
                onClick={() => navigate(`/assistant/new?q=${encodeURIComponent(text)}`)}
              >
                {text.replace(/[：:]\s*$/, '')}
              </button>
            ))}
          </fieldset>
        </div>
        <List className="m-assistant-files-entry">
          <List.Item arrow data-action="m-assistant-files" onClick={() => navigate('/assistant/files')}>
            {t('assistantFiles.mobileEntry')}
          </List.Item>
        </List>
        {q.isPending ? (
          <Loading />
        ) : q.isError ? (
          <ErrorView error={q.error} onRetry={() => void q.refetch()} />
        ) : items.length === 0 ? (
          <div className="m-pad">
            <EmptyState illustration="start" title={t('mobile.assistant.empty')} />
          </div>
        ) : (
          // 按 今天 / 昨天 / 更早 分组，与桌面侧栏一致（ADR-424）
          conversationDayGroups(items, new Date()).map((g) => (
            <List
              key={g.key}
              data-zk="m-assistant-group"
              data-group={g.key}
              header={t(`mobile.assistant.groups.${g.key}`)}
            >
              {g.items.map((c) => (
                <List.Item
                  key={c.id}
                  data-zk="m-assistant-conversation"
                  description={fmt.dateTime(c.updatedAt)}
                  extra={
                    c.lastTask && !isTerminalTaskState(c.lastTask.state) ? (
                      <StatusTag tone="warning">
                        {t(`mobile.assistant.taskState.${assistantThread.taskStateKey(c.lastTask.state)}`)}
                      </StatusTag>
                    ) : undefined
                  }
                  onClick={() => navigate(`/assistant/c/${encodeURIComponent(c.id)}`)}
                >
                  {c.title || t('mobile.assistant.untitled')}
                </List.Item>
              ))}
            </List>
          ))
        )}
      </div>
    </Page>
  )
}

/** 一段对话：以服务端为准重建，订阅进行中任务（与桌面端同一归约，ADR-208）。 */
function useMobileThread(conversationId: string | undefined, onCreated: (id: string) => void) {
  const client = useApiClient()
  const qc = useQueryClient()
  const [chat, setChat] = useState<ConversationState>(() => initialConversationState())
  const [load, setLoad] = useState<'loading' | 'ready' | { error: unknown }>(conversationId ? 'loading' : 'ready')
  const [send, dispatch] = useReducer(sendReducer, { status: 'idle' })
  const [stream, setStream] = useState<'ok' | 'reconnecting' | 'lost'>('ok')
  const [nonce, setNonce] = useState(0)
  const own = useRef<string | undefined>(undefined)

  useEffect(() => {
    if (!conversationId || own.current === conversationId) return
    const ac = new AbortController()
    setLoad('loading')
    void (async () => {
      try {
        const d = await getAssistantConversation(client, conversationId, { signal: ac.signal })
        const snaps = await Promise.all(
          d.tasks.slice(-3).map(async (tk) => {
            try {
              return [tk.id, (await getAgentTaskEvents(client, tk.id, { signal: ac.signal })).events ?? []] as const
            } catch {
              return [tk.id, []] as const
            }
          }),
        )
        if (ac.signal.aborted) return
        own.current = conversationId
        setChat(hydrateConversation(d, Object.fromEntries(snaps)))
        setLoad('ready')
      } catch (e) {
        if (!ac.signal.aborted) setLoad({ error: e })
      }
    })()
    return () => ac.abort()
  }, [conversationId, client])

  const active = activeTasks(chat)
  const key = active.map((a) => a.taskId).join(',')
  const activeRef = useRef(active)
  activeRef.current = active
  // biome-ignore lint/correctness/useExhaustiveDependencies: 以任务集合与重连次数为准
  useEffect(() => {
    if (!key) return
    const ac = new AbortController()
    for (const { taskId, since } of activeRef.current) {
      void followTaskEvents({
        taskId,
        since,
        signal: ac.signal,
        open: (id, s, signal) => streamTaskEvents(id, { since: s, ...(signal ? { signal } : {}) }),
        onEvent: (e) => {
          setChat((p) => applyAgentEvent(p, e))
          invalidatePendingOnEvent(qc, e) // 出现新的确认 / 提问：待我处理立即更新（fix8 X2）
        },
        onResult: (r) => {
          setChat((p) => applyTaskResult(p, r))
          void qc.invalidateQueries({ queryKey: LIST_KEY })
          invalidatePendingOnResult(qc, r)
        },
        onStatus: (s) => setStream(s === 'reconnecting' ? 'reconnecting' : 'ok'),
      }).catch(() => {
        if (!ac.signal.aborted) setStream('lost')
      })
    }
    return () => ac.abort()
  }, [key, nonce, qc])

  const submit = async (
    text: string,
    context?: Record<string, unknown>,
    refs?: readonly ChatRef[],
    attachments?: readonly MessageAttachment[],
  ): Promise<boolean> => {
    const message = text.trim()
    const files = attachments ?? []
    if ((!message && files.length === 0) || send.status === 'sending') return false
    dispatch({ type: 'send' })
    try {
      const out = await personalChat(
        client,
        {
          ...(conversationId ? { conversationId } : {}),
          message,
          ...(context ? { context } : {}),
          ...(refs && refs.length > 0 ? { refs } : {}),
          ...(files.length > 0 ? { attachments: files } : {}),
        },
        idem(),
      )
      own.current = out.conversationId
      setChat((p) => appendUserMessage(p, out.taskId, message, false, undefined, files))
      dispatch({ type: 'done' })
      void qc.invalidateQueries({ queryKey: LIST_KEY })
      if (out.conversationId !== conversationId) onCreated(out.conversationId)
      return true
    } catch (e) {
      dispatch({ type: 'failed', error: e })
      return false
    }
  }
  /** 重新生成（ADR-332）：从该轮起替换，成功后本地截断并订阅新任务；失败时抛出。 */
  const resend = async (taskId: string, text: string): Promise<void> => {
    if (!conversationId) return
    const out = await personalChat(client, { conversationId, message: text, replaceFrom: taskId }, idem())
    setChat((p) => appendUserMessage(truncateFromTask(p, taskId), out.taskId, text))
    void qc.invalidateQueries({ queryKey: LIST_KEY })
  }
  return {
    chat,
    setChat,
    load,
    send,
    stream,
    submit,
    resend,
    edit: () => dispatch({ type: 'edit' }),
    reconnect: () => {
      setStream('ok')
      setNonce((n) => n + 1)
    },
  }
}

/**
 * 命令审批（ADR-243）：助理读过外部内容后想执行命令。一句话原因 + 命令代码块 + 按钮
 * （允许执行 / 不执行 / 本次对话内都允许），点按即提交。
 */
function MobileCommandApproval({
  entry,
  question,
  onAnswered,
}: {
  entry: ChatEntry
  question: AssistantQuestion
  onAnswered: (summary: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [busy, setBusy] = useState<string | null>(null)
  const choices = assistantThread.commandApprovalChoices(question)
  const answer = async (value: string) => {
    setBusy(value)
    try {
      await answerAgentTask(client, entry.taskId, { [question.id]: value }, idem())
      onAnswered(value)
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setBusy(null)
    }
  }
  return (
    <div className="m-assistant-card" data-zk="m-command-approval">
      <strong>{t('mobile.assistant.command.title')}</strong>
      <span>{question.text.trim() || t('mobile.assistant.command.fallbackReason')}</span>
      {question.command && <pre className="m-assistant-command">{question.command}</pre>}
      <Button
        color="primary"
        block
        data-action="m-command-allow"
        loading={busy === choices.allow}
        disabled={busy !== null}
        onClick={() => void answer(choices.allow)}
      >
        {t('mobile.assistant.command.allow')}
      </Button>
      <Button
        block
        data-action="m-command-deny"
        loading={busy === choices.deny}
        disabled={busy !== null}
        onClick={() => void answer(choices.deny)}
      >
        {t('mobile.assistant.command.deny')}
      </Button>
      {choices.session && (
        <Button
          fill="none"
          color="primary"
          block
          data-action="m-command-allow-session"
          loading={busy === choices.session}
          disabled={busy !== null}
          onClick={() => void answer(choices.session as string)}
        >
          {t('mobile.assistant.command.session')}
        </Button>
      )}
    </div>
  )
}

export function MobileAnswer({ entry, onAnswered }: { entry: ChatEntry; onAnswered: (summary: string) => void }) {
  const questions: AssistantQuestion[] = entry.questions ?? []
  // 需要连接 / 授权过期（ADR-404）
  if (questions.length === 1 && questions[0] && mobileConnectQuestion(questions[0])) {
    return (
      <MobileConnectorConnect
        taskId={entry.taskId}
        question={questions[0]}
        answered={entry.answered}
        answerSummary={entry.answerSummary}
        onAnswered={onAnswered}
      />
    )
  }
  const command = questions.length === 1 && questions[0]?.kind === 'command_approval' ? questions[0] : undefined
  if (command && !entry.answered)
    return <MobileCommandApproval entry={entry} question={command} onAnswered={onAnswered} />
  return <MobileQuestionForm entry={entry} onAnswered={onAnswered} />
}

function MobileQuestionForm({ entry, onAnswered }: { entry: ChatEntry; onAnswered: (summary: string) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const questions: AssistantQuestion[] = entry.questions ?? []
  const [draft, setDraft] = useState<Record<string, { selected: string[]; other: string }>>({})
  const [busy, setBusy] = useState(false)
  if (entry.answered) {
    return (
      <div className="m-assistant-note">{t('mobile.assistant.answered', { summary: entry.answerSummary ?? '' })}</div>
    )
  }
  const submit = async () => {
    const r = buildAnswers(questions, draft)
    if (!r.ok) {
      Toast.show({ content: t('mobile.assistant.answerMissing') })
      return
    }
    setBusy(true)
    try {
      await answerAgentTask(client, entry.taskId, r.answers, idem())
      onAnswered(answerSummary(questions, r.answers))
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="m-assistant-card" data-zk="m-answer-card">
      <strong>{t('mobile.assistant.answerTitle')}</strong>
      {questions.map((q) => {
        const d = draft[q.id] ?? { selected: [], other: '' }
        const set = (next: Partial<typeof d>) => setDraft((p) => ({ ...p, [q.id]: { ...d, ...next } }))
        return (
          <div key={q.id} style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
            <span>{q.text}</span>
            {q.kind === 'command_approval' && q.command && <pre className="m-assistant-command">{q.command}</pre>}
            {q.options && q.options.length > 0 && (
              <Selector
                multiple={q.multiple === true}
                options={q.options.map((o) => ({ label: o, value: o }))}
                value={d.selected}
                onChange={(v) => set({ selected: v })}
              />
            )}
            {q.kind !== 'command_approval' && (
              <Input placeholder="…" value={d.other} onChange={(v) => set({ other: v })} />
            )}
          </div>
        )
      })}
      <Button color="primary" loading={busy} data-action="m-answer-submit" onClick={() => void submit()}>
        {t('mobile.assistant.answerSubmit')}
      </Button>
    </div>
  )
}

function TaskFiles({ taskId }: { taskId: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.assistant.file.list', 'task', taskId],
    retry: false,
    queryFn: ({ signal }) => listAssistantFiles(client, { taskId, signal }),
  })
  const [saveTo, setSaveTo] = useState<AssistantFileItem>()
  const items = q.data?.items ?? []
  // 交付物与改动过的员工文件照常列出；助理过程文件折叠成一行（ADR-362）
  if (items.length === 0 && !q.data?.hiddenCount) return null
  const canRead = q.data?.workspace.available === true
  const download = async (f: AssistantFileItem) => {
    try {
      await downloadAssistantItem(client, f)
    } catch (e) {
      Toast.show({ icon: 'fail', content: `${t('mobile.assistant.downloadFailed')}：${errorText(t, e)}` })
    }
  }
  return (
    <>
      <List header={t('mobile.assistant.files')} data-zk="m-assistant-files">
        {items.map((f) => (
          <List.Item key={f.path} data-zk="m-assistant-file">
            <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2], minWidth: 0, width: '100%' }}>
              <div
                title={f.path}
                style={{
                  display: '-webkit-box',
                  WebkitLineClamp: 2,
                  WebkitBoxOrient: 'vertical',
                  overflow: 'hidden',
                  wordBreak: 'break-word',
                  lineHeight: 1.45,
                }}
              >
                {canRead && f.source === 'workspace' ? (
                  <Link to={filePreviewHref(f.path)} data-action="m-file-open">
                    {f.name}
                  </Link>
                ) : (
                  f.name
                )}
              </div>
              {(canRead || f.appFile) && (
                <span
                  style={{
                    display: 'flex',
                    flexWrap: 'wrap',
                    justifyContent: 'flex-end',
                    gap: tokens.space[2],
                  }}
                >
                  {canRead && f.source === 'workspace' && (
                    <Button size="mini" data-action="m-file-save-to" onClick={() => setSaveTo(f)}>
                      {t('assistantFiles.saveTo')}
                    </Button>
                  )}
                  <Button size="mini" data-action="m-file-download" onClick={() => void download(f)}>
                    {t('mobile.assistant.download')}
                  </Button>
                </span>
              )}
            </div>
          </List.Item>
        ))}
        <MobileProcessFold taskId={taskId} count={q.data?.hiddenCount} />
      </List>
      <MobileSaveToRecord file={saveTo} onClose={() => setSaveTo(undefined)} />
    </>
  )
}

/** /assistant/c/:conversationId 与 /assistant/new：手机上的助理对话。 */
export function MobileChatPage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { conversationId } = useParams()
  const [search] = useSearchParams()
  // 首页示例带入（?q=，ADR-224）：只填入输入框，不直接发送；站点 "问助理"（ADR-263）带页面上下文与 send=1，自动发送一次
  const [ask] = useState(() => (conversationId ? undefined : askFromSearch(search)))
  const [text, setText] = useState(() => (ask && !ask.send ? ask.text : ''))
  // 输入框引用（ADR-346）：@ 应用或记录、# 文件
  const [refs, setRefs] = useState<ChatRef[]>([])
  const att = useMobileAttachments()
  const [refKind, setRefKind] = useState<MobileRefKind | undefined>()
  const addRef = (r: ChatRef) => {
    if (refs.length >= CHAT_REFS_MAX) Toast.show({ content: t('mobile.assistant.refs.full', { max: CHAT_REFS_MAX }) })
    setRefs((p) => withRef(p, r))
    setRefKind(undefined)
    // 由输入 @ / # 打开时去掉那个字符
    setText((p) => (p.endsWith('@') || p.endsWith('#') ? p.slice(0, -1) : p))
  }
  const th = useMobileThread(conversationId, (id) =>
    navigate(`/assistant/c/${encodeURIComponent(id)}`, { replace: true }),
  )
  const sentAsk = useRef(false)
  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在进入新对话时自动发送一次
  useEffect(() => {
    if (!ask?.send || !ask.text || sentAsk.current) return
    sentAsk.current = true
    void th.submit(ask.text, ask.context ? { ...ask.context } : undefined).then((ok) => {
      if (!ok) setText(ask.text)
    })
  }, [])
  const qc = useQueryClient()
  const focusTask = search.get('task') ?? ''
  // 智能滚动（修 B5）：停在底部才跟随，上翻后给 "回到底部"；深链 ?task= 定位任务卡片时不自动滚到底（ADR-290）
  const stick = useMobileStick(th.chat, focusTask !== '')
  useFocusTask(th.load === 'ready', th.chat.entries)
  const entryIndex = new Map<string, number>()
  th.chat.entries.forEach((e, i) => {
    entryIndex.set(e.id, i)
  })
  const processItems = groupProcess(th.chat.entries)
  // 有对外发送步骤（connector_send）的任务：确认处理后仍可查看逐项结果、重试失败的（ADR-406）
  const sendTasks = new Set(
    th.chat.entries.filter((e) => e.kind === 'tool' && e.capabilityId === 'connector_send').map((e) => e.taskId),
  )
  const lastItemOfTask = new Map<string, number>()
  processItems.forEach((item, i) => {
    lastItemOfTask.set(item.kind === 'process' ? item.taskId : item.entry.taskId, i)
  })

  const renderEntry = (e: ChatEntry) => {
    const action = entryAction(e, th.chat)
    switch (e.kind) {
      case 'user':
        return (
          <>
            {e.text ? <div className="m-bubble m-bubble-mine">{e.text}</div> : null}
            {e.attachments && e.attachments.length > 0 && <MobileSentAttachments items={e.attachments} />}
          </>
        )
      case 'assistant':
        // 平滑吐字、光标、思考过程、已停止（ADR-323～325）
        return <MobileAssistantAnswer entry={e} />
      case 'tool': {
        const target = e.target
        const step = (
          <div className="m-assistant-step" data-zk="m-chat-tool">
            <MobileFileStepTitle entry={e} />
            <span className="m-assistant-step-status">
              {t(
                toolStatusKey({
                  status: e.toolStatus ?? 'started',
                  ...(e.pendingType ? { pendingType: e.pendingType } : {}),
                }),
              )}
            </span>
            {target && e.toolStatus === 'ok' && !e.card && (
              <Button size="mini" fill="none" color="primary" onClick={() => navigate(toolTargetHref(target))}>
                {t('mobile.assistant.openRecord', { object: '' })}
              </Button>
            )}
            <MobileFileDetail entry={e} />
          </div>
        )
        // 记录 / 列表 / 图表卡片（ADR-275～278，简化布局）
        return e.card && e.toolStatus === 'ok' ? (
          <>
            {step}
            <MobileStepCard entry={e} />
          </>
        ) : (
          step
        )
      }
      case 'question':
        if (e.form)
          return (
            <MobileFormCard
              entry={e}
              onAnswered={(summary) => th.setChat((p) => markQuestionAnswered(p, e.id, summary))}
            />
          )
        return (
          <MobileAnswer
            entry={e}
            onAnswered={(summary) => {
              th.setChat((p) => markQuestionAnswered(p, e.id, summary))
              // 命令审批选 "本次对话内都允许" 后，顶部出现可撤销的许可（ADR-290）
              if (conversationId) void qc.invalidateQueries({ queryKey: commandRuleKey(conversationId) })
            }}
          />
        )
      case 'notice':
        if (e.noticeCode === 'waiting_approval') {
          if (e.notice?.resolved) {
            const resultId =
              !e.notice.abandoned && sendTasks.has(e.taskId) && e.notice.waitingForType === 'confirmation'
                ? e.notice.waitingId
                : undefined
            return (
              <div className="m-assistant-note" data-abandoned={e.notice.abandoned ? 'true' : undefined}>
                {t(e.notice.abandoned ? 'mobile.assistant.abandoned' : 'mobile.assistant.resolved')}
                {resultId && (
                  <Button
                    size="mini"
                    fill="none"
                    color="primary"
                    data-action="m-batch-result"
                    onClick={() => navigate(`/confirm/${encodeURIComponent(resultId)}`)}
                  >
                    {t('batchConfirm.resultTitle')}
                  </Button>
                )}
              </div>
            )
          }
          return (
            <div className="m-assistant-card" data-zk="m-assistant-waiting">
              <strong>
                {action?.kind === 'confirm' ? t('mobile.assistant.confirmTitle') : t('mobile.assistant.approvalTitle')}
              </strong>
              {action?.kind === 'confirm' ? (
                <Button
                  color="primary"
                  data-action="m-go-confirm"
                  onClick={() => navigate(`/confirm/${encodeURIComponent(action.id)}`)}
                >
                  {t('mobile.assistant.goConfirm')}
                </Button>
              ) : (
                <Button data-action="m-go-todo" onClick={() => navigate('/todo')}>
                  {t('mobile.assistant.goTodo')}
                </Button>
              )}
            </div>
          )
        }
        if (e.noticeCode === 'blocked') {
          return (
            <BlockedCard
              taskId={e.taskId}
              active={action?.kind === 'blocked'}
              message={e.notice?.errorMessage ?? ''}
              reason={e.notice?.errorReasonKey}
            />
          )
        }
        if (e.noticeCode === 'failed') {
          return (
            <div className="m-assistant-card" data-zk="m-assistant-failed">
              <strong>{t('mobile.assistant.failedTitle')}</strong>
              <span>{e.notice?.errorMessage ?? ''}</span>
              {action?.kind === 'retry' && (
                <Button size="small" onClick={() => void th.submit(action.goal)}>
                  {t('mobile.assistant.retry')}
                </Button>
              )}
            </div>
          )
        }
        if (e.noticeCode === 'origin_changed')
          return (
            <div className="m-assistant-note">
              {e.notice?.originReason === 'sandbox_output'
                ? t('mobile.assistant.originChangedNetwork')
                : t('mobile.assistant.originChanged')}
            </div>
          )
        if (e.noticeCode === 'cancelled')
          // 回复末尾已标注 "已停止"（ADR-324）时不再重复一行
          return stoppedAnswerShown(th.chat, e.taskId) ? null : (
            <div className="m-assistant-note">{t('mobile.assistant.cancelled')}</div>
          )
        return null
      case 'plan':
        // 计划卡（ADR-328）：任务进行中默认展开
        return <MobilePlanCard plan={e.plan} active={!isTerminalTaskState(th.chat.tasks?.[e.taskId]?.state)} />
      default:
        return e.kind === 'result' ? (
          <div data-zk="m-chat-result" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
            <span
              data-zk="m-chat-result-label"
              style={{ fontSize: tokens.font.size.xs, lineHeight: 1.5, color: 'var(--adm-color-weak)' }}
            >
              {t('assistantSteps.detail.result')}
            </span>
            <AnswerBubble text={e.text ?? ''} />
          </div>
        ) : (
          <AnswerBubble text={e.text ?? ''} />
        )
    }
  }

  return (
    <Page title={t('mobile.assistant.title')}>
      <div data-zk="m-assistant-chat" className="m-assistant-chat">
        {th.stream !== 'ok' && (
          <NoticeBar
            color="alert"
            content={th.stream === 'reconnecting' ? t('mobile.assistant.reconnecting') : t('mobile.assistant.lost')}
            extra={
              th.stream === 'lost' ? (
                <Button size="mini" onClick={th.reconnect}>
                  {t('mobile.assistant.reconnect')}
                </Button>
              ) : undefined
            }
          />
        )}
        <CommandRuleBar conversationId={conversationId} />
        <div className="m-assistant-entries">
          {th.load === 'loading' ? (
            <Loading />
          ) : typeof th.load === 'object' ? (
            <ErrorView error={th.load.error} onRetry={() => navigate(0)} />
          ) : th.chat.entries.length === 0 ? (
            <EmptyState illustration="start" size="inline" title={t('mobile.assistant.empty')} />
          ) : (
            // 对话消息流的区块级错误边界（ADR-260）：一条消息渲染异常时输入框仍可用
            <ZkErrorBoundary resetKey={conversationId}>
              {processItems.map((item, idx) => {
                // 每轮回答上方一行 "处理过程"（ADR-367）；data-entry-index 取组内第一条，便于深链定位
                const e = item.kind === 'process' ? (item.items[0]?.entry as ChatEntry) : item.entry
                const i = entryIndex.get(e.id) ?? 0
                const taskState = th.chat.tasks?.[e.taskId]?.state
                return (
                  <div
                    key={item.kind === 'process' ? item.id : e.id}
                    data-zk="m-chat-entry"
                    data-kind={item.kind === 'process' ? 'steps' : e.kind}
                    data-task={e.taskId}
                    data-entry-index={i}
                  >
                    {item.kind === 'process' ? (
                      <>
                        <MobileProcessGroup group={item} taskState={taskState} />
                        {/* 记录 / 列表 / 图表卡片（ADR-275～278）：处理过程之后依次出现，不并入折叠 */}
                        {item.steps
                          .filter((x) => x.card && x.toolStatus === 'ok')
                          .map((x) => (
                            <MobileStepCard key={x.id} entry={x} />
                          ))}
                      </>
                    ) : (
                      renderEntry(e)
                    )}
                    {taskState === 'done' && lastItemOfTask.get(e.taskId) === idx && <TaskFiles taskId={e.taskId} />}
                    {/* 回答操作栏（ADR-331）：已结束任务的最后一段回复下；停止时没有回复则挂在 "已停止" 下（ADR-367） */}
                    {item.kind !== 'process' &&
                      (e.kind === 'assistant' || e.kind === 'result' || e.noticeCode === 'cancelled') && (
                        <MobileAnswerActions
                          conversationId={conversationId}
                          chat={th.chat}
                          entry={e}
                          resend={th.resend}
                          send={(text) => void th.submit(text)}
                        />
                      )}
                  </div>
                )
              })}
            </ZkErrorBoundary>
          )}
          <MobileStreamStatus chat={th.chat} />
        </div>
        <div className="m-assistant-composer">
          {/* 回到底部与停止生成（ADR-323、324） */}
          <MobileJumpToBottom stick={stick} />
          <MobileStopButton chat={th.chat} />
          {th.send.status === 'failed' && (
            <div role="alert" className="m-assistant-error">
              {t('mobile.assistant.sendFailed', { reason: errorText(t, th.send.error) })}
            </div>
          )}
          <MobileAttachmentCards items={att.items} seesImages={att.seesImages} onRemove={att.remove} />
          <MobileRefChips refs={refs} onRemove={(i) => setRefs((p) => p.filter((_, j) => j !== i))} />
          <MobileRefPicker kind={refKind} onPick={addRef} onClose={() => setRefKind(undefined)} />
          <div className="m-assistant-composer-row">
            <MobileRefButtons onOpen={setRefKind} />
            <MobileUpload available={att.available} busy={att.uploading} onFiles={att.upload} />
            <TextArea
              data-zk="m-assistant-input"
              value={text}
              placeholder={t('mobile.assistant.placeholder')}
              autoSize={{ minRows: 1, maxRows: 5 }}
              onChange={(v) => {
                // 刚输入的 @ / #（行首或空白后）打开选择
                if (v.length === text.length + 1) {
                  const trig = refTrigger(v, v.length)
                  if (trig && trig.char !== '/') setRefKind(trig.char)
                }
                setText(v)
                th.edit()
              }}
            />
            {/* 行内圆形发送键（P13，ADR-352）：不再是整宽大按钮 */}
            <Button
              color="primary"
              shape="rounded"
              className="m-send"
              data-action="m-assistant-send"
              aria-label={t('mobile.assistant.send')}
              loading={th.send.status === 'sending'}
              disabled={!att.canSend(text)}
              onClick={() =>
                void th.submit(text, undefined, refs, att.forSend()).then((ok) => {
                  if (!ok) return
                  setText((cur) => textAfterSend(cur, text))
                  setRefs([])
                  att.clear()
                })
              }
            >
              <svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true">
                <path
                  d="M8 13V3M3.5 7.5 8 3l4.5 4.5"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="1.8"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                />
              </svg>
            </Button>
          </div>
        </div>
      </div>
    </Page>
  )
}
