import { useQuery, useQueryClient } from '@tanstack/react-query'
import { getAssistantConversation, isUuid, revokeCommandRule } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, px, tokens } from '@zeokeel/ui'
import { App, Button } from 'antd'
import { useState } from 'react'
import { idem } from '../../shared/useAction.ts'

/** 会话级命令许可（「本次对话内都允许」，ADR-242）的查询键。 */
export const commandRuleKey = (conversationId: string) => ['assistant.commandRule', conversationId] as const

/** 本对话是否有「本次对话内都允许」的命令许可（取自 platform.assistant.conversation.get 的 commandRule）。 */
export function useCommandRule(conversationId: string | undefined): boolean {
  const client = useApiClient()
  const q = useQuery({
    queryKey: commandRuleKey(conversationId ?? ''),
    // 非 UUID 的对话地址不查询（服务端 400；第八轮审计：/assistant/c/不存在 会多打一次 conversation.get）
    enabled: isUuid(conversationId),
    retry: false,
    staleTime: 30_000,
    queryFn: async ({ signal }) => {
      const d = await getAssistantConversation(client, conversationId as string, { signal })
      return d.commandRule?.allowCommands === true
    },
  })
  return q.data === true
}

/** 右侧面板：本对话已允许助理直接执行命令 + 撤销。 */
export function CommandRuleSection({ conversationId }: { conversationId: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [busy, setBusy] = useState(false)
  const revoke = async () => {
    setBusy(true)
    try {
      await revokeCommandRule(client, conversationId, idem())
      qc.setQueryData(commandRuleKey(conversationId), false)
      void message.success(t('assistantWorkbench.commandRule.revoked'))
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <section
      data-zk="assistant-command-rule"
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[1],
        padding: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
        borderRadius: tokens.radius.control,
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
      }}
    >
      <span style={{ fontWeight: tokens.font.weight.medium, color: cssVar('color.text') }}>
        {t('assistantWorkbench.commandRule.title')}
      </span>
      <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
        {t('assistantWorkbench.commandRule.hint')}
      </span>
      <div>
        <Button size="small" data-action="assistant-command-rule-revoke" loading={busy} onClick={() => void revoke()}>
          {t('assistantWorkbench.commandRule.revoke')}
        </Button>
      </div>
    </section>
  )
}
