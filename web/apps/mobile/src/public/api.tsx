import { createPublicApi, type PublicApi } from '@zeokeel/api-client'
import { createContext, type ReactNode, useContext } from 'react'

// 公开页面的匿名接口（第 11.11 节）；测试中可注入替身。
const defaultApi = createPublicApi()
const Ctx = createContext<PublicApi>(defaultApi)

export function PublicApiProvider({ api, children }: { api: PublicApi; children: ReactNode }) {
  return <Ctx.Provider value={api}>{children}</Ctx.Provider>
}

export const usePublicApi = (): PublicApi => useContext(Ctx)
