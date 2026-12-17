import { HistoryOutlined, PlusOutlined } from '@ant-design/icons'
import { errorFromResponse } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { errorText } from '@zeokeel/ui'
import { Alert, Button, Popover, Skeleton, Space } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import { useStore } from 'zustand'
import type { StoreApi } from 'zustand/vanilla'
import { type AssistantActions, AssistantThread } from './AssistantThread.tsx'
import { HistoryList } from './HistoryList.tsx'
import { NotConfigured } from './NotConfigured.tsx'
import type { AssistantState } from './store.ts'

export interface AssistantPanelProps {
  store: StoreApi<AssistantState>
  actions?: AssistantActions
  /** 站点设置页地址（"助手未配置" 时的入口）；仅对平台管理员提供。 */
  settingsHref?: string
  /** 加载或删除会话失败时的提示。 */
  onError?: (e: unknown) => void
  /** 空对话时显示的内容（见 AssistantThread.empty）。 */
  empty?: ReactNode
}

/** 助手面板：状态（未配置 / 不可用 / 就绪）、会话历史、新对话与对话区。 */
export function AssistantPanel({ store, actions, settingsHref, onError, empty }: AssistantPanelProps) {
  const { t } = useTranslation()
  const status = useStore(store, (s) => s.status)
  const statusError = useStore(store, (s) => s.statusError)
  const conversations = useStore(store, (s) => s.conversations)
  const current = useStore(store, (s) => s.conversationId)
  const [historyOpen, setHistoryOpen] = useState(false)

  useEffect(() => {
    if (store.getState().status === 'idle') void store.getState().init()
  }, [store])

  if (status === 'idle' || status === 'loading') return <Skeleton active />
  if (status === 'not_configured') return <NotConfigured settingsHref={settingsHref} />
  if (status === 'unavailable') {
    return (
      <Alert
        type="error"
        showIcon
        title={t('assistant.unavailable')}
        description={statusError ? errorText(t, errorFromResponse(0, statusError)) : undefined}
        action={
          <Button size="small" onClick={() => void store.getState().init()}>
            {t('common.retry')}
          </Button>
        }
      />
    )
  }

  const run = (p: Promise<unknown>) => p.catch((e) => onError?.(e))

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', minHeight: 0 }}>
      <Space style={{ marginBottom: 8 }}>
        <Button icon={<PlusOutlined />} onClick={() => store.getState().newChat()}>
          {t('assistant.newChat')}
        </Button>
        <Popover
          trigger="click"
          placement="bottomLeft"
          open={historyOpen}
          onOpenChange={setHistoryOpen}
          title={t('assistant.history')}
          content={
            <div style={{ width: 320, maxHeight: 400, overflowY: 'auto' }}>
              <HistoryList
                items={conversations}
                current={current}
                onOpen={(id) => {
                  setHistoryOpen(false)
                  void run(store.getState().open(id))
                }}
                onDelete={(id) => void run(store.getState().remove(id))}
              />
            </div>
          }
        >
          <Button icon={<HistoryOutlined />}>{t('assistant.history')}</Button>
        </Popover>
      </Space>
      <div style={{ flex: 1, minHeight: 0 }}>
        <AssistantThread key={current ?? 'new'} store={store} actions={actions} {...(empty ? { empty } : {})} />
      </div>
    </div>
  )
}
