import type { ComponentType } from 'react'
import type { RouteObject } from 'react-router'
import type { FeatureMessages, FeatureModule, FeatureRouteHandle, MessageTree, NavItem, RouteFrame } from './types.ts'

export type { FeatureModule } from './types.ts'

export interface CollectedFeatures {
  bare: RouteObject[]
  shell: RouteObject[]
  app: RouteObject[]
  /** 应用站点页面（frame: site），路径相对 /a/:app 与 /t/:app（第 12.12 节）。 */
  site: RouteObject[]
  /** 构建工作室页面（frame: studio），路径相对 /studio/:app（第 12.11.3 节）。 */
  studio: RouteObject[]
  /** 功能导出的工作室布局（没有时工作室页面直接渲染在控制台外壳中）。 */
  studioLayout?: ComponentType
  nav: NavItem[]
}

const APP_PREFIX = /^\/?apps\/:app(\/|$)/
const SITE_PREFIX = /^\/?[at]\/:app(\/|$)/
const STUDIO_PREFIX = /^\/?studio\/:app(\/|$)/

function featureName(file: string): string {
  return file.split('/').at(-2) ?? file
}

function frameOf(r: RouteObject): RouteFrame {
  const h = r.handle as FeatureRouteHandle | undefined
  if (h?.frame) return h.frame
  return r.path && APP_PREFIX.test(r.path) ? 'app' : 'shell'
}

/** 框架内的路由一律改为相对路径（去掉前导 / 与 apps/:app/ 前缀）。 */
function relative(r: RouteObject, frame: RouteFrame): RouteObject {
  if (frame === 'none' || r.path === undefined) return r
  let path = r.path.replace(frame === 'site' ? SITE_PREFIX : frame === 'studio' ? STUDIO_PREFIX : APP_PREFIX, '')
  path = path.replace(/^\/+/, '')
  return { ...r, path } as RouteObject
}

/** 收集 features/*\/routes.tsx：按框架分组路由、合并导航（按 order、key 排序）；重复的路由 ID 或导航 key 报错。 */
export function collectFeatures(modules: Record<string, FeatureModule>): CollectedFeatures {
  const out: CollectedFeatures = { bare: [], shell: [], app: [], site: [], studio: [], nav: [] }
  let layoutFrom: string | undefined
  const ids = new Map<string, string>()
  const navKeys = new Map<string, string>()
  for (const file of Object.keys(modules).sort()) {
    const mod = modules[file] as FeatureModule
    const name = featureName(file)
    for (const r of mod.routes ?? []) {
      if (!r.id) throw new Error(`功能 ${name} 的路由缺少 id（path = ${r.path ?? '(index)'}）`)
      const prev = ids.get(r.id)
      if (prev) throw new Error(`路由 id ${r.id} 重复：${prev}、${name}`)
      ids.set(r.id, name)
      const frame = frameOf(r)
      const target = { none: out.bare, app: out.app, site: out.site, studio: out.studio, shell: out.shell }[frame]
      target.push(relative(r, frame))
    }
    if (mod.studioLayout) {
      if (layoutFrom) throw new Error(`studioLayout 只能由一个功能导出：${layoutFrom}、${name}`)
      layoutFrom = name
      out.studioLayout = mod.studioLayout
    }
    for (const n of mod.nav ?? []) {
      const k = `${n.group}/${n.key}`
      const prev = navKeys.get(k)
      if (prev) throw new Error(`导航项 ${k} 重复：${prev}、${name}`)
      navKeys.set(k, name)
      out.nav.push(n)
    }
  }
  out.nav.sort((a, b) => (a.order ?? 100) - (b.order ?? 100) || a.key.localeCompare(b.key))
  return out
}

function merge(into: MessageTree, from: MessageTree, path: string): void {
  for (const [k, v] of Object.entries(from)) {
    if (k === '__proto__' || k === 'constructor' || k === 'prototype') {
      throw new Error(`文案键非法：${path ? `${path}.${k}` : k}`)
    }
    const p = path ? `${path}.${k}` : k
    const cur = Object.hasOwn(into, k) ? into[k] : undefined
    if (cur === undefined) {
      into[k] = typeof v === 'string' ? v : structuredClone(v)
    } else if (typeof cur === 'string' || typeof v === 'string') {
      throw new Error(`文案键 ${p} 在多个功能中定义`)
    } else {
      merge(cur, v, p)
    }
  }
}

/** 合并 features/*\/i18n.ts 的文案；同一个叶子键在两个功能中出现时报错。 */
export function collectMessages(modules: Record<string, FeatureMessages>): FeatureMessages['messages'] {
  const out: FeatureMessages['messages'] = { 'zh-CN': {}, 'en-US': {} }
  for (const file of Object.keys(modules).sort()) {
    const m = (modules[file] as FeatureMessages).messages
    merge(out['zh-CN'], m['zh-CN'], '')
    merge(out['en-US'], m['en-US'], '')
  }
  return out
}
