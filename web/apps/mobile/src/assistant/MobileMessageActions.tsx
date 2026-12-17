import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  answerCopyText,
  type assistantThread,
  type FeedbackItem,
  type FeedbackReason,
  feedbackMap,
  listAssistantFeedback,
  messageActionTargets,
  setAssistantFeedback,
  taskTiming,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, MessageActionBar } from '@zeokeel/ui'
import { Toast } from 'antd-mobile'
import { useState } from 'react'
import { idem } from '../client.ts'

// 手机端回答操作栏（第 21.3.4.5 节，ADR-331、332）：复制、重新生成（最后一轮）、赞 / 踩、用时；与桌面共用 MessageActionBar。

type ConversationState = assistantThread.ConversationState
type ChatEntry = assistantThread.ChatEntry

const feedbackKey = (conversationId: string) => ['platform.assistant.feedback.list', conversationId] as const

export function MobileAnswerActions({
  conversationId,
  chat,
  entry,
  resend,
  send,
}: {
  conversationId: string | undefined
  chat: ConversationState
  entry: ChatEntry
  resend: (taskId: string, text: string) => Promise<void>
  /** 发一条新消息（停止后的 "继续"，ADR-367）。 */
  send?: ((text: string) => unknown) | undefined
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const [regenerating, setRegenerating] = useState(false)
  const target = messageActionTargets(chat).answers.get(entry.id)
  const feedback = useQuery({
    queryKey: feedbackKey(conversationId ?? ''),
    queryFn: ({ signal }) => listAssistantFeedback(client, conversationId ?? '', { signal }),
    enabled: !!conversationId && !!target,
    staleTime: 60_000,
  })
  if (!target) return null
  const { taskId } = target
  const goal = chat.entries.find((e) => e.kind === 'user' && e.taskId === taskId)?.text
  const rate = async (rating: 'up' | 'down' | 'none', detail?: { reason?: string; comment?: string }) => {
    const prev = qc.getQueryData<{ items: FeedbackItem[] }>(feedbackKey(conversationId ?? ''))
    qc.setQueryData<{ items: FeedbackItem[] }>(feedbackKey(conversationId ?? ''), (old) => {
      const items = (old?.items ?? []).filter((i) => i.taskId !== taskId)
      if (rating !== 'none') items.push({ taskId, rating, updatedAt: new Date().toISOString() })
      return { items }
    })
    try {
      await setAssistantFeedback(
        client,
        {
          taskId,
          rating,
          ...(detail?.reason ? { reason: detail.reason as FeedbackReason } : {}),
          ...(detail?.comment ? { comment: detail.comment } : {}),
        },
        idem(),
      )
    } catch (e) {
      qc.setQueryData(feedbackKey(conversationId ?? ''), prev)
      Toast.show({ icon: 'fail', content: errorText(t, e) })
      throw e
    }
  }
  return (
    <div className="m-message-actions">
      <MessageActionBar
        copyText={answerCopyText(chat, taskId)}
        rating={feedbackMap(feedback.data?.items ?? []).get(taskId)?.rating}
        timing={taskTiming(chat, taskId)}
        regenerating={regenerating}
        {...(conversationId ? { onRate: rate } : {})}
        {...(target.canRegenerate && goal && conversationId && !regenerating
          ? {
              onRegenerate: () => {
                setRegenerating(true)
                resend(taskId, goal)
                  .catch((e: unknown) => Toast.show({ icon: 'fail', content: errorText(t, e) }))
                  .finally(() => setRegenerating(false))
              },
            }
          : {})}
        {...(target.canContinue && send && !regenerating
          ? { onContinue: () => void send(t('assistantProcess.continuePrompt')) }
          : {})}
      />
    </div>
  )
}
