import { describe, expect, it } from 'vitest'
import { type ChartTokens, categoricalPalette, chartTheme, isDarkSurface } from './theme.ts'

const light: ChartTokens = {
  colorText: 'rgba(0,0,0,0.88)',
  colorTextSecondary: 'rgba(0,0,0,0.65)',
  colorTextTertiary: 'rgba(0,0,0,0.45)',
  colorBorder: '#d9d9d9',
  colorBorderSecondary: '#f0f0f0',
  colorBgContainer: '#ffffff',
  colorBgElevated: '#ffffff',
  fontFamily: 'system-ui',
  fontSize: 14,
}
const dark: ChartTokens = {
  ...light,
  colorText: 'rgba(255,255,255,0.85)',
  colorBgContainer: '#141414',
  colorBgElevated: '#1f1f1f',
}

describe('isDarkSurface', () => {
  it('按背景亮度判断明暗', () => {
    expect(isDarkSurface('#ffffff')).toBe(false)
    expect(isDarkSurface('#141414')).toBe(true)
    expect(isDarkSurface('#fff')).toBe(false)
    expect(isDarkSurface('rgb(20, 20, 20)')).toBe(true)
  })
  it('无法解析时按浅色处理', () => {
    expect(isDarkSurface('transparent')).toBe(false)
  })
})

describe('categoricalPalette', () => {
  it('浅色与深色各 8 个固定顺序的颜色，两者不同', () => {
    const l = categoricalPalette(false)
    const d = categoricalPalette(true)
    expect(l).toHaveLength(8)
    expect(d).toHaveLength(8)
    expect(l[0]).toBe('#1677ff')
    expect(d).not.toEqual(l)
  })
  it('返回副本，调用方修改不影响后续结果', () => {
    const l = categoricalPalette(false)
    l[0] = '#000000'
    expect(categoricalPalette(false)[0]).toBe('#1677ff')
  })
})

describe('chartTheme', () => {
  it('文字、坐标轴、网格线跟随 antd token；背景透明', () => {
    const t = chartTheme(light)
    expect(t.backgroundColor).toBe('transparent')
    expect(t.color).toEqual(categoricalPalette(false))
    expect(t.textStyle).toEqual({ color: light.colorText, fontFamily: 'system-ui', fontSize: 12 })
    expect(t.categoryAxis.axisLabel.color).toBe(light.colorTextSecondary)
    expect(t.categoryAxis.axisLine.lineStyle.color).toBe(light.colorBorder)
    expect(t.valueAxis.splitLine.lineStyle.color).toBe(light.colorBorderSecondary)
    expect(t.legend.textStyle.color).toBe(light.colorTextSecondary)
    expect(t.tooltip.backgroundColor).toBe(light.colorBgElevated)
    expect(t.tooltip.textStyle.color).toBe(light.colorText)
  })
  it('深色背景时使用深色调色板', () => {
    expect(chartTheme(dark).color).toEqual(categoricalPalette(true))
  })
  it('饼图扇区标签用主题文字色、不加描边（ECharts 默认深色字 + 白描边，暗色下发虚）', () => {
    expect(chartTheme(dark).pie.label).toEqual({ color: dark.colorText, textBorderWidth: 0 })
  })
})

describe('chartTheme 主色（应用 branding.primaryColor）', () => {
  it('给出 colorPrimary 时作为第一个系列色，其余调色板顺延且不重复', () => {
    const t = chartTheme({ ...light, colorPrimary: '#0F7B6C' })
    expect(t.color[0]).toBe('#0F7B6C')
    expect(t.color).toHaveLength(categoricalPalette(false).length)
    expect(new Set(t.color).size).toBe(t.color.length)
    // 默认首色（蓝）被主色取代
    expect(t.color).not.toContain(categoricalPalette(false)[0])
  })
  it('主色与调色板中的颜色相同（大小写不同）时不重复', () => {
    const p = categoricalPalette(false)
    const t = chartTheme({ ...light, colorPrimary: (p[2] as string).toUpperCase() })
    expect(t.color[0]).toBe((p[2] as string).toUpperCase())
    expect(t.color.map((c) => c.toLowerCase()).filter((c) => c === (p[2] as string).toLowerCase())).toHaveLength(1)
  })
})
