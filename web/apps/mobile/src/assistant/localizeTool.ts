// 手机端：工具名按界面语言显示（ADR-503，规则见 api-client 的 localizeToolEntry）。
import { assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'

type ChatEntry = assistantThread.ChatEntry

export function useLocalizedToolEntry(): (e: ChatEntry) => ChatEntry {
  const { t, i18n } = useTranslation()
  const zh = (i18n.language ?? '').startsWith('zh')
  const toolName = (id: string) =>
    i18n.exists(`assistantSteps.tool.${id}`) ? t(`assistantSteps.tool.${id}`) : undefined
  return (e) => assistantThread.localizeToolEntry(e, zh, toolName)
}
