import { type ThemeConfig, theme } from 'antd'
import { contrastRatio, liftToContrast, mixHex, parseHex } from './contrast.ts'
import type { Tokens } from './tokens.ts'

/** 应用站点可覆盖的外观（第 5.4 节 branding；主题只使用 primaryColor）。 */
export interface BrandingTheme {
  primaryColor?: string | null
}

/** 暗色主题数量徽标底色（白字 ≥ 4.5:1，不刺眼）。 */
const BADGE_RED = '#C8322F'

const HEX = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i

/**
 * 生效的主色：合法的 branding.primaryColor，否则为 token 主色。
 * 暗色主题下 branding 主色与卡片底色对比度不足 4.5:1 时向白色提亮（文字、链接、选中态都用主色，ADR-129）。
 */
export function effectivePrimary(t: Tokens, branding?: BrandingTheme | null): string {
  const p = branding?.primaryColor
  if (!p || !HEX.test(p)) return t.color.primary
  return t.scheme === 'dark' ? liftToContrast(p, t.color.bgContainer, 4.6) : p
}

/**
 * antd darkAlgorithm 实际呈现的主色 / 链接色：@ant-design/colors 的暗色色阶把 seed 与 #141414 按 85% 混合后作为第 6 档
 * （antd 6.7 的 generateColorPalettes：colorPrimary / colorLink / colorInfo 都取这一档）。若直接把已经提亮到
 * ≥ 4.5:1 的品牌主色当 seed 传给 antd，它会被再压暗一次（#6682DF → #5A72C1，对比度 3.8:1，第八轮审计发现）。
 */
export function antdDarkPrimary(seed: string): string {
  return mixHex('#141414', seed, 0.85)
}

/**
 * 暗色下给 antd 的主色 seed：antd 生成出来的 colorPrimary（antdDarkPrimary(seed)）对卡片底色必须 ≥ min（4.5:1）。
 * 先按 85% 反推 seed；反推不中（通道越界、取整误差）时向白色小步提亮直到达标。
 */
export function antdDarkSeed(visible: string, bg: string, min = 4.5): string {
  const hex2 = (v: number) =>
    Math.round(Math.min(255, Math.max(0, v)))
      .toString(16)
      .padStart(2, '0')
  const f = parseHex(visible)
  const inv = (v: number) => (v - 0.15 * 0x14) / 0.85
  let seed = `#${f.map((v) => hex2(inv(v))).join('')}`.toUpperCase()
  for (let i = 0; i < 40 && contrastRatio(antdDarkPrimary(seed), bg) < min; i++) {
    seed = mixHex(seed, '#FFFFFF', 0.05)
  }
  return seed
}

/** 主色按钮上的文字色：主色与白色对比度 < 3:1 时改为 colorText（第 12.10.1 节）。 */
export function onPrimaryText(t: Tokens, primary: string): string {
  return contrastRatio(primary, t.color.textOnPrimary) < 3 ? t.color.text : t.color.textOnPrimary
}

/**
 * 键盘焦点环颜色：主色与页面各背景对比度都 ≥ 3:1 时用主色，否则用 colorText（WCAG 1.4.11，ADR-042）。
 */
export function focusRingColor(t: Tokens, primary: string): string {
  const c = t.color
  const ok = [c.bgContainer, c.bgLayout, c.bgSider, c.fillHover].every((bg) => contrastRatio(primary, bg) >= 3)
  return ok ? primary : c.text
}

/** antd 6 ConfigProvider 的 theme（第 12.10 节）。branding 只替换主色。 */
export interface ThemeOptions {
  /** 紧凑密度：控件高 32、表格行高 36（第 12.10.3 节）。 */
  density?: 'default' | 'compact'
}

