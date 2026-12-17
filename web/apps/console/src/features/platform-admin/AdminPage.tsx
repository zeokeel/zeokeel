import { PageHeader } from '@zeokeel/ui'
import type { ReactNode } from 'react'

/** 平台管理页面的外框：与 "我的应用" 等页面相同的页头（PageHeader，第 12.10.4 节），内容在其下方。 */
export function AdminPage({
  title,
  description,
  actions,
  children,
}: {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  children: ReactNode
}) {
  return (
    <div data-zk="admin-page">
      <PageHeader title={title} description={description} actions={actions} />
      {children}
    </div>
  )
}
