import type { ReactNode } from 'react'

export interface SectionProps {
  title: ReactNode
  /** 标题右侧（"查看全部" 链接等）。 */
  extra?: ReactNode
  children: ReactNode
  /** 内容区不加内边距（列表行自带内边距时）。 */
  flush?: boolean
  id?: string
}

/** 平铺区块：白底、1px 边框、8 圆角，无阴影；标题 16/600（工作台、概览页的分区）。 */
export function Section({ title, extra, children, flush, id }: SectionProps) {
  const headingId = id ? `${id}-title` : undefined
  return (
    <section className="zk-section" data-zk="section" aria-labelledby={headingId}>
      <div className="zk-section-head">
        <h2 className="zk-section-title" id={headingId}>
          {title}
        </h2>
        {extra}
      </div>
      {flush ? children : <div className="zk-section-body">{children}</div>}
    </section>
  )
}
