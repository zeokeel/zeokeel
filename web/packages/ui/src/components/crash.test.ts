import { describe, expect, it } from 'vitest'
import { crashSummary, diagnosticText, isChunkLoadError, newDiagnosticId } from './crash.ts'

describe('错误边界的诊断信息（ADR-260）', () => {
  it('诊断编号：ZK- + 时间（36 进制大写）+ 4 位随机', () => {
    const id = newDiagnosticId(1_765_000_000_000, () => 0.5)
    expect(id).toMatch(/^ZK-[0-9A-Z]+-[0-9A-Z]{4}$/)
    expect(id.split('-')[1]).toBe((1_765_000_000_000).toString(36).toUpperCase())
    expect(newDiagnosticId()).not.toBe(newDiagnosticId())
  })

  it('识别前端模块下载失败（新版本发布后旧页面按需加载）', () => {
    expect(isChunkLoadError(new TypeError('Failed to fetch dynamically imported module: https://x/assets/a.js'))).toBe(
      true,
    )
    expect(isChunkLoadError(new TypeError('Importing a module script failed.'))).toBe(true)
    expect(isChunkLoadError(new Error('error loading dynamically imported module'))).toBe(true)
    expect(isChunkLoadError(Object.assign(new Error('x'), { name: 'ChunkLoadError' }))).toBe(true)
    expect(isChunkLoadError(new Error('Unable to preload CSS for /assets/a.css'))).toBe(true)
    expect(isChunkLoadError(new TypeError("Cannot read properties of undefined (reading 'map')"))).toBe(false)
    expect(isChunkLoadError('boom')).toBe(false)
  })

  it('错误摘要：Error 为 名称: 消息；路由错误响应为状态；其他转字符串', () => {
    expect(crashSummary(new TypeError('a is undefined'))).toBe('TypeError: a is undefined')
    expect(crashSummary({ status: 404, statusText: 'Not Found', internal: true, data: '' })).toBe('HTTP 404 Not Found')
    expect(crashSummary('boom')).toBe('boom')
    expect(crashSummary(undefined)).toBe('未知错误')
  })

  it('诊断文本含编号、时间、地址、错误与浏览器，不含页面数据', () => {
    const s = diagnosticText({
      id: 'ZK-ABC-1234',
      error: new TypeError('x is not a function'),
      at: new Date('2026-12-15T02:00:00Z'),
      href: 'https://paas.example/a/crm/objects/customer',
      userAgent: 'Mozilla/5.0 Chrome/140',
    })
    expect(s).toContain('诊断编号：ZK-ABC-1234')
    expect(s).toContain('时间：2026-12-15T02:00:00.000Z')
    expect(s).toContain('地址：https://paas.example/a/crm/objects/customer')
    expect(s).toContain('错误：TypeError: x is not a function')
    expect(s).toContain('浏览器：Mozilla/5.0 Chrome/140')
  })

  it('诊断文本的地址去掉查询参数中的令牌类参数', () => {
    const s = diagnosticText({
      id: 'ZK-1-AAAA',
      error: new Error('x'),
      at: new Date(0),
      href: 'https://p/x?token=abc&q=1#code=zz',
      userAgent: '',
    })
    expect(s).not.toContain('abc')
    expect(s).not.toContain('zz')
    expect(s).toContain('q=1')
  })
})
