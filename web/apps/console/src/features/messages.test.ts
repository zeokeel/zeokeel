import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { PLATFORM_ABILITIES } from '@zeokeel/api-client'
import { resources } from '@zeokeel/i18n'
import { describe, expect, it } from 'vitest'
import { createConsoleI18n, ensurePageMessages } from '../shared/i18n.ts'
import { lazyPage } from './lazy.tsx'
import { featureMessages, loadPageMessages, messageModules, pageMessageLoaders } from './messages.ts'
import { collectMessages } from './registry.ts'
import type { FeatureMessages, MessageTree } from './types.ts'

function keys(t: MessageTree, prefix = ''): string[] {
  return Object.entries(t).flatMap(([k, v]) => (typeof v === 'string' ? [`${prefix}${k}`] : keys(v, `${prefix}${k}.`)))
}

function lookup(t: MessageTree, path: string): unknown {
  return path.split('.').reduce<unknown>((o, p) => (o && typeof o === 'object' ? (o as MessageTree)[p] : undefined), t)
}

const pageModules: Record<string, FeatureMessages> = {}
for (const [f, load] of Object.entries(pageMessageLoaders)) pageModules[f] = await load()

describe('功能文案（features/*/i18n.ts 与 i18n.lazy.ts，第 12.7 节）', () => {
  it.each([...Object.keys(messageModules), ...Object.keys(pageModules)])(
    '%s：zh-CN 与 en-US 键集合一致、没有空文案',
    (file) => {
      const m = (messageModules[file] ?? pageModules[file])?.messages as Record<'zh-CN' | 'en-US', MessageTree>
      expect(keys(m['en-US']).sort()).toEqual(keys(m['zh-CN']).sort())
      for (const lng of ['zh-CN', 'en-US'] as const) {
        for (const k of keys(m[lng])) expect(lookup(m[lng], k), `${lng}:${k}`).not.toBe('')
      }
    },
  )

  it('createConsoleI18n 加载功能文案（含页面文案），且不覆盖 @zeokeel/i18n 的核心文案', async () => {
    const zh = await createConsoleI18n('zh-CN')
    expect(zh.t('common.yes')).toBe('是')
    for (const k of keys(featureMessages['zh-CN'])) expect(zh.exists(k), k).toBe(true)
    for (const k of keys((await loadPageMessages())['zh-CN'])) expect(zh.exists(k), k).toBe(true)
    const en = await createConsoleI18n('en-US')
    expect(en.t('common.yes')).toBe('Yes')
  })

  it('首屏文案与页面文案没有重复的叶子键', () => {
    expect(() => collectMessages({ ...messageModules, ...pageModules })).not.toThrow()
  })
})

