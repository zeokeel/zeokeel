// 会话级命令许可（"本次对话内都允许"，ADR-242）在移动端的查看与撤销（ADR-290）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { getAssistantConversation, revokeCommandRule } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText } from '@zeokeel/ui'
import { Button, Toast } from 'antd-mobile'
import { useState } from 'react'
import { idem } from '../client.ts'

/** 查询键（与桌面 commandRuleKey 同形，各自的 QueryClient）。 */
export const commandRuleKey = (conversationId: string) => ['assistant.commandRule', conversationId] as const

/** 对话顶部一行："本对话已允许助理直接执行命令" + 撤销；没有许可或新对话时不显示。 */
export function CommandRuleBar({ conversationId }: { conversationId: string | undefined }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const [busy, setBusy] = useState(false)
  const q = useQuery({
    queryKey: commandRuleKey(conversationId ?? ''),
    enabled: conversationId !== undefined,
    retry: false,
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      const d = await getAssistantConversation(client, conversationId as string, { signal })
      return d.commandRule?.allowCommands === true
    },
  })
  if (!conversationId || q.data !== true) return null
  const revoke = async () => {
    setBusy(true)
    try {
      await revokeCommandRule(client, conversationId, idem())
      qc.setQueryData(commandRuleKey(conversationId), false)
      Toast.show({ content: t('mobile.assistant.commandRuleRevoked') })
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <div data-zk="m-command-rule" className="m-assistant-rule">
      <span>{t('mobile.assistant.commandRule')}</span>
      <Button size="mini" data-action="m-command-rule-revoke" loading={busy} onClick={() => void revoke()}>
        {t('mobile.assistant.commandRuleRevoke')}
      </Button>
    </div>
  )
}
