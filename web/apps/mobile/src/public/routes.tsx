import type { RouteObject } from 'react-router'
import { withRouteErrors } from '../layout/RouteError.tsx'
import { PublicFormPage } from './PublicFormPage.tsx'
import { PublicNotFound } from './PublicShell.tsx'
import { PublicStatusPage } from './PublicStatusPage.tsx'

/** 公开页面的路由表（basename /p，第 12.13 节）：不需要登录。应用 key 至少 2 个字符，/s/ 不会与应用冲突。 */
export const publicRouteTable: RouteObject[] = withRouteErrors([
  { id: 'public-status', path: '/s/:token', Component: PublicStatusPage },
  { id: 'public-form', path: '/:app/:form', Component: PublicFormPage },
  { id: 'public-404', path: '*', Component: PublicNotFound },
])
