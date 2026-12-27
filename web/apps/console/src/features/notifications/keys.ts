import { useQuery } from '@tanstack/react-query'
import type { NotificationCountOutput } from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'

/** 通知请求的超时：网络中断时请求可能一直挂起（issue #1），到期报错，界面显示重试。 */
export const NOTIFICATION_TIMEOUT_MS = 15_000

/** 通知相关查询的键前缀；标为已读后统一失效（首页、顶栏、通知页）。单独成文件：顶栏铃铛静态引用它，通知页按需加载。 */
export const NOTIFICATION_KEY = 'platform.notification.list'

/** 未读数（platform.notification.count，ADR-093）：顶栏徽标与通知中心页签共用。 */
export function useNotificationCount() {
  const client = useApiClient()
  return useQuery({
    queryKey: [NOTIFICATION_KEY, 'count'],
    refetchInterval: 60_000,
    retry: false,
    queryFn: ({ signal }) =>
      client.call<NotificationCountOutput>(
        'platform.notification.count',
        {},
        { signal, timeoutMs: NOTIFICATION_TIMEOUT_MS },
      ),
  })
}
