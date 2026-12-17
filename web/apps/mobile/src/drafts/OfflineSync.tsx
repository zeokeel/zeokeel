// 恢复联网或应用回到前台时提交离线队列，并提示结果（ADR-098）。挂在一级页面与应用站点的外壳中。

import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe } from '@zeokeel/renderer'
import { Toast } from 'antd-mobile'
import { useEffect } from 'react'
import { apiSubmitter, notifyQueueChanged } from './hooks.ts'
import { flushQueue, queueFor } from './queue.ts'
import { localStore } from './store.ts'

export function OfflineSync() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const me = useMe({ staleTime: Number.POSITIVE_INFINITY })
  const user = me.data?.id
  useEffect(() => {
    if (!user) return
    const run = async () => {
      if (!navigator.onLine) return
      const waiting = (await queueFor(localStore(), user)).filter((q) => q.status === 'waiting')
      if (waiting.length === 0) return
      const before = new Set(waiting.map((q) => q.key))
      const r = await flushQueue(localStore(), user, apiSubmitter(client))
      notifyQueueChanged()
      const left = await queueFor(localStore(), user)
      const failedNow = left.filter((q) => q.status === 'failed' && before.has(q.key)).length
      if (r.submitted > 0) {
        Toast.show({ icon: 'success', content: t('offline.synced', { count: r.submitted }) })
        await qc.invalidateQueries({ queryKey: ['query'] })
      }
      if (failedNow > 0) Toast.show({ icon: 'fail', content: t('offline.syncFailed', { count: failedNow }) })
    }
    const onVisible = () => {
      if (document.visibilityState === 'visible') void run().catch(() => {})
    }
    const onOnline = () => void run().catch(() => {})
    void run().catch(() => {})
    window.addEventListener('online', onOnline)
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      window.removeEventListener('online', onOnline)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [user, client, qc, t])
  return null
}
