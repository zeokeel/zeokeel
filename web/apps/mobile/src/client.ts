import { createApiClient } from '@zeokeel/api-client'
import { createConfirmStore } from '@zeokeel/ui'

export { idem } from '@zeokeel/api-client'

/** 全局的确认弹层队列与 api-client：能力调用收到 428 时打开确认弹层（第 12.3.4 节）。 */
export const confirmStore = createConfirmStore()
export const apiClient = createApiClient({ confirm: (guide, cap) => confirmStore.getState().request(guide, cap) })
