import type { ColorScheme, Tokens } from './tokens.ts'

/**
 * 液态玻璃材质（第 12.10.7 节，ADR-435、442）：默认主题就是液态玻璃——外壳、浮层与卡片都是半透明玻璃，
 * 叠在柔和的环境光（纯色背景）或背景图之上；表格与对话正文保持接近实底，文字始终清晰（对比度见 glass.test.ts）。
 * 层级靠不透明度与模糊区分，不靠彩色；边缘为 1px 内描边 + 顶部高光 + 内侧底部反光，阴影柔和而深。
 *
 * 不透明度以百分比表示（CSS 变量 --zk-glass-<层>，供 color-mix 使用）。每层的实际值 = max(设计下限, 文字对比度所需)：
 * 文字（正文、次要、辅助、链接）在 "玻璃色叠在其下方最深 / 最浅的颜色上" 的合成色上必须 ≥ 4.5:1（WCAG AA）。
 *
 * 纯色背景（默认）下，页面背后是四个低饱和柔光光斑（AMBIENT，颜色范围 AMBIENT_BOUNDS，见 ADR-442）：
 * 玻璃只有透出这些光才有液态的层次感；各层设计下限在环境光上仍满足文字 ≥ 4.5:1。
 *
 * 敞开区域（open）：AI 首页与对话页不铺内容层，只叠一层很淡的页面色（无模糊），让环境光/背景图清楚地透出来；
 * 输入框、待办数字块、下一步卡、对话正文各自是浮在背景上的玻璃卡片（内容层不透明度）。
 * 侧栏与敞开区域里辅助说明改用次要文字色，所以这两层只需让正文、次要文字、链接达标（surfaceTexts）。
 */
export type GlassSurface = 'shell' | 'sheet' | 'menu' | 'panel' | 'open'
export type GlassLevels = { readonly [K in GlassSurface]: number }

export interface GlassStyle {
  /** 各层不透明度的设计下限（%）。 */
  readonly floor: GlassLevels
  /** 模糊半径（px）；窄屏（< 768）与移动端更小；小玻璃卡用 blurSmall。 */
  readonly blur: number
  readonly blurNarrow: number
  readonly blurSmall: number
  /** 背景透过玻璃时的饱和度（让背景的颜色"活"起来，液态玻璃的关键之一）。 */
  readonly saturate: number
  /** 多层内描边：外圈 1px 冷色线、顶部高光、底部内反光。 */
  readonly edge: string
  /** 顶部 1px 高光色（保留给其它样式引用）。 */
  readonly highlight: string
  /** 外侧 1px 细线（与背景分界）。 */
  readonly line: string
  /** 浮层阴影（柔和而深，带主色微光）与内容层阴影。 */
  readonly shadow: string
  readonly sheetShadow: string
  /** 顶部与左上角的镜面高光（玻璃的"液态"反光）。 */
  readonly sheen: string
  /** 纯色背景下的环境光（若干低饱和柔光光斑 + 底色），见 AMBIENT_BOUNDS。 */
  readonly ambient: string
}

/** 纯色背景（默认）下的环境光：低饱和的柔光光斑 + 微渐变底色（ADR-442）。 */
const AMBIENT_LIGHT =
  'radial-gradient(1100px 720px at 6% 2%,rgba(183,198,255,.28),rgba(183,198,255,0) 62%),' +
  'radial-gradient(920px 620px at 94% 6%,rgba(220,196,255,.28),rgba(220,196,255,0) 60%),' +
  'radial-gradient(1040px 780px at 84% 98%,rgba(176,234,223,.28),rgba(176,234,223,0) 62%),' +
  'radial-gradient(780px 540px at 8% 96%,rgba(255,223,192,.28),rgba(255,223,192,0) 60%),' +
  'linear-gradient(160deg,#F8F9FD 0%,#F3F5FB 55%,#F7F4FA 100%)'
const AMBIENT_DARK =
  'radial-gradient(1100px 720px at 6% 2%,rgba(56,84,190,.30),rgba(56,84,190,0) 60%),' +
  'radial-gradient(920px 620px at 94% 6%,rgba(112,64,190,.28),rgba(112,64,190,0) 58%),' +
  'radial-gradient(1040px 780px at 84% 98%,rgba(26,138,128,.26),rgba(26,138,128,0) 60%),' +
  'radial-gradient(780px 540px at 8% 96%,rgba(168,96,40,.24),rgba(168,96,40,0) 58%),' +
  'linear-gradient(160deg,#0C0F16 0%,#0F1219 55%,#0E1118 100%)'

/**
 * 环境光最暗 / 最亮的颜色（保守界限）：glass.test.ts 用它证明各层设计下限在环境光上仍让文字 ≥ 4.5:1。
 * 与 AMBIENT_LIGHT / AMBIENT_DARK 的光斑（28–30% 叠在底色上）对应。
 */
