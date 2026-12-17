// "待提交"：离线新建队列（ADR-098）。等待联网的条目可立即提交；需要修改的条目打开表单修改后再提交；可删除。
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, TimeText } from '@zeokeel/ui'
import { Button, Dialog, List, Popup, Toast } from 'antd-mobile'
import { useState } from 'react'
import { useNavigate } from 'react-router'
import { appPath } from '../paths.ts'
import { apiSubmitter, notifyQueueChanged, usePendingQueue } from './hooks.ts'
import { failureError, flushQueue, type QueueItem } from './queue.ts'
import { localStore } from './store.ts'

const newPath = (q: QueueItem) =>
  `${appPath(q.app, q.env)}/objects/${encodeURIComponent(q.object)}/new?queued=${encodeURIComponent(q.key)}`

/** PendingEntry："我的" 页上的待提交入口（有条目时显示），点击打开列表。 */
export function PendingEntry({ user }: { user: string | undefined }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const items = usePendingQueue(user)
  const [open, setOpen] = useState(false)
  if (!user || items.length === 0) return null
  const retry = async () => {
    const r = await flushQueue(localStore(), user, apiSubmitter(client))
    notifyQueueChanged()
    if (r.submitted > 0) Toast.show({ icon: 'success', content: t('offline.synced', { count: r.submitted }) })
    else if (r.waiting > 0) Toast.show({ content: t('offline.pendingWaiting') })
  }
  return (
    <>
      <List>
        <List.Item data-role="pending-entry" onClick={() => setOpen(true)}>
          {t('offline.pendingCount', { count: items.length })}
        </List.Item>
      </List>
      <Popup visible={open} onMaskClick={() => setOpen(false)} bodyStyle={{ maxHeight: '75vh', overflowY: 'auto' }}>
        <List header={t('offline.pending')} data-role="pending-list">
          {items.map((q) => (
            <List.Item
              key={q.key}
              data-status={q.status}
              description={
                <div className="m-pending-item">
                  <span>
                    {q.status === 'failed' ? t('offline.pendingFailed') : t('offline.pendingWaiting')} ·{' '}
                    <TimeText value={q.createdAt} />
                  </span>
                  {(q.error || q.failure) && (
                    <span className="m-pending-error">{q.error ?? errorText(t, failureError(q))}</span>
                  )}
                  <div className="m-row">
                    {q.status === 'failed' ? (
                      <Button
                        size="mini"
                        color="primary"
                        data-action="pending-edit"
                        onClick={() => {
                          setOpen(false)
                          navigate(newPath(q))
                        }}
                      >
                        {t('offline.pendingEdit')}
                      </Button>
                    ) : (
                      <Button size="mini" color="primary" data-action="pending-retry" onClick={() => void retry()}>
                        {t('offline.pendingRetry')}
                      </Button>
                    )}
                    <Button
                      size="mini"
                      color="danger"
                      fill="outline"
                      onClick={async () => {
                        if (!(await Dialog.confirm({ content: t('offline.pendingDeleteConfirm') }))) return
                        await localStore().delete('queue', q.key)
                        notifyQueueChanged()
                      }}
                    >
                      {t('offline.pendingDelete')}
                    </Button>
                  </div>
                </div>
              }
            >
              {q.title}
            </List.Item>
          ))}
        </List>
      </Popup>
    </>
  )
}
