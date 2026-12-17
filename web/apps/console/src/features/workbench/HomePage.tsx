import { Navigate, useLocation } from 'react-router'
import { homeTarget } from './homeLogic.ts'

/**
 * `/`（ADR-440）：工作台已取消，任何身份都进入 AI 首页（新对话空状态，第 21.3.3.1 节）。
 * 入口包里只有这一跳转，首页界面随 AI 工作台按需加载（第 12.2 节）。
 */
export function HomePage() {
  const { search } = useLocation()
  return <Navigate to={homeTarget(search)} replace />
}
