import { errorFromResponse, shouldRetryQuery } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { createQueryClient } from './queryClient.ts'

describe('控制台 QueryClient（ADR-130）', () => {
  it('查询的重试判定是 shouldRetryQuery：4xx 不重试，不必等约 7 秒骨架屏', () => {
    const q = createQueryClient().getDefaultOptions().queries
    expect(q?.retry).toBe(shouldRetryQuery)
    const retry = q?.retry as (n: number, e: unknown) => boolean
    expect(retry(0, errorFromResponse(404, {}))).toBe(false)
    expect(retry(0, errorFromResponse(403, {}))).toBe(false)
    expect(retry(0, errorFromResponse(502, {}))).toBe(true)
  })

  it('保留原有的缓存设置', () => {
    const q = createQueryClient().getDefaultOptions().queries
    expect(q?.staleTime).toBe(30_000)
    expect(q?.refetchOnWindowFocus).toBe(false)
  })
})
