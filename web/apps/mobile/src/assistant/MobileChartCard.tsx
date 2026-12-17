// 手机端图表卡片（ADR-278）：与桌面同一组件（@zeokeel/renderer AssistantChartCard），高度 200、不提供 "复制数据"。
// 由 ChatCards 按需懒加载，图表库不进入手机端首屏。
import { AssistantChartCard, type AssistantChartData } from '@zeokeel/renderer'
import type { ReactNode } from 'react'

export default function MobileChartCard({
  chart,
  app,
  object,
  header,
}: {
  chart: AssistantChartData
  app?: string
  object?: string
  header?: ReactNode
}) {
  return (
    <AssistantChartCard
      chart={chart}
      {...(app ? { app } : {})}
      {...(object ? { object } : {})}
      height={200}
      compact
      header={header}
    />
  )
}
