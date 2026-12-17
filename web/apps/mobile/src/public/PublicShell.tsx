import type { PublicBrand } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import type { CSSProperties, ReactNode } from 'react'
import { brandVars } from './model.ts'
import './public.css'

/** 公开页面外壳（第 12.13 节）：品牌页头、居中卡片、页脚。不显示平台导航，不加载会话。 */
export function PublicShell({ brand, children }: { brand?: PublicBrand | undefined; children: ReactNode }) {
  const { t } = useTranslation()
  return (
    <div className="pf-root" style={brandVars(brand?.primaryColor) as CSSProperties}>
      <div className="pf-band" aria-hidden="true" />
      <div className="pf-wrap">
        {brand && (
          <header className="pf-brand">
            {brand.logo?.startsWith('data:image/') && <img className="pf-logo" src={brand.logo} alt="" />}
            <span className="pf-brand-title">{brand.title}</span>
          </header>
        )}
        <main className="pf-card">{children}</main>
        <footer className="pf-footer">
          {brand?.footer && <p>{brand.footer}</p>}
          <p className="pf-powered">{t('publicForm.poweredBy')}</p>
        </footer>
      </div>
    </div>
  )
}

/** 说明页：表单不存在、已停止收集、链接无效等。 */
export function PublicNotice({
  icon,
  title,
  desc,
  action,
}: {
  icon: 'missing' | 'closed' | 'error'
  title: string
  desc?: string | undefined
  action?: ReactNode
}) {
  return (
    <section className="pf-notice" data-testid="pf-notice">
      <div className={`pf-notice-icon pf-notice-${icon}`} aria-hidden="true">
        <Icon name={icon === 'closed' ? 'clock' : 'alert'} />
      </div>
      <h1 className="pf-notice-title">{title}</h1>
      {desc && <p className="pf-notice-desc">{desc}</p>}
      {action}
    </section>
  )
}

export function PublicLoading() {
  const { t } = useTranslation()
  return (
    <div className="pf-loading" role="status">
      <span className="pf-spinner" aria-hidden="true" />
      {t('publicForm.loading')}
    </div>
  )
}

const PATHS = {
  check: 'M5 12.5l4.5 4.5L19 7.5',
  clock: 'M12 7v5l3 2M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z',
  alert: 'M12 8v5M12 16.5v.5M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z',
  link: 'M10 14a4 4 0 0 0 5.66 0l3-3a4 4 0 0 0-5.66-5.66l-1 1M14 10a4 4 0 0 0-5.66 0l-3 3a4 4 0 0 0 5.66 5.66l1-1',
  mail: 'M4 6h16v12H4zM4 7l8 6 8-6',
} as const

/** 线性图标（24×24，描边随文字颜色）。 */
export function Icon({ name, size = 24 }: { name: keyof typeof PATHS; size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d={PATHS[name]} />
    </svg>
  )
}

export function PublicNotFound() {
  const { t } = useTranslation()
  return (
    <PublicShell>
      <PublicNotice icon="missing" title={t('publicForm.notFoundTitle')} desc={t('publicForm.notFoundDesc')} />
    </PublicShell>
  )
}
