import { DesktopOutlined } from '@ant-design/icons'
import type { InstallMode } from '@zeokeel/ui'

/** 个人菜单中 "安装到桌面" 的键（第 12.14 节，ADR-433）。 */
export const PWA_INSTALL_KEY = 'pwa:install'

/**
 * 个人菜单中的安装入口：浏览器支持安装（或可以手工添加到主屏幕 / 程序坞）且尚未安装时才有一项。
 * iPhone / iPad 上叫 "添加到主屏幕"，与系统菜单里的说法一致。
 */
export function installMenuItems(mode: InstallMode, t: (k: string) => string) {
  if (!mode) return []
  return [
    {
      key: PWA_INSTALL_KEY,
      icon: <DesktopOutlined />,
      label: t(mode === 'ios' ? 'pwa.installMobile' : 'pwa.install'),
    },
  ]
}
