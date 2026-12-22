import { contrastRatio } from './contrast.ts'
import type { ColorScheme, Tokens } from './tokens.ts'

/**
 * 液态玻璃材质（第 12.10.7 节，ADR-478；参考 Apple WWDC25《Meet Liquid Glass》、HIG Materials、HarmonyOS 沉浸光感）。
 *
 * 分层：
 * - 导航 / 控件层（Regular 玻璃）：侧栏、页面工具条、对话输入框、首页模式切换、下拉 / 选择框 / 气泡 / 日期面板、
 *   对话框、抽屉、通知与 GlassSurface。透镜为主（边缘位移折射，见 glassRuntime.ts），模糊为辅（4–10px），
 *   中间基本通透；边缘一圈沿形状分布的高光（光从左上来，底部弱反光），指针 / 触点下方亮起，按压时弹性回弹。
 * - 内容层（实底）：卡片、区块、表格、列表、输入框、默认按钮、首页卡片与对话正文，干净的实底 + 细边 / 极轻阴影。
 *   内容层不用背景滤镜，玻璃上不再叠玻璃。
 * - 着色主操作：只有主按钮带主色玻璃（主色按不透明度混合，保留高光），其他按钮不着色。
 * - Clear：只在背景图模式用于外壳导航层，叠一层暗化（页面色）以保证文字。
 *
 * 不透明度以百分比表示（CSS 变量 --zk-glass-<层>，供 color-mix 使用）。每层的实际值 = max(设计下限, 文字对比度所需)：
 * 文字（正文、次要、辅助、链接）在 "玻璃色叠在其下方最深 / 最浅的颜色上" 的合成色上必须 ≥ 4.5:1（WCAG AA，glass.test.ts）。
 * 尺寸越大材质越 "厚"：控件 < 导航 < 浮层，模糊、透镜与阴影依次加强。
 */
export type GlassLayer = 'shell' | 'sheet' | 'menu' | 'panel' | 'open'
export type GlassLevels = { readonly [K in GlassLayer]: number }
export type GlassSize = 'control' | 'nav' | 'overlay'
export const GLASS_SIZES: readonly GlassSize[] = ['control', 'nav', 'overlay']

/** 透过背景滤镜（模糊 + 饱和度）看背景的层；内容层（sheet）与敞开区域（open）直接叠在背景上。 */
export const FILTERED_LAYERS: readonly GlassLayer[] = ['shell', 'menu', 'panel']

/** 边缘透镜：位移强度 scale（px）与位移带宽度 bezel（px）。 */
export interface LensParams {
  readonly scale: number
  readonly bezel: number
}

export interface GlassStyle {
  /** 各层不透明度的设计下限（%）。 */
  readonly floor: GlassLevels
  /** 模糊半径（px），按尺寸。 */
  readonly blur: Readonly<Record<GlassSize, number>>
  /** 背景透过玻璃时的饱和度（附近彩色内容的溢光）。 */
  readonly saturate: number
  /** 边缘透镜参数，按尺寸。 */
  readonly lens: Readonly<Record<GlassSize, LensParams>>
  /** 边缘高光环：最亮处（左上）、侧边、底部反光。 */
  readonly rim: { readonly hi: string; readonly side: string; readonly low: string }
  /** 1px 内描边 + 外侧细线（兼容外观页预览引用的 --zk-glass-edge）。 */
  readonly edge: string
  /** 外侧细线（与背景分界）。 */
  readonly line: string
  /** 指针 / 触点光的颜色（强度由 --zk-glass-lit 控制）。 */
  readonly glow: string
  /** 顶部镜面渐变（叠在玻璃底色上）。 */
  readonly sheen: string
  /** 外投影（按尺寸，透明度随 --zk-glass-depth 加深）与内容层阴影。 */
  readonly shadow: Readonly<Record<GlassSize, string>>
  readonly contentShadow: string
  /** 纯色背景下的环境光：光斑（呼吸层）与底色。 */
  readonly ambientBlobs: string
  readonly ambientBase: string
}

