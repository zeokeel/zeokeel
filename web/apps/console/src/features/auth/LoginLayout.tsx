import { brandLogos } from '@zeokeel/brand'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, tokens } from '@zeokeel/ui'
import type { ReactNode } from 'react'

// 登录页（第 12.12.1 节：只用平台名称与 Logo，不暴露应用信息）：左侧品牌大图，右侧登录框。
// 布局类 .zk-login* 与窄屏规则在 @zeokeel/ui 的组件样式中；配色取 tokens.brandPanel。
// 产品 logo 取品牌目录的浅色源 logo（brand/logo.svg，品牌插件在构建期提供 /logo.svg），不再内联手绘图形；
// 其余插图为内联 SVG：CSP 的 img-src 只允许 'self' 与 data:，同源 logo 满足约束且不引入外部请求。
const bp = tokens.brandPanel
const sp = tokens.space

function BrandMark() {
  return (
    <img
      src={brandLogos.light}
      alt=""
      aria-hidden="true"
      width={32}
      height={32}
      draggable={false}
      style={{ flex: 'none', display: 'block' }}
    />
  )
}

function Brand({ name }: { name: string }) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: sp[2] + 2 }}>
      <BrandMark />
      <span style={{ fontSize: tokens.font.size.md + 1, fontWeight: tokens.font.weight.semibold, letterSpacing: 0.2 }}>
        {name}
      </span>
    </div>
  )
}

function Check() {
  return (
    <svg width={20} height={20} viewBox="0 0 20 20" aria-hidden="true" style={{ flex: 'none' }}>
      <circle cx="10" cy="10" r="10" fill={bp.checkBg} />
      <path d="M6 10.3l2.6 2.5L14 7.6" fill="none" stroke={bp.check} strokeWidth="1.8" strokeLinecap="round" />
    </svg>
  )
}

/** 产品示意：应用窗口（侧栏、指标、列表）+ 浮动的趋势卡片与审批卡片。只有几何形状，不含文字。 */
function ProductIllustration() {
  const rows = [0, 1, 2, 3, 4]
  return (
    <svg
      viewBox="-10 -16 730 476"
      width="100%"
      height="100%"
      preserveAspectRatio="xMaxYMax meet"
      aria-hidden="true"
      style={{ display: 'block' }}
    >
      <defs>
        <linearGradient id="zk-win" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor={bp.winFrom} />
          <stop offset="1" stopColor={bp.winTo} />
        </linearGradient>
        <filter id="zk-shadow" x="-20%" y="-20%" width="140%" height="160%">
          <feDropShadow dx="0" dy="18" stdDeviation="18" floodColor={bp.shadow} floodOpacity="0.45" />
        </filter>
      </defs>

      {/* 应用窗口 */}
      <rect x="20" y="40" width="600" height="380" rx="16" fill="url(#zk-win)" stroke={bp.line} />
      {[44, 60, 76].map((cx) => (
        <circle key={cx} cx={cx} cy="62" r="4.5" fill={bp.faint} />
      ))}
      <line x1="20" y1="84" x2="620" y2="84" stroke={bp.line} />
      {/* 侧栏 */}
      <line x1="160" y1="84" x2="160" y2="420" stroke={bp.line} />
      <rect x="40" y="106" width="96" height="26" rx="7" fill={bp.navActive} />
      {[148, 180, 212, 244].map((y) => (
        <rect key={y} x="40" y={y} width={y === 212 ? 64 : 84} height="10" rx="5" fill={bp.faint} />
      ))}
      {/* 指标卡 */}
      {[184, 330, 476].map((x, i) => (
        <g key={x}>
          <rect x={x} y="106" width="124" height="70" rx="10" fill={bp.faint} />
          <rect x={x + 14} y="122" width="48" height="8" rx="4" fill={bp.bar} />
          <rect x={x + 14} y="142" width={[70, 56, 82][i]} height="16" rx="5" fill={bp.strong} />
        </g>
      ))}
      {/* 列表 */}
      <rect x="184" y="196" width="416" height="30" rx="8" fill={bp.faint} />
      {rows.map((r) => (
        <g key={r}>
          <rect x="198" y={244 + r * 34} width="120" height="9" rx="4.5" fill={bp.bar} />
          <rect x="342" y={244 + r * 34} width="76" height="9" rx="4.5" fill={bp.faint} />
          <rect x="440" y={240 + r * 34} width="46" height="17" rx="8.5" fill={bp.pills[r]} opacity="0.85" />
          <line x1="184" y1={266 + r * 34} x2="600" y2={266 + r * 34} stroke={bp.line} strokeOpacity="0.6" />
        </g>
      ))}

      {/* 浮动趋势卡 */}
      <g filter="url(#zk-shadow)">
        <rect x="488" y="0" width="184" height="124" rx="14" fill={bp.card} />
      </g>
      <rect x="506" y="18" width="64" height="9" rx="4.5" fill={bp.cardTrack} />
      <rect x="506" y="34" width="44" height="14" rx="5" fill={bp.cardHeading} />
      {[30, 44, 38, 58, 50, 70].map((h, i) => (
        <rect
          key={h}
          x={506 + i * 25}
          y={110 - h}
          width="15"
          height={h}
          rx="4"
          style={{ fill: cssVar('color.primary') }}
          opacity={0.35 + i * 0.13}
        />
      ))}

      {/* 浮动审批卡 */}
      <g filter="url(#zk-shadow)">
        <rect x="400" y="262" width="272" height="150" rx="14" fill={bp.card} />
      </g>
      <circle cx="430" cy="294" r="14" fill={bp.avatar} />
      <rect x="454" y="284" width="96" height="9" rx="4.5" fill={bp.cardText} opacity="0.85" />
      <rect x="454" y="300" width="64" height="8" rx="4" fill={bp.cardMuted} />
      <rect x="600" y="284" width="54" height="20" rx="10" fill={bp.pendingBg} />
      <rect x="612" y="291" width="30" height="6" rx="3" fill={bp.pendingFg} />
      <rect x="418" y="326" width="236" height="8" rx="4" fill={bp.cardLine} />
      <rect x="418" y="342" width="168" height="8" rx="4" fill={bp.cardLine} />
      <rect x="418" y="368" width="112" height="28" rx="8" style={{ fill: cssVar('color.primary') }} />
      <rect x="444" y="379" width="60" height="6" rx="3" fill={bp.card} />
      <rect x="540" y="368" width="114" height="28" rx="8" fill={bp.card} stroke={bp.cardMuted} />
      <rect x="570" y="379" width="54" height="6" rx="3" fill={bp.cardSubtle} />
    </svg>
  )
}

