import { useTranslation } from '@zeokeel/i18n'
import { focusTrapRef } from '@zeokeel/ui'
import { Modal } from 'antd'
import { useCallback } from 'react'
import { useStore } from 'zustand'
import { confirmStore } from '../client.ts'
import { ConfirmPanel } from './ConfirmPanel.tsx'

/**
 * 428 时弹出的确认对话框（复用确认页组件）。关闭对话框不撤销确认，调用方得到 cancelled。
 * 无障碍：antd Modal 提供 role="dialog"、aria-modal、aria-labelledby（标题）、Esc 关闭与关闭后焦点回到触发元素；
 * antd 自带的焦点锁在最后一个元素按 Tab 时会让焦点落到 <body> 一次（叠在另一个对话框上时尤其明显），
 * 这里再加一层 Tab 循环，焦点始终留在对话框内。
 */
export function ConfirmDialog() {
  const { t } = useTranslation()
  const current = useStore(confirmStore, (s) => s.current)
  const resolve = useStore(confirmStore, (s) => s.resolve)
  const onFinished = useCallback((o: Parameters<typeof resolve>[0]) => resolve(o), [resolve])
  return (
    <Modal
      open={!!current}
      title={t('confirm.title')}
      footer={null}
      destroyOnHidden
      maskClosable={false}
      onCancel={() => resolve({ status: 'cancelled' })}
      keyboard
      focusable={{ trap: true, focusTriggerAfterClose: true }}
      modalRender={(node) => (
        <div data-zk="confirm-dialog" ref={focusTrapRef}>
          {node}
        </div>
      )}
    >
      {current && (
        <ConfirmPanel key={current.guide.confirmationId} id={current.guide.confirmationId} onFinished={onFinished} />
      )}
    </Modal>
  )
}
