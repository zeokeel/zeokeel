// 图表选项构造：把类目数据转换为 ECharts 选项（纯函数，便于测试）。
// 标记规范：细柱、数据端 4px 圆角、2px 折线、8px 标记点、扇区 2px 表面色间隙；两个及以上系列才显示图例。
import type { EChartsCoreOption } from 'echarts/core'

export interface CategorySeries {
  name: string
  /** 与 categories 一一对应；null 表示无数据。 */
  values: (number | null)[]
}

export interface CategoryData {
  categories: string[]
  series: CategorySeries[]
}

export interface Slice {
  name: string
  value: number
}

export type ValueFormatter = (v: number) => string

export interface CommonOptions {
  /** 数值格式（轴标签、提示框）。 */
  valueFormatter?: ValueFormatter
  /** 无障碍描述：写入 ECharts aria（读屏软件读取）。 */
  description?: string
}

export interface BarOptions extends CommonOptions {
  horizontal?: boolean
  stacked?: boolean
}

export interface PieOptions extends CommonOptions {
  /** 图表背景色：扇区之间的间隙颜色。 */
  surface?: string
}

const GRID = { left: 8, right: 16, top: 16, bottom: 8, containLabel: true }

function aria(description?: string) {
  return { enabled: true, ...(description ? { label: { description } } : {}) }
}

function legend(n: number) {
  return { show: n >= 2, type: 'scroll', bottom: 0, icon: 'roundRect', itemWidth: 12, itemHeight: 12 }
}

function tooltipFormatter(f?: ValueFormatter) {
  return f ? { valueFormatter: (v: unknown) => (typeof v === 'number' ? f(v) : String(v ?? '—')) } : {}
}

/** 全部数据都是整数（计数类）时，数值轴最小间隔为 1，避免出现 0.2 个、0.4 个这类刻度（B7）。 */
function allIntegers(d: CategoryData): boolean {
  return d.series.every((s) => s.values.every((v) => v === null || Number.isInteger(v)))
}

function valueAxis(f: ValueFormatter | undefined, integers: boolean) {
  return {
    type: 'value',
    ...(integers ? { minInterval: 1 } : {}),
    ...(f ? { axisLabel: { formatter: (v: number) => f(v) } } : {}),
  }
}

/** 超过该数量的类目按间隔显示标签（首尾必显示），否则全部显示。 */
const MAX_LABELS = 24

/**
 * categoryLabel：类目轴标签。ECharts 默认按空间自动跳过标签（看起来像漏了月份），
 * 这里每个类目都显示（interval 0）；类目较多时倾斜 30° 并截断过长文字；超过 24 个时等间隔抽样，首尾保留。
 */
function categoryLabel(n: number, rotate: boolean) {
  const interval =
    n <= MAX_LABELS
      ? 0
      : (() => {
          const step = Math.ceil(n / (MAX_LABELS / 2))
          return (i: number) => i % step === 0 || i === n - 1
        })()
  return {
    interval,
    hideOverlap: false,
    width: 96,
    overflow: 'truncate',
    ...(rotate && n > 6 ? { rotate: 30 } : {}),
  }
}

function withLegendSpace(n: number) {
  return n >= 2 ? { ...GRID, bottom: 32 } : GRID
}

export function barOption(d: CategoryData, o: BarOptions = {}): EChartsCoreOption {
  const cat = {
    type: 'category',
    data: d.categories,
    axisTick: { show: false },
    axisLabel: categoryLabel(d.categories.length, !o.horizontal),
  }
  const val = valueAxis(o.valueFormatter, allIntegers(d))
  // 只有一个类目时柱子收窄并在柱端标出数值（单值卡片不再是一根孤零零的粗柱）
  const single = d.categories.length === 1
  return {
    aria: aria(o.description),
    grid: withLegendSpace(d.series.length),
    legend: legend(d.series.length),
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' }, ...tooltipFormatter(o.valueFormatter) },
    xAxis: o.horizontal ? val : cat,
    yAxis: o.horizontal ? cat : val,
    series: d.series.map((s) => ({
      type: 'bar',
      name: s.name,
      data: s.values,
      barMaxWidth: 32,
      ...(single
        ? {
            label: {
              show: true,
              position: o.horizontal ? 'right' : 'top',
              ...(o.valueFormatter ? { formatter: (p: { value: number }) => o.valueFormatter?.(p.value) ?? '' } : {}),
            },
          }
        : {}),
      ...(o.stacked ? { stack: 'total' } : {}),
      itemStyle: { borderRadius: o.horizontal ? [0, 4, 4, 0] : [4, 4, 0, 0] },
    })),
  }
}

export function lineOption(d: CategoryData, o: CommonOptions = {}): EChartsCoreOption {
  return {
    aria: aria(o.description),
    grid: withLegendSpace(d.series.length),
    legend: legend(d.series.length),
    tooltip: { trigger: 'axis', axisPointer: { type: 'cross' }, ...tooltipFormatter(o.valueFormatter) },
    xAxis: {
      type: 'category',
      data: d.categories,
      boundaryGap: false,
      axisLabel: categoryLabel(d.categories.length, true),
    },
    yAxis: valueAxis(o.valueFormatter, allIntegers(d)),
    series: d.series.map((s) => ({
      type: 'line',
      name: s.name,
      data: s.values,
      symbol: 'circle',
      symbolSize: 8,
      showSymbol: d.categories.length <= 31,
      connectNulls: false,
      lineStyle: { width: 2 },
    })),
  }
}

export function pieOption(slices: Slice[], o: PieOptions = {}): EChartsCoreOption {
  return {
    aria: aria(o.description),
    legend: legend(slices.length),
    tooltip: { trigger: 'item', ...tooltipFormatter(o.valueFormatter) },
    series: [
      {
        type: 'pie',
        radius: ['45%', '72%'],
        center: ['50%', slices.length >= 2 ? '45%' : '50%'],
        data: slices,
        avoidLabelOverlap: true,
        label: { show: slices.length <= 6, formatter: '{b}' },
        itemStyle: { borderColor: o.surface ?? '#ffffff', borderWidth: 2, borderRadius: 4 },
      },
    ],
  }
}

export interface DescribeOptions {
  format?: ValueFormatter
  locale?: string
}

function punct(locale?: string) {
  const zh = !locale || locale.startsWith('zh')
  return zh ? { colon: '：', item: '，', group: '；' } : { colon: ': ', item: ', ', group: '; ' }
}

const show = (v: number | null, f?: ValueFormatter) => (v === null ? '—' : f ? f(v) : String(v))

/** 类目数据的文字描述（无障碍）：每个系列列出各类目的值。 */
export function describeCategory(d: CategoryData, o: DescribeOptions = {}): string {
  const p = punct(o.locale)
  return d.series
    .map(
      (s) => s.name + p.colon + d.categories.map((c, i) => `${c} ${show(s.values[i] ?? null, o.format)}`).join(p.item),
    )
    .join(p.group)
}

/** 扇区数据的文字描述（无障碍）。 */
export function describeSlices(slices: Slice[], o: DescribeOptions = {}): string {
  return slices.map((s) => `${s.name} ${show(s.value, o.format)}`).join(punct(o.locale).item)
}
