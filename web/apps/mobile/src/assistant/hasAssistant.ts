import { useQuery } from '@tanstack/react-query'
import { useApiClient } from '@zeokeel/renderer'

// 底部标签栏用：单独成文件，避免把对话页代码带进首屏。
/** 能否使用个人助理（platform.assistant.personal.chat）。 */
export function useHasAssistant(): boolean {
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['capabilities', ''],
    queryFn: async () => new Set((await client.capabilities()).map((c) => c.id)),
    staleTime: 300_000,
  })
  return q.data?.has('platform.assistant.personal.chat') ?? false
}
