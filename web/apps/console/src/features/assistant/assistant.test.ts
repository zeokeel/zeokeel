import type { AssistantApi } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { collectFeatures } from '../registry.ts'
import { assistantStoreFor } from './logic.ts'
import { nav, routes } from './routes.tsx'

describe('助手入口（routes.tsx）', () => {
  it('v2：AI 构建页由构建工作室（features/builder）提供 /studio/:app/build（第 12.2 节），本功能只提供面板组件', () => {
    const f = collectFeatures({ './assistant/routes.tsx': { routes, nav } })
    expect(f.studio).toEqual([])
    expect(f.app).toEqual([])
  })

  it('应用站点的菜单中不提供构建助手（数据问答在站点顶栏，第 12.3.5 节）', () => {
    expect(nav.filter((n) => n.group === 'app')).toEqual([])
  })
})

describe('assistantStoreFor', () => {
  it('同一应用共用一个面板状态（侧边抽屉与页面之间保持对话）', () => {
    const api = {} as AssistantApi
    const a = assistantStoreFor(api, 'crm')
    expect(assistantStoreFor(api, 'crm')).toBe(a)
    expect(assistantStoreFor(api, 'hr')).not.toBe(a)
    expect(a.getState().app).toBe('crm')
  })

  it('数据问答与构建助手各用一个状态（第 14.10 节）', () => {
    const api = {} as AssistantApi
    const build = assistantStoreFor(api, 'crm', 'u1')
    const data = assistantStoreFor(api, 'crm', 'u1', 'data')
    expect(data).not.toBe(build)
    expect(assistantStoreFor(api, 'crm', 'u1', 'data')).toBe(data)
  })
})
