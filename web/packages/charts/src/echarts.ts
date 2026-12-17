// ECharts 6 按需引入（规格第 2.3 节、第 12.3.2 节）：只注册仪表盘用到的图表与组件，控制包体积。
import { BarChart, LineChart, PieChart } from 'echarts/charts'
import { AriaComponent, GridComponent, LegendComponent, TooltipComponent } from 'echarts/components'
import { type EChartsCoreOption, type EChartsType, init, use } from 'echarts/core'
import { CanvasRenderer, SVGRenderer } from 'echarts/renderers'

use([
  BarChart,
  LineChart,
  PieChart,
  AriaComponent,
  GridComponent,
  LegendComponent,
  TooltipComponent,
  CanvasRenderer,
  SVGRenderer,
])

export type { EChartsCoreOption, EChartsType }

export interface InitOptions {
  renderer?: 'canvas' | 'svg'
  locale?: string
}

/** 在浏览器中创建图表实例。ECharts 内置文案（aria 自动描述等）按界面语言选择 ZH / EN。 */
export function createChart(dom: HTMLElement, theme: object, o: InitOptions = {}): EChartsType {
  return init(dom, theme, { renderer: o.renderer ?? 'canvas', locale: o.locale?.startsWith('zh') ? 'ZH' : 'EN' })
}

/** 服务端渲染为 SVG 字符串（测试与无 DOM 环境使用）。 */
export function renderToSvg(option: EChartsCoreOption, theme: object, size: { width: number; height: number }): string {
  const chart = init(null, theme, { renderer: 'svg', ssr: true, width: size.width, height: size.height })
  try {
    chart.setOption({ ...option, animation: false })
    return chart.renderToSVGString()
  } finally {
    chart.dispose()
  }
}
