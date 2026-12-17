import { useTranslation } from '@zeokeel/i18n'
import { InstallSteps, type PwaState, setPwa, UpdateBanner, usePwa } from '@zeokeel/ui'
import { Dialog } from 'antd-mobile'
import { useState } from 'react'

/** 移动端的可安装应用浮层（第 12.14 节）：顶部的新版本提示（底部是标签栏）与 "添加到主屏幕" 的步骤。 */
export function PwaLayerView({ state }: { state: PwaState }) {
  const { t } = useTranslation()
  const [later, setLater] = useState(false)
  const text = {
    title: t('pwa.update.title'),
    hint: t('pwa.update.hint'),
    reload: t('pwa.update.reload'),
    later: t('pwa.update.later'),
  }
  return (
    <>
      {state.update && !later && (
        <UpdateBanner
          text={text}
          placement="top"
          onReload={() => window.location.reload()}
          onLater={() => setLater(true)}
        />
      )}
      <Dialog
        visible={state.guide}
        title={t('pwa.guide.iosTitle')}
        content={<InstallSteps mode="ios" steps={[t('pwa.guide.ios1'), t('pwa.guide.ios2'), t('pwa.guide.ios3')]} />}
        closeOnMaskClick
        onClose={() => setPwa({ guide: false })}
        actions={[{ key: 'ok', text: t('pwa.guide.ok') }]}
        onAction={() => setPwa({ guide: false })}
      />
    </>
  )
}

export default function PwaLayer() {
  return <PwaLayerView state={usePwa()} />
}
