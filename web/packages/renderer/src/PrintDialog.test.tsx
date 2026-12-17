import { describe, expect, it } from 'vitest'
import { PrintFrame } from './PrintDialog.tsx'
import { render } from './testing.tsx'

describe('PrintFrame（打印预览，ADR-087）', () => {
  it('在禁止脚本的沙箱 iframe 中预览', async () => {
    const html = await render(<PrintFrame html={'<p>采购订单</p><script>alert(1)</script>'} title="采购订单" />)
    expect(html).toContain('sandbox="allow-same-origin allow-modals"')
    expect(html).not.toContain('allow-scripts')
    expect(html).toContain('data-print-preview')
    expect(html).toMatch(/srcDoc="|srcdoc="/i)
  })
})
