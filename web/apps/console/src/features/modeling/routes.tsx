import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import { STUDIO_DEVELOP } from '../nav.ts'
import type { NavItem } from '../types.ts'

// 设计器较重（xyflow、Monaco），按需加载
export const routes: RouteObject[] = [
  {
    id: 'app-admin-modeling',
    // /model 与深链接 /model/:object 是同一路由（可选段）：切换对象时页面不重新挂载，未保存的修改不丢失
    path: 'model/:object?',
    ...lazyPage(
      () => import('./ModelingFocus.tsx'),
      (m) => m.ModelPage,
    ),
    handle: { frame: 'studio', requires: STUDIO_DEVELOP },
  },
]

export const nav: NavItem[] = [
  {
    key: 'modeling',
    group: 'app-admin',
    label: 'modeling.title',
    path: 'model',
    order: 15,
    requires: { capability: '{app}.dsl.draft.save' },
  },
]
