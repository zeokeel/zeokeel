/**
 * 设计 token：控制台与应用站点的唯一来源（规格第 12.10 节）。
 * 业务代码禁止写死颜色、字号、间距；一律从这里（或 CSS 变量 --zk-*、antd 主题 token）取值。
 */

const color = {
  /** 主操作、选中态、链接；应用站点可由 branding.primaryColor 覆盖（仅此一项）。 */
  primary: '#3358D4',
  /** 主按钮与链接的悬停 / 按下态（浅色压暗、深色提亮，文字对比度仍 ≥ 4.5:1）。 */
  primaryHover: '#2848B8',
  primaryActive: '#213C9E',
  success: '#1A7F4B',
  /** 规格原值 #B25E09 在页面背景上对比度 4.32:1，按第 12.10.6 节调深（见第 19 章）。 */
  warning: '#A15C07',
  error: '#C8322F',
  errorHover: '#A92724',
  info: '#3358D4',
  /** 测试版专用标识色：色带、描边；其他场景禁止使用。 */
  envTest: '#D97706',
  envTestBg: '#FFF7E6',
  /** 测试版徽标与提示条中的文字（#D97706 作文字时对比度不足 4.5:1）。 */
  envTestText: '#B45309',
  bgLayout: '#F5F6F8',
  bgContainer: '#FFFFFF',
  /** 浮层（下拉、对话框、抽屉）底色；浅色时同卡片。 */
  bgElevated: '#FFFFFF',
  bgSider: '#FAFBFC',
  /** 悬停、选中等轻量填充。 */
  fillHover: '#F0F2F5',
  /** 导航选中、按下等比悬停略深的中性填充（ADR-352：选中态不用主色大块）。 */
  fillActive: '#E8EBF0',
  /** 模态遮罩（对话框后方的页面压暗层）。 */
  scrim: 'rgba(15, 17, 21, 0.48)',
  primaryBgSubtle: '#EEF2FD',
  border: '#E3E5EA',
  split: '#EDEFF2',
  text: '#1D2129',
  textSecondary: '#4E5669',
  /** 规格原值 #86909C 与白底对比度 3.24:1，按第 12.10.6 节调深（见第 19 章）。 */
  textTertiary: '#697184',
  /**
   * 规格原值 #C2C7D0 在禁用控件底色（fillHover）上只有 1.51:1，禁用按钮的文字几乎看不清；
   * 调深到各背景 ≥ 3:1，仍明显弱于 textTertiary（ADR-042）。
   */
  textDisabled: '#828A99',
  /**
   * 键盘焦点环（outline）。默认与主色相同；branding 主色与背景对比度不足 3:1 时改用 text（见 focusRingColor）。
   * antd 默认用浅色 colorPrimaryBorder（与背景约 1.5:1）画焦点环，主题中已替换（ADR-042）。
   */
  focusRing: '#3358D4',
  /** 主色按钮上的文字。 */
  textOnPrimary: '#FFFFFF',
  /** 终端 / 命令输出块（两种明暗主题都保持深色，语义色对 terminalBg ≥ 4.5:1）。 */
  terminalBg: '#1E2228',
  terminalFg: '#E6E8EB',
  terminalInfo: '#9ECBFF',
  terminalError: '#FF9B94',
  terminalMuted: '#9AA1A9',
} as const

/** StatusTag 的六种可选色（DSL x-zeokeel-ui.colors 只允许这些名字）；fg / bg 对比度均 ≥ 4.5:1。 */
export const STATUS_COLORS = {
  default: { fg: '#4E5669', bg: '#F0F2F5', border: '#E3E5EA' },
  blue: { fg: '#2848B8', bg: '#EEF2FD', border: '#C9D5F7' },
  green: { fg: '#16703F', bg: '#E8F5EE', border: '#BFE3CE' },
  orange: { fg: '#97520A', bg: '#FFF4E5', border: '#F6D9AE' },
  red: { fg: '#B02A27', bg: '#FDEEEE', border: '#F5C9C8' },
  purple: { fg: '#6339B5', bg: '#F3EEFC', border: '#DDD0F6' },
} as const

export type StatusColor = keyof typeof STATUS_COLORS

/** 颜色 token 的形状（浅色与暗色两套取值）。 */
export type ColorTokens = { readonly [K in keyof typeof color]: string }
/** 状态色板的形状。 */
export type StatusPalette = {
  readonly [K in StatusColor]: { readonly fg: string; readonly bg: string; readonly border: string }
}

