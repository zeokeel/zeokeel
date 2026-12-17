import type { RouteObject } from 'react-router'
import type { NavItem } from '../types.ts'

// 仪表盘没有独立路由：路由表固定（第 12.2 节），仪表盘就是 /apps/:app/views/:view 中 type = dashboard 的视图。
// 该路由由 records 功能注册，其 ViewRoute 渲染渲染器的 ViewPage，ViewPage 对 type = dashboard 渲染 DashboardView。
// 本目录的 DashboardRoute 供需要单独嵌入仪表盘的页面使用。
export const routes: RouteObject[] = []

export const nav: NavItem[] = []
