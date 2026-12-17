import { QueryClient } from '@tanstack/react-query'
import { shouldRetryQuery } from '@zeokeel/api-client'

/**
 * 控制台与应用站点（含测试版的独立缓存）共用的 QueryClient 配置：
 * 查询只对网络错误与 5xx 有限重试，4xx 立即显示错误态（ADR-130）。
 */
export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: { queries: { staleTime: 30_000, refetchOnWindowFocus: false, retry: shouldRetryQuery } },
  })
}
