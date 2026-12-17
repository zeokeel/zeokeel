import { useTranslation } from '@zeokeel/i18n'
import { Button, Popup } from 'antd-mobile'
import { useStore } from 'zustand'
import { confirmStore } from '../client.ts'
import { ConfirmPanel } from './ConfirmPanel.tsx'

/** HTTP 428 时的确认弹层（复用确认页组件，第 12.3.4 节）。关闭即取消，结果返回给发起调用的页面。 */
export function ConfirmPopup() {
  const { t } = useTranslation()
  const current = useStore(confirmStore, (s) => s.current)
  const resolve = useStore(confirmStore, (s) => s.resolve)
  return (
    <Popup
      visible={!!current}
      onMaskClick={() => resolve({ status: 'cancelled' })}
      bodyStyle={{ maxHeight: '90vh', overflowY: 'auto' }}
      destroyOnClose
    >
      <div className="m-popup-title">{t('confirm.title')}</div>
      {current && (
        <ConfirmPanel key={current.guide.confirmationId} id={current.guide.confirmationId} onFinished={resolve} />
      )}
      <div className="m-pad">
        <Button block fill="none" onClick={() => resolve({ status: 'cancelled' })}>
          {t('common.cancel')}
        </Button>
      </div>
    </Popup>
  )
}
