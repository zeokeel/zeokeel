import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  answerCopyText,
  type FeedbackItem,
  feedbackMap,
  listAssistantFeedback,
  messageActionTargets,
  setAssistantFeedback,
  taskTiming,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, MessageActionBar, MessageEditor, tokens, UserMessageActions } from '@zeokeel/ui'
import { App } from 'antd'
import { type ReactNode, useState } from 'react'
import { idem } from '../../shared/useAction.ts'
import type { ChatEntry, ConversationState } from './personalAssistant.ts'
import { SkillSuggestHint } from './skills/SkillSuggestHint.tsx'

// 回答操作栏、员工消息复制 / 编辑重发（第 21.3.4.5 节，ADR-331、332）。ThreadEntries 只留两个挂载点。

export interface ThreadMessageActions {
  /** 条目之后（已结束任务的最后一段回复下方）的操作栏；没有时返回 null。 */
  after: (entry: ChatEntry) => ReactNode
  /** 员工消息：默认气泡 + 悬停操作，编辑中替换为编辑框。 */
  user: (entry: ChatEntry, bubble: ReactNode) => ReactNode
}

export const feedbackKey = (conversationId: string) => ['platform.assistant.feedback.list', conversationId] as const

export interface MessageActionsHostProps {
  conversationId: string | undefined
  chat: ConversationState
  resend: (taskId: string, text: string) => Promise<void>
  /** 发一条新消息（停止后的 "继续"，ADR-367）；不提供时不显示继续。 */
  send?: ((text: string) => unknown) | undefined
  children: (actions: ThreadMessageActions) => ReactNode
}

/** 持有反馈状态与编辑状态，把挂载点交给 ThreadEntries。 */
export function MessageActionsHost({ conversationId, chat, resend, send, children }: MessageActionsHostProps) {
  return <>{children(useThreadMessageActions(conversationId, chat, resend, send))}</>
}

export function useThreadMessageActions(
  conversationId: string | undefined,
  chat: ConversationState,
  resend: (taskId: string, text: string) => Promise<void>,
  send?: (text: string) => unknown,
): ThreadMessageActions {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [editing, setEditing] = useState<string | undefined>()
  const [regenerating, setRegenerating] = useState<string | undefined>()
  const feedback = useQuery({
    queryKey: feedbackKey(conversationId ?? ''),
    queryFn: ({ signal }) => listAssistantFeedback(client, conversationId ?? '', { signal }),
    enabled: !!conversationId,
    staleTime: 60_000,
  })
  const ratings = feedbackMap(feedback.data?.items ?? [])
  const targets = messageActionTargets(chat)
  const busy = !!regenerating || !!editing

  const rate = async (
    taskId: string,
    rating: 'up' | 'down' | 'none',
    detail?: { reason?: string; comment?: string },
  ) => {
    const prev = qc.getQueryData<{ items: FeedbackItem[] }>(feedbackKey(conversationId ?? ''))
    // 乐观更新：按钮立即变化，失败时恢复并提示
    qc.setQueryData<{ items: FeedbackItem[] }>(feedbackKey(conversationId ?? ''), (old) => {
      const items = (old?.items ?? []).filter((i) => i.taskId !== taskId)
      if (rating !== 'none')
        items.push({
          taskId,
          rating,
          ...(detail?.reason ? { reason: detail.reason as FeedbackItem['reason'] & string } : {}),
          updatedAt: new Date().toISOString(),
        })
      return { items }
    })
    try {
      await setAssistantFeedback(
        client,
        {
          taskId,
          rating,
          ...(detail?.reason ? { reason: detail.reason as NonNullable<FeedbackItem['reason']> } : {}),
          ...(detail?.comment ? { comment: detail.comment } : {}),
        },
        idem(),
      )
    } catch (e) {
      qc.setQueryData(feedbackKey(conversationId ?? ''), prev)
      void message.error(errorText(t, e))
      throw e
    }
  }

  const doResend = async (taskId: string, text: string): Promise<boolean> => {
    try {
      await resend(taskId, text)
      setEditing(undefined)
      return true
    } catch (e) {
      void message.error(errorText(t, e))
      return false
    }
  }

  return {
    after: (entry) => {
      const target = targets.answers.get(entry.id)
      if (!target) return null
      const { taskId } = target
      const goal = chat.entries.find((e) => e.kind === 'user' && e.taskId === taskId)?.text
      return (
        <>
          <MessageActionBar
            copyText={answerCopyText(chat, taskId)}
            rating={ratings.get(taskId)?.rating}
            timing={taskTiming(chat, taskId)}
            {...(conversationId ? { onRate: (r, d) => rate(taskId, r, d) } : {})}
            {...(target.canRegenerate && goal && conversationId && !busy
              ? {
                  onRegenerate: () => {
                    setRegenerating(taskId)
                    void doResend(taskId, goal).finally(() => setRegenerating(undefined))
                  },
                }
              : {})}
            regenerating={regenerating === taskId}
            {...(target.canContinue && send && !busy
              ? { onContinue: () => void send(t('assistantProcess.continuePrompt')) }
              : {})}
          />
          {/* 完成多步任务后轻提示 "存为技能"（r6skill，ADR-337 ④） */}
          <SkillSuggestHint chat={chat} taskId={taskId} isLast={target.canRegenerate} />
        </>
      )
    },
    user: (entry, bubble) => {
      const canEdit = !!conversationId && targets.editable.has(entry.id) && !busy
      if (editing === entry.id)
        return (
          <MessageEditor
            initial={entry.text ?? ''}
            onCancel={() => setEditing(undefined)}
            onSubmit={(text) => doResend(entry.taskId, text)}
          />
        )
      return (
        <div
          className="zk-msg-host"
          style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: tokens.space[1] }}
        >
          {bubble}
          <UserMessageActions text={entry.text ?? ''} {...(canEdit ? { onEdit: () => setEditing(entry.id) } : {})} />
        </div>
      )
    },
  }
}