/** 纯色背景（默认）下的环境光：低饱和的柔光光斑 + 微渐变底色（ADR-442）。 */
const BLOBS_LIGHT =
  'radial-gradient(1100px 720px at 6% 2%,rgba(183,198,255,.28),rgba(183,198,255,0) 62%),' +
  'radial-gradient(920px 620px at 94% 6%,rgba(220,196,255,.28),rgba(220,196,255,0) 60%),' +
  'radial-gradient(1040px 780px at 84% 98%,rgba(176,234,223,.28),rgba(176,234,223,0) 62%),' +
  'radial-gradient(780px 540px at 8% 96%,rgba(255,223,192,.28),rgba(255,223,192,0) 60%)'
const BASE_LIGHT = 'linear-gradient(160deg,#F8F9FD 0%,#F3F5FB 55%,#F7F4FA 100%)'
const BLOBS_DARK =
  'radial-gradient(1100px 720px at 6% 2%,rgba(56,84,190,.30),rgba(56,84,190,0) 60%),' +
  'radial-gradient(920px 620px at 94% 6%,rgba(112,64,190,.28),rgba(112,64,190,0) 58%),' +
  'radial-gradient(1040px 780px at 84% 98%,rgba(26,138,128,.26),rgba(26,138,128,0) 60%),' +
  'radial-gradient(780px 540px at 8% 96%,rgba(168,96,40,.24),rgba(168,96,40,0) 58%)'
const BASE_DARK = 'linear-gradient(160deg,#0C0F16 0%,#0F1219 55%,#0E1118 100%)'

/**
 * 环境光最暗 / 最亮的颜色（保守界限）：glass.test.ts 用它证明各层设计下限在环境光上仍让文字 ≥ 4.5:1。
 * 呼吸层只在 0.72–1 倍之间调节光斑强度，不超出这里的界限。
 */
export const AMBIENT_BOUNDS: Record<ColorScheme, readonly [string, string]> = {
  light: ['#E2E8FC', '#F8F0EA'],
  dark: ['#0F1219', '#3D291E'],
}

const depth = (base: number, extra: number) => `calc(${base} + ${extra} * var(--zk-glass-depth))`

