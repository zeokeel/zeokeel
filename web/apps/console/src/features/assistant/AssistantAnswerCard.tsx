import { ApiError, answerAgentTask } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Checkbox, Input, Radio } from 'antd'
import { useState } from 'react'
import { idem } from '../../shared/useAction.ts'
import { ConnectorConnectCard, isConnectQuestion } from '../connectors/ConnectorThreadCards.tsx'
import {
  type AnswerDraft,
  type AssistantQuestion,
  answerSummary,
  buildAnswers,
  commandApprovalChoices,
} from './personalAssistant.ts'

type SubmitError = { kind: 'conflict' } | { kind: 'other'; error: unknown }

const answeredBoxStyle = {
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: tokens.space[2],
  padding: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
  borderRadius: tokens.radius.control,
  border: `solid ${cssVar('color.border')}`,
  borderWidth: 1,
  background: cssVar('color.bgLayout'),
} as const

type CommandChoice = 'allow' | 'session' | 'deny'

/** 命令审批折叠摘要：回答值 → 业务说明（回答值未知时为 answered）。 */
function commandDoneKey(summary: string, q: AssistantQuestion): CommandChoice | 'answered' {
  if (summary === '') return 'answered'
  const c = commandApprovalChoices(q)
  if (c.session && summary === c.session) return 'session'
  if (summary === c.deny) return 'deny'
  return 'allow'
}

/**
 * 命令审批卡（ADR-243）：助理读过外部内容后想执行命令。一句话原因 + 命令代码块（只显示一次）+ 按钮：
 * 主按钮 "允许执行"、次按钮 "不执行"、附加 "本次对话内都允许"（服务端给出该选项时）。点按钮即提交。
 */
export function CommandApprovalCard({
  taskId,
  entryId,
  question,
  answered,
  answerSummary: answeredText,
  onAnswered,
}: {
  taskId: string
  entryId?: string
  question: AssistantQuestion
  answered?: boolean
  answerSummary?: string
  onAnswered?: (entryId: string | undefined, summary: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [busy, setBusy] = useState<CommandChoice | null>(null)
  const [error, setError] = useState<SubmitError | null>(null)
  const [submitted, setSubmitted] = useState<string | undefined>(undefined)
  const choices = commandApprovalChoices(question)
  const done = answeredText ?? submitted ?? (answered ? '' : undefined)
  if (done !== undefined) {
    const key = commandDoneKey(done, question)
    return (
      <div data-zk="command-approval-card" data-answered="true" data-choice={key} style={answeredBoxStyle}>
        <StatusTag tone={key === 'deny' ? 'neutral' : 'success'}>
          {t(`assistantWorkbench.command.done.${key}`)}
        </StatusTag>
        {question.command && (
          <code style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs, overflowWrap: 'anywhere' }}>
            {question.command}
          </code>
        )}
      </div>
    )
  }
  const answer = async (choice: CommandChoice) => {
    const value = choice === 'session' ? choices.session : choices[choice]
    if (!value) return
    setError(null)
    setBusy(choice)
    try {
      await answerAgentTask(client, taskId, { [question.id]: value }, idem())
      setSubmitted(value)
      onAnswered?.(entryId, value)
    } catch (e) {
      if (e instanceof ApiError && e.code === 'conflict') setError({ kind: 'conflict' })
      else setError({ kind: 'other', error: e })
    } finally {
      setBusy(null)
    }
  }
  const reason = question.text.trim() || t('assistantWorkbench.command.fallbackReason')
  return (
    <div
      data-zk="command-approval-card"
      data-question-id={question.id}
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        padding: tokens.space[3],
        borderRadius: tokens.radius.card,
        border: `solid ${cssVar('color.warning')}`,
        borderWidth: 1,
        background: cssVar('color.bgContainer'),
      }}
    >
      <span style={{ fontWeight: tokens.font.weight.semibold, color: cssVar('color.text') }}>
        {t('assistantWorkbench.command.title')}
      </span>
      <span data-zk="command-approval-reason" style={{ color: cssVar('color.textSecondary') }}>
        {reason}
      </span>
      {question.command && (
        <pre
          data-zk="answer-command"
          style={{
            margin: 0,
            padding: tokens.space[2],
            borderRadius: tokens.radius.control,
            background: cssVar('color.bgLayout'),
            border: `solid ${cssVar('color.border')}`,
            borderWidth: 1,
            fontFamily: tokens.font.familyMono,
            fontSize: tokens.font.size.xs,
            whiteSpace: 'pre-wrap',
            overflowWrap: 'anywhere',
            maxHeight: 240,
            overflowY: 'auto',
          }}
        >
          {question.command}
        </pre>
      )}
      {error && (
        <Alert
          type="error"
          showIcon
          data-zk="answer-error"
          title={error.kind === 'conflict' ? t('personalAssistant.answer.conflict') : errorText(t, error.error)}
        />
      )}
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}>
        <Button
          type="primary"
          data-action="command-allow"
          loading={busy === 'allow'}
          disabled={busy !== null && busy !== 'allow'}
          onClick={() => void answer('allow')}
        >
          {t('assistantWorkbench.command.allow')}
        </Button>
        <Button
          data-action="command-deny"
          loading={busy === 'deny'}
          disabled={busy !== null && busy !== 'deny'}
          onClick={() => void answer('deny')}
        >
          {t('assistantWorkbench.command.deny')}
        </Button>
        {choices.session && (
          <Button
            type="link"
            data-action="command-allow-session"
            loading={busy === 'session'}
            disabled={busy !== null && busy !== 'session'}
            onClick={() => void answer('session')}
            title={t('assistantWorkbench.command.sessionHint')}
          >
            {t('assistantWorkbench.command.session')}
          </Button>
        )}
      </div>
    </div>
  )
}