// 首屏体积（第 12.2 节、ADR-215）：功能文案分两份——i18n.ts 随入口加载（导航标签、首屏页面用到的文案），
// i18n.lazy.ts 与按需页面一起加载。入口只带首屏文案。
describe('页面文案按需加载（ADR-215）', () => {
  it('入口携带的功能文案不超过 40 KB', () => {
    expect(JSON.stringify(featureMessages).length).toBeLessThan(40_000)
  })

  it('deferPageMessages：页面文案在 ensurePageMessages 之后才加入', async () => {
    const pageKey = keys((await loadPageMessages())['zh-CN'])[0] as string
    const i18n = await createConsoleI18n('zh-CN', { deferPageMessages: true })
    expect(i18n.exists(pageKey)).toBe(false)
    await ensurePageMessages()
    expect(i18n.exists(pageKey)).toBe(true)
    // 已经加载过：之后创建的实例立即带上
    const later = await createConsoleI18n('en-US', { deferPageMessages: true })
    expect(later.exists(pageKey)).toBe(true)
  })

  // 入口可达的源码（从 main.tsx 沿静态 import 与 eager glob 走到的模块）里出现的功能文案键，必须在首屏文案中：
  // 首屏页面（登录、确认、授权、工作台）与外壳不会等待页面文案。模板字符串（`ns.x.${k}`）要求整个前缀子树在首屏文案中。
  it('入口可达源码引用的功能文案键都在首屏文案中', () => {
    const src = fileURLToPath(new URL('..', import.meta.url))
    const web = resolve(src, '../../..')
    const resolveSpec = (from: string, spec: string): string | undefined => {
      let base: string
      if (spec.startsWith('.')) base = resolve(dirname(from), spec)
      else if (spec.startsWith('@zeokeel/')) {
        const [, p, ...rest] = spec.split('/')
        base = `${web}/packages/${p}/src/${rest.length ? rest.join('/') : 'index'}`
      } else return undefined
      return [base, `${base}.ts`, `${base}.tsx`, `${base}/index.ts`, `${base}/index.tsx`].find(
        (c) => existsSync(c) && statSync(c).isFile() && /\.tsx?$/.test(c),
      )
    }
    const seen = new Set<string>()
    const queue = [`${src}/main.tsx`]
    while (queue.length) {
      const f = queue.pop() as string
      if (seen.has(f)) continue
      seen.add(f)
      const text = readFileSync(f, 'utf8')
      for (const g of text.matchAll(/import\.meta\.glob[^(]*\(\s*'\.\/\*\/([^']+)'\s*,\s*\{\s*eager:\s*true/g)) {
        for (const d of readdirSync(dirname(f))) {
          const c = `${dirname(f)}/${d}/${g[1]}`
          if (existsSync(c)) queue.push(c)
        }
      }
      for (const m of text.matchAll(/^\s*(?:import|export)\s+(?!type\b)(?:[^'"]*?\sfrom\s+)?['"]([^'"]+)['"]/gms)) {
        const r = resolveSpec(f, m[1] as string)
        if (r) queue.push(r)
      }
    }
    const pageNs = new Set(Object.values(pageModules).flatMap((m) => Object.keys(m.messages['zh-CN'])))
    const eager = featureMessages['zh-CN']
    const missing: string[] = []
    for (const f of seen) {
      if (/i18n(\.lazy)?\.ts$|Messages\.ts$/.test(f)) continue
      for (const m of readFileSync(f, 'utf8').matchAll(/['"`]([a-zA-Z]+(?:\.[a-zA-Z0-9_]+)+)(\.\$\{)?/g)) {
        const key = m[1] as string
        if (!pageNs.has(key.split('.')[0] as string)) continue
        // 平台权限集的 ability（admin.users 等，第 8.11 节）不是文案键
        if ((PLATFORM_ABILITIES as readonly string[]).includes(key)) continue
        // @zeokeel/i18n 核心文案中已有（同名命名空间，如 runtime.*）：不依赖功能文案
        if (lookup(resources['zh-CN'] as unknown as MessageTree, key) !== undefined) continue
        const v = lookup(eager, key)
        // 模板前缀：整个子树在首屏文案中；普通键：叶子在首屏文案中
        if (m[2] ? typeof v !== 'object' : typeof v !== 'string')
          missing.push(`${key}${m[2] ? '.*' : ''} ← ${f.slice(web.length + 1)}`)
      }
    }
    expect([...new Set(missing)].sort()).toEqual([])
  })
})

function PageStub() {
  return null
}

describe('lazyPage 等待页面文案（ADR-215）', () => {
  it('页面模块与页面文案都就绪后才返回组件', async () => {
    const pageKey = keys((await loadPageMessages())['zh-CN'])[0] as string
    const i18n = await createConsoleI18n('zh-CN', { deferPageMessages: true })
    const r = await lazyPage(
      async () => ({ Page: PageStub }),
      (m) => m.Page,
    ).lazy()
    expect(r.Component).toBe(PageStub)
    expect(i18n.exists(pageKey)).toBe(true)
  })
})