export const GLASS: Record<ColorScheme, GlassStyle> = {
  light: {
    floor: { shell: 56, sheet: 96, menu: 92, panel: 94, open: 0 },
    blur: { control: 4, nav: 7, overlay: 9 },
    saturate: 1.25,
    lens: { control: { scale: 10, bezel: 8 }, nav: { scale: 18, bezel: 14 }, overlay: { scale: 26, bezel: 20 } },
    rim: { hi: 'rgba(255,255,255,.98)', side: 'rgba(255,255,255,.4)', low: 'rgba(255,255,255,.7)' },
    edge: 'inset 0 0 0 1px rgba(255,255,255,.5),0 0 0 1px rgba(17,24,39,.06)',
    line: 'rgba(17,24,39,.08)',
    glow: 'rgba(255,255,255,.55)',
    sheen: 'linear-gradient(180deg,rgba(255,255,255,.34),rgba(255,255,255,0) 38%)',
    shadow: {
      control: `0 0 0 1px rgba(17,24,39,.06),0 2px 6px -2px rgba(17,24,39,${depth(0.1, 0.06)})`,
      nav: `0 0 0 1px rgba(17,24,39,.05),0 10px 30px -14px rgba(17,24,39,${depth(0.18, 0.14)})`,
      overlay: `0 0 0 1px rgba(17,24,39,.06),0 4px 12px -4px rgba(17,24,39,.08),0 28px 64px -24px rgba(17,24,39,${depth(0.32, 0.12)})`,
    },
    contentShadow: '0 0 0 1px rgba(17,24,39,.06),0 1px 2px rgba(17,24,39,.04)',
    ambientBlobs: BLOBS_LIGHT,
    ambientBase: BASE_LIGHT,
  },
  dark: {
    floor: { shell: 50, sheet: 94, menu: 80, panel: 90, open: 0 },
    blur: { control: 5, nav: 8, overlay: 10 },
    saturate: 1.2,
    lens: { control: { scale: 10, bezel: 8 }, nav: { scale: 18, bezel: 14 }, overlay: { scale: 26, bezel: 20 } },
    rim: { hi: 'rgba(255,255,255,.34)', side: 'rgba(255,255,255,.07)', low: 'rgba(255,255,255,.16)' },
    edge: 'inset 0 0 0 1px rgba(255,255,255,.08),0 0 0 1px rgba(0,0,0,.5)',
    line: 'rgba(0,0,0,.5)',
    glow: 'rgba(255,255,255,.04)',
    sheen: 'linear-gradient(180deg,rgba(255,255,255,.04),rgba(255,255,255,0) 36%)',
    shadow: {
      control: `0 0 0 1px rgba(0,0,0,.4),0 2px 8px -2px rgba(0,0,0,${depth(0.4, 0.15)})`,
      nav: `0 0 0 1px rgba(0,0,0,.45),0 12px 36px -14px rgba(0,0,0,${depth(0.55, 0.2)})`,
      overlay: `0 0 0 1px rgba(0,0,0,.5),0 4px 14px -4px rgba(0,0,0,.4),0 30px 72px -24px rgba(0,0,0,${depth(0.7, 0.15)})`,
    },
    contentShadow: '0 0 0 1px rgba(255,255,255,.06),0 1px 2px rgba(0,0,0,.3)',
    ambientBlobs: BLOBS_DARK,
    ambientBase: BASE_DARK,
  },
}

/** 主按钮顶部镜面高光的白色强度（%），着色不透明度按叠上它之后计算。 */
export const TINT_SHEEN = 6

const mixHexA = (fg: string, bg: string, a: number) => {
  const f = Number.parseInt(fg.slice(1), 16)
  const b = Number.parseInt(bg.slice(1), 16)
  const ch = (s: number) => Math.round(((f >> s) & 255) * a + ((b >> s) & 255) * (1 - a))
  return `#${[16, 8, 0].map((s) => ch(s).toString(16).padStart(2, '0')).join('')}`
}

/**
 * 着色主按钮的主色不透明度（%）：让按钮文字在主色叠在纯白 / 纯黑 / 页面色 / 卡片色上（再叠顶部高光）都 ≥ 4.5:1，
 * 设计下限 88%（保留一点通透；再低时主按钮在深色下发灰，像禁用）。
 */
export function tintAlpha(t: Tokens): number {
  const unders = ['#FFFFFF', '#000000', t.color.bgLayout, t.color.bgContainer]
  for (let a = 88; a <= 100; a++) {
    const ok = unders.every((u) => {
      const c = mixHexA(t.color.primary, u, a / 100)
      return [c, mixHexA('#FFFFFF', c, TINT_SHEEN / 100)].every((x) => contrastRatio(t.color.textOnPrimary, x) >= 4.5)
    })
    if (ok) return a
  }
  return 100
}

/** 玻璃宿主（样式与运行时共用）：按尺寸分组。内容层（卡片、表格、输入框）不在其中。 */
export const GLASS_HOSTS: Readonly<Record<GlassSize, readonly string[]>> = {
  control: ['.zk-shell[data-full="true"] .ant-segmented', '.zk-glass[data-glass-size="control"]'],
  nav: ['.zk-shell-sider', '.zk-ai-composer', '.zk-glass[data-glass-size="nav"]'],
  overlay: [
    '.ant-dropdown-menu',
    '.ant-select-dropdown',
    '.ant-popover-container',
    '.ant-picker-dropdown .ant-picker-panel-container',
    '.ant-modal-container',
    '.ant-drawer-section',
    '.ant-notification-notice',
    '.ant-message-notice-content',
    '.zk-glass[data-glass-size="overlay"]',
  ],
}
const ALL_HOSTS = [...GLASS_HOSTS.control, ...GLASS_HOSTS.nav, ...GLASS_HOSTS.overlay]
/** 运行时的指针光 / 透镜目标选择器。 */
export const GLASS_HOST_SELECTOR = ALL_HOSTS.join(',')

