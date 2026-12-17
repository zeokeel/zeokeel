import { Markdown } from '@zeokeel/ui'
import type { MouseEvent, ReactNode } from 'react'

/**
 * 对话中的助理回复 / 任务结果：受限 Markdown 渲染（第 21.3.4 节，ADR-267）。
 * 点开回答里的站内链接时通知宿主（抽屉内据此收起抽屉，与步骤条的应用去处一致）。
 */
export function AnswerMarkdown({
  text,
  tail,
  onNavigate,
}: {
  text: string
  tail?: ReactNode
  onNavigate?: (() => void) | undefined
}) {
  const click = (e: MouseEvent<HTMLDivElement>) => {
    const a = (e.target as HTMLElement).closest?.('a[href]')
    if (onNavigate && a?.getAttribute('href')?.startsWith('/')) onNavigate()
  }
  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: 只监听内部链接的点击（键盘回车同样触发 click），本身不可交互
    // biome-ignore lint/a11y/useKeyWithClickEvents: 同上
    <div onClick={click}>
      <Markdown text={text} tail={tail} />
    </div>
  )
}
