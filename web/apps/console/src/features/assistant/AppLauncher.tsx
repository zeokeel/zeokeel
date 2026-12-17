import { useTranslation } from '@zeokeel/i18n'
import { AppIcon, tokens } from '@zeokeel/ui'
import { Skeleton, Typography } from 'antd'
import { Link } from 'react-router'
import { useWorkApps } from './aiworkHooks.ts'
import './aiwork.css'

const LAUNCHER_APPS = 12

/**
 * 应用网格（新手引导第 2 步 "打开应用" 的弹出层，ADR-261）：员工可用的应用（最近使用在前，最多 12 个）+ "全部应用"。
 * 第五轮起顶栏不再有九宫格启动器，应用常驻左侧栏 "我的应用" 与首屏卡片（ADR-287、288）。
 */
export function LauncherPanel({ onNavigate }: { onNavigate?: () => void }) {
  const { t } = useTranslation()
  const { apps, pending } = useWorkApps()
  return (
    <div
      data-zk="ai-launcher-panel"
      style={{ width: 312, display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}
    >
      <div style={{ display: 'flex', alignItems: 'baseline', justifyContent: 'space-between' }}>
        <Typography.Text strong>{t('assistantWorkbench.aiwork.launcher.apps')}</Typography.Text>
        <Link
          to="/apps"
          onClick={onNavigate}
          data-action="ai-launcher-all-apps"
          style={{ fontSize: tokens.font.size.xs }}
        >
          {t('assistantWorkbench.aiwork.launcher.allApps')}
        </Link>
      </div>
      {pending ? (
        <Skeleton active paragraph={{ rows: 2 }} title={false} />
      ) : apps.length === 0 ? (
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {t('assistantWorkbench.aiwork.launcher.noApps')}
        </Typography.Text>
      ) : (
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(3, minmax(0, 1fr))', gap: tokens.space[1] }}>
          {apps.slice(0, LAUNCHER_APPS).map((a) => (
            <Link
              key={a.key}
              to={`/a/${encodeURIComponent(a.key)}`}
              className="zk-ai-tile"
              data-zk="ai-launcher-app"
              data-app={a.key}
              onClick={onNavigate}
              title={a.name}
            >
              <AppIcon
                name={a.name}
                icon={a.branding?.icon}
                logo={a.branding?.logo}
                color={a.branding?.primaryColor}
                size={36}
              />
              <span>{a.name}</span>
            </Link>
          ))}
        </div>
      )}
    </div>
  )
}
