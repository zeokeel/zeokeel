// AI 工作台顶栏的页面插槽（第 21.3.3 节，ADR-425、426）：外壳在顶栏中间留一块，对话页把本对话的入口
// （已启用连接器的小图标、"本对话" 抽屉按钮）放进去，不另占一行高度。
import { createContext, type ReactNode, useContext } from 'react'
import { createPortal } from 'react-dom'

/** undefined：不在 AI 工作台外壳内（单独渲染页面时就地显示）；null：外壳还没挂载好插槽。 */
const TopbarSlotContext = createContext<HTMLElement | null | undefined>(undefined)

export const TopbarSlotProvider = TopbarSlotContext.Provider

/** 把内容放进外壳顶栏；不在外壳内时就地渲染。 */
export function TopbarSlot({ children }: { children: ReactNode }) {
  const slot = useContext(TopbarSlotContext)
  if (slot === undefined) return <>{children}</>
  if (slot === null) return null
  return createPortal(children, slot)
}