/** 登录页外壳：左侧平台品牌区（大图），右侧放登录表单（children）。窄屏只显示右侧。 */
export function LoginLayout({ children }: { children: ReactNode }) {
  const { t } = useTranslation()
  const product = t('shell.product')
  const year = new Date().getFullYear()
  return (
    <div className="zk-login">
      <section className="zk-login-hero" data-region="login-hero" aria-label={product}>
        {/* 点阵与光晕 */}
        <svg aria-hidden="true" style={{ position: 'absolute', inset: 0, width: '100%', height: '100%' }}>
          <defs>
            <pattern id="zk-dots" width="22" height="22" patternUnits="userSpaceOnUse">
              <circle cx="1.5" cy="1.5" r="1.2" fill={bp.dot} />
            </pattern>
            <radialGradient id="zk-glow" cx="85%" cy="8%" r="60%">
              <stop offset="0" stopColor={bp.glow} />
              <stop offset="1" stopColor={bp.glowEnd} />
            </radialGradient>
          </defs>
          <rect width="100%" height="100%" fill="url(#zk-dots)" />
          <rect width="100%" height="100%" fill="url(#zk-glow)" />
        </svg>

        <div style={{ position: 'relative' }}>
          <Brand name={product} />
        </div>

        <div style={{ position: 'relative', marginTop: '10vh', maxWidth: 520 }}>
          <h1
            style={{ margin: 0, fontSize: 38, lineHeight: 1.25, fontWeight: 600, letterSpacing: 0.5, color: bp.text }}
          >
            {t('loginPage.heroTitle')}
          </h1>
          <p
            style={{
              margin: 0,
              marginTop: sp[4],
              fontSize: tokens.font.size.md,
              lineHeight: 1.7,
              color: bp.textSecondary,
            }}
          >
            {t('loginPage.heroSubtitle')}
          </p>
          <ul
            style={{ listStyle: 'none', padding: 0, margin: 0, marginTop: sp[6] + 4, display: 'grid', gap: sp[3] + 2 }}
          >
            {(['point1', 'point2', 'point3'] as const).map((k) => (
              <li
                key={k}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: sp[3],
                  fontSize: tokens.font.size.base + 1,
                  color: bp.textList,
                }}
              >
                <Check />
                {t(`loginPage.${k}`)}
              </li>
            ))}
          </ul>
        </div>

        {/* 插图在剩余高度内等比缩放，贴底靠右，不被裁切 */}
        <div style={{ position: 'relative', flex: 1, minHeight: 200, marginTop: sp[10] }}>
          <div style={{ position: 'absolute', top: 0, left: 0, right: 0, bottom: sp[8] }}>
            <ProductIllustration />
          </div>
        </div>
      </section>

      <main className="zk-login-panel" data-region="login-panel">
        <div className="zk-login-panel-brand" style={{ color: cssVar('color.text') }}>
          <Brand name={product} />
        </div>
        <div style={{ flex: 1, display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
          <div style={{ width: '100%', maxWidth: 380 }}>{children}</div>
        </div>
        <div style={{ textAlign: 'center', fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
          {t('loginPage.copyright', { year, product })}
        </div>
      </main>
    </div>
  )
}
