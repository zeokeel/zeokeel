import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 状态与文案的源码守卫（ADR-130~133）：空状态统一用 @zeokeel/ui 的 EmptyState（区块级 inline / 整页级），
// 不直接使用 antd / antd-mobile 的 Empty（默认插画与全站线框插画风格不一）。
const WEB = fileURLToPath(new URL('../../../', import.meta.url))
const ROOTS = ['apps/console/src', 'apps/mobile/src', 'packages']

function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((d) => {
    const p = join(dir, d.name)
    if (d.isDirectory()) return d.name === 'node_modules' || d.name === 'dist' ? [] : sources(p)
    return /\.tsx?$/.test(d.name) && !/\.test\.tsx?$/.test(d.name) ? [p] : []
  })
}

const files = ROOTS.flatMap((r) => sources(join(WEB, r)))

function hits(re: RegExp): string[] {
  return files.flatMap((f) =>
    readFileSync(f, 'utf8')
      .split('\n')
      .flatMap((line, i) => (re.test(line) ? [`${relative(WEB, f)}:${i + 1}`] : [])),
  )
}

describe('空状态统一用 EmptyState（ADR-131）', () => {
  it('不从 antd / antd-mobile 引入 Empty', () => {
    // 单行与多行 import 都匹配
    const found = files.flatMap((f) => {
      const src = readFileSync(f, 'utf8')
      const m = src.match(/import \{([^}]*)\} from 'antd(-mobile)?'/g) ?? []
      return m.some((s) => /(^|[\s,{])Empty([\s,}]|$)/.test(s)) ? [relative(WEB, f)] : []
    })
    expect(found).toEqual([])
  })

  it('不使用 <Empty 与 Empty.PRESENTED_IMAGE_*', () => {
    expect(hits(/<Empty[\s/>]|Empty\.PRESENTED_IMAGE/)).toEqual([])
  })
})

describe('查询重试策略（ADR-130）', () => {
  it('移动端每个 QueryClient 都使用 shouldRetryQuery（含测试版站点的独立缓存）', () => {
    const own = hits(/new QueryClient\(/).filter((h) => h.startsWith('apps/mobile/src/'))
    expect(own.length).toBeGreaterThan(0)
    for (const h of own) {
      const file = h.slice(0, h.lastIndexOf(':'))
      expect(readFileSync(join(WEB, file), 'utf8'), file).toMatch(/retry: shouldRetryQuery/)
    }
  })
  it('控制台不在 createQueryClient 之外另建 QueryClient（测试版站点的独立缓存同样经它创建）', () => {
    const own = hits(/new QueryClient\(/).filter(
      (h) => h.startsWith('apps/console/src/') && !h.includes('/queryClient.ts'),
    )
    expect(own).toEqual([])
  })
})

// B7（ADR-369）：返回裸枚举值（waiting_user、budget_exhausted…）的函数不能直接交给 t()，
// 否则缺少命名空间前缀，界面上会原样显示状态码。必须写成 t(`某命名空间.${taskStateKey(x)}`)。
describe('状态码不直接作为文案键（ADR-369）', () => {
  const BARE =
    /\bt\(\s*(?:\w+\.)?(taskStateKey|taskReasonKey|turnFailReasonKey|skipReasonKey|memorySourceKey|autoRuleReasonKey|avatarPresetKey)\(/
  it('t() 的参数不是裸枚举函数的返回值', () => {
    expect(hits(BARE)).toEqual([])
  })
  it('守卫本身能识别错误写法', () => {
    expect(BARE.test('{t(assistantThread.taskStateKey(c.lastTask.state))}')).toBe(true)
    // biome-ignore lint/suspicious/noTemplateCurlyInString: 测试数据就是源码文本
    expect(BARE.test('{t(`mobile.assistant.taskState.${assistantThread.taskStateKey(s)}`)}')).toBe(false)
  })
})
