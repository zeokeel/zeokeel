// 右侧"需要你处理"每一项的标题（ADR-220）。
import type { useTranslation } from '@zeokeel/i18n'
import type { ChatEntry } from './personalAssistant.ts'

type TFn = ReturnType<typeof useTranslation>['t']

export function attentionLabel(t: TFn, e: ChatEntry): string {
  if (e.kind === 'question') {
    const q = e.questions?.length === 1 ? e.questions[0] : undefined
    if (q?.kind === 'command_approval') return t('assistantWorkbench.command.title')
    // 需要连接 / 授权过期（第 23.5.7.4 节）：和对话里的卡片标题一致
    if ((q?.kind === 'connector_connect' || q?.kind === 'connector_reauth') && q.connectorTitle)
      return t(q.kind === 'connector_reauth' ? 'connectors.thread.reauthTitle' : 'connectors.thread.connectTitle', {
        title: q.connectorTitle,
      })
    return t('personalAssistant.answer.title')
  }
  if (e.noticeCode === 'blocked') return t('assistantWorkbench.blocked.title')
  if (e.notice?.waitingForType === 'confirmation') return t('assistantWorkbench.waiting.confirmTitle')
  if (e.notice?.waitingForType === 'approval') return t('assistantWorkbench.waiting.approvalTitle')
  return t('assistantWorkbench.waiting.genericTitle')
}
