// 对话里的连接器卡片（第 23.5.3 节，ADR-401～404）：
// - 需要连接 / 授权过期：助理要用某个连接器但员工还没授权（或授权过期），任务在等员工。主按钮打开授权弹窗，
//   授权完成后平台自动让助理继续；"这次不用"告诉助理这件事做不了。
// - 步骤提示：公司还没开通（没有按钮，员工自己处理不了）、你关掉了、在微信里需要先到电脑上授权、自定义连接授权过期。
// 本文件随工作台首屏加载：授权弹窗按需加载（连同页面文案）。
import { ApiError, answerAgentTask, type assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button } from 'antd'
import { lazy, Suspense, useState } from 'react'
import { Link } from 'react-router'
import { idem } from '../../shared/useAction.ts'
import { withPageMessages } from '../lazy.tsx'
import {
  CONNECT_ANSWER,
  CONNECTORS_PATH,
  type ConnectorCard,
  connectDoneKey,
  connectorStepNotices,
  connectQuestionOf,
} from './connectors.ts'

const ConnectorAuthModal = lazy(() =>
  withPageMessages(import('./ConnectorAuthModal.tsx')).then((m) => ({ default: m.ConnectorAuthModal })),
)

const T = 'connectors.thread'

const doneBox = {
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

/** 这个问题是否由连接器卡片渲染。 */
export function isConnectQuestion(qs: readonly assistantThread.AssistantQuestion[]): boolean {
  return qs.length === 1 && qs[0] !== undefined && connectQuestionOf(qs[0]) !== undefined
}

export function ConnectorConnectCard({
  taskId,
  entryId,
  question,
  answered,
  answerSummary,
  onAnswered,
}: {
  taskId: string
  entryId?: string | undefined
  question: assistantThread.AssistantQuestion
  answered?: boolean | undefined
  answerSummary?: string | undefined
  onAnswered?: ((entryId: string | undefined, summary: string) => void) | undefined
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const info = connectQuestionOf(question)
  const [submitted, setSubmitted] = useState<string | undefined>()
  const [busy, setBusy] = useState<'auth' | 'skip' | null>(null)
  const [error, setError] = useState<string | undefined>()
  const [card, setCard] = useState<ConnectorCard | undefined>()
  const [notEnabled, setNotEnabled] = useState(false)
  if (!info) return null
  const done = answerSummary ?? submitted ?? (answered ? '' : undefined)
  const markDone = (value: string) => {
    setSubmitted(value)
    onAnswered?.(entryId, value)
  }
  // 授权弹窗：完成后卡片先收起，弹窗显示"已连接"2 秒后自己关闭（两种状态下都保留挂载）
  const modal = card && (
    <Suspense fallback={null}>
      <ConnectorAuthModal
        card={card}
        onClose={() => setCard(undefined)}
        onConnected={() => markDone(CONNECT_ANSWER.done)} // 平台已自动让助理继续
      />
    </Suspense>
  )
  if (done !== undefined) {
    const key = connectDoneKey(done)
    return (
      <>
        <div data-zk="connector-connect-card" data-answered="true" data-choice={key} style={doneBox}>
          <StatusTag tone={key === 'skipped' ? 'neutral' : 'success'}>
            {t(`${T}.done.${key}`, { title: info.title })}
          </StatusTag>
        </div>
        {modal}
      </>
    )
  }
  const answer = async (value: string) => {
    await answerAgentTask(client, taskId, { [question.id]: value }, idem())
    markDone(value)
  }
  const authorize = async () => {
    setError(undefined)
    setBusy('auth')
    try {
      const c = await client.call<ConnectorCard>('platform.connector.get', { name: info.name })
      if (c.status === 'not_enabled') setNotEnabled(true)
      else if (c.status === 'available')
        await answer(CONNECT_ANSWER.done) // 已在别处授权过：直接继续
      else setCard(c)
    } catch (e) {
      setError(e instanceof ApiError && e.code === 'conflict' ? t(`${T}.conflict`) : errorText(t, e))
    } finally {
      setBusy(null)
    }
  }
  const skip = async () => {
    setError(undefined)
    setBusy('skip')
    try {
      await answer(CONNECT_ANSWER.skip)
    } catch (e) {
      setError(e instanceof ApiError && e.code === 'conflict' ? t(`${T}.conflict`) : errorText(t, e))
    } finally {
      setBusy(null)
    }
  }
  return (
    <>
      <div
        data-zk="connector-connect-card"
        data-connector={info.name}
        data-reauth={info.reauth ? 'true' : 'false'}
        style={{
          display: 'flex',
          flexDirection: 'column',
          gap: tokens.space[2],
          padding: tokens.space[3],
          borderRadius: tokens.radius.card,
          border: `solid ${cssVar(info.reauth ? 'color.warning' : 'color.primary')}`,
          borderWidth: 1,
          background: cssVar('color.bgContainer'),
        }}
      >
        <span style={{ fontWeight: tokens.font.weight.semibold, color: cssVar('color.text') }}>
          {t(info.reauth ? `${T}.reauthTitle` : `${T}.connectTitle`, { title: info.title })}
        </span>
        <span style={{ color: cssVar('color.textSecondary') }}>
          {t(info.reauth ? `${T}.reauthDesc` : `${T}.connectDesc`, { title: info.title })}
        </span>
        {notEnabled ? (
          <span data-zk="connector-connect-not-enabled" style={{ color: cssVar('color.textSecondary') }}>
            {t(`${T}.notEnabledNow`, { title: info.title })}
          </span>
        ) : (
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}>
            <Button
              type="primary"
              data-action="connector-connect-authorize"
              loading={busy === 'auth'}
              disabled={busy !== null}
              onClick={() => void authorize()}
            >
              {t(info.reauth ? `${T}.reauthorize` : `${T}.authorize`, { title: info.title })}
            </Button>
            <Button
              data-action="connector-connect-skip"
              loading={busy === 'skip'}
              disabled={busy !== null}
              onClick={() => void skip()}
            >
              {t(`${T}.skip`)}
            </Button>
          </div>
        )}
        {error && <Alert type="error" showIcon title={error} />}
      </div>
      {modal}
    </>
  )
}

/** 步骤组下方的连接提示（没有按钮的"公司没开通"等）；没有需要提示的连接时不渲染。 */
export function ConnectorStepNoticeList({
  steps,
  onNavigate,
}: {
  steps: ReadonlyArray<{
    connector?: assistantThread.ThreadConnectorInfo | undefined
    reauth?: assistantThread.ThreadReauthInfo | undefined
  }>
  onNavigate?: (() => void) | undefined
}) {
  const { t } = useTranslation()
  const notices = connectorStepNotices(steps)
  if (notices.length === 0) return null
  return (
    <div data-zk="connector-step-notices" style={{ display: 'grid', gap: tokens.space[1] }}>
      {notices.map((n) => (
        <div
          key={n.key}
          data-zk="connector-step-notice"
          data-kind={n.kind}
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            gap: tokens.space[2],
            color: cssVar('color.textSecondary'),
            fontSize: tokens.font.size.xs,
          }}
        >
          <span>{t(`${T}.notice.${n.kind}`, { title: n.title })}</span>
          {n.kind === 'off' && (
            <Link to={CONNECTORS_PATH} onClick={onNavigate} data-action="connector-notice-open">
              {t(`${T}.openConnectors`)}
            </Link>
          )}
          {n.kind === 'reauth' && n.url && (
            <Link to={n.url} onClick={onNavigate} data-action="connector-notice-reauth">
              {t(`${T}.reauthLink`)}
            </Link>
          )}
        </div>
      ))}
    </div>
  )
}
