// 渲染器上下文：api-client 与 manifest 查询（pages.tsx、仪表盘、保存的视图共用）。
import type { ApiClient } from '@zeokeel/api-client'
import { createContext, type ReactNode, useContext } from 'react'
import { useManifestQuery } from './hooks.ts'

const ClientContext = createContext<ApiClient | null>(null)

/** RendererProvider 向渲染器提供 api-client（渲染器只通过它取数，第 12.3.1 节）。 */
export function RendererProvider({ client, children }: { client: ApiClient; children: ReactNode }) {
  return <ClientContext.Provider value={client}>{children}</ClientContext.Provider>
}

export function useApiClient(): ApiClient {
  const c = useContext(ClientContext)
  if (!c) throw new Error('缺少 RendererProvider')
  return c
}

export function useManifest(app: string, opts: { enabled?: boolean } = {}) {
  return useManifestQuery(useApiClient(), app, opts)
}