/**
 * waiting_user 追问卡：展示问题正文与选项/自填输入，提交 platform.agent.task.answer 后折叠为回答摘要。
 * 回答必填（每个问题都要作答）；提交冲突（任务已不在等待回答/已超时）给明确文案，其余错误经 errorText 归类。
 */
export function AnswerCard({
  taskId,
  entryId,
  questions,
  answered,
  answerSummary: answeredText,
  onAnswered,
}: {
  taskId: string
  entryId?: string
  questions: readonly AssistantQuestion[]
  answered?: boolean
  answerSummary?: string
  onAnswered?: (entryId: string | undefined, summary: string) => void
}) {
  // 需要连接 / 授权过期（ADR-404）：连接器卡片（授权弹窗 + 这次不用）
  if (isConnectQuestion(questions) && questions[0]) {
    return (
      <ConnectorConnectCard
        taskId={taskId}
        question={questions[0]}
        entryId={entryId}
        answered={answered}
        answerSummary={answeredText}
        onAnswered={onAnswered}
      />
    )
  }
  const command = questions.length === 1 && questions[0]?.kind === 'command_approval' ? questions[0] : undefined
  if (command) {
    return (
      <CommandApprovalCard
        taskId={taskId}
        question={command}
        {...(entryId !== undefined ? { entryId } : {})}
        {...(answered !== undefined ? { answered } : {})}
        {...(answeredText !== undefined ? { answerSummary: answeredText } : {})}
        {...(onAnswered ? { onAnswered } : {})}
      />
    )
  }
  return (
    <QuestionForm
      taskId={taskId}
      questions={questions}
      {...(entryId !== undefined ? { entryId } : {})}
      {...(answered !== undefined ? { answered } : {})}
      {...(answeredText !== undefined ? { answerSummary: answeredText } : {})}
      {...(onAnswered ? { onAnswered } : {})}
    />
  )
}

