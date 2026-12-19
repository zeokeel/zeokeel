import { useQueryClient } from '@tanstack/react-query'
import { type AssistantPart, createAssistantApi } from '@zeokeel/api-client'
import { type AssistantActions, type AssistantState, toolCapability } from '@zeokeel/assistant'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe } from '@zeokeel/renderer'
import { errorText } from '@zeokeel/ui'
import { App } from 'antd'
import { useEffect, useMemo } from 'react'
import type { StoreApi } from 'zustand/vanilla'
import { confirmStore } from '../../client.ts'
import { PlanView } from '../app-admin/migration/MigrationViews.tsx'
import { refreshTestEnvAfterTurns, useDraft, useSaveDraft } from '../builder/api.ts'
import { useCapabilities } from '../useNav.ts'
import { assistantStoreFor } from './logic.ts'

type ToolPart = Extract<AssistantPart, { type: 'tool_call' }>

export interface AssistantPanelBinding {
  store: StoreApi<AssistantState>
  actions: AssistantActions
  settingsHref?: string
  onError: (e: unknown) => void
}

/**
 * 助手面板与 console 的连接：
 * - 助手发起的、需要人工确认的调用：打开确认对话框，由用户在同一浏览器会话中确认（第 10.6.2 节第 1 条）；
 * - 逐项接受 / 撤销接受：以用户本人身份调用 <app>.dsl.draft.save（第 14.3.3 节）；助手本身不保存草稿、不能发布，
 *   发布在构建工作室 "发布" 页由用户完成。
 */
export function useAssistantPanel(app: string): AssistantPanelBinding {
  const client = useApiClient()
  const me = useMe()
  const platformCaps = useCapabilities()
  const draft = useDraft(app)
  const { save } = useSaveDraft(app)
  const { t } = useTranslation()
  const { message } = App.useApp()
  const api = useMemo(() => createAssistantApi({ client }), [client])
  const store = assistantStoreFor(api, app, me.data?.id)
  const qc = useQueryClient()
  // 助手重试测试版同步或在测试版写数据后（ADR-468、第 14.9 节），测试版状态随之刷新
  useEffect(() => refreshTestEnvAfterTurns(store, qc, app), [store, qc, app])

  const actions: AssistantActions = {
    onConfirmTool: (part: ToolPart) => {
      if (!part.confirmation) return
      void confirmStore
        .getState()
        .request(part.confirmation, toolCapability(app, part.tool))
        .then((o) => store.getState().resolveToolConfirmation(part.id, o))
    },
    renderPlan: (plan) => <PlanView plan={plan} />,
    // 逐项接受（第 14.3.3 节）：接受状态由当前草稿的资源哈希推导；保存后刷新草稿、测试版状态
    ...(draft.data ? { draft: draft.data.hashes } : {}),
    saveDraft: async (input) => {
      const r = await save(input)
      void message.success(t('assistant.proposal.saved'))
      return { valid: r.valid }
    },
  }

  return {
    store,
    actions,
    // 模型接入参数由平台管理员在站点设置中修改（platform.settings.update，第 14.2 节）
    ...(platformCaps?.has('platform.settings.update') ? { settingsHref: '/admin/models' } : {}),
    onError: (e) => void message.error(errorText(t, e)),
  }
}
