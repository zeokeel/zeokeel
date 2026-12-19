import { brandLogos } from '@zeokeel/brand'
import { useTranslation } from '@zeokeel/i18n'
import { useColorScheme } from '@zeokeel/ui'
import type { ReactNode } from 'react'
import { AuthScene } from './AuthScene.tsx'
import { GlassCard, seq } from './GlassCard.tsx'
import { BrandLogo } from './LoginLayout.tsx'

/**
 * 确认页 / 授权页的外壳：居中一张玻璃卡片（标题 + 内容），场景跟随当前明暗（登录之后，读个人偏好）。
 * 卡片头部是平台 logo 与产品名，只用平台品牌（第 12.12.1 节）。
 */
export function AuthPage({
  titleId,
  title,
  width,
  children,
}: {
  titleId: string
  title: ReactNode
  width: number
  children: ReactNode
}) {
  const { t } = useTranslation()
  const scheme = useColorScheme()
  return (
    <AuthScene variant="center" scheme="follow">
      <main className="zk-auth-panel">
        <div className="zk-auth-panel-body">
          <GlassCard labelledBy={titleId} width={width}>
            <div className="zk-auth-card-head zk-auth-seq" style={seq(0)}>
              <BrandLogo
                size={36}
                src={scheme === 'dark' ? brandLogos.dark : brandLogos.light}
                className="zk-auth-logo"
              />
              <span className="zk-auth-card-name zk-auth-card-name-always">{t('shell.product')}</span>
            </div>
            <h1 id={titleId} className="zk-auth-title zk-auth-seq" style={seq(1)}>
              {title}
            </h1>
            <div className="zk-auth-page-body zk-auth-seq" style={seq(2)}>
              {children}
            </div>
          </GlassCard>
        </div>
      </main>
    </AuthScene>
  )
}
