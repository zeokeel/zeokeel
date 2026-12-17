// ECharts 主题：跟随 antd 6 的设计 token（规格第 12.3.2 节、第 12.7 节）。
// 分类调色板取自 antd 预设色板，按明暗分别选取色阶，已用色觉缺陷分离度与亮度带校验（见报告）。

/** 生成主题需要的 antd token 子集（theme.useToken().token 满足此结构）。 */
export interface ChartTokens {
  colorText: string
  colorTextSecondary: string
  colorTextTertiary: string
  colorBorder: string
  colorBorderSecondary: string
  colorBgContainer: string
  colorBgElevated: string
  fontFamily: string
  fontSize: number
  /** 主色（应用站点为 branding.primaryColor）：作为第一个系列色，使图表与应用主色一致。 */
  colorPrimary?: string
}

// 固定顺序，不循环生成新色：第 9 个及以后的系列由调用方合并为"其他"。
// 浅色：blue6 orange7 cyan7 purple6 green7 magenta7 gold7 geekblue6
const LIGHT = ['#1677ff', '#d46b08', '#08979c', '#722ed1', '#389e0d', '#c41d7f', '#d48806', '#2f54eb']
// 深色：blue5 orange7 cyan7 purple5 green7 magenta5 gold7 geekblue5
const DARK = ['#4096ff', '#d46b08', '#08979c', '#9254de', '#389e0d', '#f759ab', '#d48806', '#597ef7']

/** 分类调色板的容量。 */
export const PALETTE_SIZE = LIGHT.length

export function categoricalPalette(dark: boolean): string[] {
  return [...(dark ? DARK : LIGHT)]
}

function parseColor(c: string): [number, number, number] | undefined {
  const s = c.trim().toLowerCase()
  const hex = /^#([0-9a-f]{3}|[0-9a-f]{6})$/.exec(s)
  if (hex?.[1]) {
    const h = hex[1].length === 3 ? [...hex[1]].map((x) => x + x).join('') : hex[1]
    return [0, 2, 4].map((i) => Number.parseInt(h.slice(i, i + 2), 16)) as [number, number, number]
  }
  const rgb = /^rgba?\(\s*(\d+)[\s,]+(\d+)[\s,]+(\d+)/.exec(s)
  if (rgb) return [Number(rgb[1]), Number(rgb[2]), Number(rgb[3])]
  return undefined
}

/** 背景色的相对亮度低于 0.5 时视为深色主题；无法解析时按浅色处理。 */
export function isDarkSurface(color: string): boolean {
  const rgb = parseColor(color)
  if (!rgb) return false
  const [r, g, b] = rgb.map((v) => {
    const x = v / 255
    return x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4
  }) as [number, number, number]
  return 0.2126 * r + 0.7152 * g + 0.0722 * b < 0.18
}

/**
 * seriesPalette：分类调色板，主色排在第一位。主色已在调色板中时移到首位，否则取代默认首色（蓝）；
 * 容量不变，不产生重复色。
 */
export function seriesPalette(dark: boolean, primary?: string): string[] {
  const base = categoricalPalette(dark)
  if (!primary || !parseColor(primary)) return base
  const key = primary.trim().toLowerCase()
  const rest = base.filter((c) => c.toLowerCase() !== key)
  return [primary, ...(rest.length === base.length ? rest.slice(1) : rest)]
}

/** chartTheme 由 antd token 生成 ECharts 主题对象：文字用文字 token，网格与坐标轴弱化，背景透明。 */
export function chartTheme(t: ChartTokens) {
  const axis = (splitLine: boolean) => ({
    axisLine: { show: !splitLine, lineStyle: { color: t.colorBorder } },
    axisTick: { show: false, lineStyle: { color: t.colorBorder } },
    axisLabel: { color: t.colorTextSecondary },
    splitLine: { show: splitLine, lineStyle: { color: t.colorBorderSecondary, width: 1 } },
    nameTextStyle: { color: t.colorTextSecondary },
  })
  return {
    color: seriesPalette(isDarkSurface(t.colorBgContainer), t.colorPrimary),
    backgroundColor: 'transparent',
    textStyle: { color: t.colorText, fontFamily: t.fontFamily, fontSize: 12 },
    title: { textStyle: { color: t.colorText }, subtextStyle: { color: t.colorTextSecondary } },
    legend: { textStyle: { color: t.colorTextSecondary }, inactiveColor: t.colorTextTertiary },
    tooltip: {
      backgroundColor: t.colorBgElevated,
      borderColor: t.colorBorderSecondary,
      textStyle: { color: t.colorText, fontFamily: t.fontFamily },
    },
    // 饼图扇区标签：ECharts 默认深色字 + 白描边，不跟随主题文字色（暗色下发虚），这里显式指定
    pie: { label: { color: t.colorText, textBorderWidth: 0 } },
    categoryAxis: axis(false),
    valueAxis: axis(true),
    timeAxis: axis(false),
  }
}

export type ChartTheme = ReturnType<typeof chartTheme>
