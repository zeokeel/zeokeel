// 输入框工具行的 "本次对话使用的连接器" 菜单：打开时就停在入口正上方，不先出现在别处再挪过来（漂移）。
import { installAssistant } from '../../mock/assistant.ts'
import { installConnectors } from '../../mock/connectors.ts'
import { installPersonalMcp } from '../../mock/personalMcp.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('欢迎页打开连接器菜单：弹层从第一帧起贴着入口，位置不漂移 @mock', async ({ page, context, backend, crm, loginAs }) => {
  await installAssistant(backend, context)
  // 输入框只显示已授权的连接器（ADR-502）：开放给全员并已授权
  const m = installConnectors(backend)
  m.grants.set('demo', [{ subjectType: 'all', label: '全员' }])
  m.accounts.set(`${crm.users.sales1.id}:demo`, { status: 'connected', mode: 'personal' })
  installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  const entry = page.locator('[data-zk="assistant-composer"] [data-action="mcp-session-open"]')
  await expect(entry).toBeVisible({ timeout: 15_000 })
  await page.waitForTimeout(800)
  const samples = await page.evaluate(async () => {
    const btn = document.querySelector('[data-zk="assistant-composer"] [data-action="mcp-session-open"]') as HTMLElement
    const out: { t: number; top: number; bottom: number; left: number; entryTop: number }[] = []
    const t0 = performance.now()
    btn.click()
    await new Promise<void>((done) => {
      const tick = () => {
        // 量弹层外层（定位作用的元素，不参与缩放动画）
        const pop = document.querySelector('.ant-popover:not(.ant-popover-hidden):has([data-zk="mcp-session-menu"])') as HTMLElement | null
        const e = btn.getBoundingClientRect()
        if (pop) {
          const r = pop.getBoundingClientRect()
          out.push({ t: Math.round(performance.now() - t0), top: Math.round(r.top), bottom: Math.round(r.bottom), left: Math.round(r.left), entryTop: Math.round(e.top) })
        }
        if (performance.now() - t0 < 1200) requestAnimationFrame(tick)
        else done()
      }
      requestAnimationFrame(tick)
    })
    return out
  })
  expect(samples.length).toBeGreaterThan(5)
  const last = samples.at(-1)
  if (!last) throw new Error('没有采到弹层位置')
  expect(last.bottom).toBeLessThanOrEqual(last.entryTop)
  expect(last.entryTop - last.bottom).toBeLessThan(24)
  for (const s of samples) {
    if (s.top < -1000) continue // 尚未定位（屏幕外），还看不见
    expect(Math.abs(s.bottom - last.bottom), `t=${s.t}ms`).toBeLessThan(3)
    expect(Math.abs(s.left - last.left), `t=${s.t}ms`).toBeLessThan(3)
  }
})
