import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { contrastRatio } from '../theme/contrast.ts'
import { AppIcon } from './AppIcon.tsx'
import { APP_COLOR_PALETTE, appColor } from './appColor.ts'

// 应用图标缺省配色按名称稳定生成（ADR-289）
describe('appColor', () => {
  it('同名同色、结果在调色板内', () => {
    expect(appColor('客户关系管理')).toBe(appColor('客户关系管理'))
    expect(APP_COLOR_PALETTE).toContain(appColor('合同管理'))
    expect(APP_COLOR_PALETTE).toContain(appColor(''))
  })

  it('不同名称分散到多个颜色', () => {
    const names = ['客户关系管理', '合同管理', '费用报销', '固定资产', '采购管理', '项目管理', '招聘', '库存']
    expect(new Set(names.map(appColor)).size).toBeGreaterThanOrEqual(4)
  })

  it('调色板每个颜色与白字对比度 ≥ 4.5:1', () => {
    expect(APP_COLOR_PALETTE.length).toBe(8)
    for (const c of APP_COLOR_PALETTE) expect(contrastRatio(c, '#ffffff')).toBeGreaterThanOrEqual(4.5)
  })

  it('AppIcon：没有主色时用名称配色，设置了主色时不变', () => {
    const auto = renderToString(<AppIcon name="合同管理" />)
    expect(auto).toContain(`background:${appColor('合同管理')}`)
    const set = renderToString(<AppIcon name="合同管理" color="#1677FF" />)
    expect(set).toContain('background:#1677FF')
    const bad = renderToString(<AppIcon name="合同管理" color="blue" />)
    expect(bad).toContain(`background:${appColor('合同管理')}`)
  })
})
