import { ChromeOutlined, SettingOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { useState } from 'react'
import { Link } from 'react-router'
import { browserLabel } from '../../shared/browserDevices.ts'
import { AgentAvatar, useAgentProfile } from './AgentAvatar.tsx'
import { AssistantSettingsDrawer } from './AssistantSettingsDrawer.tsx'
import { useBrowserLink } from './aiworkHooks.ts'
import './aishell.css'

/** 浏览器连接状态一行（ADR-223、287）：绿点已连接 / 灰点去连接；管理员关闭或无权限时不显示。 */
function BrowserItem({ onNavigate }: { onNavigate?: (() => void) | undefined }) {
  const { t } = useTranslation()
  const link = useBrowserLink()
  if (link.kind === 'hidden') return null
  const online = link.kind === 'online'
  return (
    <Link
      to="/me/browser"
      className="zk-ai-link"
      data-zk="ai-rail-browser"
      data-state={link.kind}
      data-action="ai-rail-browser"
      onClick={onNavigate}
      title={online ? t('aiShell.browser.onlineNamed', { name: browserLabel(link.browser) }) : undefined}
    >
      <ChromeOutlined aria-hidden="true" />
      <span className="zk-ai-ellipsis">{online ? t('aiShell.browser.online') : t('aiShell.browser.offline')}</span>
      <span className={online ? 'zk-ai-dot zk-ai-dot-on' : 'zk-ai-dot'} aria-hidden="true" />
    </Link>
  )
}

/** 助理身份行：头像 + 名字 + 设置图标，打开助理设置抽屉（第 21.14.1 节）。 */
function IdentityItem() {
  const { t } = useTranslation()
  const profile = useAgentProfile()
  const [open, setOpen] = useState(false)
  const name = profile.data?.effectiveName
  return (
    <>
      <button
        type="button"
        className="zk-ai-link zk-ai-identity"
        data-action="assistant-settings-open"
        aria-label={name ? `${name} · ${t('aiShell.identity.settings')}` : t('aiShell.identity.settings')}
        title={t('aiShell.identity.settings')}
        onClick={() => setOpen(true)}
      >
        <AgentAvatar {...(profile.data ? { avatar: profile.data.avatar } : {})} size={22} />
        <span className="zk-ai-ellipsis" style={{ color: 'var(--zk-color-text)' }}>
          {name ?? t('aiShell.identity.settings')}
        </span>
        <SettingOutlined aria-hidden="true" className="zk-ai-identity-gear" />
      </button>
      <AssistantSettingsDrawer open={open} onClose={() => setOpen(false)} />
    </>
  )
}

/**
 * 左侧栏底部（ADR-351）：浏览器连接状态与助理身份 / 设置。办事入口（待我处理、任务记录、定时任务、我的文件）
 * 与个性化入口移到侧栏上方的 RailNav（aiRailNav.ts 扩展点）。
 */
export function RailTools({ onNavigate }: { onNavigate?: (() => void) | undefined }) {
  return (
    <div data-zk="ai-rail-status" className="zk-ai-rail-foot">
      <BrowserItem onNavigate={onNavigate} />
      <IdentityItem />
    </div>
  )
}
