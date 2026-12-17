import { useTranslation } from '@zeokeel/i18n'
import { type InstallMode, requestInstall } from '@zeokeel/ui'
import { List } from 'antd-mobile'

/**
 * "我的 · 通用" 里的 "添加到主屏幕"（第 12.14 节，ADR-433）：浏览器支持安装（Android 直接安装、iPhone 给出
 * "分享 → 添加到主屏幕" 的步骤）且尚未安装时才出现。
 */
export function InstallItem({ mode }: { mode: InstallMode }) {
  const { t } = useTranslation()
  if (!mode) return null
  return (
    <List.Item data-action="pwa-install" onClick={() => void requestInstall()}>
      {t('pwa.installMobile')}
    </List.Item>
  )
}
