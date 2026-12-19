import { CheckOutlined } from '@ant-design/icons'
import { brandLogos } from '@zeokeel/brand'
import { useTranslation } from '@zeokeel/i18n'
import type { CSSProperties, ReactNode } from 'react'
import { AuthScene, type AuthState } from './AuthScene.tsx'
import { GlassCard, seq } from './GlassCard.tsx'

// 登录页（第 12.12.1 节：只用平台名称与 Logo，不暴露应用信息）：整页是液态玻璃场景，左侧品牌区，右侧玻璃卡片里放登录表单。
// 产品 logo 取品牌目录的浅色源 logo（brand/logo.svg，品牌插件在构建期提供 /logo.svg），不内联手绘图形；
// CSP 的 img-src 只允许 'self' 与 data:，同源 logo 满足约束且不引入外部请求。样式见 auth.css。

/** 品牌 logo（装饰，产品名另以文字给出）。 */
export function BrandLogo({
  size,
  src = brandLogos.light,
  className,
}: {
  size: number
  src?: string
  className?: string
}) {
  return <img src={src} alt="" aria-hidden="true" width={size} height={size} draggable={false} className={className} />
}

/** 登录页外壳：品牌区（产品名、主标语、副标语、三条要点）+ 表单区（玻璃卡片，children 为卡片内容）。窄屏只显示表单区。 */
export function LoginLayout({
  children,
  state = 'idle',
  shake = 0,
  labelledBy = 'zk-login-title',
}: {
  children: ReactNode
  state?: AuthState
  shake?: number
  /** 卡片标题的 id。 */
  labelledBy?: string
}) {
  const { t } = useTranslation()
  const product = t('shell.product')
  const year = new Date().getFullYear()
  return (
    <AuthScene variant="split" scheme="light" state={state} region="login-scene">
      <section className="zk-auth-hero" data-region="login-hero" aria-label={product}>
        <div className="zk-auth-brand zk-auth-seq" style={seq(0)}>
          <BrandLogo size={36} />
          <span>{product}</span>
        </div>
        <div className="zk-auth-hero-copy">
          <p className="zk-auth-tagline zk-auth-seq" style={seq(1)}>
            {t('loginPage.heroTitle')}
          </p>
          <p className="zk-auth-sub zk-auth-seq" style={seq(2)}>
            {t('loginPage.heroSubtitle')}
          </p>
          <ul className="zk-auth-points">
            {(['point1', 'point2', 'point3'] as const).map((k, i) => (
              <li key={k} className="zk-auth-seq" style={seq(3 + i)}>
                <span className="zk-auth-point" style={{ '--zk-auth-phase': i } as CSSProperties}>
                  <span className="zk-auth-check" aria-hidden="true">
                    <CheckOutlined />
                  </span>
                  {t(`loginPage.${k}`)}
                </span>
              </li>
            ))}
          </ul>
        </div>
      </section>

      <main className="zk-auth-panel" data-region="login-panel">
        <div className="zk-auth-panel-body">
          <GlassCard labelledBy={labelledBy} state={state} shake={shake}>
            <div className="zk-auth-card-head zk-auth-seq" style={seq(0)}>
              <BrandLogo size={44} className="zk-auth-logo" />
              <span className="zk-auth-card-name">{product}</span>
            </div>
            {children}
          </GlassCard>
        </div>
        <div className="zk-auth-copy">{t('loginPage.copyright', { year, product })}</div>
      </main>
    </AuthScene>
  )
}
