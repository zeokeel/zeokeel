import { describe, expect, it } from 'vitest'
import { DeploymentTagView } from './DeploymentTag.tsx'
import { renderHtml } from './testing.tsx'

describe('部署环境标识（ADR-097）', () => {
  it('设置了环境标识时显示，预设色名作为标签颜色', async () => {
    const html = await renderHtml(<DeploymentTagView info={{ envLabel: '测试环境', envColor: 'orange' }} />)
    expect(html).toContain('测试环境')
    expect(html).toContain('data-zk="deployment-env"')
    expect(html).toContain('当前环境：测试环境')
    expect(html).toContain('ant-tag-orange')
  })
  it('#RRGGBB 颜色原样使用；没有标识时不渲染', async () => {
    const html = await renderHtml(<DeploymentTagView info={{ envLabel: '正式', envColor: '#cf1322' }} />)
    expect(html).toContain('正式')
    expect(html.toLowerCase()).toContain('#cf1322')
    expect(await renderHtml(<DeploymentTagView info={{ envLabel: '', envColor: 'red' }} />)).toBe('')
    expect(await renderHtml(<DeploymentTagView />)).toBe('')
  })
})
