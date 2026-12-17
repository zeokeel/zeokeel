import { useQuery } from '@tanstack/react-query'
import type { ApiClient, AppItem } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'

/** platform.app.list 的查询键：缓存中保存 AppItem[]（所有页面共用，不得以其他形状写入同一个键）。 */
export const APPS_QUERY_KEY = ['platform.app.list'] as const

export function appsQuery(client: Pick<ApiClient, 'call'>) {
  return {
    queryKey: APPS_QUERY_KEY,
    queryFn: async () => (await client.call<{ items: AppItem[] }>('platform.app.list')).items,
  }
}

/** 当前用户可见的应用列表。 */
export function useApps() {
  return useQuery(appsQuery(useApiClient()))
}
