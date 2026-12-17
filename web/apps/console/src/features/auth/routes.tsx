import type { RouteObject } from 'react-router'
import { ConfirmPage } from './ConfirmPage.tsx'
import { ConsentPage } from './ConsentPage.tsx'
import { LoginPage } from './LoginPage.tsx'

// 登录、确认页、授权页不带平台框架（第 12.4 节）。
export const routes: RouteObject[] = [
  { id: 'login', path: '/login', Component: LoginPage, handle: { frame: 'none' } },
  { id: 'confirm', path: '/confirm/:id', Component: ConfirmPage, handle: { frame: 'none' } },
  { id: 'consent', path: '/consent/:id', Component: ConsentPage, handle: { frame: 'none' } },
]
