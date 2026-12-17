import { describe, expect, it } from 'vitest'
import {
  applyBranding,
  brandingErrors,
  brandingOf,
  LOGO_MAX_BYTES,
  logoFileProblem,
  logoUriProblem,
  lowContrast,
} from './branding.ts'

const b64 = (n: number) => btoa('x'.repeat(n))

describe('branding 校验（与后端 internal/schema/dsl/branding.go 一致，第 5.4 节）', () => {
  it('Logo data URI：只允许 png / webp / svg+xml 的 base64，解码后 ≤ 48 KB', () => {
    expect(logoUriProblem(`data:image/png;base64,${b64(10)}`)).toBeUndefined()
    expect(logoUriProblem(`data:image/svg+xml;base64,${b64(10)}`)).toBeUndefined()
    expect(logoUriProblem(`data:image/jpeg;base64,${b64(10)}`)).toBe('type')
    expect(logoUriProblem('data:image/png,abc')).toBe('type')
    expect(logoUriProblem(`data:image/webp;base64,${b64(LOGO_MAX_BYTES)}`)).toBeUndefined()
    expect(logoUriProblem(`data:image/webp;base64,${b64(LOGO_MAX_BYTES + 3)}`)).toBe('size')
  })
  it('读取文件前先按类型与大小拒绝', () => {
    expect(logoFileProblem({ type: 'image/png', size: 1000 })).toBeUndefined()
    expect(logoFileProblem({ type: 'image/gif', size: 1000 })).toBe('type')
    expect(logoFileProblem({ type: 'image/svg+xml', size: LOGO_MAX_BYTES + 1 })).toBe('size')
  })
  it('各字段规则', () => {
    expect(brandingErrors({})).toEqual({})
    expect(
      brandingErrors({
        title: 'x'.repeat(41),
        primaryColor: 'red',
        home: 'Bad-View',
        footer: 'f'.repeat(201),
        navLayout: 'left',
        density: 'x',
      }),
    ).toEqual({
      title: 'title',
      primaryColor: 'color',
      home: 'home',
      footer: 'footer',
      navLayout: 'enum',
      density: 'enum',
    })
    expect(brandingErrors({ title: '', home: 'deal_board' })).toEqual({ title: 'title' })
  })
  it('主色与白色对比度 < 3:1 时警告（不失败）', () => {
    expect(lowContrast('#3358D4')).toBe(false)
    expect(lowContrast('#FFD666')).toBe(true)
    expect(lowContrast('bad')).toBe(false)
  })
})

const src = `apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: crm
  title: 客户关系
spec:
  icon: briefcase # 图标
  branding:
    title: 销售
    footer: 旧页脚
---
apiVersion: paas.example.com/v1
kind: Object
metadata:
  name: deal
`

describe('applyBranding / brandingOf（写回草稿中 Application.spec.branding，其他文档原样保留）', () => {
  it('读取当前 branding', () => {
    expect(brandingOf(src)).toEqual({ title: '销售', footer: '旧页脚' })
  })
  it('设置与删除键；空串视为删除；保留注释与其他文档', () => {
    const out = applyBranding(src, { title: '销售管理', primaryColor: '#123456', footer: '' })
    expect(brandingOf(out)).toEqual({ title: '销售管理', primaryColor: '#123456' })
    expect(out).toContain('# 图标')
    expect(out.endsWith('kind: Object\nmetadata:\n  name: deal\n')).toBe(true)
  })
  it('全部清空时删除 branding', () => {
    expect(applyBranding(src, {})).not.toContain('branding')
  })
})
