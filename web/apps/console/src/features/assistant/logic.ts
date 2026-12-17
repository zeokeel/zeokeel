import type { AssistantApi, AssistantMode } from '@zeokeel/api-client'
import { type AssistantState, createAssistantStore } from '@zeokeel/assistant'
import type { StoreApi } from 'zustand/vanilla'

const stores = new WeakMap<AssistantApi, Map<string, StoreApi<AssistantState>>>()

/**
 * 每个（用户, 应用）一个面板状态：侧边抽屉与助手页面共用，切换页面不丢失正在进行的对话。
 * 一次对话绑定一个应用（第 14.1 节）；按用户区分，避免同一标签页换用户后看到上一个用户的会话。
 */
export function assistantStoreFor(
  api: AssistantApi,
  app: string,
  userId = '',
  mode: AssistantMode = 'build',
): StoreApi<AssistantState> {
  let byKey = stores.get(api)
  if (!byKey) {
    byKey = new Map()
    stores.set(api, byKey)
  }
  // 数据问答（应用站点，第 14.10 节）与构建助手各用一个状态
  const key = `${mode}/${userId}/${app}`
  let s = byKey.get(key)
  if (!s) {
    s = createAssistantStore(api, app, mode === 'data' ? { mode } : {})
    byKey.set(key, s)
  }
  return s
}