export function antdTheme(t: Tokens, branding?: BrandingTheme | null, opts: ThemeOptions = {}): ThemeConfig {
  const c = t.color
  const compact = opts.density === 'compact'
  const rowHeight = compact ? t.layout.tableRowHeightCompact : t.layout.tableRowHeight
  const primary = effectivePrimary(t, branding)
  // 暗色下品牌主色要反推 antd 的 seed：antd 会把 seed 再与 #141414 混合一次（antdDarkPrimary），
  // 否则实际链接/按钮色比 --zk-color-primary 暗、对比度不达标（第八轮审计：业务应用站点深色 3.8:1）。
  const brandDark = t.scheme === 'dark' && !!branding?.primaryColor && HEX.test(branding.primaryColor)
  const seed = brandDark ? antdDarkSeed(primary, c.bgContainer) : primary
  // 悬停 / 按下态：默认取设计 token；应用站点的品牌主色按同一方向派生（浅色压暗、深色提亮），
  // 避免硬套默认蓝色悬停色（ADR-553）。
  const branded = !!branding?.primaryColor && HEX.test(branding.primaryColor)
  const primaryHover = branded ? mixHex(primary, t.scheme === 'dark' ? '#FFFFFF' : '#000000', 0.2) : c.primaryHover
  const primaryActive = branded ? mixHex(primary, '#000000', 0.18) : c.primaryActive
  const f = t.font
  const focus = focusRingColor(t, primary)
  return {
    ...(t.scheme === 'dark' ? { algorithm: theme.darkAlgorithm } : {}),
    cssVar: { prefix: 'ant' },
    hashed: false,
    token: {
      colorPrimary: seed,
      colorLink: seed,
      colorInfo: seed,
      colorPrimaryHover: primaryHover,
      colorPrimaryActive: primaryActive,
      colorLinkHover: primaryHover,
      colorLinkActive: primaryActive,
      colorErrorHover: c.errorHover,
      // antd 的焦点 outline 一律取 colorPrimaryBorder（默认是主色的浅色阶，与背景约 1.5:1）：改为焦点环色
      colorPrimaryBorder: focus,
      // 输入框、选择框聚焦时的外描边：1px 焦点环色，与主色边框合计 2px
      controlOutline: focus,
      controlOutlineWidth: 1,
      colorSuccess: c.success,
      colorWarning: c.warning,
      colorError: c.error,
      colorBgLayout: c.bgLayout,
      colorBgContainer: c.bgContainer,
      colorBgElevated: c.bgElevated,
      colorBorder: c.border,
      colorBorderSecondary: c.split,
      colorSplit: c.split,
      colorText: c.text,
      colorTextHeading: c.text,
      colorTextSecondary: c.textSecondary,
      colorTextTertiary: c.textTertiary,
      colorTextDescription: c.textTertiary,
      colorTextQuaternary: c.textDisabled,
      colorTextPlaceholder: c.textTertiary,
      colorTextDisabled: c.textDisabled,
      colorFillTertiary: c.fillHover,
      fontFamily: f.family,
      fontFamilyCode: f.familyMono,
      fontSize: f.size.base,
      fontSizeSM: f.size.xs,
      fontSizeLG: f.size.md,
      fontSizeHeading1: f.size.xxl,
      fontSizeHeading2: f.size.xl,
      fontSizeHeading3: f.size.lg,
      fontSizeHeading4: f.size.md,
      fontSizeHeading5: f.size.base,
      fontWeightStrong: f.weight.semibold,
      lineHeight: f.lineHeight.base / f.size.base,
      controlHeight: compact ? t.control.heightSM : t.control.height,
      controlHeightSM: t.control.heightSM,
      controlHeightLG: t.control.heightLG,
      borderRadius: t.radius.control,
      borderRadiusSM: t.radius.tag,
      borderRadiusXS: t.radius.tag,
      borderRadiusLG: t.radius.card,
      boxShadow: t.shadow.md,
      boxShadowSecondary: t.shadow.md,
      boxShadowTertiary: t.shadow.sm,
      motionDurationFast: `${t.motion.fast / 1000}s`,
      motionDurationMid: `${t.motion.fast / 1000}s`,
      motionDurationSlow: `${t.motion.slow / 1000}s`,
      motionEaseOut: t.motion.easing,
      wireframe: false,
    },
    components: {
      Layout: {
        headerBg: c.bgContainer,
        headerHeight: t.layout.headerHeight,
        headerPadding: `0 ${t.space[5]}px`,
        headerColor: c.text,
        siderBg: c.bgSider,
        lightSiderBg: c.bgSider,
        bodyBg: c.bgLayout,
        triggerBg: c.bgSider,
        triggerColor: c.textSecondary,
        lightTriggerBg: c.bgSider,
        lightTriggerColor: c.textSecondary,
      },
      Menu: {
        itemBg: 'transparent',
        subMenuItemBg: 'transparent',
        itemColor: c.textSecondary,
        itemHoverColor: c.text,
        itemHoverBg: c.fillHover,
        // 选中态中性灰底 + 正文色（ADR-352），与 AI 工作台侧栏一致
        itemSelectedBg: c.fillActive,
        itemSelectedColor: c.text,
        itemActiveBg: c.fillHover,
        itemHeight: t.control.heightSM + 2,
        itemBorderRadius: t.radius.control,
        itemMarginInline: t.space[2],
        itemMarginBlock: 2,
        groupTitleColor: c.textTertiary,
        groupTitleFontSize: f.size.xs,
        activeBarBorderWidth: 0,
        iconSize: f.size.md,
        collapsedIconSize: f.size.md,
      },
      Button: {
        primaryColor: onPrimaryText(t, primary),
        // 危险主按钮的文字：与主色按钮同一套 "按钮上的文字色"（暗色主题的浅红底上用深色字，白字只有约 2.6:1）
        dangerColor: c.textOnPrimary,
        fontWeight: f.weight.medium,
        defaultShadow: 'none',
        primaryShadow: 'none',
        dangerShadow: 'none',
        paddingInline: t.space[4] - 1,
      },
      Card: {
        paddingLG: t.layout.cardPadding,
        headerFontSize: f.size.md,
        headerHeight: 52,
        boxShadowTertiary: 'none',
      },
      Table: {
        headerBg: c.bgSider,
        headerColor: c.textSecondary,
        headerSplitColor: 'transparent',
        cellPaddingBlock: (rowHeight - f.lineHeight.base) / 2,
        cellPaddingBlockSM: (t.layout.tableRowHeightCompact - f.lineHeight.base) / 2,
        rowHoverBg: c.bgSider,
        borderColor: c.split,
      },
      Tag: { defaultBg: c.fillHover, defaultColor: c.textSecondary },
      Modal: { borderRadiusLG: t.radius.panel, titleFontSize: f.size.md },
      Drawer: { borderRadiusLG: t.radius.panel },
      Form: {
        verticalLabelPadding: `0 0 ${t.space[2]}px`,
        itemMarginBottom: t.layout.formFieldGap,
        labelColor: c.text,
      },
      Select: { optionSelectedBg: c.primaryBgSubtle },
      Tabs: { horizontalItemGutter: t.space[6], titleFontSize: f.size.base },
      // 步骤序号在进度圆底上的文字：暗色主题主色是浅色、白字只有约 3.6:1，改用 onPrimaryText（深色字）
      Steps: { titleLineHeight: f.lineHeight.base, colorTextLightSolid: onPrimaryText(t, primary) },
      Typography: { titleMarginBottom: 0, titleMarginTop: 0 },
      Segmented: { itemSelectedBg: c.bgContainer, trackBg: c.fillHover },
      // 数量徽标白字：暗色主题的 error（浅红）与白字对比不足，改用深一档的红（ADR-352）
      Badge: { dotSize: 8, colorError: contrastRatio('#FFFFFF', c.error) >= 4.5 ? c.error : BADGE_RED },
      Dropdown: { controlItemBgHover: c.fillHover, paddingBlock: 6 },
      Breadcrumb: { linkColor: c.textTertiary, separatorColor: c.textDisabled, lastItemColor: c.textSecondary },
    },
  }
}
