import { describe, expect, it } from 'vitest'
import { renderToSvg } from './echarts.ts'
import { barOption, lineOption, pieOption } from './options.ts'
import { chartTheme } from './theme.ts'

const theme = chartTheme({
  colorText: '#000',
  colorTextSecondary: '#333',
  colorTextTertiary: '#666',
  colorBorder: '#d9d9d9',
  colorBorderSecondary: '#f0f0f0',
  colorBgContainer: '#ffffff',
  colorBgElevated: '#ffffff',
  fontFamily: 'sans-serif',
  fontSize: 14,
})
const data = { categories: ['甲', '乙'], series: [{ name: '数量', values: [1, 2] }] }

describe('按需引入的 ECharts', () => {
  it('柱状图、折线图、饼图都已注册，可在服务端渲染为 SVG', () => {
    for (const o of [barOption(data), lineOption(data), pieOption([{ name: '甲', value: 1 }])]) {
      const svg = renderToSvg(o, theme, { width: 400, height: 300 })
      expect(svg).toMatch(/^<svg/)
      expect(svg).toContain('<path')
    }
  })
  it('使用主题颜色', () => {
    const svg = renderToSvg(barOption(data), theme, { width: 400, height: 300 })
    expect(svg.toLowerCase()).toContain('#1677ff')
  })
})
