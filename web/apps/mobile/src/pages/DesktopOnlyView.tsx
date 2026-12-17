import { useTranslation } from '@zeokeel/i18n'
import { copyText, EmptyState } from '@zeokeel/ui'
import { Button, Toast } from 'antd-mobile'
import { useNavigate } from 'react-router'
import { desktopChoiceHref } from '../list/model.ts'

export interface DesktopOnlyViewProps {
  /** 视图的显示名。 */
  name: string
  /** 桌面站点上该页面的地址（站内路径，不带 /m）。 */
  href: string
  /** 应用首页（路由内路径）。 */
  home: string
}

/**
 * 移动端不提供的页面（仪表盘，第 12.6 节）：说明原因并给出去处，而不是 "暂不支持" 的死路。
 * "打开桌面版" 是真实链接，带 desktop=1（手机浏览器打开时后端不再转回移动端，第 12.12.5 节），另可复制链接发到电脑。
 */
export function DesktopOnlyView({ name, href, home }: DesktopOnlyViewProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const copy = async () => {
    const url = typeof window === 'undefined' ? href : new URL(href, window.location.origin).href
    if (await copyText(url)) {
      Toast.show({ icon: 'success', content: t('mobile.desktopView.copied') })
    } else {
      Toast.show({ content: url })
    }
  }
  return (
    <div className="m-desktop-only" data-page="desktop-only">
      <EmptyState
        illustration="start"
        title={t('mobile.desktopView.title', { name })}
        description={t('mobile.desktopView.description')}
        action={
          <a className="m-link-button m-link-button-primary" href={desktopChoiceHref(href)} data-action="open-desktop">
            {t('mobile.openDesktop')}
          </a>
        }
        secondary={
          <span className="m-desktop-only-secondary">
            <Button size="small" data-action="copy-link" onClick={() => void copy()}>
              {t('mobile.desktopView.copyLink')}
            </Button>
            <Button size="small" fill="none" color="primary" data-action="home" onClick={() => navigate(home)}>
              {t('mobile.desktopView.home')}
            </Button>
          </span>
        }
      />
    </div>
  )
}
