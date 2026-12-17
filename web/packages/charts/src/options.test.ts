import { describe, expect, it } from 'vitest'
import { barOption, type CategoryData, describeCategory, describeSlices, lineOption, pieOption } from './options.ts'

const one: CategoryData = { categories: ['线索', '赢单'], series: [{ name: '数量', values: [3, 5] }] }
const two: CategoryData = {
  categories: ['1月', '2月'],
  series: [
    { name: '甲', values: [1, null] },
    { name: '乙', values: [2, 4] },
  ],
}

// biome-ignore lint/suspicious/noExplicitAny: 测试中检查 ECharts 选项结构
type Any = any

describe('barOption', () => {
  it('类目轴 + 数值轴，每个系列一个 bar，数据端圆角', () => {
    const o: Any = barOption(one)
    expect(o.xAxis.type).toBe('category')
    expect(o.xAxis.data).toEqual(['线索', '赢单'])
    expect(o.yAxis.type).toBe('value')
    expect(o.series).toHaveLength(1)
    expect(o.series[0]).toMatchObject({ type: 'bar', name: '数量', data: [3, 5] })
    expect(o.series[0].itemStyle.borderRadius).toEqual([4, 4, 0, 0])
    expect(o.tooltip.trigger).toBe('axis')
    expect(o.aria.enabled).toBe(true)
  })
  it('单系列不显示图例，多系列显示', () => {
    expect((barOption(one) as Any).legend.show).toBe(false)
    expect((barOption(two) as Any).legend.show).toBe(true)
  })
  it('横向时交换坐标轴', () => {
    const o: Any = barOption(one, { horizontal: true })
    expect(o.yAxis.type).toBe('category')
    expect(o.xAxis.type).toBe('value')
    expect(o.series[0].itemStyle.borderRadius).toEqual([0, 4, 4, 0])
  })
  it('valueFormatter 用于数值轴标签和提示框', () => {
    const f = (v: number) => `${v}元`
    const o: Any = barOption(one, { valueFormatter: f })
    expect(o.yAxis.axisLabel.formatter(3)).toBe('3元')
    expect(o.tooltip.valueFormatter(3)).toBe('3元')
  })
  it('描述文字写入 aria', () => {
    const o: Any = barOption(one, { description: '说明' })
    expect(o.aria.label.description).toBe('说明')
  })
})

describe('整数刻度与单类目（B7，ADR-354）', () => {
  const counts: CategoryData = { categories: ['客户'], series: [{ name: '数量', values: [1] }] }
  it('数据全是整数（计数）时数值轴最小间隔为 1，不出现 0.2、0.4 这类刻度', () => {
    const o = barOption(counts) as { yAxis: { minInterval?: number } }
    expect(o.yAxis.minInterval).toBe(1)
    const l = lineOption({ categories: ['1月', '2月'], series: [{ name: 'n', values: [0, 3] }] }) as {
      yAxis: { minInterval?: number }
    }
    expect(l.yAxis.minInterval).toBe(1)
  })
  it('有小数时不限制刻度', () => {
    const o = barOption({ categories: ['a'], series: [{ name: '金额', values: [1.5] }] }) as {
      yAxis: { minInterval?: number }
    }
    expect(o.yAxis.minInterval).toBeUndefined()
  })
  it('只有一个类目时柱子不超过 40px，并在柱顶显示数值', () => {
    const o = barOption(counts) as { series: Array<{ barMaxWidth: number; label?: { show: boolean } }> }
    expect(o.series[0]?.barMaxWidth).toBeLessThanOrEqual(40)
    expect(o.series[0]?.label?.show).toBe(true)
  })
})

describe('lineOption', () => {
  it('折线 2px、标记 8px、十字准线提示，空值断开', () => {
    const o: Any = lineOption(two)
    expect(o.series).toHaveLength(2)
    expect(o.series[0]).toMatchObject({ type: 'line', name: '甲', data: [1, null], symbolSize: 8, connectNulls: false })
    expect(o.series[0].lineStyle.width).toBe(2)
    expect(o.tooltip.axisPointer.type).toBe('cross')
    expect(o.xAxis.boundaryGap).toBe(false)
  })
})

describe('pieOption', () => {
  it('环形饼图，扇区之间 2px 间隙（描边为表面色）', () => {
    const o: Any = pieOption([{ name: '甲', value: 1 }], { surface: '#fff' })
    expect(o.series[0].type).toBe('pie')
    expect(o.series[0].data).toEqual([{ name: '甲', value: 1 }])
    expect(o.series[0].itemStyle).toMatchObject({ borderColor: '#fff', borderWidth: 2 })
    expect(o.tooltip.trigger).toBe('item')
    expect(o.legend.show).toBe(false)
  })
  it('多于一个扇区显示图例', () => {
    const o: Any = pieOption([
      { name: '甲', value: 1 },
      { name: '乙', value: 2 },
    ])
    expect(o.legend.show).toBe(true)
  })
})

describe('describe*', () => {
  it('类目数据：按系列列出各类目的值', () => {
    expect(describeCategory(one)).toBe('数量：线索 3，赢单 5')
    expect(describeCategory(two, { format: (v) => `${v}个` })).toBe('甲：1月 1个，2月 —；乙：1月 2个，2月 4个')
  })
  it('非中文 locale 使用半角标点', () => {
    expect(describeCategory(one, { locale: 'en-US' })).toBe('数量: 线索 3, 赢单 5')
  })
  it('扇区数据：列出名称和值', () => {
    expect(
      describeSlices([
        { name: '甲', value: 1 },
        { name: '乙', value: 2 },
      ]),
    ).toBe('甲 1，乙 2')
  })
})

describe('类目轴标签不跳过（仪表盘 X 轴每个类目都显示）', () => {
  const many: CategoryData = {
    categories: Array.from({ length: 12 }, (_, i) => `2026-${String(i + 1).padStart(2, '0')}`),
    series: [{ name: '原值', values: Array.from({ length: 12 }, (_, i) => i) }],
  }
  it('柱状图：interval 0；类目多时倾斜并截断过长标签', () => {
    const o: Any = barOption(many)
    expect(o.xAxis.axisLabel.interval).toBe(0)
    expect(o.xAxis.axisLabel.rotate).toBeGreaterThan(0)
    expect(o.xAxis.axisLabel.overflow).toBe('truncate')
    const few: Any = barOption(one)
    expect(few.xAxis.axisLabel.interval).toBe(0)
    expect(few.xAxis.axisLabel.rotate ?? 0).toBe(0)
  })
  it('横向柱状图：类目在 Y 轴，同样不跳过', () => {
    const o: Any = barOption(many, { horizontal: true })
    expect(o.yAxis.axisLabel.interval).toBe(0)
  })
  it('折线图：interval 0', () => {
    const o: Any = lineOption(many)
    expect(o.xAxis.axisLabel.interval).toBe(0)
    expect(o.xAxis.axisLabel.rotate).toBeGreaterThan(0)
  })
  it('类目超过 24 个时按间隔显示（避免重叠），但首尾都在', () => {
    const lots: CategoryData = {
      categories: Array.from({ length: 60 }, (_, i) => `d${i}`),
      series: [{ name: 'x', values: Array.from({ length: 60 }, () => 1) }],
    }
    const o: Any = lineOption(lots)
    expect(typeof o.xAxis.axisLabel.interval).toBe('function')
    expect(o.xAxis.axisLabel.interval(0)).toBe(true)
    expect(o.xAxis.axisLabel.interval(59)).toBe(true)
  })
})