/** 真正的 ask_user 提问：单选 / 多选 / 自填表单（不显示 "单选" 等技术字样，ADR-243）。 */
function QuestionForm({
  taskId,
  entryId,
  questions,
  answered,
  answerSummary: answeredText,
  onAnswered,
}: {
  taskId: string
  entryId?: string
  questions: readonly AssistantQuestion[]
  answered?: boolean
  answerSummary?: string
  onAnswered?: (entryId: string | undefined, summary: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [draft, setDraft] = useState<AnswerDraft>(() => {
    const init: AnswerDraft = {}
    for (const q of questions) init[q.id] = { selected: [], other: '' }
    return init
  })
  const [missing, setMissing] = useState<string[]>([])
  const [error, setError] = useState<SubmitError | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [submitted, setSubmitted] = useState<string | undefined>(undefined)

  if (answered || submitted !== undefined || answeredText !== undefined) {
    const summary = answeredText ?? submitted ?? ''
    return (
      <div data-zk="answer-card" data-answered="true" style={answeredBoxStyle}>
        <StatusTag tone="success">{t('personalAssistant.answer.answered')}</StatusTag>
        <span style={{ color: cssVar('color.text'), fontSize: tokens.font.size.base }}>
          {t('personalAssistant.answer.summaryLabel')}：{summary}
        </span>
      </div>
    )
  }

  const update = (qid: string, next: { selected: string[]; other: string }) => {
    setDraft((prev) => ({ ...prev, [qid]: next }))
    setMissing((prev) => prev.filter((id) => id !== qid))
  }

  const submit = async () => {
    setError(null)
    const built = buildAnswers(questions, draft)
    if (!built.ok) {
      setMissing(built.missing)
      return
    }
    setMissing([])
    setSubmitting(true)
    try {
      await answerAgentTask(client, taskId, built.answers, idem())
      const summary = answerSummary(questions, built.answers)
      setSubmitted(summary)
      onAnswered?.(entryId, summary)
    } catch (e) {
      if (e instanceof ApiError && e.code === 'conflict') setError({ kind: 'conflict' })
      else setError({ kind: 'other', error: e })
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div
      data-zk="answer-card"
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[3],
        padding: tokens.space[3],
        borderRadius: tokens.radius.control,
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        background: cssVar('color.bgLayout'),
      }}
    >
      <div
        style={{
          fontSize: tokens.font.size.base,
          fontWeight: tokens.font.weight.semibold,
          color: cssVar('color.text'),
        }}
      >
        {t('personalAssistant.answer.title')}
      </div>
      {questions.map((q) => {
        const command = q.kind === 'command_approval'
        const d = draft[q.id] ?? { selected: [], other: '' }
        const hasError = missing.includes(q.id)
        return (
          <div
            key={q.id}
            data-zk="answer-question"
            data-question-id={q.id}
            style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}
          >
            <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: tokens.space[2] }}>
              <span style={{ color: cssVar('color.text'), fontSize: tokens.font.size.base }}>{q.text}</span>
              {q.options && q.options.length > 0 && q.multiple && (
                <span style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
                  {t('personalAssistant.answer.multipleHint')}
                </span>
              )}
            </div>
            {command && q.command && (
              // 命令审批（approve_bash_*）：先看清要执行的命令，再选 "允许执行 / 不执行"
              <pre
                data-zk="answer-command"
                style={{
                  margin: 0,
                  padding: tokens.space[2],
                  borderRadius: tokens.radius.control,
                  background: cssVar('color.bgContainer'),
                  border: `solid ${cssVar('color.border')}`,
                  borderWidth: 1,
                  fontFamily: tokens.font.familyMono,
                  fontSize: tokens.font.size.xs,
                  whiteSpace: 'pre-wrap',
                  overflowWrap: 'anywhere',
                  maxHeight: 240,
                  overflowY: 'auto',
                }}
              >
                {q.command}
              </pre>
            )}
            {q.options && q.options.length > 0 && q.multiple && (
              <Checkbox.Group
                value={d.selected}
                options={q.options}
                onChange={(vals) => update(q.id, { selected: vals as string[], other: d.other })}
              />
            )}
            {q.options && q.options.length > 0 && !q.multiple && (
              <Radio.Group
                value={d.selected[0] ?? ''}
                options={q.options}
                onChange={(e) => update(q.id, { selected: [String(e.target.value)], other: '' })}
              />
            )}
            {!command && (
              <Input
                value={d.other}
                aria-label={`${q.text} ${t('personalAssistant.answer.otherPlaceholder')}`}
                placeholder={t('personalAssistant.answer.otherPlaceholder')}
                onChange={(e) => {
                  const other = e.target.value
                  if (q.multiple) update(q.id, { selected: d.selected, other })
                  else update(q.id, { selected: other.trim() ? [] : d.selected, other })
                }}
                disabled={submitting}
                autoComplete="off"
              />
            )}
            {hasError && (
              <div
                role="alert"
                data-zk="answer-required"
                style={{ color: cssVar('color.error'), fontSize: tokens.font.size.xs }}
              >
                {t('personalAssistant.answer.required')}
              </div>
            )}
          </div>
        )
      })}
      {error && (
        <Alert
          type="error"
          showIcon
          data-zk="answer-error"
          title={error.kind === 'conflict' ? t('personalAssistant.answer.conflict') : errorText(t, error.error)}
        />
      )}
      <div>
        <Button type="primary" data-action="answer-submit" loading={submitting} onClick={() => void submit()}>
          {submitting ? t('personalAssistant.answer.submitting') : t('personalAssistant.answer.submit')}
        </Button>
      </div>
    </div>
  )
}