/** 每个宿主的玻璃底色（color-mix 的颜色与层）；GlassSurface 缺省为浮层色，可用内联 --zk-glass-fill 覆盖。 */
const FILL: [string, string, GlassLayer][] = [
  ['.zk-shell-sider', 'bg-sider', 'shell'],
  [':is(.zk-ai-composer,.ant-segmented)', 'bg-container', 'menu'],
  [
    ':is(.ant-dropdown-menu,.ant-select-dropdown,.ant-popover-container,.ant-picker-panel-container)',
    'bg-elevated',
    'menu',
  ],
  [
    ':is(.ant-modal-container,.ant-drawer-section,.ant-notification-notice,.ant-message-notice-content)',
    'bg-elevated',
    'panel',
  ],
  [':where(.zk-glass)', 'bg-elevated', 'panel'],
]

/** 弹层外层（antd 的进出场动画挂在它们上面）。 */
const OVERLAY_WRAPS =
  '.ant-dropdown,.ant-select-dropdown,.ant-picker-dropdown,.ant-popover,.ant-cascader-dropdown,.ant-tree-select-dropdown,.ant-mentions-dropdown,.ant-modal'

const levelVars = (f: GlassLevels, suffix = '%') =>
  Object.entries(f)
    .map(([k, v]) => `--zk-glass-${k}:${v}${suffix};`)
    .join('')
const SOLID = `${levelVars({ shell: 100, sheet: 100, menu: 100, panel: 100, open: 100 }, '% !important')}--zk-glass-tint:100% !important;--zk-glass-sheen:none !important;--zk-glass-ambient:none !important;--zk-glass-blur-control:0px !important;--zk-glass-blur-nav:0px !important;--zk-glass-blur-overlay:0px !important;`

/**
 * 玻璃样式（随主题注入，进首屏）：
 * - <html data-zk-glass="on|off">：on 时导航 / 控件层是液态玻璃，内容层实底；off（本人选择减少透明度、系统减少透明度、
 *   不支持 backdrop-filter、低性能设备）时整套回到实底外壳（chrome.css 的实色布局）。
 * - <html data-zk-glass-tier="immersive|adaptive|off">（glassRuntime 写入）：immersive 才有边缘透镜与环境光呼吸。
 * - 玻璃面画在宿主的 ::before（z-index:-1，宿主 isolation:isolate）上：背景滤镜、底色、指针光与顶部镜面；
 *   ::after 是 1px 的边缘高光环；外投影在宿主上（Chromium 会把带 backdrop-filter 元素的外阴影裁出硬边）。
 * - 弹层进出场改为 "凝结"：动画 --zk-glass-k（模糊、底色强度）与缩放，外层不做整体淡入
 *   （祖先 opacity < 1 会成为 backdrop root，玻璃在淡入期间看不到背后的内容）。
 */
