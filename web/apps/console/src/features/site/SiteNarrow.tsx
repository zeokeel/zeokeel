import { MenuOutlined, MobileOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, hairline, tint, tokens } from '@zeokeel/ui'
import { Button, Drawer } from 'antd'
import { type ReactNode, useState } from 'react'

/**
 * 窄屏（< 768px）时应用站点的手机版建议（第 12.12.2 节）：醒目的横幅，主按钮直达 /m 下的同一页面；
 * 不强制跳转（用户可能只是把桌面窗口缩窄），可以 "继续使用电脑版" 关闭，本次会话内不再出现。
 */
export function MobileSuggestion({ href, onDismiss }: { href: string; onDismiss: () => void }) {
  const { t } = useTranslation()
  return (
    <section
      aria-labelledby="mobile-suggestion-title"
      data-zk="mobile-suggestion"
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[3],
        padding: tokens.space[4],
        marginBottom: tokens.space[4],
        borderRadius: tokens.radius.card,
        border: hairline(tint(cssVar('color.primary'), 30)),
        background: tint(cssVar('color.primary'), 6),
      }}
    >
      <div style={{ display: 'flex', gap: tokens.space[3], alignItems: 'flex-start' }}>
        <span
          aria-hidden
          style={{
            flex: 'none',
            display: 'inline-flex',
            alignItems: 'center',
            justifyContent: 'center',
            width: 40,
            height: 40,
            borderRadius: tokens.radius.control,
            background: cssVar('color.primary'),
            color: cssVar('color.textOnPrimary'),
            fontSize: tokens.font.size.lg,
          }}
        >
          <MobileOutlined />
        </span>
        <div style={{ minWidth: 0 }}>
          <h2
            id="mobile-suggestion-title"
            style={{
              margin: 0,
              fontSize: tokens.font.size.md,
              lineHeight: `${tokens.font.lineHeight.md}px`,
              fontWeight: tokens.font.weight.semibold,
              color: cssVar('color.text'),
            }}
          >
            {t('site.narrowHint')}
          </h2>
          <p style={{ margin: `${tokens.space[1]}px 0 0`, color: cssVar('color.textSecondary') }}>
            {t('site.narrowDesc')}
          </p>
        </div>
      </div>
      <Button
        type="primary"
        size="large"
        block
        href={href}
        icon={<MobileOutlined />}
        data-action="open-mobile"
        style={{ height: 44 }}
      >
        {t('site.narrowLink')}
      </Button>
      <Button type="text" block onClick={onDismiss} data-action="dismiss-mobile" style={{ minHeight: 44 }}>
        {t('site.narrowDismiss')}
      </Button>
    </section>
  )
}

const DISMISS_KEY = 'zeokeel.site.mobileSuggestionDismissed'

/** "继续使用电脑版" 之后本次会话（标签页）内不再提示。 */
export function useMobileSuggestion(): [boolean, () => void] {
  const [dismissed, setDismissed] = useState(() => {
    try {
      return sessionStorage.getItem(DISMISS_KEY) === '1'
    } catch {
      return false
    }
  })
  const dismiss = () => {
    setDismissed(true)
    try {
      sessionStorage.setItem(DISMISS_KEY, '1')
    } catch {}
  }
  return [!dismissed, dismiss]
}

export const NAV_DRAWER_ID = 'site-nav-drawer'

/** 窄屏顶栏左侧的菜单按钮（触屏 44×44）。 */
export function NavToggle({ open, onClick }: { open: boolean; onClick: () => void }) {
  const { t } = useTranslation()
  return (
    <Button
      type="text"
      icon={<MenuOutlined />}
      onClick={onClick}
      aria-label={t('site.openMenu')}
      aria-expanded={open}
      aria-controls={NAV_DRAWER_ID}
      data-action="open-nav"
      style={{ flex: 'none', width: 44, height: 44, marginInlineStart: -tokens.space[2] }}
    />
  )
}

/** 窄屏导航抽屉：完整菜单文字，选中后自动关闭。 */
export function NavDrawer({
  open,
  onClose,
  title,
  children,
}: {
  open: boolean
  onClose: () => void
  title: ReactNode
  children: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <Drawer
      id={NAV_DRAWER_ID}
      open={open}
      onClose={onClose}
      placement="left"
      size={Math.min(300, typeof window === 'undefined' ? 300 : window.innerWidth - 56)}
      title={title}
      closable={{ 'aria-label': t('site.closeMenu') }}
      styles={{
        body: { padding: `${tokens.space[2]}px 0` },
        header: { padding: `${tokens.space[3]}px ${tokens.space[4]}px` },
      }}
      rootClassName="zk-site-nav-drawer"
    >
      {children}
    </Drawer>
  )
}
