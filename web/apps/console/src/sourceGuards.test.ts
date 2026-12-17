import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 错误显示一律经 describeError / errorText / ErrorState（第 12.10.6 节、ADR-041）：平台缺陷不显示原始消息。
// 这里扫描源码，防止再出现直接显示 e.message / q.error.message 的写法。
const ROOT = fileURLToPath(new URL('.', import.meta.url))
const RAW = [
  /\b\w+\.error\.message\b/,
  /title=\{err\.message\}/,
  /\? e\.message : String\(e\)/,
  /\? error\.message : String\(error\)/,
  /content: f\.message|message\.error\(f\.message\)/,
]
/** 允许的例外：不是把后端错误显示给用户（如解析本地 YAML / 表达式、协议转发）。 */
const ALLOW: ReadonlySet<string> = new Set([])

function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((d) => {
    const p = join(dir, d.name)
    if (d.isDirectory()) return sources(p)
    return /\.tsx?$/.test(d.name) && !/\.test\.tsx?$/.test(d.name) ? [p] : []
  })
}

describe('错误显示不直接使用原始消息（ADR-041）', () => {
  it('源码中没有 e.message / q.error.message 的直接显示', () => {
    const hits: string[] = []
    for (const f of sources(ROOT)) {
      const rel = relative(ROOT, f)
      readFileSync(f, 'utf8')
        .split('\n')
        .forEach((line, i) => {
          if (RAW.some((r) => r.test(line)) && !ALLOW.has(`${rel}:${i + 1}`) && !ALLOW.has(rel))
            hits.push(`${rel}:${i + 1}`)
        })
    }
    expect(hits).toEqual([])
  })
})

describe('空状态不只显示 "暂无数据"（第 12.10.4 节）', () => {
  it("源码中没有 t('common.empty') 的直接使用，改用 EmptyState 写清原因与去处", () => {
    const hits = sources(ROOT)
      .filter((f) => readFileSync(f, 'utf8').includes("t('common.empty')"))
      .map((f) => relative(ROOT, f))
    expect(hits).toEqual([])
  })
})

// 同一 queryKey 只能对应一种数据形状：['platform.app.list'] 由 shared/apps.ts 的 appsQuery 独占（缓存值为数组）。
// 其他页面曾用同一 key 缓存 { items } 对象，侧栏 useApps 读到后 .some 崩溃（"o.some is not a function"）。
describe('应用列表查询共用缓存键时形状一致', () => {
  it("除 shared/apps.ts 外不得直接使用 queryKey ['platform.app.list']", () => {
    const hits: string[] = []
    for (const f of sources(ROOT)) {
      const rel = relative(ROOT, f)
      if (rel === join('shared', 'apps.ts')) continue
      readFileSync(f, 'utf8')
        .split('\n')
        .forEach((line, i) => {
          if (/queryKey:\s*\[\s*'platform\.app\.list'\s*\]/.test(line)) hits.push(`${rel}:${i + 1}`)
        })
    }
    expect(hits).toEqual([])
  })
})

// 首屏预算（第 12.12 节，16-first-screen-perf）：features/*/routes.tsx 随首屏注册，只能引用路由壳与轻量常量，
// 不能静态引用功能领域模块（页面逻辑、对话卡片解析等）；它们由 lazyPage 按需加载。
describe('功能路由文件只引用轻量模块（首屏预算）', () => {
  it('features/*/routes.tsx 不静态引用本功能的领域模块', () => {
    const HEAVY_LOCAL = /from '\.\/(connectors|[A-Z]\w*)\.tsx?'/
    // 首屏页本身（登录页、工作台）按设计随首屏加载
    const FIRST_SCREEN = new Set(['auth', 'workbench'])
    const hits = readdirSync(join(ROOT, 'features'), { withFileTypes: true })
      .filter((d) => d.isDirectory() && !FIRST_SCREEN.has(d.name))
      .map((d) => join(ROOT, 'features', d.name, 'routes.tsx'))
      .filter((f) => {
        try {
          return readFileSync(f, 'utf8')
            .split('\n')
            .some((l) => l.startsWith('import ') && HEAVY_LOCAL.test(l))
        } catch {
          return false
        }
      })
      .map((f) => relative(ROOT, f))
    expect(hits).toEqual([])
  })
})

