import {
  BarChartOutlined,
  BgColorsOutlined,
  BulbOutlined,
  CheckOutlined,
  LogoutOutlined,
  SettingOutlined,
  UpOutlined,
} from '@ant-design/icons'
import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe } from '@zeokeel/renderer'
import { cssVar, px, requestInstall, tokens, usePwa } from '@zeokeel/ui'
import { Dropdown, type DropdownProps, type MenuProps } from 'antd'
import type { ReactNode } from 'react'
import { useNavigate } from 'react-router'
import { installMenuItems, PWA_INSTALL_KEY } from '../features/pwa/menu.tsx'
import { useNav } from '../features/useNav.ts'
import { PREFERENCES_KEY, usePreferences } from '../shared/preferences.ts'
import { userMenuEntries } from './userMenu.ts'

const ENTRY_ICON: Record<string, ReactNode> = {
  settings: <SettingOutlined />,
  skills: <BulbOutlined />,
  usage: <BarChartOutlined />,
}
const THEMES = ['light', 'dark', 'system'] as const

/** 头像：姓名首字 + 主色浅底。 */
export function Avatar({ name, size = 28 }: { name: string; size?: number }) {
  return (
    <span
      aria-hidden="true"
      style={{
        width: size,
        height: size,
        borderRadius: '50%',
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        flex: 'none',
        background: cssVar('color.primaryBgSubtle'),
        color: cssVar('color.primary'),
        fontSize: tokens.font.size.xs,
        lineHeight: px(size),
        fontWeight: tokens.font.weight.semibold,
      }}
    >
      {[...name.trim()][0]?.toUpperCase() ?? '?'}
    </span>
  )
}

/**
 * 个人菜单（ADR-351，取代 ADR-121 的平铺；第八轮移到左侧栏底部，ADR-424）：账户信息（姓名、邮箱）· 设置（/me，左侧导航列出全部个人设置）·
 * 技能与连接 · 用量（有权限时）· 外观（浅色 / 深色 / 跟随系统，改动即保存）· 安装到桌面（可安装时，第 12.14 节）· 退出。
 * 两套外壳共用。
 */
export interface UserMenuProps {
  placement?: NonNullable<DropdownProps['placement']>
  /** 只显示头像。 */
  compact?: boolean
  /** 外壳按位置追加的菜单项（如业务应用的 "切换应用"、"进入构建工作室"）：放在个人设置各项之后。 */
  extraItems?: NonNullable<MenuProps['items']>
  /** 处理追加项的点击；返回 true 表示已处理。 */
  onExtra?: (key: string) => boolean
  /** 退出登录前（业务应用清除 "以…身份查看"）。 */
  beforeLogout?: () => void
}

export function UserMenu({
  placement = 'bottomRight',
  compact = false,
  extraItems = [],
  onExtra,
  beforeLogout,
}: UserMenuProps = {}) {
  const { t } = useTranslation()
  const me = useMe()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const entries = userMenuEntries(useNav('me'))
  const prefs = usePreferences()
  const theme = typeof prefs.data?.theme === 'string' ? prefs.data.theme : 'light'
  const install = usePwa().install
  const name = me.data?.displayName || me.data?.username || ''
  const logout = async () => {
    beforeLogout?.()
    await client.auth.logout()
    qc.clear()
    navigate('/login', { replace: true })
  }
  const setTheme = async (value: string) => {
    qc.setQueryData(PREFERENCES_KEY, { ...(prefs.data ?? {}), theme: value })
    try {
      await client.call('platform.ui.preferences.set', { key: 'theme', value })
    } catch {
      void qc.invalidateQueries({ queryKey: PREFERENCES_KEY })
    }
  }
  return (
    <Dropdown
      trigger={['click']}
      placement={placement}
      menu={{
        style: { minWidth: 240 },
        items: [
          {
            key: 'who',
            disabled: true,
            label: (
              <div
                data-zk="user-menu-who"
                style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3], paddingBlock: tokens.space[1] }}
              >
                <Avatar name={name || '?'} size={32} />
                <div style={{ minWidth: 0 }}>
                  <div style={{ color: cssVar('color.text'), fontWeight: tokens.font.weight.medium }}>{name}</div>
                  {me.data?.email && (
                    <div style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
                      {me.data.email}
                    </div>
                  )}
                </div>
              </div>
            ),
          },
          { type: 'divider' },
          ...entries.map((e) => ({ key: e.path, icon: ENTRY_ICON[e.key], label: t(e.label) })),
          ...extraItems,
          { type: 'divider' },
          {
            key: 'appearance',
            icon: <BgColorsOutlined />,
            label: t('chrome.user.appearance'),
            children: [
              ...THEMES.map((x) => ({
                key: `theme:${x}`,
                label: (
                  <span
                    data-zk="user-menu-theme"
                    data-value={x}
                    style={{
                      display: 'inline-flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: tokens.space[4],
                      minWidth: 120,
                    }}
                  >
                    {t(`chrome.user.theme.${x}`)}
                    {theme === x && <CheckOutlined style={{ color: cssVar('color.primary') }} />}
                  </span>
                ),
              })),
              // 背景图与透明度（第 12.10.7 节，r8glass）：完整设置页
              { type: 'divider' as const },
              { key: '/me/appearance', label: <span data-zk="user-menu-appearance-more">{t('appearance.more')}</span> },
            ],
          },
          // 安装到桌面（第 12.14 节）：浏览器支持安装且尚未安装时才有
          ...installMenuItems(install, t),
          { type: 'divider' },
          { key: 'logout', icon: <LogoutOutlined />, label: t('shell.logout') },
        ],
        onClick: ({ key }) => {
          if (onExtra?.(key)) return
          if (key === 'logout') void logout()
          else if (key === PWA_INSTALL_KEY) void requestInstall()
          else if (key.startsWith('theme:')) void setTheme(key.slice(6))
          else navigate(key)
        },
      }}
    >
      <button
        type="button"
        className="zk-user-button"
        aria-label={name || t('shell.settings')}
        title={compact ? name : undefined}
        data-action="user-menu"
        data-compact={compact ? 'true' : 'false'}
      >
        <Avatar name={name || '?'} />
        {!compact && <span className="zk-user-name">{name}</span>}
        {!compact && <UpOutlined style={{ fontSize: tokens.font.size.xs - 2, color: cssVar('color.textTertiary') }} />}
      </button>
    </Dropdown>
  )
}
