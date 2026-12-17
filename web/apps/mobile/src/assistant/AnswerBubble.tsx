import { Markdown, ZkNavigationProvider } from '@zeokeel/ui'
import type { ReactNode } from 'react'
import { useNavigate } from 'react-router'
import { BASENAME } from '../paths.ts'

/**
 * 助理回答 / 任务结果气泡：受限 Markdown 渲染（第 21.3.7 节，ADR-267）。
 * tail 接在最后一段文字后面（流式光标，ADR-323）。
 * 站内链接经路由在移动端内跳转（应用站点 /a/:app 与桌面端同构）；href 带 /m 前缀，新标签页打开也留在移动端（ADR-290）。
 */
export function AnswerBubble({ text, tail }: { text: string; tail?: ReactNode }) {
  const navigate = useNavigate()
  return (
    <div className="m-bubble">
      <ZkNavigationProvider navigate={(to) => void navigate(to)} basename={BASENAME}>
        <Markdown text={text} tail={tail} />
      </ZkNavigationProvider>
    </div>
  )
}
