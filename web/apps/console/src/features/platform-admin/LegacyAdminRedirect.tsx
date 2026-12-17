// 旧地址跳转页（ADR-421）：与功能页一样按需加载，不进首屏。
import { Navigate, useLocation } from 'react-router'
import { legacyAdminTarget } from './legacyRedirect.ts'

export function LegacyAdminRedirect() {
  const { pathname, search, hash } = useLocation()
  return <Navigate to={legacyAdminTarget(pathname, search, hash)} replace />
}
