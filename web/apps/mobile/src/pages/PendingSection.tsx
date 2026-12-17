// 移动端 "待我处理"（ADR-246）：/todo 顶部的 "助理在等你" 与 "待你确认"，读 platform.me.pending；
// 都没有时不出现。助理等待 → 对话里的任务卡片；待确认 → 确认页（看清参数再决定）。

import { useQuery } from '@tanstack/react-query'
import { fetchMePending, pendingAssistantPath, pendingConfirmationPath } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { List } from 'antd-mobile'
import { useNavigate } from 'react-router'

export function PendingSection() {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const q = useQuery({
    queryKey: ['me-pending'],
    queryFn: ({ signal }) => fetchMePending(client, { signal }),
    retry: false, // 旧后端没有该能力时不出现
    refetchInterval: 30_000,
  })
  const d = q.data
  if (!d || d.assistant.count + d.confirmations.count + d.browser.count === 0) return null
  return (
    <div data-zk="todo-pending">
      {d.assistant.count > 0 && (
        <List header={`${t('mobile.pending.assistant')} ${d.assistant.count}`}>
          {d.assistant.items.map((it) => (
            <List.Item
              key={it.taskId}
              data-zk="pending-assistant-item"
              description={it.conversationTitle}
              onClick={() => navigate(pendingAssistantPath(it))}
            >
              {it.title}
            </List.Item>
          ))}
        </List>
      )}
      {d.confirmations.count > 0 && (
        <List header={`${t('mobile.pending.confirmations')} ${d.confirmations.count}`}>
          {d.confirmations.items.map((c) => (
            <List.Item
              key={c.id}
              data-zk="pending-confirmation-item"
              description={t('mobile.pending.from', { name: c.clientName })}
              onClick={() => navigate(pendingConfirmationPath(c))}
            >
              {c.title}
            </List.Item>
          ))}
        </List>
      )}
      {d.browser.count > 0 && <List.Item>{t('mobile.pending.browser', { count: d.browser.count })}</List.Item>}
    </div>
  )
}
