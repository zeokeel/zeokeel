import { readFileSync } from 'node:fs'
import { QueryClient } from '@tanstack/react-query'
import { describe, expect, it } from 'vitest'
import { APPS_QUERY_KEY, appsQuery } from './apps.ts'

const srcRoot = new URL('../', import.meta.url)

describe('platform.app.list 查询（所有页面共用同一缓存形状）', () => {
  it('缓存中保存应用数组', async () => {
    const client = { call: async () => ({ items: [{ key: 'crm', name: 'CRM', status: 'active' }] }) }
    const qc = new QueryClient()
    const data = await qc.fetchQuery(appsQuery(client as never))
    expect(Array.isArray(data)).toBe(true)
    expect(qc.getQueryData(APPS_QUERY_KEY)).toEqual([{ key: 'crm', name: 'CRM', status: 'active' }])
  })

  it('其他文件不得自行定义 platform.app.list 的 queryKey（形状不一致会让首页报 n.filter is not a function）', () => {
    const files = [
      'features/workbench/HomeSections.tsx',
      'features/platform-admin/AppsHub.tsx',
      'shell/useConsole.ts',
      'features/platform-admin/AppsPage.tsx',
      'features/saved-views/SavedViewsPage.tsx',
    ]
    for (const f of files) {
      const text = readFileSync(new URL(f, srcRoot), 'utf8')
      expect(text, f).not.toMatch(/\[\s*'platform\.app\.list'\s*\]/)
    }
  })
})
