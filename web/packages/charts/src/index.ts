export { Chart, type ChartProps } from './Chart.tsx'
// 只导出类型：echarts.ts 在模块顶层注册 ECharts 组件（有副作用），静态导出会把 ECharts 打进每个引用本包的入口；
// Chart 在挂载时动态加载它（第 12.2 节）。服务端渲染 renderToSvg 直接从 ./echarts.ts 引用（测试）。
export type { EChartsCoreOption, EChartsType, InitOptions } from './echarts.ts'
export {
  type BarOptions,
  barOption,
  type CategoryData,
  type CategorySeries,
  type CommonOptions,
  type DescribeOptions,
  describeCategory,
  describeSlices,
  lineOption,
  type PieOptions,
  pieOption,
  type Slice,
  type ValueFormatter,
} from './options.ts'
export {
  type ChartTheme,
  type ChartTokens,
  categoricalPalette,
  chartTheme,
  isDarkSurface,
  PALETTE_SIZE,
  seriesPalette,
} from './theme.ts'
