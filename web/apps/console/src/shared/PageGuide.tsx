// 个人设置中 AI 连接页的首屏说明（第 12.11.5 节，ADR-236）："这是什么、我需要做什么"，技术细节折叠在 "给技术人员" 中。
import { cssVar, px, tokens } from '@zeokeel/ui'
import { Collapse, Typography } from 'antd'
import type { CSSProperties, ReactNode } from 'react'

export interface PageGuideText {
  /** 小标题 "这是什么"。 */
  whatLabel: string
  what: ReactNode
  /** 小标题 "我需要做什么"。 */
  todoLabel: string
  todo: ReactNode
}

/** 首屏说明块：两行业务说明。 */
export function PageGuide({ text, style }: { text: PageGuideText; style?: CSSProperties }) {
  return (
    <div
      data-zk="page-guide"
      style={{
        display: 'grid',
        gridTemplateColumns: 'auto 1fr',
        columnGap: tokens.space[3],
        rowGap: tokens.space[1],
        padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
        borderRadius: tokens.radius.card,
        background: cssVar('color.fillHover'),
        ...style,
      }}
    >
      <Typography.Text strong>{text.whatLabel}</Typography.Text>
      <Typography.Text>{text.what}</Typography.Text>
      <Typography.Text strong>{text.todoLabel}</Typography.Text>
      <Typography.Text data-zk="page-guide-todo">{text.todo}</Typography.Text>
    </div>
  )
}

/** "给技术人员" 折叠区：默认收起；内容预先渲染（便于复制与检索），只是隐藏。 */
export function ForTechnicians({ label, children }: { label: string; children: ReactNode }) {
  return <Collapse data-zk="for-tech" size="small" items={[{ key: 'tech', label, forceRender: true, children }]} />
}