export const AMBIENT_BOUNDS: Record<ColorScheme, readonly [string, string]> = {
  light: ['#E2E8FC', '#F8F0EA'],
  dark: ['#0F1219', '#3D291E'],
}

export const GLASS: Record<ColorScheme, GlassStyle> = {
  light: {
    floor: { shell: 56, sheet: 64, menu: 92, panel: 94, open: 0 },
    blur: 28,
    blurNarrow: 14,
    blurSmall: 14,
    saturate: 1.5,
    edge: 'inset 0 0 0 1px rgba(255,255,255,.55),inset 0 1.5px 0 rgba(255,255,255,.95),inset 0 -1px 0 rgba(255,255,255,.28),0 0 0 1px rgba(17,24,39,.06)',
    highlight: 'rgba(255,255,255,.95)',
    line: 'rgba(17,24,39,.08)',
    shadow: '0 2px 6px rgba(17,24,39,.05),0 24px 64px -20px rgba(17,24,39,.3),0 10px 28px -14px rgba(51,88,212,.16)',
    sheetShadow: '0 1px 2px rgba(17,24,39,.04),0 18px 48px -18px rgba(17,24,39,.22)',
    sheen:
      'radial-gradient(120% 90% at 8% 0%,rgba(255,255,255,.66),rgba(255,255,255,0) 58%),linear-gradient(180deg,rgba(255,255,255,.4),rgba(255,255,255,0) 46%)',
    ambient: AMBIENT_LIGHT,
  },
  dark: {
    floor: { shell: 50, sheet: 56, menu: 80, panel: 90, open: 0 },
    blur: 28,
    blurNarrow: 14,
    blurSmall: 14,
    saturate: 1.4,
    edge: 'inset 0 0 0 1px rgba(255,255,255,.1),inset 0 1.5px 0 rgba(255,255,255,.2),inset 0 -1px 0 rgba(0,0,0,.4),0 0 0 1px rgba(0,0,0,.5)',
    highlight: 'rgba(255,255,255,.2)',
    line: 'rgba(0,0,0,.5)',
    shadow: '0 2px 10px rgba(0,0,0,.4),0 28px 72px -20px rgba(0,0,0,.74),0 12px 34px -16px rgba(0,0,0,.55)',
    sheetShadow: '0 2px 8px rgba(0,0,0,.35),0 20px 56px -18px rgba(0,0,0,.66)',
    sheen:
      'radial-gradient(120% 90% at 8% 0%,rgba(255,255,255,.13),rgba(255,255,255,0) 55%),linear-gradient(180deg,rgba(255,255,255,.07),rgba(255,255,255,0) 42%)',
    ambient: AMBIENT_DARK,
  },
}

const levelVars = (f: GlassLevels, suffix = '%') =>
  Object.entries(f)
    .map(([k, v]) => `--zk-glass-${k}:${v}${suffix};`)
    .join('')
const SOLID = `${levelVars({ shell: 100, sheet: 100, menu: 100, panel: 100, open: 100 }, '% !important')}--zk-glass-card:100% !important;--zk-glass-input:100% !important;--zk-glass-sheen:none !important;--zk-glass-ambient:none !important;`

/**
 * 玻璃样式（随主题注入，进首屏）：
 * - <html data-zk-glass="on|off">：on 时整套外壳、卡片、浮层与输入框都是液态玻璃（纯色背景时叠在环境光上；
 *   有背景图时叠在背景层上，见 appearance.css / ShellBackdrop）；off（本人选择减少透明度、系统减少透明度、
 *   浏览器不支持 backdrop-filter、低性能设备）时各层 100% 实底、无环境光、外壳回到实色布局。
 * - 玻璃外壳的样式也在这里（不再只在有背景图时生效，ADR-442）：侧栏与内容层是四周留 10px 的浮动圆角玻璃板
 *   （宽 ≥ 900）；AI 首页与对话页（data-full）不铺内容层，输入框、待办数字块、下一步卡与对话正文是玻璃卡片。
 * - 浮层（下拉、气泡、选择框、日期面板、对话框、抽屉、通知、全局提示）用 panel / menu 层。
 */