// 首屏预算（16-first-screen-perf，r8admin）：平台管理的路由表、地址表与分组定义随首屏加载，
// 跳转逻辑、模型页签逻辑、登录方式页都按需加载，不能被静态引用进首屏。
describe('平台管理随首屏的部分只放常量与纯数据（首屏预算，ADR-421）', () => {
  it('adminPaths.ts 只有字符串常量（没有函数、组件与模块引用）', () => {
    const src = readFileSync(join(ROOT, 'features', 'platform-admin', 'adminPaths.ts'), 'utf8')
    expect(src).not.toMatch(/^import /m)
    expect(src).not.toMatch(/\bfunction\b|=>|\bclass\b/)
  })
  it('platform-admin/routes.tsx 不静态引用跳转页、模型页签与登录方式页（它们由 lazyPage 按需加载）', () => {
    const src = readFileSync(join(ROOT, 'features', 'platform-admin', 'routes.tsx'), 'utf8')
    const statics = src
      .split('\n')
      .filter((l) => /^import (?!type )/.test(l))
      .join('\n')
    expect(statics).not.toMatch(
      /legacyRedirect|LegacyAdminRedirect|modelsTabs|ModelsHome|loginMethods|LoginMethodsPage|IdpPage/,
    )
    expect(src).toMatch(/import\('\.\/LegacyAdminRedirect\.tsx'\)/)
    expect(src).toMatch(/import\('\.\/LoginMethodsPage\.tsx'\)/)
  })
  it('shell/consoleNav.ts（管理分组定义）只引用类型', () => {
    const src = readFileSync(join(ROOT, 'shell', 'consoleNav.ts'), 'utf8')
    expect(src.split('\n').filter((l) => /^import (?!type )/.test(l))).toEqual([])
  })
})

describe('全局确认面板只静态带单项确认（首屏预算）', () => {
  it('ConfirmPanel 按需加载批量确认卡', () => {
    const src = readFileSync(join(ROOT, 'confirm', 'ConfirmPanel.tsx'), 'utf8')
    expect(src).not.toMatch(/^import (?!type ).*from '\.\/BatchConfirmView\.tsx'/m)
    expect(src).toMatch(/import\('\.\/BatchConfirmView\.tsx'\)/)
  })
})

describe('AI 首页（空对话）不下载对话渲染（首屏预算，ADR-440）', () => {
  it('PersonalAssistantPage 不静态引用消息流与 "本对话" 抽屉内容，改为有消息时按需加载', () => {
    const src = readFileSync(join(ROOT, 'features', 'assistant', 'PersonalAssistantPage.tsx'), 'utf8')
    const statics = src
      .split('\n')
      .filter((l) => /^import (?!type )/.test(l) || /^\} from '/.test(l))
      .join('\n')
    expect(statics).not.toMatch(/ThreadView|ContextFileCard|WorkspaceBrowser|MessageActions|ConversationBody/)
    expect(src).toMatch(/import\('\.\/ConversationBody\.tsx'\)/)
  })
})

// 跨 feature 依赖收紧（工程化审计 P2）：features/<a>/ 不得新增对 ../<b>/ 的静态引用（含嵌套目录的 ../../<b>/）。
// 现有边是历史遗留，冻结在清单里；新增共享逻辑应上移到 src/shared/、@zeokeel/renderer 或 @zeokeel/api-client。
const CROSS_FEATURE_EDGES: ReadonlySet<string> = new Set([
  'app-admin->builder',
  'app-admin->modeling',
  'assistant->app-admin',
  'assistant->bots',
  'assistant->builder',
  'assistant->connectors',
  'assistant->federation',
  'assistant->me',
  'assistant->pending',
  'assistant->workbench',
  'bots->bot-channel',
  'bots->bot-embed',
  'builder->app-admin',
  'builder->assistant',
  'builder->modeling',
  'builder->platform-admin',
  'connectors->assistant',
  'connectors->federation',
  'me->assistant',
  'me->platform-admin',
  'modeling->builder',
  'pending->workbench',
  'platform-admin->app-admin',
  'platform-admin->assistant',
  'platform-admin->me',
  'site->assistant',
  'site->notifications',
  'workbench->assistant',
  'workbench->federation',
  'workbench->pending',
])

describe('跨 feature 依赖不新增（冻结清单）', () => {
  it('features/* 之间的静态 import 边只允许冻结清单内的组合', () => {
    const features = readdirSync(join(ROOT, 'features'), { withFileTypes: true })
      .filter((d) => d.isDirectory())
      .map((d) => d.name)
    const featureSet = new Set(features)
    const hits: string[] = []
    for (const feature of features) {
      for (const f of sources(join(ROOT, 'features', feature))) {
        const rel = relative(ROOT, f)
        for (const line of readFileSync(f, 'utf8').split('\n')) {
          for (const m of line.matchAll(/from '(?:\.\.\/)+([a-z-]+)\/[^']*'/g)) {
            const target = m[1] ?? ''
            if (target === feature || !featureSet.has(target)) continue
            const edge = `${feature}->${target}`
            if (!CROSS_FEATURE_EDGES.has(edge)) hits.push(`${rel}: ${edge}`)
          }
        }
      }
    }
    expect(hits).toEqual([])
  })
})
