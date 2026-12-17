import { createApiClient } from '@zeokeel/api-client'
import { createConfirmStore } from '@zeokeel/ui'

/** 全局的确认对话框队列与 api-client：能力调用收到 428 时打开确认对话框（第 12.3.4 节）。 */
export const confirmStore = createConfirmStore()
export const apiClient = createApiClient({ confirm: (guide, cap) => confirmStore.getState().request(guide, cap) })
