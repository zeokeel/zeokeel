import { describe, expect, it } from 'vitest'
import { collectFeatures } from '../registry.ts'
import { nav, routes, studioLayout } from './routes.tsx'

describe('builder 路由（第 12.2 节）', () => {
  const f = collectFeatures({ './builder/routes.tsx': { routes, nav, studioLayout } })
  it('控制台外壳：/new、/templates、/templates/:name', () => {
    expect(f.shell.map((r) => r.path)).toEqual(['new', 'templates', 'templates/:name'])
  })
  it('构建工作室：概览（index）、AI 构建、流程与审批、页面与导航、测试版、发布、运行记录、使用情况', () => {
    expect(f.studio.map((r) => (r.index ? '' : r.path))).toEqual([
      '',
      'build',
      'flows/:name?',
      'pages',
      'test',
      'publish',
      'runs',
      'usage',
      'settings/appearance',
    ])
  })
  it('导出构建工作室外壳', () => {
    expect(f.studioLayout).toBe(studioLayout)
  })
})
