import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { Chart } from './Chart.tsx'
import { barOption } from './options.ts'

const option = barOption({ categories: ['甲'], series: [{ name: '数量', values: [1] }] })

describe('Chart', () => {
  it('容器是带可访问名称的图像，描述放入可访问描述', () => {
    const html = renderToString(<Chart option={option} title="商机数" description="数量：甲 1" height={240} />)
    expect(html).toContain('role="img"')
    expect(html).toContain('aria-label="商机数"')
    expect(html).toMatch(/aria-describedby="[^"]+"/)
    expect(html).toContain('数量：甲 1')
    expect(html).toContain('height:240px')
  })
  it('无描述时不输出 aria-describedby', () => {
    const html = renderToString(<Chart option={option} title="商机数" />)
    expect(html).not.toContain('aria-describedby')
  })
})
