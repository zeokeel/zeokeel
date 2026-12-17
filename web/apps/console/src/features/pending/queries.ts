// 待我处理（platform.me.pending，ADR-246）：AI 工作台、原工作台、/todo 共用同一查询。

import { useQuery } from '@tanstack/react-query'
import { fetchMePending, type MePendingOutput } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'
import { useCapabilities } from '../useNav.ts'

export const ME_PENDING_KEY = ['me-pending'] as const

/** 待我处理汇总；后端没有该能力（旧版本）时不请求。 */
export function usePending() {
  const client = useApiClient()
  const caps = useCapabilities()
  const enabled = caps?.has('platform.me.pending') ?? false
  return useQuery<MePendingOutput>({
    queryKey: ME_PENDING_KEY,
    queryFn: ({ signal }) => fetchMePending(client, { signal }),
    enabled,
    refetchInterval: 30_000,
    staleTime: 10_000,
  })
}

/** 只关心助理与确认（工作台提示行）：两者都为 0 时返回 undefined。 */
export function attentionCounts(
  p: MePendingOutput | undefined,
): { assistant: number; confirmations: number } | undefined {
  if (!p) return undefined
  const a = p.assistant.count
  const c = p.confirmations.count
  return a + c > 0 ? { assistant: a, confirmations: c } : undefined
}