/**
 * 暗色主题的颜色（第 12.10.1 节、ADR-129）：深灰而非纯黑的分层背景（页面 < 侧栏 < 卡片 < 浮层），
 * 主色提亮以保证文字与链接对比度，主色按钮上用深色文字。全部文字 / 背景组合 ≥ 4.5:1（见 dark.test.tsx）。
 */
const darkColor: ColorTokens = {
  primary: '#7B96F7',
  primaryHover: '#94ABFF',
  primaryActive: '#6B86E8',
  success: '#4CC38A',
  warning: '#E5A13A',
  error: '#F47C78',
  errorHover: '#FF9E9A',
  info: '#7B96F7',
  envTest: '#D97706',
  envTestBg: '#33250F',
  envTestText: '#F5B75A',
  bgLayout: '#0F1115',
  bgContainer: '#171A21',
  bgElevated: '#1E222B',
  bgSider: '#13161C',
  fillHover: '#242833',
  fillActive: '#2C313D',
  scrim: 'rgba(0, 0, 0, 0.58)',
  primaryBgSubtle: '#1D2645',
  border: '#2E333E',
  split: '#252933',
  text: '#E6E8EE',
  textSecondary: '#B4BAC6',
  textTertiary: '#959DAC',
  textDisabled: '#6E7686',
  focusRing: '#7B96F7',
  textOnPrimary: '#0B1020',
  terminalBg: '#1E2228',
  terminalFg: '#E6E8EB',
  terminalInfo: '#9ECBFF',
  terminalError: '#FF9B94',
  terminalMuted: '#9AA1A9',
}

const DARK_STATUS_COLORS: StatusPalette = {
  default: { fg: '#B4BAC6', bg: '#262A33', border: '#363B47' },
  blue: { fg: '#A3B6FF', bg: '#1C2547', border: '#2E3D73' },
  green: { fg: '#74D6A4', bg: '#132F20', border: '#1F4A31' },
  orange: { fg: '#F2BA6B', bg: '#352511', border: '#523A17' },
  red: { fg: '#FF9E9A', bg: '#3A1B1B', border: '#5A2826' },
  purple: { fg: '#C7AEFF', bg: '#2A1F45', border: '#40306A' },
}

const font = {
  family:
    '-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif',
  familyMono: '"SFMono-Regular", Consolas, "Liberation Mono", "Noto Sans Mono CJK SC", monospace',
  /** 字号（px）：xs 辅助说明、compact 表头 / 密集文本、base 正文、md 卡片与分区标题、lg 次级标题、xl 页面标题 / KPI 数值、xxl 问候与大空态。 */
  size: { xs: 12, compact: 13, base: 14, md: 16, lg: 20, xl: 24, xxl: 30 },
  /** 与 size 一一对应的行高（px）。 */
  lineHeight: { xs: 20, compact: 20, base: 22, md: 24, lg: 28, xl: 32, xxl: 38 },
  weight: { regular: 400, medium: 500, semibold: 600 },
} as const

/** 间距刻度（4 的倍数）。 */
const space = { 1: 4, 2: 8, 3: 12, 4: 16, 5: 20, 6: 24, 8: 32, 10: 40, 12: 48, 16: 64 } as const

const layout = {
  pagePadding: 24,
  pagePaddingNarrow: 16,
  cardPadding: 20,
  cardGap: 16,
  formFieldGap: 16,
  formGroupGap: 32,
  formMaxWidth: 720,
  headerHeight: 56,
  siderWidth: 260,
  siderCollapsedWidth: 64,
  /** 详情、表单、设置页。 */
  contentMaxWidth: 1200,
  /** 工作台。 */
  workbenchMaxWidth: 1280,
  tableRowHeight: 44,
  tableRowHeightCompact: 36,
  envBandHeight: 4,
  /** AI 助手侧边面板宽度；宽屏时停靠在右侧，内容区让出同样宽度。 */
  assistantPanelWidth: 520,
} as const

const control = {
  height: 36,
  heightSM: 32,
  heightLG: 40,
  /**
   * 筛选与输入控件的宽度三档（第 12.10.3 节、ADR-480）：sm 短选项下拉（状态、级别、类型）；
   * md 普通下拉、数字与时长输入；lg 搜索框、人员 / 部门选择。页面不再各写 120～280 的数字。
   */
  width: { sm: 140, md: 200, lg: 240 },
} as const

