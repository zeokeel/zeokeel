// ECharts 的 React 封装：主题跟随 antd token（切换明暗或主题色时重建实例；主色为第一个系列色）、随容器尺寸自适应、
// 容器为带可访问名称的图像（role="img"），描述文字供读屏软件读取（规格第 12.7 节）。
import { prefersReducedMotion } from '@zeokeel/api-client'
import { theme as antdTheme } from 'antd'
import { type CSSProperties, useEffect, useId, useMemo, useRef, useState } from 'react'
// ECharts 按需加载（第 12.2 节）：只有渲染图表时才下载（约 560 KB），不进入引用渲染器的首屏入口
import type { EChartsCoreOption, EChartsType } from './echarts.ts'
import { chartTheme } from './theme.ts'

export interface ChartProps {
  option: EChartsCoreOption
  /** 可访问名称（通常为图表标题）。 */
  title: string
  /** 可访问描述：图表数据的文字版本。 */
  description?: string
  /** 高度（px），默认 280；宽度随容器。 */
  height?: number
  renderer?: 'canvas' | 'svg'
  /** 界面语言（决定 ECharts 内置文案）。 */
  locale?: string
  onItemClick?: (params: { name: string; seriesName?: string; dataIndex: number }) => void
  style?: CSSProperties
}

const visuallyHidden: CSSProperties = {
  position: 'absolute',
  width: 1,
  height: 1,
  padding: 0,
  margin: -1,
  overflow: 'hidden',
  clip: 'rect(0,0,0,0)',
  whiteSpace: 'nowrap',
  border: 0,
}

export function Chart({
  option,
  title,
  description,
  height = 280,
  renderer = 'canvas',
  locale,
  onItemClick,
  style,
}: ChartProps) {
  const ref = useRef<HTMLDivElement>(null)
  const [chart, setChart] = useState<EChartsType | null>(null)
  const click = useRef(onItemClick)
  useEffect(() => {
    click.current = onItemClick
  })
  const descId = useId()
  const { token } = antdTheme.useToken()
  const {
    colorText,
    colorTextSecondary,
    colorTextTertiary,
    colorBorder,
    colorBorderSecondary,
    colorBgContainer,
    colorBgElevated,
    fontFamily,
    fontSize,
    colorPrimary,
  } = token
  const themeObj = useMemo(
    () =>
      chartTheme({
        colorText,
        colorTextSecondary,
        colorTextTertiary,
        colorBorder,
        colorBorderSecondary,
        colorBgContainer,
        colorBgElevated,
        fontFamily,
        fontSize,
        colorPrimary,
      }),
    [
      colorText,
      colorTextSecondary,
      colorTextTertiary,
      colorBorder,
      colorBorderSecondary,
      colorBgContainer,
      colorBgElevated,
      fontFamily,
      fontSize,
      colorPrimary,
    ],
  )

  useEffect(() => {
    const el = ref.current
    if (!el) return
    let c: EChartsType | undefined
    let ro: ResizeObserver | undefined
    let cancelled = false
    void import('./echarts.ts').then(({ createChart }) => {
      if (cancelled) return
      const chart = createChart(el, themeObj, { renderer, ...(locale ? { locale } : {}) })
      c = chart
      chart.on('click', (p) => {
        const e = p as { name?: unknown; seriesName?: unknown; dataIndex?: unknown }
        click.current?.({
          name: String(e.name ?? ''),
          ...(typeof e.seriesName === 'string' ? { seriesName: e.seriesName } : {}),
          dataIndex: typeof e.dataIndex === 'number' ? e.dataIndex : -1,
        })
      })
      setChart(chart)
      ro = typeof ResizeObserver === 'function' ? new ResizeObserver(() => chart.resize()) : undefined
      ro?.observe(el)
    })
    return () => {
      cancelled = true
      ro?.disconnect()
      c?.dispose()
      setChart(null)
    }
  }, [themeObj, renderer, locale])

  useEffect(() => {
    // 实例随主题、渲染器、语言重建；重建后重新设置选项
    chart?.setOption({ animation: !prefersReducedMotion(), ...option }, { notMerge: true })
  }, [chart, option])

  return (
    <div style={{ position: 'relative', width: '100%', ...style }}>
      <div
        ref={ref}
        role="img"
        aria-label={title}
        {...(description ? { 'aria-describedby': descId } : {})}
        style={{ width: '100%', height }}
      />
      {description && (
        <p id={descId} style={visuallyHidden}>
          {description}
        </p>
      )}
    </div>
  )
}
