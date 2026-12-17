import { useTranslation } from '@zeokeel/i18n'
import { InstallSteps, type PwaState, setPwa, UpdateBanner, usePwa } from '@zeokeel/ui'
import { Modal } from 'antd'
import { useState } from 'react'

/**
 * 可安装应用的浮层（第 12.14 节，ADR-433）：新版本提示（右下角卡片）与手工安装步骤（对话框）。
 * 只在需要时由 PwaSlot 按需加载，不进首屏。
 */
export function PwaLayerView({ state }: { state: PwaState }) {
  const { t } = useTranslation()
  const [later, setLater] = useState(false)
  const text = {
    title: t('pwa.update.title'),
    hint: t('pwa.update.hint'),
    reload: t('pwa.update.reload'),
    later: t('pwa.update.later'),
  }
  const mode = state.install === 'mac' ? 'mac' : 'ios'
  return (
    <>
      {state.update && !later && (
        <UpdateBanner text={text} onReload={() => window.location.reload()} onLater={() => setLater(true)} />
      )}
      <Modal
        open={state.guide}
        title={t(`pwa.guide.${mode}Title`)}
        onCancel={() => setPwa({ guide: false })}
        footer={null}
        width={420}
        destroyOnHidden
      >
        <InstallSteps mode={mode} steps={[1, 2, 3].map((i) => t(`pwa.guide.${mode}${i}`))} />
      </Modal>
    </>
  )
}

export default function PwaLayer() {
  return <PwaLayerView state={usePwa()} />
}
