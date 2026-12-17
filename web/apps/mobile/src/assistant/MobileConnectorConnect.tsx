// 手机上的"需要连接 / 授权过期"卡片（第 23.5.3 节，ADR-404）：手机上不显示二维码，只给"打开授权页"按钮；
// 授权完成后平台自动让助理继续（这里每 3 秒查一次结果，只用于更新卡片）。"这次不用"告诉助理这件事做不了。
import { answerAgentTask, type assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, StatusTag } from '@zeokeel/ui'
import { Button, Toast } from 'antd-mobile'
import { useEffect, useState } from 'react'
import { idem } from '../client.ts'

const DONE = '已连接，继续'
const SKIP = '这次不用'
const POLL_MS = 3000

interface Prompt {
  state: string
  status: 'pending' | 'done'
  url?: string
}

/** 问题是否是"需要连接 / 授权过期"。 */
export function mobileConnectQuestion(
  q: assistantThread.AssistantQuestion | undefined,
): { name: string; title: string; reauth: boolean } | undefined {
  if (!q || (q.kind !== 'connector_connect' && q.kind !== 'connector_reauth')) return undefined
  if (!q.connector || !q.connectorTitle) return undefined
  return { name: q.connector, title: q.connectorTitle, reauth: q.kind === 'connector_reauth' }
}

export function MobileConnectorConnect({
  taskId,
  question,
  answered,
  answerSummary,
  onAnswered,
}: {
  taskId: string
  question: assistantThread.AssistantQuestion
  answered?: boolean | undefined
  answerSummary?: string | undefined
  onAnswered: (summary: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const info = mobileConnectQuestion(question)
  const [busy, setBusy] = useState(false)
  const [prompt, setPrompt] = useState<Prompt>()
  const [note, setNote] = useState<string>()
  const [done, setDone] = useState<string>()
  const P = 'mobile.assistant.connector'

  // 等员工在授权页确认：查到完成后卡片收起（平台已让助理继续）
  useEffect(() => {
    if (!prompt || !info || done) return
    const h = setInterval(() => {
      void client
        .call<{ status: string }>('platform.connector.auth.poll', { name: info.name, state: prompt.state })
        .then((r) => {
          if (r.status === 'done') {
            setDone(DONE)
            onAnswered(DONE)
          } else if (r.status === 'org_disabled') {
            setPrompt(undefined)
            setNote(t(`${P}.orgDisabled`, { title: info.title }))
          } else if (r.status !== 'pending') {
            setPrompt(undefined)
            setNote(t(`${P}.failed`))
          }
        })
        .catch(() => {})
    }, POLL_MS)
    return () => clearInterval(h)
  }, [prompt, info, done, client, onAnswered, t])

  if (!info) return null
  const finished = done ?? answerSummary ?? (answered ? '' : undefined)
  if (finished !== undefined) {
    const skipped = finished === SKIP
    return (
      <div className="m-assistant-note" data-zk="m-connect-card" data-answered="true">
        <StatusTag tone={skipped ? 'neutral' : 'success'}>
          {t(skipped ? `${P}.skipped` : `${P}.connected`, { title: info.title })}
        </StatusTag>
      </div>
    )
  }
  const answer = async (value: string) => {
    await answerAgentTask(client, taskId, { [question.id]: value }, idem())
    setDone(value)
    onAnswered(value)
  }
  const authorize = async () => {
    setBusy(true)
    setNote(undefined)
    try {
      const card = await client.call<{ status: string }>('platform.connector.get', { name: info.name })
      if (card.status === 'not_enabled') {
        setNote(t(`${P}.notEnabled`, { title: info.title }))
      } else if (card.status === 'available') {
        await answer(DONE)
      } else {
        const p = await client.call<Prompt>('platform.connector.auth.start', { name: info.name }, idem())
        if (p.status === 'done') {
          setDone(DONE)
          onAnswered(DONE)
        } else setPrompt(p)
      }
    } catch (e) {
      const reason = (e as { body?: { details?: { reason?: unknown } } }).body?.details?.reason
      if (reason === 'connector_org_disabled') setNote(t(`${P}.orgDisabled`, { title: info.title }))
      else Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }
  const skip = async () => {
    setBusy(true)
    try {
      await answer(SKIP)
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="m-assistant-card" data-zk="m-connect-card" data-connector={info.name}>
      <strong>{t(info.reauth ? `${P}.reauthTitle` : `${P}.connectTitle`, { title: info.title })}</strong>
      <span>{t(`${P}.desc`)}</span>
      {note && <span data-zk="m-connect-note">{note}</span>}
      {prompt?.url ? (
        <>
          <Button
            block
            color="primary"
            data-action="m-connect-open"
            onClick={() => {
              window.open(prompt.url, '_blank', 'noopener')
            }}
          >
            {t(`${P}.open`)}
          </Button>
          <span data-zk="m-connect-waiting">{t(`${P}.waiting`)}</span>
        </>
      ) : (
        <Button
          block
          color="primary"
          loading={busy}
          disabled={busy}
          data-action="m-connect-authorize"
          onClick={() => void authorize()}
        >
          {t(info.reauth ? `${P}.reauthorize` : `${P}.authorize`, { title: info.title })}
        </Button>
      )}
      <Button block fill="outline" disabled={busy} data-action="m-connect-skip" onClick={() => void skip()}>
        {t(`${P}.skip`)}
      </Button>
    </div>
  )
}