export function glassCss(t: Tokens): string {
  const g = GLASS[t.scheme]
  const f = g.floor
  const mix = (color: string, level: string) =>
    `color-mix(in srgb,var(--zk-color-${color}) var(--zk-glass-${level}),transparent)`
  const filter = 'blur(var(--zk-glass-blur)) saturate(var(--zk-glass-saturate))'
  const bf = `-webkit-backdrop-filter:${filter};backdrop-filter:${filter};`
  const on = 'html[data-zk-glass="on"]'
  const menus =
    '.ant-dropdown-menu,.ant-dropdown .ant-dropdown-menu-sub,.ant-select-dropdown,.ant-popover .ant-popover-inner,.ant-picker-dropdown .ant-picker-panel-container,.ant-cascader-dropdown,.ant-tree-select-dropdown,.ant-mentions-dropdown'
  const panels =
    '.ant-modal .ant-modal-content,.ant-drawer .ant-drawer-content,.ant-notification-notice,.ant-message-notice-content'
  return `
:root{${levelVars(f)}--zk-glass-blur:${g.blur}px;--zk-glass-blur-sm:${g.blurSmall}px;--zk-glass-saturate:${g.saturate};--zk-glass-card:84%;--zk-glass-input:78%;--zk-glass-edge:${g.edge};--zk-glass-shadow:${g.shadow};--zk-glass-sheet-shadow:${g.sheetShadow};--zk-glass-sheen:${g.sheen};--zk-glass-line:${g.line};--zk-glass-ambient:${g.ambient};}
@media (max-width:${t.breakpoint.narrow - 1}px){:root{--zk-glass-blur:${g.blurNarrow}px;--zk-glass-blur-sm:10px;}}
html[data-zk-glass="off"]{${SOLID}}
@media (prefers-reduced-transparency:reduce){:root:root{${SOLID}}}
@supports not ((backdrop-filter:blur(1px)) or (-webkit-backdrop-filter:blur(1px))){:root:root{${SOLID}}}
${on}:not([data-zk-bg="image"]),${on}:not([data-zk-bg="image"]) body{background-color:var(--zk-color-bg-layout);background-image:var(--zk-glass-ambient);background-size:160% 160%;background-attachment:fixed;animation:zk-ambient-drift 28s ease-in-out infinite alternate;}
@keyframes zk-ambient-drift{0%{background-position:0% 0%,100% 0%,100% 100%,0% 100%,50% 50%}100%{background-position:8% 6%,92% 4%,96% 94%,4% 96%,50% 50%}}
${on} :is(${menus}){background:${mix('bg-elevated', 'menu')};background-image:var(--zk-glass-sheen);${bf}box-shadow:var(--zk-glass-edge),var(--zk-glass-shadow);}
${on} :is(${panels}){background:${mix('bg-elevated', 'panel')};background-image:var(--zk-glass-sheen);${bf}box-shadow:var(--zk-glass-edge),var(--zk-glass-shadow);}
${on} .ant-drawer .ant-drawer-header{background:transparent;}
${on} .ant-popover .ant-popover-inner,${on} :is(.ant-dropdown-menu,.ant-select-dropdown),${on} .ant-picker-dropdown .ant-picker-panel-container{border-radius:var(--zk-radius-panel);}
${on} .zk-shell,${on} .zk-shell[data-full="true"]{background:transparent;}
${on} .zk-shell-rail{background:transparent;border-right:0;}
${on} .zk-shell-sider{background:${mix('bg-sider', 'shell')};background-image:var(--zk-glass-sheen);${bf}box-shadow:var(--zk-glass-edge),var(--zk-glass-sheet-shadow);}
${on} .zk-shell-col{background:${mix('bg-container', 'sheet')};background-image:var(--zk-glass-sheen);${bf}box-shadow:var(--zk-glass-edge),var(--zk-glass-sheet-shadow);}
${on} .zk-shell-pagebar{background:${mix('bg-container', 'menu')};background-image:var(--zk-glass-sheen);${bf}}
${on} .zk-shell[data-full="true"] .zk-shell-pagebar,${on} .zk-shell-main-full{background:transparent;}
${on} .zk-shell[data-full="true"] .zk-shell-col{background:color-mix(in srgb,var(--zk-color-bg-layout) var(--zk-glass-open),transparent);box-shadow:none;-webkit-backdrop-filter:none;backdrop-filter:none;}
@media (min-width:900px){
${on} .zk-shell-rail{padding:10px 0 10px 10px;}
${on} .zk-shell-sider{top:10px;height:calc(100dvh - 20px);border-radius:22px;box-shadow:var(--zk-glass-edge),var(--zk-glass-shadow);}
${on} .zk-shell-col{margin:10px;border-radius:22px;min-height:calc(100dvh - 20px);}
${on} .zk-shell[data-sider="hidden"] .zk-shell-col{margin-left:10px;}
${on} .zk-shell[data-full="true"] .zk-shell-col{margin:0;border-radius:0;min-height:0;box-shadow:none;overflow:clip;}
${on} .zk-shell-pagebar{border-radius:22px 22px 0 0;}
${on} .zk-shell[data-full="true"] .zk-shell-pagebar{border-radius:0;}
}
${on} .zk-shell-sider,${on} .zk-shell[data-full="true"] .zk-shell-col{--zk-color-text-tertiary:var(--zk-color-text-secondary);}
html[data-zk-scheme="dark"]${on} .zk-shell[data-full="false"] .zk-shell-col{background-color:color-mix(in srgb,var(--zk-color-bg-layout) var(--zk-glass-sheet),transparent);}
${on} :is(.zk-card,.zk-section,.ant-card){background-color:${mix('bg-container', 'card')};background-image:var(--zk-glass-sheen);border-color:transparent;box-shadow:var(--zk-glass-edge),var(--zk-glass-sheet-shadow);-webkit-backdrop-filter:blur(var(--zk-glass-blur-sm)) saturate(var(--zk-glass-saturate));backdrop-filter:blur(var(--zk-glass-blur-sm)) saturate(var(--zk-glass-saturate));}
${on} :is(.zk-card,.zk-section,.ant-card) :is(.zk-card,.zk-section,.ant-card),${on} .ant-modal :is(.zk-card,.zk-section,.ant-card){background-image:none;-webkit-backdrop-filter:none;backdrop-filter:none;box-shadow:none;}
${on} .zk-card-interactive:hover{box-shadow:var(--zk-glass-edge),var(--zk-glass-shadow);}
${on} .zk-shell[data-full="true"] :is(.zk-home-tile,.zk-home-step,.zk-home-busy,.ant-segmented,.zk-ai-thread,.zk-ai-composer){background-color:${mix('bg-container', 'sheet')};background-image:var(--zk-glass-sheen);box-shadow:var(--zk-glass-edge),var(--zk-glass-sheet-shadow);-webkit-backdrop-filter:blur(var(--zk-glass-blur-sm)) saturate(var(--zk-glass-saturate));backdrop-filter:blur(var(--zk-glass-blur-sm)) saturate(var(--zk-glass-saturate));}
${on} .zk-shell[data-full="true"] .zk-home-tile:hover{background-color:${mix('bg-container', 'panel')};}
${on} .zk-shell[data-full="true"] .zk-ai-composer{background-color:${mix('bg-container', 'card')};border-color:transparent;}
${on} .zk-shell[data-full="true"] .zk-ai-composer textarea.ant-input{background:transparent;}
${on} .zk-shell[data-full="true"] .zk-ai-composer:focus-within{border-color:color-mix(in srgb,var(--zk-color-primary) 60%,transparent);box-shadow:var(--zk-glass-edge),var(--zk-glass-shadow);}
${on} .zk-shell[data-full="true"] .zk-ai-thread{margin-top:var(--zk-space-2);margin-bottom:var(--zk-space-3);padding:var(--zk-space-4) var(--zk-space-5) var(--zk-space-6);border-radius:var(--zk-radius-panel);box-sizing:border-box;}
${on} :is(.ant-input:not([type=checkbox]):not([type=radio]),.ant-input-affix-wrapper,.ant-input-number,.ant-input-number-affix-wrapper,.ant-select:not(.ant-select-customize-input) .ant-select-selector,.ant-picker,.ant-input-outlined){background-color:${mix('bg-container', 'input')};}
${on} .ant-btn:not(.ant-btn-icon-only):not(.ant-btn-link):not(.ant-btn-text){border-radius:999px;}
${on} .ant-btn-primary:not(:disabled){background-image:linear-gradient(180deg,rgba(255,255,255,.28),rgba(255,255,255,0) 54%),linear-gradient(180deg,rgba(255,255,255,0) 62%,rgba(0,0,0,.1));box-shadow:inset 0 1px 0 rgba(255,255,255,.42),inset 0 -1px 0 rgba(0,0,0,.16),0 8px 18px -10px color-mix(in srgb,var(--zk-color-primary) 72%,transparent);}
${on} .ant-btn-default:not(:disabled):not(.ant-btn-dangerous){background-color:${mix('bg-container', 'menu')};background-image:var(--zk-glass-sheen);-webkit-backdrop-filter:blur(var(--zk-glass-blur-sm)) saturate(var(--zk-glass-saturate));backdrop-filter:blur(var(--zk-glass-blur-sm)) saturate(var(--zk-glass-saturate));box-shadow:var(--zk-glass-edge),0 1px 2px rgba(17,24,39,.06);}
${on} .ant-segmented{background-color:${mix('bg-container', 'menu')};background-image:var(--zk-glass-sheen);box-shadow:var(--zk-glass-edge),0 2px 8px -4px rgba(17,24,39,.12);}
@media (max-width:599px){${on} .zk-shell[data-full="true"] .zk-ai-thread{padding:var(--zk-space-3) var(--zk-space-3) var(--zk-space-4);}}
`
}