export function glassCss(t: Tokens): string {
  const g = GLASS[t.scheme]
  const on = 'html[data-zk-glass="on"]'
  const each = (suffix: string) => ALL_HOSTS.map((h) => `${on} ${h}${suffix}`).join(',')
  const hostList = ALL_HOSTS.join(',')
  const any = `:is(${hostList})`
  const k = 'var(--zk-glass-k)'
  const mix = (color: string, level: GlassLayer) =>
    `color-mix(in srgb,var(--zk-color-${color}) calc(var(--zk-glass-${level}) * ${k}),transparent)`
  const lens = `var(--zk-glass-lens,) blur(calc(var(--zk-glass-blur-self) * ${k})) saturate(calc(1 + (var(--zk-glass-saturate) - 1) * ${k}))`
  const glow = (color: string, r: string) =>
    `radial-gradient(calc(${r} * var(--zk-glass-press)) circle at var(--zk-glass-px,30%) var(--zk-glass-py,0%),color-mix(in srgb,${color} calc(var(--zk-glass-lit) * 100%),transparent),transparent 72%)`
  const ring =
    'conic-gradient(from var(--zk-glass-angle),var(--zk-glass-rim-hi),var(--zk-glass-rim-side) 22%,var(--zk-glass-rim-low) 50%,var(--zk-glass-rim-side) 78%,var(--zk-glass-rim-hi))'
  const mask =
    '-webkit-mask:linear-gradient(black 0 0) content-box,linear-gradient(black 0 0);-webkit-mask-composite:xor;mask:linear-gradient(black 0 0) content-box,linear-gradient(black 0 0);mask-composite:exclude;'
  const bf = (v: string) => `-webkit-backdrop-filter:${v};backdrop-filter:${v};`
  const ease = 'var(--zk-glass-spring)'
  const enter = `:is(${OVERLAY_WRAPS}):is([class*="-enter"],[class*="-appear"])`
  const leave = `:is(${OVERLAY_WRAPS})[class*="-leave"]`
  const overlayKids = ':is(.ant-dropdown-menu,.ant-popover-container,.ant-picker-panel-container,.ant-modal-container)'
  const primary = `${on} .ant-btn-primary:not(:disabled):not(.ant-btn-dangerous)`
  return `
@property --zk-glass-k{syntax:"<number>";inherits:true;initial-value:1}
@property --zk-glass-lit{syntax:"<number>";inherits:true;initial-value:0}
@property --zk-glass-press{syntax:"<number>";inherits:true;initial-value:0}
@property --zk-glass-depth{syntax:"<number>";inherits:true;initial-value:0}
@property --zk-glass-rim{syntax:"<number>";inherits:true;initial-value:1}
@property --zk-glass-angle{syntax:"<angle>";inherits:true;initial-value:-38deg}
:root{${levelVars(g.floor)}--zk-glass-blur-control:${g.blur.control}px;--zk-glass-blur-nav:${g.blur.nav}px;--zk-glass-blur-overlay:${g.blur.overlay}px;--zk-glass-saturate:${g.saturate};--zk-glass-tint:${tintAlpha(t)}%;--zk-glass-spring:cubic-bezier(0.34,1.56,0.64,1);--zk-glass-rim-hi:${g.rim.hi};--zk-glass-rim-side:${g.rim.side};--zk-glass-rim-low:${g.rim.low};--zk-glass-glow:${g.glow};--zk-glass-edge:${g.edge};--zk-glass-shadow:${g.shadow.overlay};--zk-glass-sheet-shadow:${g.contentShadow};--zk-glass-sheen:${g.sheen};--zk-glass-line:${g.line};--zk-glass-ambient:${g.ambientBlobs},${g.ambientBase};}
html[data-zk-glass="off"]{${SOLID}}
@media (prefers-reduced-transparency:reduce){:root:root{${SOLID}}}
@supports not ((backdrop-filter:blur(1px)) or (-webkit-backdrop-filter:blur(1px))){:root:root{${SOLID}}}
${on}:not([data-zk-bg="image"]){background-color:var(--zk-color-bg-layout);background-image:${g.ambientBase};background-attachment:fixed;}
${on}:not([data-zk-bg="image"]) body{background:transparent;}
${on}:not([data-zk-bg="image"]) body::before{content:"";position:fixed;inset:0;z-index:-1;pointer-events:none;background-image:${g.ambientBlobs};}
html[data-zk-glass-tier="immersive"]${on.slice(4)}:not([data-zk-bg="image"]) body::before{animation:zk-ambient-breathe 16s ease-in-out infinite alternate;}
@keyframes zk-ambient-breathe{0%{opacity:.72;transform:none}100%{opacity:1;transform:scale(1.05) translate3d(1%,-1%,0)}}
${on}[data-zk-bg="image"]{--zk-glass-clear-dim:linear-gradient(180deg,color-mix(in srgb,var(--zk-color-bg-layout) 16%,transparent),color-mix(in srgb,var(--zk-color-bg-layout) 6%,transparent));--zk-glass-sheen:none;}
html[data-zk-window="blur"]{--zk-glass-rim:0.45;}
html[data-zk-scrolled="true"]{--zk-glass-depth:1;}
${GLASS_SIZES.map((s) => `${on} :is(${GLASS_HOSTS[s].join(',')}){--zk-glass-blur-self:var(--zk-glass-blur-${s});box-shadow:${g.shadow[s]};}`).join('\n')}
${FILL.map(([sel, color, level]) => `${on} ${sel}{--zk-glass-fill:${mix(color, level)};}`).join('\n')}
${on} ${any}{isolation:isolate;background:transparent;border-color:transparent;transition:box-shadow .3s ease,--zk-glass-lit .45s ease,--zk-glass-press .5s ease,--zk-glass-angle .7s ${ease},--zk-glass-rim .4s ease,transform .5s ${ease};}
:where(${on}) :where(.zk-ai-composer,.ant-popover-container,.ant-picker-panel-container,.ant-drawer-section,.ant-segmented,.ant-message-notice-content,.zk-glass){position:relative;}
${on} .zk-glass::before,${each('::before')}{content:"";position:absolute;inset:0;z-index:-1;border-radius:inherit;pointer-events:none;background-color:var(--zk-glass-fill);background-image:${glow('var(--zk-glass-glow)', '140px + 420px')},var(--zk-glass-clear-dim,none),var(--zk-glass-sheen);box-shadow:inset 0 1px 0 color-mix(in srgb,var(--zk-glass-rim-hi) 60%,transparent);${bf(lens)}}
html:not([data-zk-glass-tier="immersive"]) ${any}::before{--zk-glass-lens:initial;}
${on} .zk-glass::after,${on} ${any}::after{content:"";position:absolute;inset:0;border-radius:inherit;padding:1px;pointer-events:none;background:${ring};${mask}opacity:calc(.9 * var(--zk-glass-rim) * ${k});}
${on} :is(.zk-ai-composer,.zk-glass[data-focus-glow]):focus-within{--zk-glass-rim:1.3;box-shadow:0 0 0 3px color-mix(in srgb,var(--zk-color-primary) 22%,transparent),0 14px 36px -16px color-mix(in srgb,var(--zk-color-primary) 45%,transparent);}
${on} ${any}:focus-within{--zk-glass-rim:1.2;}
${on} :is(.ant-modal-header,.ant-modal-footer,.ant-drawer-header,.ant-drawer-body,.ant-drawer-footer){background:transparent;}
${on} .ant-popover{--antd-arrow-background-color:${mix('bg-elevated', 'menu')};}
${on} :is(.ant-popover .ant-popover-container,.ant-dropdown-menu,.ant-select-dropdown,.ant-picker-dropdown .ant-picker-panel-container){border-radius:var(--zk-radius-panel);}
${on} .zk-glass[aria-busy="true"]{animation:zk-glass-flow 1.8s linear infinite;}
@keyframes zk-glass-flow{0%{--zk-glass-angle:-38deg}100%{--zk-glass-angle:322deg}}
${on} ${enter}{animation:zk-glass-condense .34s ease-out both !important;opacity:1 !important;transform:none !important;}
${on} ${enter} ${overlayKids}{animation:zk-glass-pop .46s ${ease} both;}
${on} ${leave}{animation:zk-glass-dissolve .18s ease-in both !important;opacity:1 !important;pointer-events:none;}
${on} ${enter} ${overlayKids}>*,${on} .ant-select-dropdown:is([class*="-enter"],[class*="-appear"])>*{animation:zk-glass-content .3s ease-out both;}
${on} ${leave} ${overlayKids}>*,${on} .ant-select-dropdown[class*="-leave"]>*{animation:zk-glass-content .14s ease-in reverse both;}
${on} .zk-glass-condense{animation:zk-glass-condense .5s ease-out both,zk-glass-pop .6s ${ease} both;}
@keyframes zk-glass-condense{0%{--zk-glass-k:0}100%{--zk-glass-k:1}}
@keyframes zk-glass-pop{0%{transform:scale(.94)}100%{transform:none}}
@keyframes zk-glass-dissolve{0%{--zk-glass-k:1;transform:none}100%{--zk-glass-k:0;transform:scale(.96)}}
@keyframes zk-glass-content{0%{opacity:0}40%{opacity:0}100%{opacity:1}}
${on} .ant-btn:not(.ant-btn-link){transition:transform .5s ${ease},background-color .2s ease,color .2s ease,border-color .2s ease,box-shadow .25s ease,--zk-glass-lit .4s ease,--zk-glass-press .45s ease;}
${on} :is(.ant-btn:not(.ant-btn-link),.zk-glass[data-pressable])[data-zk-press]{transform:scale(0.965);--zk-glass-press:1;--zk-glass-lit:1;transition-duration:.12s;}
${on} .ant-btn:not(.ant-btn-icon-only):not(.ant-btn-link):not(.ant-btn-text){border-radius:999px;}
${primary},${primary}:is(:hover,:active,:focus-visible){background-color:color-mix(in srgb,var(--zk-color-primary) var(--zk-glass-tint),transparent);background-image:${glow('rgba(255,255,255,.4)', '40px + 200px')},linear-gradient(180deg,rgba(255,255,255,${TINT_SHEEN / 100}),rgba(255,255,255,0) 55%);box-shadow:inset 0 1px 0 rgba(255,255,255,.42),inset 0 -1px 0 rgba(0,0,0,.14),inset 0 0 0 1px rgba(255,255,255,.1),0 6px 16px -8px color-mix(in srgb,var(--zk-color-primary) 70%,transparent);}
${primary}:hover{box-shadow:inset 0 1px 0 rgba(255,255,255,.5),inset 0 -1px 0 rgba(0,0,0,.14),inset 0 0 0 1px rgba(255,255,255,.14),0 10px 22px -10px color-mix(in srgb,var(--zk-color-primary) 80%,transparent);}
${on} .ant-btn-primary.ant-btn-loading{background-image:linear-gradient(105deg,rgba(255,255,255,0) 30%,rgba(255,255,255,.32) 50%,rgba(255,255,255,0) 70%);background-size:220% 100%;animation:zk-glass-sweep 1.4s linear infinite;}
@keyframes zk-glass-sweep{0%{background-position:120% 0}100%{background-position:-120% 0}}
${on} .zk-shell,${on} .zk-shell[data-full="true"]{background:transparent;}
${on} .zk-shell-rail{background:transparent;border-right:0;}
${on} .zk-shell-col{background:color-mix(in srgb,var(--zk-color-bg-container) var(--zk-glass-sheet),transparent);box-shadow:var(--zk-glass-sheet-shadow);}
html[data-zk-scheme="dark"]${on.slice(4)} .zk-shell[data-full="false"] .zk-shell-col{background-color:color-mix(in srgb,var(--zk-color-bg-layout) var(--zk-glass-sheet),transparent);}
${on} .zk-shell[data-full="true"] .zk-shell-col{background:color-mix(in srgb,var(--zk-color-bg-layout) var(--zk-glass-open),transparent);box-shadow:none;}
${on} .zk-shell-pagebar,${on} .zk-shell[data-full="true"] .zk-shell-main-full{background:transparent;}
${on} .zk-shell[data-full="false"] .zk-shell-pagebar{border-bottom-color:transparent;}
${on} .zk-shell[data-full="false"] .zk-shell-pagebar::before{content:"";position:absolute;inset:0 0 -18px;z-index:-1;pointer-events:none;border-radius:inherit;background:color-mix(in srgb,var(--zk-color-bg-container) var(--zk-glass-menu),transparent);${bf('blur(var(--zk-glass-blur-nav)) saturate(var(--zk-glass-saturate))')}-webkit-mask-image:linear-gradient(to bottom,black calc(100% - 18px),transparent);mask-image:linear-gradient(to bottom,black calc(100% - 18px),transparent);}
${on} [data-zk="assistant-scroll"]{-webkit-mask-image:linear-gradient(to bottom,transparent,black 20px,black calc(100% - 20px),transparent);mask-image:linear-gradient(to bottom,transparent,black 20px,black calc(100% - 20px),transparent);}
@media (min-width:900px){
${on} .zk-shell-rail{padding:10px 0 10px 10px;}
${on} .zk-shell-sider{top:10px;height:calc(100dvh - 20px);border-radius:22px;}
${on} .zk-shell-col{margin:10px;border-radius:22px;min-height:calc(100dvh - 20px);}
${on} .zk-shell[data-sider="hidden"] .zk-shell-col{margin-left:10px;}
${on} .zk-shell[data-full="true"] .zk-shell-col{margin:0;border-radius:0;min-height:0;overflow:clip;}
${on} .zk-shell-pagebar{border-radius:22px 22px 0 0;}
${on} .zk-shell[data-full="true"] .zk-shell-pagebar{border-radius:0;}
}
${on} .zk-shell-sider,${on} .zk-shell[data-full="true"] .zk-shell-col{--zk-color-text-tertiary:var(--zk-color-text-secondary);}
${on} :is(.zk-card,.zk-section,.ant-card){background-color:var(--zk-color-bg-container);box-shadow:var(--zk-glass-sheet-shadow);}
${on} .zk-card-interactive:hover{box-shadow:var(--zk-glass-sheet-shadow),0 8px 24px -14px rgba(17,24,39,.22);}
${on} .zk-shell[data-full="true"] :is(.zk-home-tile,.zk-home-step,.zk-home-busy,.zk-ai-thread){background-color:var(--zk-color-bg-container);box-shadow:var(--zk-glass-sheet-shadow);}
${on} .zk-shell[data-full="true"] .zk-home-tile:hover{background-color:color-mix(in srgb,var(--zk-color-primary) 4%,var(--zk-color-bg-container));}
${on} .zk-shell[data-full="true"] .zk-ai-thread{margin-top:var(--zk-space-2);margin-bottom:var(--zk-space-3);padding:var(--zk-space-4) var(--zk-space-5) var(--zk-space-6);border-radius:var(--zk-radius-panel);box-sizing:border-box;}
${on} .zk-ai-composer textarea.ant-input{background:transparent;}
${on} .zk-ai-composer[data-dragging="true"]{--zk-glass-fill:color-mix(in srgb,var(--zk-color-primary) 8%,var(--zk-color-bg-container));}
@media (max-width:599px){${on} .zk-shell[data-full="true"] .zk-ai-thread{padding:var(--zk-space-3) var(--zk-space-3) var(--zk-space-4);}}
@media (prefers-contrast:more){:root:root{${SOLID}}${on} ${any}::after{background:color-mix(in srgb,var(--zk-color-text) 60%,transparent);opacity:1;}${on} ${any}::before{background-image:none;box-shadow:none;}}
@media (prefers-reduced-motion:reduce){${on} :is(.ant-btn,.zk-glass)[data-zk-press]{transform:none;}${on} .zk-glass[aria-busy="true"],${on} .ant-btn-primary.ant-btn-loading,${on} body::before{animation:none;}}
`
}
