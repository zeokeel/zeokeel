import { describe, expect, it } from 'vitest'
import { applyBasicInfo, basicInfoErrors, basicInfoOf } from './basicInfo.ts'

const SRC = `# 应用
apiVersion: paas.example.com/v1
kind: Application
metadata:
  name: crm
  title: 客户管理 # 名称
spec: {timezone: Asia/Shanghai}
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: customer, title: 客户}
spec: {}
`

describe('基本信息（Application 的 metadata.title / description，第 5.4、12.2 节）', () => {
  it('读取名称与描述', () => {
    expect(basicInfoOf(SRC)).toEqual({ title: '客户管理', description: '' })
    expect(basicInfoOf('')).toEqual({ title: '', description: '' })
  })
  it('写回 Application，保留注释与其他文档；描述为空时删除', () => {
    const out = applyBasicInfo(SRC, { title: '销售管理', description: '管理客户与商机' })
    expect(basicInfoOf(out)).toEqual({ title: '销售管理', description: '管理客户与商机' })
    expect(out).toContain('# 应用')
    expect(out).toContain('metadata: {name: customer, title: 客户}')
    expect(applyBasicInfo(out, { title: '销售管理', description: '' })).not.toContain('description')
  })
  it('没有 Application 时报错', () => {
    expect(() => applyBasicInfo('', { title: 'x', description: '' })).toThrow()
  })
  it('名称必填且不超过 64 字；描述不超过 1024 字', () => {
    expect(basicInfoErrors({ title: ' ', description: '' })).toEqual({ title: 'required' })
    expect(basicInfoErrors({ title: 'a'.repeat(65), description: 'b'.repeat(1025) })).toEqual({
      title: 'tooLong',
      description: 'tooLong',
    })
    expect(basicInfoErrors({ title: '客户管理', description: '' })).toEqual({})
  })
})