/** 圆角：标签 4、控件 / 芯片 8、卡片 12、浮层与面板 16；full 仅用于头像、状态点与圆形图标按钮。 */
const radius = { tag: 4, control: 8, card: 12, panel: 16, full: 9999 } as const

/** 只有三级阴影；平铺卡片不加阴影，用边框。 */
const shadow = {
  sm: '0 1px 2px rgba(29, 33, 41, 0.06), 0 2px 8px rgba(29, 33, 41, 0.06)',
  md: '0 4px 12px rgba(29, 33, 41, 0.10), 0 1px 3px rgba(29, 33, 41, 0.06)',
  lg: '0 12px 32px rgba(29, 33, 41, 0.14), 0 2px 6px rgba(29, 33, 41, 0.06)',
} as const

const motion = { fast: 150, slow: 240, easing: 'cubic-bezier(0.22, 1, 0.36, 1)' } as const

/** 断点（px）。 */
const breakpoint = {
  narrow: 768,
  wizard: 1024,
  wide: 1200,
  /** AI 助手面板停靠（内容区让出面板宽度后仍有足够空间）的最小视口宽度；更窄时面板为模态抽屉。 */
  assistantDock: 1440,
} as const

/**
 * 登录页左侧品牌区（深色背景、点阵光晕、产品示意插图）的配色，只用于登录页（第 12.12.1 节）。
 * 不进入全局 CSS 变量；插图在深色底上，不受 branding.primaryColor 以外的主题影响。
 */
const brandPanel = {
  bgFrom: '#0A1430',
  bgVia: '#102158',
  bgTo: '#1B3A94',
  glow: 'rgba(96, 132, 255, 0.45)',
  glowEnd: 'rgba(96, 132, 255, 0)',
  dot: 'rgba(255, 255, 255, 0.07)',
  text: '#FFFFFF',
  textSecondary: 'rgba(255, 255, 255, 0.72)',
  textList: 'rgba(255, 255, 255, 0.88)',
  textMuted: 'rgba(255, 255, 255, 0.45)',
  checkBg: 'rgba(255, 255, 255, 0.12)',
  check: '#9DB5FF',
  markInk: '#0E1D4D',
  winFrom: 'rgba(255, 255, 255, 0.10)',
  winTo: 'rgba(255, 255, 255, 0.03)',
  line: 'rgba(255, 255, 255, 0.14)',
  bar: 'rgba(255, 255, 255, 0.22)',
  faint: 'rgba(255, 255, 255, 0.10)',
  strong: 'rgba(255, 255, 255, 0.55)',
  navActive: 'rgba(51, 88, 212, 0.55)',
  shadow: '#020617',
  card: '#FFFFFF',
  cardHeading: '#0F1E4A',
  cardText: '#1E293B',
  cardLine: '#E2E8F0',
  cardMuted: '#CBD5E1',
  cardSubtle: '#94A3B8',
  cardTrack: '#E2E8F5',
  avatar: '#DCE5FF',
  pendingBg: '#FEF3C7',
  pendingFg: '#D97706',
  pills: ['#4ADE80', '#FBBF24', '#93B4FF', '#4ADE80', '#F87171'],
} as const

/** 明暗方案。 */
export type ColorScheme = 'light' | 'dark'

const base = { font, space, layout, control, radius, shadow, motion, breakpoint, brandPanel } as const

export interface Tokens extends Readonly<typeof base> {
  readonly scheme: ColorScheme
  readonly color: ColorTokens
  /** StatusTag 色板（CSS 变量 --zk-status-<色>-fg / bg / border）。 */
  readonly status: StatusPalette
}

export const tokens = { scheme: 'light', color, status: STATUS_COLORS, ...base } as const satisfies Tokens

/** 暗色主题 token：只替换颜色与状态色，其余（字号、间距、尺寸）共用。 */
export const darkTokens: Tokens = { ...tokens, scheme: 'dark', color: darkColor, status: DARK_STATUS_COLORS }

/** 明暗方案对应的 token。 */
export function themeTokens(scheme: ColorScheme): Tokens {
  return scheme === 'dark' ? darkTokens : tokens
}

/** 偏好 theme（light / dark / system）→ 实际方案；system 跟随系统，缺省浅色。 */
export function resolveScheme(pref: string | undefined, systemDark: boolean): ColorScheme {
  if (pref === 'dark') return 'dark'
  if (pref === 'system') return systemDark ? 'dark' : 'light'
  return 'light'
}
